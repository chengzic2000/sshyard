//go:build !windows

package app

import (
	"testing"

	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/settings"
)

// TestLocalExitClosesPane: this computer's shell follows the setting: on
// success, exit 1 keeps the pane and exit 0 closes it; always closes it on
// exit 1.
func TestLocalExitClosesPane(t *testing.T) {
	withShells(t, session.Shell{ID: "sh", Name: "sh", Path: "/bin/sh"})
	a, tt := newTestApp(t)
	run := func(mode, line string) *conn {
		t.Helper()
		a.settings.ExitClose = mode
		id, err := a.OpenLocalTerminal()
		c := shellPane(t, a, id, err)
		waitDrained(t, a, tt, "connected", func() bool { return c.s.Status().State == session.Connected })
		c.s.Write([]byte(line + "\n"))
		waitDrained(t, a, tt, "exited", func() bool { return c.s.Status().State == session.Exited || a.conns[id] == nil })
		a.drain()
		return c
	}
	c := run(settings.ExitCloseSuccess, "exit 1")
	if a.conns[c.id] != c {
		t.Fatal("success: exit 1 closed the pane")
	}
	a.CloseSession(c.id)
	c = run(settings.ExitCloseSuccess, "exit 0")
	waitDrained(t, a, tt, "pane closed", func() bool { return a.conns[c.id] == nil })
	c = run(settings.ExitCloseAlways, "exit 1")
	waitDrained(t, a, tt, "pane closed", func() bool { return a.conns[c.id] == nil })
	c = run(settings.ExitCloseNever, "exit 0")
	if a.conns[c.id] != c {
		t.Fatal("never: the pane was closed")
	}
}
