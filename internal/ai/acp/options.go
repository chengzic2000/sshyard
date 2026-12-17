package acp

import (
	"context"
	"errors"

	"github.com/Licoy/sshyard/internal/ai/policy"

	sdk "github.com/coder/acp-go-sdk"
)

// Option categories the pane shows: the model and how much it thinks.
// The mode is SSHYard's to pin and is never offered.
const (
	CategoryModel   = "model"
	CategoryThought = "thought_level"
)

// Option is one of the agent's session settings with a list of values,
// as the agent reports it.
type Option struct {
	ID       string
	Name     string
	Category string
	Current  string
	Values   []Choice
}

// Choice is one value of an Option.
type Choice struct {
	Value       string
	Name        string
	Description string
}

// Value is the choice with this value, if the option has it.
func (o Option) Value(v string) (Choice, bool) {
	for _, c := range o.Values {
		if c.Value == v {
			return c, true
		}
	}
	return Choice{}, false
}

// Find is the option with this id.
func Find(opts []Option, id string) (Option, bool) {
	for _, o := range opts {
		if o.ID == id {
			return o, true
		}
	}
	return Option{}, false
}

// shown says whether the pane offers an option of this category.
func shown(category string) bool {
	return category == CategoryModel || category == CategoryThought
}

// options keeps the agent's model and thinking selectors, in its order.
// Values are capped; an option without a value is left out.
func options(in []sdk.SessionConfigOption) []Option {
	var out []Option
	for _, o := range in {
		sel := o.Select
		if sel == nil || sel.Category == nil || !shown(string(*sel.Category)) {
			continue
		}
		// IDs are opaque. Never turn a long ID into another valid ID.
		if len(sel.Id) > maxOptionID || len(sel.CurrentValue) > maxOptionID {
			continue
		}
		opt := Option{ID: string(sel.Id), Name: clip(sel.Name, 200), Category: string(*sel.Category), Current: string(sel.CurrentValue)}
		add := func(c sdk.SessionConfigSelectOption) {
			if len(opt.Values) >= maxChoices || c.Value == "" || len(c.Value) > maxOptionID {
				return
			}
			ch := Choice{Value: string(c.Value), Name: clip(c.Name, 200)}
			if c.Description != nil {
				ch.Description = clip(*c.Description, 500)
			}
			if ch.Name == "" {
				ch.Name = ch.Value
			}
			opt.Values = append(opt.Values, ch)
		}
		if sel.Options.Ungrouped != nil {
			for _, c := range *sel.Options.Ungrouped {
				add(c)
			}
		}
		if sel.Options.Grouped != nil {
			for _, g := range *sel.Options.Grouped {
				for _, c := range g.Options {
					add(c)
				}
			}
		}
		if opt.ID != "" && len(opt.Values) > 0 {
			out = append(out, opt)
		}
	}
	return out
}

const (
	maxChoices  = 200
	maxOptionID = 4096
)

// ErrModel means the requested model was unavailable or unconfirmed.
var ErrModel = errors.New("agent did not confirm the selected model")

// Options are the agent's model and thinking selectors as last reported.
func (s *Session) Options() []Option {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Option(nil), s.options...)
}

// SetOption sets one of the agent's selectors to a value it offered and
// returns the selectors as they are now: a new model can change the
// thinking levels.
func (s *Session) SetOption(ctx context.Context, id, value string) ([]Option, error) {
	s.mu.Lock()
	sid := s.sid
	opt, ok := Find(s.options, id)
	s.mu.Unlock()
	if sid == "" {
		return nil, errors.New("session is not open")
	}
	if !ok {
		return nil, errors.New("agent has no such option")
	}
	if _, ok := opt.Value(value); !ok {
		return nil, errInvalid
	}
	resp, err := s.conn.SetSessionConfigOption(ctx, sdk.SetSessionConfigOptionRequest{
		ValueId: &sdk.SetSessionConfigOptionValueId{
			ConfigId:  sdk.SessionConfigId(id),
			SessionId: sid,
			Value:     sdk.SessionConfigValueId(value),
		},
	})
	if err != nil {
		return nil, setupRequestError(ctx, err)
	}
	// Earlier notifications must not overwrite this response.
	s.flushUpdates()
	opts := options(resp.ConfigOptions)
	current, ok := Find(opts, id)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Keep the last known choices available for recovery after an
	// incomplete reply. A different reported value is authoritative.
	if ok && current.Category == opt.Category {
		s.options = opts
	}
	confirmed := ok && current.Category == opt.Category && current.Current == value
	if opt.Category == CategoryModel {
		if !confirmed {
			return opts, ErrModel
		}
		s.modelID, s.wantedModel = id, value
	}
	if err := s.checkModel(); err != nil {
		return opts, err
	}
	if !confirmed {
		return opts, errors.New("agent did not confirm the selected option")
	}
	return opts, nil
}

