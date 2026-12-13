package app

import (
	"sync"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/keychain"
	"github.com/Licoy/sshyard/internal/rdplaunch"
	"github.com/Licoy/sshyard/internal/session"
)

// TestSystemRequest: what the Windows client is asked for follows the
// host's options, and a host behind jump hosts goes through a tunnel.
func TestSystemRequest(t *testing.T) {
	a, _ := newTestApp(t)
	h := assets.Host{ID: "h", Protocol: assets.ProtoRDP, Address: "192.0.2.10", Port: 3390, User: "admin",
		RDP: &assets.RDPOptions{Domain: "CORP", Security: "tls", Width: 1024, Height: 768, Admin: true, NoClipboard: true}}
	r := a.systemRequest(h, &conn{host: h, unattended: true})
	want := rdplaunch.Options{Address: "192.0.2.10:3390", User: "admin", Domain: "CORP", TLS: true, Width: 1024, Height: 768, Admin: true}
	if r.Options != want || r.Dial != nil || r.Password != "" {
		t.Fatalf("request %+v, want %+v and no dial", r, want)
	}
	h.RDP = &assets.RDPOptions{Security: "rdp"}
	if r = a.systemRequest(h, &conn{host: h}); !r.TLS {
		t.Fatalf("standard RDP options %+v, want CredSSP disabled", r.Options)
	}
	h.RDP = nil
	if r = a.systemRequest(h, &conn{host: h}); r.TLS || r.Width != 0 || !r.Clipboard || r.Admin {
		t.Fatalf("default options %+v", r.Options)
	}

	jump, err := a.store.Add(assets.Host{Name: "jump", Address: "192.0.2.1", User: "root"})
	if err != nil {
		t.Fatal(err)
	}
	h.JumpChain = []string{jump.ID}
	if r = a.systemRequest(h, &conn{host: h}); r.Dial == nil || r.Address != "192.0.2.10:3390" {
		t.Fatalf("behind a jump host: %+v, dial %v", r.Options, r.Dial != nil)
	}
}

type memCredStore struct {
	mu      sync.Mutex
	entries map[string][2]string
}

func (s *memCredStore) Comment(target string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.entries[target]
	return rdplaunch.Marker, ok, nil
}

func (s *memCredStore) Write(target, user, password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[target] = [2]string{user, password}
	return nil
}

func (s *memCredStore) Delete(target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, target)
	return nil
}

func (s *memCredStore) get(target string) ([2]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[target]
	return e, ok
}

// TestLaunchSystemDesktop: the saved password is lent to the Windows
// client, the host counts as connected while it runs, and both end when
// it quits.
func TestLaunchSystemDesktop(t *testing.T) {
	a, _ := newTestApp(t)
	h, err := a.store.Add(assets.Host{Name: "win", Protocol: assets.ProtoRDP, Address: "192.0.2.10", User: "admin", Auth: assets.AuthPassword})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.kc.Set(keychain.Host(h.ID, keychain.Password), []byte("test-password")); err != nil {
		t.Fatal(err)
	}
	store := &memCredStore{entries: map[string][2]string{}}
	started, quit := make(chan string, 1), make(chan struct{})
	a.rdpLauncher = &rdplaunch.Launcher{Dir: t.TempDir(), Creds: rdplaunch.NewCreds(store), Start: func(file string) (func() error, error) {
		started <- file
		return func() error { <-quit; return nil }, nil
	}}

	a.launchSystemDesktop(h)
	if st, ok := a.hostState(h.ID); !ok || st != session.Connected {
		t.Fatalf("host state %v, %v while the client starts", st, ok)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the client never started")
	}
	if e, ok := store.get("TERMSRV/192.0.2.10"); !ok || e != [2]string{"admin", "test-password"} {
		t.Fatalf("lent %q, %v", e, ok)
	}

	close(quit)
	deadline := time.Now().Add(5 * time.Second)
	for len(a.sysDesktops) > 0 && time.Now().Before(deadline) {
		a.drain()
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := a.hostState(h.ID); ok {
		t.Fatal("still connected after the client quit")
	}
	if _, ok := store.get("TERMSRV/192.0.2.10"); ok {
		t.Fatal("password kept after the client quit")
	}
}

// TestLaunchSystemDesktopNoPassword: a host logged in to by hand lends
// none, and the client asks.
func TestLaunchSystemDesktopNoPassword(t *testing.T) {
	a, _ := newTestApp(t)
	h, err := a.store.Add(assets.Host{Name: "win", Protocol: assets.ProtoRDP, Address: "192.0.2.10", User: "admin", Auth: assets.AuthNone})
	if err != nil {
		t.Fatal(err)
	}
	store := &memCredStore{entries: map[string][2]string{}}
	started := make(chan struct{}, 1)
	a.rdpLauncher = &rdplaunch.Launcher{Dir: t.TempDir(), Creds: rdplaunch.NewCreds(store), Start: func(string) (func() error, error) {
		started <- struct{}{}
		return func() error { return nil }, nil
	}}
	a.launchSystemDesktop(h)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the client never started")
	}
	if len(store.entries) != 0 {
		t.Fatalf("lent %v", store.entries)
	}
}
