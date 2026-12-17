package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/keychain"
)

// TestSetOpenAtLoginReadsBackSystem: the switch shows what the system
// did, not what was asked, and says when it did not do it.
func TestSetOpenAtLoginReadsBackSystem(t *testing.T) {
	a, _ := newTestApp(t)
	if err := a.setOpenAtLogin(true); !errors.Is(err, errLoginUnsupported) {
		t.Fatalf("no system login item: %v", err)
	}
	var system bool
	var setErr error
	approve := true
	a.p.OpenAtLogin = func() bool { return system }
	a.p.SetOpenAtLogin = func(on bool) error {
		if approve || !on {
			system = on
		}
		return setErr
	}
	a.login.known = false
	if a.openAtLogin() {
		t.Fatal("read on before it was set")
	}
	if err := a.setOpenAtLogin(true); err != nil || !a.openAtLogin() {
		t.Fatalf("turn on: %v %v", err, a.openAtLogin())
	}
	if err := a.setOpenAtLogin(false); err != nil || a.openAtLogin() {
		t.Fatalf("turn off: %v %v", err, a.openAtLogin())
	}
	// macOS registers the item but waits for the user's approval.
	approve = false
	if err := a.setOpenAtLogin(true); err == nil || a.openAtLogin() {
		t.Fatalf("awaiting approval: %v %v", err, a.openAtLogin())
	}
	approve, setErr = true, errors.New("denied")
	if err := a.setOpenAtLogin(true); err == nil || !a.openAtLogin() {
		t.Fatalf("error with the item on: %v %v", err, a.openAtLogin())
	}
	// Changed in the system's settings meanwhile: read again as the
	// settings open.
	system = false
	a.openSettings(prefGeneral)
	if a.openAtLogin() {
		t.Fatal("kept a stale login item")
	}
}

// TestLockedMCPNotifiesAfterLoginStart: a start at login whose secrets
// stay locked says that the device MCP waits for them, asking for no
// authorization until the notification is clicked.
func TestLockedMCPNotifiesAfterLoginStart(t *testing.T) {
	for _, c := range []struct {
		name          string
		inTray, mcpOn bool
		allowed, want bool
	}{
		{"locked", true, true, false, true},
		{"unlocked silently", true, true, true, false},
		{"opened by the user", false, true, false, false},
		{"MCP off", true, false, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			b := &silentBackend{authorizationBackend: authorizationBackend{Memory: keychain.NewMemory()}}
			b.allowed.Store(c.allowed)
			kc, err := keychain.Open(keychain.OpenOptions{Path: filepath.Join(dir, "secrets.enc"), LockPath: filepath.Join(dir, "secrets.lock"), Scope: "sshyard", System: b.Memory})
			if err != nil {
				t.Fatal(err)
			}
			if err := kc.Set("secret", []byte("value")); err != nil {
				t.Fatal(err)
			}
			if err := kc.Close(); err != nil {
				t.Fatal(err)
			}
			notes := make(chan Notification, 1)
			activated := 0
			p := newDispatchPump()
			a, err := New(Platform{Post: p.post, DataDir: dir, Secrets: b, HomeDir: dir, CacheDir: filepath.Join(dir, "cache"),
				Notify: func(_ context.Context, n Notification) (func(), error) {
					notes <- n
					return func() {}, nil
				},
				ActivateMainWindow: func() { activated++ },
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(a.Close)
			a.settings.MCPEnabled, a.settings.MCPPort = c.mcpOn, 0
			if c.inTray {
				a.StartInTray()
			}
			a.probeUnlock()
			p.next(t)
			var note Notification
			select {
			case note = <-notes:
			case <-time.After(200 * time.Millisecond):
			}
			if got := note.OnClick != nil; got != c.want {
				t.Fatalf("notified=%v, want %v", got, c.want)
			}
			if b.calls.Load() != 0 {
				t.Fatalf("startup asked for authorization %d times", b.calls.Load())
			}
			if !c.want {
				return
			}
			note.OnClick()
			p.next(t)
			for deadline := time.Now().Add(5 * time.Second); b.calls.Load() == 0; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the click did not ask to unlock")
				}
			}
			if activated != 1 {
				t.Fatalf("window shown %d times", activated)
			}
		})
	}
}