// checkModel requires the last explicit choice to still be in effect.
// Caller holds mu.
func (s *Session) checkModel() error {
	if s.modelID == "" {
		return nil
	}
	o, ok := Find(s.options, s.modelID)
	if !ok || o.Category != CategoryModel || o.Current != s.wantedModel {
		return ErrModel
	}
	return nil
}

// ConfirmModel checks for a later config update, including an agent
// switching models on its own, before committing a draft to a turn.
func (s *Session) ConfirmModel() error {
	s.flushUpdates()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkModel()
}

// ModelOptionID recovers the selector's ID from older settings, which
// kept only the option IDs and their values.
func ModelOptionID(saved string, want map[string]string, opts []Option) string {
	if saved != "" {
		return saved
	}
	if want["model"] != "" {
		return "model"
	}
	for _, o := range opts {
		if o.Category == CategoryModel && want[o.ID] != "" {
			return o.ID
		}
	}
	return ""
}

// Prefer applies the saved model first. Thinking levels can depend on it.
func (s *Session) Prefer(ctx context.Context, want map[string]string) error {
	opts := s.Options()
	id := ModelOptionID(s.cfg.ModelOptionID, want, opts)
	if id != "" {
		v := want[id]
		o, ok := Find(opts, id)
		if _, offered := o.Value(v); !ok || o.Category != CategoryModel || !offered {
			return ErrModel
		}
		if o.Current == v {
			s.mu.Lock()
			s.modelID, s.wantedModel = id, v
			s.mu.Unlock()
		} else if _, err := s.SetOption(ctx, id, v); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			return errors.Join(ErrModel, err)
		}
	}
	return s.PreferThinking(ctx, want)
}

// ThinkingError identifies the failed preference even if the agent
// removed its selector when replying.
type ThinkingError struct {
	ID  string
	err error
}

func (e *ThinkingError) Error() string { return "agent did not confirm the selected thinking level" }
func (e *ThinkingError) Unwrap() error { return e.err }

// PreferThinking applies only levels the new model still offers.
func (s *Session) PreferThinking(ctx context.Context, want map[string]string) error {
	for _, o := range s.Options() {
		v, ok := want[o.ID]
		if o.Category != CategoryThought || !ok || v == o.Current {
			continue
		}
		if _, ok := o.Value(v); !ok {
			continue
		}
		if _, err := s.SetOption(ctx, o.ID, v); err != nil {
			return &ThinkingError{ID: o.ID, err: err}
		}
	}
	return s.ConfirmModel()
}

// Probe starts the agent only to read its model and thinking selectors,
// then stops it. It needs no host: nothing is asked of the agent.
func Probe(ctx context.Context, cfg Config) ([]Option, error) {
	cfg.Gate, cfg.probe, cfg.OnUpdate = denyAll{}, true, nil
	s, err := Start(ctx, cfg)
	if err != nil {
		if s != nil {
			_ = s.Close()
		}
		return nil, err
	}
	defer s.Close()
	return s.Options(), nil
}

// denyAll refuses everything: a probing agent is never prompted, and any
// request it makes on its own is turned down.
type denyAll struct{}

func (denyAll) Authorize(context.Context, policy.Action, string) (policy.Verdict, error) {
	return policy.Verdict{Refusal: "not allowed"}, nil
}
func (denyAll) Done(policy.Action, policy.Verdict, int, int64, int64) error { return nil }
