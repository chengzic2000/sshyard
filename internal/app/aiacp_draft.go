package app

import (
	"context"
	"errors"
	"strings"

	"github.com/Licoy/sshyard/internal/ai/acp"
)

// A pane can already be composing the next question during startup.
// Keep this one out of history until the agent is ready to receive it.
type acpDraft struct {
	text, input string
	files       []*aiAttach
	gen         int
}

func (r *acpRuntime) takeDraft(s *aiState, text string) {
	input := s.input
	if strings.TrimSpace(input) != text {
		input = text
	}
	s.turnStart = len(s.items)
	s.gen++
	r.draft = &acpDraft{text: text, input: input, files: s.attach, gen: s.gen}
	s.input, s.attach = "", nil
}

func (r *acpRuntime) restoreDraft(s *aiState) {
	d := r.draft
	r.draft = nil
	if s.gen == d.gen && s.input == "" && len(s.attach) == 0 && s.steer == nil {
		s.input, s.attach = d.input, d.files
		s.gen++
	}
}

// beforeACPPrompt runs after initialization, preference negotiation and
// attachment validation. A cancelled or replaced turn must not be sent.
func (a *App) beforeACPPrompt(c *conn, r *acpRuntime) func(context.Context) error {
	s := c.ai
	return func(ctx context.Context) error {
		done := make(chan error, 1)
		a.post(func() {
			if ctx.Err() != nil || a.conns[c.id] != c || c.ai != s || s.acp != r || s.interrupting {
				done <- context.Canceled
				return
			}
			d := r.draft
			r.draft = nil
			a.noteQuestion(c, d.text, d.files)
			s.items = append(s.items, aiItem{kind: "user", text: d.text, files: d.files})
			s.turnStart, s.task = len(s.items), d.text
			s.msgs = nil // The built-in agent no longer holds the whole conversation.
			done <- nil
		})
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Avoid interrupting an active turn for a draft this agent cannot read.
// The process that actually submits it always checks again.
func (r *acpRuntime) checkAttachments(files []*aiAttach) error {
	if r == nil || len(files) == 0 {
		return nil
	}
	select {
	case <-r.ready:
	default: // The agent hasn't answered initialize yet.
		return nil
	}
	if r.session == nil {
		return nil // Startup failed.
	}
	for _, f := range files {
		if err := r.session.CheckAttachment(f.mime); err != nil {
			return acpPromptFailure(err)
		}
	}
	return nil
}

func acpPromptFailure(err error) error {
	var failure *acpFailure
	switch {
	case errors.As(err, &failure):
		return err
	case errors.Is(err, acp.ErrImageUnsupported):
		return &acpFailure{"image", err}
	case errors.Is(err, acp.ErrPDFUnsupported):
		return &acpFailure{"pdf", err}
	default:
		return &acpFailure{"session", err}
	}
}
