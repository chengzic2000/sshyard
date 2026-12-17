package app

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Licoy/sshyard/internal/ai/acp"
	"github.com/Licoy/sshyard/internal/ai/acp/detect"
	"github.com/Licoy/sshyard/internal/ai/policy"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

const acpOptionTimeout = 30 * time.Second

type acpRefusal struct {
	category string
	id       string // the exact thinking selector to clear, even if it disappeared
}

func rejectedACPOption(err error, fallback acp.Option) acpRefusal {
	var thinking *acp.ThinkingError
	switch {
	case errors.Is(err, acp.ErrModel):
		return acpRefusal{category: acp.CategoryModel}
	case errors.As(err, &thinking):
		return acpRefusal{category: acp.CategoryThought, id: thinking.ID}
	default:
		return acpRefusal{category: fallback.Category, id: fallback.ID}
	}
}

func (s *aiState) acpChanging() bool { return s.acp != nil && s.acp.changing }
func (s *aiState) acpBlocked() bool  { return s.acpChanging() || s.acpRefused.category != "" }

// Defaults are shared by all panes of an agent. Only one pane may
// change them while waiting for that agent to confirm a selection.
func (a *App) acpOptionBusy(c *conn, agentID string) bool {
	if c.ai.running || c.ai.interrupting {
		return true
	}
	for _, other := range a.conns {
		if other.ai != nil && other.ai.acpChanging() && other.ai.acp.config.ID == agentID {
			return true
		}
	}
	return false
}

func (a *App) saveACPChoice(cfg settings.ACPConfig) error {
	s := a.settings
	s.AIACPAgents = slices.Clone(s.AIACPAgents)
	for i, current := range s.AIACPAgents {
		if current.SameLaunch(cfg) {
			s.AIACPAgents[i] = cfg
			return a.ApplySettings(s)
		}
	}
	return errAIBackend
}

// clearACPChoice removes just the rejected preference, even when the
// agent no longer advertises the selector.
func (a *App) clearACPChoice(c *conn, agentID string) {
	cfg, ok := a.settings.ACP(c.ai.agent)
	if !ok || cfg.ID != agentID || a.acpOptionBusy(c, agentID) {
		return
	}
	opts, _ := a.acpOptions(c, cfg)
	cfg.Options = maps.Clone(cfg.Options)
	if refused := c.ai.acpRefused; refused.category == acp.CategoryThought {
		delete(cfg.Options, refused.id)
	} else {
		delete(cfg.Options, acp.ModelOptionID(cfg.ModelOptionID, cfg.Options, opts))
		cfg.ModelOptionID = ""
	}
	if err := a.saveACPChoice(cfg); err != nil {
		a.acpChoiceFailed(c, cfg, "save")
		return
	}
	a.closeACP(c)
	c.ai.acpRefused = acpRefusal{}
}

// Before the first turn the choice is a preference, verified in the
// actual session before prompting. A live session must confirm it first.
func (a *App) chooseACPOption(c *conn, agentID, optID, value string) {
	cfg, ok := a.settings.ACP(c.ai.agent)
	if !ok || cfg.ID != agentID || a.acpOptionBusy(c, agentID) {
		return
	}
	opts, _ := a.acpOptions(c, cfg)
	o, ok := acp.Find(opts, optID)
	if _, offered := o.Value(value); !ok || !offered {
		return
	}
	cfg.Options = maps.Clone(cfg.Options)
	if cfg.Options == nil {
		cfg.Options = map[string]string{}
	}
	if o.Category == acp.CategoryModel {
		delete(cfg.Options, acp.ModelOptionID(cfg.ModelOptionID, cfg.Options, opts))
		cfg.ModelOptionID = optID
	}
	cfg.Options[optID] = value
	if c.ai.acp == nil {
		if err := a.saveACPChoice(cfg); err != nil {
			a.acpChoiceFailed(c, cfg, "save")
			return
		}
		if c.ai.acpRefused.category == o.Category || o.Category == acp.CategoryModel {
			c.ai.acpRefused = acpRefusal{}
		}
		return
	}
	a.switchACPOption(c, cfg, o)
}

