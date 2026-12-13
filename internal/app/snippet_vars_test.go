package app

import (
	"errors"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/applock"
	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/session"
)

// TestSnippetVarsSendToBoundTerminal: a body with variables sends nothing
// until they are filled in, and then goes to the terminal focused when it
// was asked for, as typed, never with a value that is refused.
func TestSnippetVarsSendToBoundTerminal(t *testing.T) {
	srvA, shellA := startScript(t, "ready A")
	srvB, shellB := startScript(t, "ready B")
	a, tt := newTestApp(t)
	first := connected(t, a, tt, srvA)
	firstTab := a.ws.Active
	hostB := addHost(t, a, srvB, "box B", "secret")
	a.known.Add(srvB.Addr, srvB.HostKey.PublicKey())
	a.Connect(hostB.ID, openAt{})
	second := a.focused()
	waitFor(t, tt, "second connection", func() bool { return second.s.Status().State == session.Connected })
	n, err := a.saveSnippet(assets.Snippet{Name: "deploy", SendEnter: true}, `echo {{who}} {{n:1}} '{{.ID}}' \{{x}}`)
	if err != nil {
		t.Fatal(err)
	}
	shellA.take()
	shellB.take()

	if err := a.sendSnippet(n.ID, true); err != nil {
		t.Fatal(err)
	}
	f := a.snippets.vars
	if f == nil || !a.snippets.varsShowing || len(f.vars) != 2 || f.vals[0] != "" || f.vals[1] != "1" {
		t.Fatalf("variables sheet %+v", f)
	}
	if second.tv.snippetSending {
		t.Fatal("a write started before the variables were filled in")
	}

	// A required value left empty, or one holding a line break, is refused.
	for _, v := range []string{"", "x\nreboot"} {
		f.vals[0] = v
		a.submitSnippetVars(en)
		if a.snippets.vars != f || f.err == "" || second.tv.snippetSending {
			t.Fatalf("value %q accepted", v)
		}
		f.err = ""
	}

	// Focus moves; the snippet still goes where it was sent from.
	a.ws.Active, a.focusReq = firstTab, 0
	if a.focused() != first {
		t.Fatal("test did not switch panes")
	}
	f.vals[0] = "张三 & co"
	a.submitSnippetVars(en)
	if a.snippets.vars != nil || a.snippets.varsShowing {
		t.Fatalf("sheet stayed open: %q", f.err)
	}
	readExactly(t, tt, shellB, `echo 张三 & co 1 '{{.ID}}' {{x}}`+"\r")
	if got := shellA.take(); got != "" {
		t.Fatalf("newly focused pane received %q", got)
	}

	// A body without variables goes at once, the escape undone.
	plain, err := a.saveSnippet(assets.Snippet{Name: "plain"}, `echo \{{y}}`)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "write done", func() bool { return !second.tv.snippetSending })
	a.ws.Activate(second.id)
	if err := a.sendSnippet(plain.ID, true); err != nil || a.snippets.vars != nil {
		t.Fatalf("plain body: %v, sheet %v", err, a.snippets.vars)
	}
	readExactly(t, tt, shellB, "echo {{y}}\r")
}

