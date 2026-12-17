package app

import (
	"testing"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/internal/sshtest"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// TestClosesOnExit: a pane closes only once its shell exited, never on a
// lost connection or while reconnecting, and on success only with a
// reported code of 0.
func TestClosesOnExit(t *testing.T) {
	exited := func(code int, ok bool) session.Status {
		return session.Status{State: session.Exited, ExitCode: code, HasExitCode: ok}
	}
	for _, tc := range []struct {
		name string
		mode string
		st   session.Status
		want bool
	}{
		{"never, exit 0", settings.ExitCloseNever, exited(0, true), false},
		{"success, exit 0", settings.ExitCloseSuccess, exited(0, true), true},
		{"success, exit 1", settings.ExitCloseSuccess, exited(1, true), false},
		{"success, no code", settings.ExitCloseSuccess, exited(0, false), false},
		{"always, exit 1", settings.ExitCloseAlways, exited(1, true), true},
		{"always, no code", settings.ExitCloseAlways, exited(0, false), true},
		{"always, disconnected", settings.ExitCloseAlways, session.Status{State: session.Disconnected}, false},
		{"always, reconnecting", settings.ExitCloseAlways, session.Status{State: session.Reconnecting}, false},
		{"always, failed", settings.ExitCloseAlways, session.Status{State: session.Failed}, false},
	} {
		if got := closesOnExit(tc.mode, tc.st); got != tc.want {
			t.Errorf("%s: closes %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestExitCloseMode: an SSH host's own choice wins over the setting; a
// host following it, this computer's shell and other protocols use the
// setting.
func TestExitCloseMode(t *testing.T) {
	ssh := assets.Host{ID: "h", Address: "10.0.0.1"}
	for _, tc := range []struct {
		host assets.ExitCloseMode
		want string
	}{
		{assets.ExitCloseFollow, settings.ExitCloseAlways},
		{assets.ExitCloseNever, settings.ExitCloseNever},
		{assets.ExitCloseSuccess, settings.ExitCloseSuccess},
		{assets.ExitCloseAlways, settings.ExitCloseAlways},
	} {
		h := ssh
		h.ExitClose = tc.host
		if got := exitCloseMode(settings.ExitCloseAlways, h); got != tc.want {
			t.Errorf("host %q: %q, want %q", tc.host, got, tc.want)
		}
	}
	local := assets.Host{ID: localID, ExitClose: assets.ExitCloseNever}
	if got := exitCloseMode(settings.ExitCloseSuccess, local); got != settings.ExitCloseSuccess {
		t.Errorf("local shell: %q", got)
	}
	telnet := assets.Host{ID: "t", Protocol: assets.ProtoTelnet, ExitClose: assets.ExitCloseNever}
	if got := exitCloseMode(settings.ExitCloseAlways, telnet); got != settings.ExitCloseAlways {
		t.Errorf("telnet: %q", got)
	}
}

// waitDrained runs frames and posted work until cond holds.
func waitDrained(t *testing.T, a *App, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	waitFor(t, tt, what, func() bool {
		a.drain()
		return cond()
	})
}

// TestSSHExitClosesPane: an SSH terminal whose shell exits is closed or
// kept as its host's choice, else the setting, says; one an assistant is
// working in is kept.
func TestSSHExitClosesPane(t *testing.T) {
	srv, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	a, tt := newTestApp(t)
	h := addHost(t, a, srv, "box", "secret")
	if err := a.known.Add(h.Addr(), srv.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	open := func() *conn {
		t.Helper()
		id, err := a.Connect(h.ID, openAt{})
		if err != nil {
			t.Fatal(err)
		}
		c := a.conns[id]
		waitDrained(t, a, tt, "connected", func() bool { return c.s.Status().State == session.Connected })
		waitDrained(t, a, tt, "prompt", func() bool { return c.s.Term.ScreenText() != "" })
		return c
	}
	exit := func(c *conn, line string) {
		t.Helper()
		c.s.Write([]byte(line + "\r"))
		waitDrained(t, a, tt, "exited", func() bool { return c.s.Status().State == session.Exited || a.conns[c.id] == nil })
		a.drain()
	}
	setHost := func(mode assets.ExitCloseMode) {
		t.Helper()
		h.ExitClose = mode
		var err error
		if h, err = a.Store().Update(h); err != nil {
			t.Fatal(err)
		}
	}

	// The setting: on success, exit 3 keeps the pane, exit 0 closes it.
	a.settings.ExitClose = settings.ExitCloseSuccess
	c := open()
	exit(c, "fail")
	if a.conns[c.id] != c {
		t.Fatal("success: exit 3 closed the pane")
	}
	if st := c.s.Status(); !st.HasExitCode || st.ExitCode != 3 {
		t.Fatalf("status %+v", st)
	}
	a.CloseSession(c.id)
	c = open()
	exit(c, "exit")
	waitDrained(t, a, tt, "pane closed", func() bool { return a.conns[c.id] == nil })

	// The host's own choice wins: always closes on exit 3, never keeps.
	setHost(assets.ExitCloseAlways)
	c = open()
	exit(c, "fail")
	waitDrained(t, a, tt, "pane closed by the host's choice", func() bool { return a.conns[c.id] == nil })
	setHost(assets.ExitCloseNever)
	c = open()
	exit(c, "exit")
	if a.conns[c.id] != c {
		t.Fatal("never: the pane was closed")
	}
	a.CloseSession(c.id)

	// An assistant working in the pane keeps it.
	setHost(assets.ExitCloseAlways)
	c = open()
	ai := &conn{id: -1, kind: layout.AI, ai: &aiState{link: c.id, running: true}}
	a.conns[ai.id] = ai
	exit(c, "exit")
	if a.conns[c.id] != c {
		t.Fatal("closed a pane an assistant works in")
	}
	delete(a.conns, ai.id)
	a.CloseSession(c.id)

	// A pane connected again since its exit is not closed for it.
	c = open()
	exit(c, "exit")
	if a.conns[c.id] != nil {
		t.Fatal("always: the pane was kept")
	}
	setHost(assets.ExitCloseNever)
	c = open()
	exit(c, "exit")
	connects := c.s.Status().Connects
	c.s.Reconnect()
	waitDrained(t, a, tt, "reconnected", func() bool { return c.s.Status().State == session.Connected })
	setHost(assets.ExitCloseAlways)
	a.closeExited(c, connects)
	if a.conns[c.id] != c {
		t.Fatal("closed a pane connected again since its exit")
	}

	// The terminal shown once a focused one exits and closes takes the
	// keyboard, so the next exit can be typed without a click.
	kept := c
	c = open()
	label := locales.In("en").Terminal() + " " + h.Label()
	waitDrained(t, a, tt, "new terminal focused", func() bool { return tt.Focused(label) })
	exit(c, "exit")
	waitDrained(t, a, tt, "pane closed", func() bool { return a.conns[c.id] == nil })
	waitDrained(t, a, tt, "kept terminal focused", func() bool { return a.ws.ActiveTab().Focused().ID == kept.id && tt.Focused(label) })
}
