package app

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/keychain"
	"github.com/Licoy/sshyard/internal/keys"
	"github.com/Licoy/sshyard/internal/launch"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/settings"
)

func launchRequest(t *testing.T, args ...string) launch.Request {
	t.Helper()
	r, ok, err := launch.Connect(args)
	if !ok || err != nil {
		t.Fatalf("recognized = %v, error = %v", ok, err)
	}
	return r
}

func TestLaunchConnectErrorWaitsForStartupAndUnlock(t *testing.T) {
	for _, tt := range []struct {
		name   string
		locked bool
	}{{"unlocked", false}, {"locked", true}} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.locked {
				saveLaunchTestLock(t, dir)
			}
			var foregrounds int
			a, pump := newLaunchTestApp(t, Platform{
				DataDir: dir, ActivateMainWindow: func() { foregrounds++ },
			})
			checkFeedback := func(want int) {
				t.Helper()
				if len(a.toasts) != want || foregrounds != want || len(a.ws.Tabs) != 0 {
					t.Fatalf("want %d errors, got %d toasts, %d activations, %d tabs", want, len(a.toasts), foregrounds, len(a.ws.Tabs))
				}
				for _, pending := range a.toasts {
					if toast := pending(en); toast.Title != en.QuickLaunchInvalid() || toast.Type != "error" {
						t.Fatal("expected the localized SSH launch error")
					}
				}
			}

			a.SetLaunchConnectError()
			pump.next(t)
			checkFeedback(0)
			a.Start()
			pump.next(t)
			if tt.locked {
				checkFeedback(0)
				a.SetLaunchConnectError()
				pump.next(t)
				checkFeedback(0)
				unlockLaunchTestApp(t, a, pump, launchTestPassword)
				checkFeedback(2)
			} else {
				checkFeedback(1)
			}
			want := len(a.toasts) + 1
			a.SetLaunchConnectError()
			pump.next(t)
			checkFeedback(want)
		})
	}
}

func TestLaunchConnectWaitsForAppUnlock(t *testing.T) {
	dir := t.TempDir()
	saveLaunchTestLock(t, dir)
	s := settings.Default()
	s.OpenLocalOnStart = true
	if err := settings.Save(filepath.Join(dir, "settings.json"), s); err != nil {
		t.Fatal(err)
	}
	var foregrounds int
	dials := make(chan string, 2)
	a, pump := newLaunchTestApp(t, Platform{
		DataDir: dir, ActivateMainWindow: func() { foregrounds++ },
		Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			dials <- addr
			return nil, errors.New("stop test dial")
		},
	})
	first := launchRequest(t, "ssh://demo:one-run@127.0.0.1:2200")
	second := launchRequest(t, "--connect", "demo@127.0.0.1:2201", "--password", "second", "--title", "Test")
	a.SetLaunchConnect(first, dir)
	pump.next(t)
	if len(a.conns) != 0 || foregrounds != 0 {
		t.Fatal("connection started before the app was ready")
	}

	a.Start()
	a.SetLaunchConnect(second, dir)
	pump.next(t)
	unlockLaunchTestApp(t, a, pump, "incorrect password")
	if !a.appLocked() || len(a.temps) != 0 || len(a.conns) != 0 || foregrounds != 0 {
		t.Fatal("locked app executed a queued SSH request")
	}

	unlockLaunchTestApp(t, a, pump, launchTestPassword)
	if a.appLocked() || len(a.ws.Tabs) != 2 || foregrounds != 2 {
		t.Fatalf("after unlock: locked=%v, tabs=%d, foregrounds=%d", a.appLocked(), len(a.ws.Tabs), foregrounds)
	}
	for i, r := range []launch.Request{first, second} {
		tab := a.ws.Tabs[i]
		c := a.conns[tab.Root.Item.ID]
		if c == nil || !isTemp(c.host.ID) || c.host.Name != r.Title || tab.Title != r.Title || c.host.Port != r.Port || c.waitingSecrets {
			t.Fatalf("tab %d lacks its temporary SSH session or title", i)
		}
		cr, err := a.credentials(c, c.host)
		if err != nil || cr.Password != r.Password() {
			t.Fatalf("tab %d did not use its transient password: %v", i, err)
		}
	}
	got := map[string]bool{}
	for range 2 {
		select {
		case addr := <-dials:
			got[addr] = true
		case <-time.After(5 * time.Second):
			t.Fatal("queued SSH session never dialed")
		}
	}
	if !got["127.0.0.1:2200"] || !got["127.0.0.1:2201"] || len(a.store.List()) != 0 {
		t.Fatal("queued targets were not both dialed as temporary hosts")
	}
	if _, err := os.Stat(filepath.Join(dir, "secrets.enc")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary passwords changed the credential file: %v", err)
	}
}