// TestSnippetVarsTargetGoneOrCanceled: a canceled sheet sends nothing,
// and one whose terminal disconnected meanwhile tells so and sends nothing.
func TestSnippetVarsTargetGoneOrCanceled(t *testing.T) {
	srv, shell := startScript(t, "ready")
	a, tt := newTestApp(t)
	c := connected(t, a, tt, srv)
	n, err := a.saveSnippet(assets.Snippet{Name: "v"}, "echo {{a}}")
	if err != nil {
		t.Fatal(err)
	}
	shell.take()
	if err := a.sendSnippet(n.ID, false); err != nil || a.snippets.vars == nil {
		t.Fatalf("sheet not opened: %v", err)
	}
	a.snippets.vars.vals[0] = "typed"
	a.closeSnippetVars()
	if a.snippets.vars != nil || a.snippets.varsShowing {
		t.Fatal("canceled sheet kept")
	}

	if err := a.sendSnippet(n.ID, false); err != nil {
		t.Fatal(err)
	}
	f := a.snippets.vars
	f.vals[0] = "x"
	c.s.Close()
	a.submitSnippetVars(en)
	if a.snippets.vars != f || f.err != snippetErrorText(en, errSnippetDisconnected) {
		t.Fatalf("disconnected target: %q", f.err)
	}
	time.Sleep(20 * time.Millisecond)
	if got := shell.take(); got != "" {
		t.Fatalf("sent %q", got)
	}
	// Nothing to send to: no sheet is opened.
	a.closeSnippetVars()
	if err := a.sendSnippet(n.ID, false); !errors.Is(err, errSnippetDisconnected) || a.snippets.vars != nil {
		t.Fatalf("closed terminal: %v", err)
	}
}

// TestSnippetVarsStartup: a snippet added to a host's startup commands has
// its variables filled in as it is added, in a sheet standing in for the
// editor's, which keeps its form and comes back.
func TestSnippetVarsStartup(t *testing.T) {
	a, _ := newTestApp(t)
	n, err := a.saveSnippet(assets.Snippet{Name: "venv"}, "source {{env:~/.venv}}/bin/activate")
	if err != nil {
		t.Fatal(err)
	}
	a.openEditor(nil)
	f := a.form
	f.startup = "cd /srv"
	a.addStartupSnippet(en, f, n.ID)
	if a.editing || a.snippets.vars == nil || !a.snippetVarsKeep(f) {
		t.Fatal("variables sheet did not stand in for the editor")
	}
	// Canceled, the editor comes back unchanged.
	a.closeSnippetVars()
	if !a.editing || a.form != f || f.startup != "cd /srv" {
		t.Fatalf("cancel: editing %v, startup %q", a.editing, f.startup)
	}
	a.addStartupSnippet(en, f, n.ID)
	a.snippets.vars.vals[0] = "/opt/app"
	a.submitSnippetVars(en)
	if !a.editing || a.form != f || f.startup != "cd /srv\nsource /opt/app/bin/activate" {
		t.Fatalf("added: editing %v, startup %q", a.editing, f.startup)
	}
}

// TestSnippetVarsBroadcast: a broadcast snippet is filled in once, the same
// text going to every target.
func TestSnippetVarsBroadcast(t *testing.T) {
	a, tt, cs, shells := broadcastPair(t)
	a.ws.Activate(cs[0].id)
	n, err := a.saveSnippet(assets.Snippet{Name: "b", SendEnter: true}, "ping {{host}}")
	if err != nil {
		t.Fatal(err)
	}
	a.broadcastSnippet(n.ID)
	if a.snippets.vars == nil || a.bc.sending != 0 {
		t.Fatal("broadcast did not wait for the variables")
	}
	a.snippets.vars.vals[0] = "db1"
	a.submitSnippetVars(en)
	waitBroadcast(t, a, tt)
	readExactly(t, tt, shells[0], "\x1b[200~ping db1\x1b[201~\r")
	readExactly(t, tt, shells[1], "ping db1\r")
}

// TestSnippetVarsClosedByLock: what was typed for the variables is gone
// once the app locks.
func TestSnippetVarsClosedByLock(t *testing.T) {
	a, tt, now := lockTestApp(t)
	setUpLock(t, a, tt, applock.Password, "correct horse", *now)
	n, err := a.saveSnippet(assets.Snippet{Name: "v"}, "echo {{secret}}")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.fillSnippet(n.Name, "echo {{secret}}", snippetVarsFor{submit: snippetModeLabel(false)}, func(string) error {
		t.Fatal("ran while locked")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.snippets.vars.vals[0] = "hunter2"
	a.LockApp()
	if a.snippets.vars != nil || a.snippets.varsShowing {
		t.Fatal("variables kept behind the lock")
	}
}