func (a *App) switchACPOption(c *conn, cfg settings.ACPConfig, o acp.Option) {
	state, r := c.ai, c.ai.acp
	logConfig := cfg
	if o.Category == acp.CategoryThought {
		logConfig = r.config
	}
	r.changing = true
	a.acpWG.Add(1)
	go func() {
		defer a.acpWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), acpOptionTimeout)
		defer cancel()
		_, err := r.session.SetOption(ctx, o.ID, cfg.Options[o.ID])
		if err == nil && o.Category == acp.CategoryModel {
			err = r.session.PreferThinking(ctx, cfg.Options)
		}
		a.post(func() {
			if a.conns[c.id] != c || c.ai != state || state.acp != r {
				return
			}
			r.changing = false
			if err != nil {
				state.acpRefused = rejectedACPOption(err, o)
				stage := "option"
				if state.acpRefused.category == acp.CategoryModel {
					stage = "model"
				}
				a.acpChoiceFailed(c, logConfig, stage)
				return
			}
			if err := a.saveACPChoice(cfg); err != nil {
				state.acpRefused = rejectedACPOption(err, o)
				a.acpChoiceFailed(c, logConfig, "save")
				return
			}
			if o.Category == acp.CategoryModel {
				r.config = cfg
			}
			a.setACPOptions(c, r.session.Options())
		})
	}()
}

func (a *App) acpChoiceFailed(c *conn, cfg settings.ACPConfig, stage string) {
	opts := c.ai.acpOpts
	if r := c.ai.acp; r != nil {
		opts = r.session.Options()
		// A failed reply or save can leave the process on an unconfirmed
		// model. A new process must verify the next choice before prompting.
		a.closeACP(c)
	}
	a.logACPFailure(cfg, opts, stage)
	a.toasts = append(a.toasts, func(m locales.Messages) ui.Toast {
		title := m.AiACPThoughtFailed()
		switch stage {
		case "model":
			title = m.AiACPModelFailed()
		case "save":
			title = m.AiSettingsSaveFailed()
		}
		return ui.Toast{Title: title, Type: "error"}
	})
}

func acpOptionError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, acp.ErrModel) {
		return &acpFailure{"model", err}
	}
	return &acpFailure{"option", err}
}

func (a *App) acpTurnFailed(s *aiState, err error) {
	cfg, _ := a.settings.ACP(s.agent)
	if s.acpLast != nil {
		cfg = s.acpLast.config
	}
	stage := "session"
	var failure *acpFailure
	if errors.As(err, &failure) {
		stage = failure.stage
	}
	if stage == "model" || stage == "option" {
		s.acpRefused = rejectedACPOption(err, acp.Option{Category: acp.CategoryModel})
	}
	a.logACPFailure(cfg, s.acpOpts, stage)
}

// Model IDs come from a separate process. Never log labels, arguments,
// raw agent errors, URLs, or an identifier that resembles a credential.
var acpLogID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/-]{0,199}$`)

func acpLogModel(v string) string {
	if v == "" {
		return "unknown"
	}
	if !acpLogID.MatchString(v) || strings.Contains(v, "://") || strings.HasPrefix(v, "sk-") || strings.Contains(v, "/sk-") || policy.Redact(v) != v {
		return "[REDACTED]"
	}
	return v
}

func (a *App) logACPFailure(cfg settings.ACPConfig, opts []acp.Option, stage string) {
	agentID := cfg.Agent
	if detect.Name(agentID) == "" {
		agentID = "custom"
	}
	requested := cfg.Options[acp.ModelOptionID(cfg.ModelOptionID, cfg.Options, opts)]
	current, _ := firstOption(opts, acp.CategoryModel)
	a.logEvent("error", "ai.acp", "request failed", map[string]any{
		"agent": agentID, "acp_stage": stage,
		"requested_model": acpLogModel(requested), "effective_model": acpLogModel(current.Current),
	})
}