func TestLaunchConnectIdentityWithLockedSecrets(t *testing.T) {
	dir := t.TempDir()
	b := &authorizationBackend{Memory: keychain.NewMemory()}
	secretPath := filepath.Join(dir, "secrets.enc")
	kc, err := keychain.Open(keychain.OpenOptions{Path: secretPath, LockPath: filepath.Join(dir, "secrets.lock"), Scope: "sshyard", System: b.Memory})
	if err != nil {
		t.Fatal(err)
	}
	if err := kc.Set("saved", []byte("existing credential")); err != nil {
		t.Fatal(err)
	}
	if err := kc.Close(); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(secretPath)
	if err != nil {
		t.Fatal(err)
	}
	pass := []byte("temporary key passphrase")
	key, err := keys.Generate("test identity", pass)
	if err != nil {
		t.Fatal(err)
	}
	sender := t.TempDir()
	if err := os.WriteFile(filepath.Join(sender, "test identity"), key.PEM, 0o600); err != nil {
		t.Fatal(err)
	}

	a, pump := newLaunchTestApp(t, Platform{
		DataDir: dir, Secrets: b, LocalUser: "local-user",
		Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("stop test dial") },
	})
	a.Start()
	a.SetLaunchConnect(launchRequest(t, "--connect", "127.0.0.1", "--password", "one-run", "-i", "test identity"), sender)
	pump.next(t)
	if a.unlocked() || !a.unlock.stored || b.calls.Load() != 0 || len(a.conns) != 1 {
		t.Fatal("CLI identity did not open one tab while saved secrets were locked")
	}
	c := a.conns[a.ws.ActiveTab().Root.Item.ID]
	if c.waitingSecrets || c.host.Auth != assets.AuthKey || c.host.User != "local-user" {
		t.Fatal("CLI identity requested saved secrets or lost its auth or user")
	}
	if _, err := a.credentials(c, c.host); !errors.Is(err, session.ErrPassphraseNeeded) {
		t.Fatalf("encrypted identity did not request its passphrase: %v", err)
	}
	passKey, isPassphrase := a.promptKey(c.host, session.KindPassphrase)
	if !isPassphrase {
		t.Fatal("identity did not use the normal passphrase prompt")
	}
	a.mu.Lock()
	a.typed[passKey] = string(pass)
	a.mu.Unlock()
	got, err := a.credentials(c, c.host)
	if err != nil || !bytes.Equal(got.PrivateKey, key.PEM) || !bytes.Equal(got.Passphrase, pass) || got.Password != "one-run" {
		t.Fatalf("identity and optional password were not both available: %v", err)
	}
	a.CloseSession(c.id)
	a.mu.Lock()
	retained := a.quickIdentities[c.host.ID] != "" || a.typed[passKey] != "" || a.typed[keychain.Host(c.host.ID, keychain.Password)] != ""
	a.mu.Unlock()
	if retained {
		t.Fatal("temporary identity or credential retained after closing the tab")
	}
	after, err := os.ReadFile(secretPath)
	if err != nil || !bytes.Equal(saved, after) || b.calls.Load() != 0 || len(a.store.List()) != 0 {
		t.Fatal("temporary identity changed saved hosts or credentials")
	}
}
