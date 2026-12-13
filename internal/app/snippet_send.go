package app

import (
	"errors"
	"io"
	"strings"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/vt"
	"github.com/egoist/mygo/ui"
)

var (
	errSnippetNoTerminal   = errors.New("snippet: no focused terminal")
	errSnippetDisconnected = errors.New("snippet: terminal disconnected")
	errSnippetUnsafePaste  = errors.New("snippet: bracketed paste required")
	errSnippetSend         = errors.New("snippet: input write failed")
	errSnippetBusy         = errors.New("snippet: input write in progress")
)

// sendSnippet validates and starts one write to the currently focused shell.
// nil means the write started, or that the sheet asking for the body's
// variables opened, the write starting once they are filled in, to the same
// terminal; snippetSendResult reports its completion on the UI thread.
// Neither result confirms that a command executed successfully.
func (a *App) sendSnippet(id string, sendEnter bool) error {
	c := a.focused()
	if err := inputReady(c); err != nil {
		return err
	}
	n, ok := a.store.Snippet(id)
	body, err := a.snippetContent(id)
	if err == nil && !ok {
		err = assets.ErrNotFound
	}
	if err != nil {
		return err
	}
	cid := c.id
	return a.fillSnippet(n.Name, body, snippetVarsFor{submit: snippetModeLabel(sendEnter)}, func(text string) error {
		return a.sendInputTo(a.conns[cid], func() (string, error) { return text, nil }, sendEnter)
	})
}

// sendInput is sendSnippet for the text content reads once the terminal is
// known to take it: a snippet's body, or a command of the history.
func (a *App) sendInput(content func() (string, error), sendEnter bool) error {
	return a.sendInputTo(a.focused(), content, sendEnter)
}

// inputReady reports why c cannot take a snippet now, if it cannot: it is
// not a terminal, not connected, or still writing one.
func inputReady(c *conn) error {
	if c == nil || c.kind != layout.Terminal || c.tv == nil || c.s == nil {
		return errSnippetNoTerminal
	}
	if c.s.Status().State != session.Connected {
		return errSnippetDisconnected
	}
	if c.tv.snippetSending {
		return errSnippetBusy
	}
	return nil
}

// sendInputTo is sendInput to the terminal c, nil when it is gone.
func (a *App) sendInputTo(c *conn, content func() (string, error), sendEnter bool) error {
	if err := inputReady(c); err != nil {
		return err
	}
	v := c.tv
	w, err := c.s.CaptureInput()
	if err != nil {
		return errSnippetDisconnected
	}
	text, err := content()
	if err != nil {
		return err
	}
	payload, err := snippetBytes(text, sendEnter, v.target.Terminal().Modes())
	if err != nil {
		return err
	}
	v.snippetSending = true
	a.focusReq = c.id
	go func() {
		err := writeSnippet(w, payload)
		a.post(func() {
			v.snippetSending = false
			if err == nil {
				v.offset, v.scrollAcc = 0, 0
				v.selected, v.selecting = false, false
			}
			a.snippetSendResult(err)
		})
	}()
	return nil
}

func snippetBytes(content string, sendEnter bool, modes vt.Modes) ([]byte, error) {
	if err := assets.ValidateSnippetContent(content); err != nil {
		return nil, err
	}
	content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	content = strings.TrimRight(content, "\n")
	// A TAB outside bracketed paste can trigger completion, even in execute
	// mode. Only an explicit execute action may submit multiline input without
	// bracketed paste; insert-only must never execute an embedded newline.
	if !modes.BracketedPaste && (strings.Contains(content, "\t") || !sendEnter && strings.Contains(content, "\n")) {
		return nil, errSnippetUnsafePaste
	}
	payload := pasteBytes(content, modes)
	if sendEnter {
		enter, _ := EncodeKey(ui.KeyEnter, 0, modes)
		payload = append(payload, enter...)
	}
	return payload, nil
}

func writeSnippet(w io.Writer, payload []byte) error {
	n, err := w.Write(payload)
	if errors.Is(err, session.ErrInputBusy) {
		return errSnippetBusy
	}
	if err != nil {
		return errors.Join(errSnippetSend, err)
	}
	if n != len(payload) {
		return errors.Join(errSnippetSend, io.ErrShortWrite)
	}
	return nil
}
