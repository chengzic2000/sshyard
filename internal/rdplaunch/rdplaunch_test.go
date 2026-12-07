package rdplaunch

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
)

// decode reads a connection file back into its lines.
func decode(t *testing.T, b []byte) []string {
	t.Helper()
	if len(b) < 2 || b[0] != 0xFF || b[1] != 0xFE || len(b)%2 != 0 {
		t.Fatalf("not UTF-16LE with a BOM: % x", b[:min(len(b), 4)])
	}
	u := make([]uint16, 0, len(b)/2-1)
	for i := 2; i < len(b); i += 2 {
		u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return strings.Split(strings.TrimSuffix(string(utf16.Decode(u)), "\r\n"), "\r\n")
}

func TestFileMapsOptions(t *testing.T) {
	lines := decode(t, File(Options{Address: "srv.example:3390", User: "张三", Domain: "CORP", Admin: true, Clipboard: true}))
	for _, want := range []string{
		"full address:s:srv.example:3390",
		`username:s:CORP\张三`,
		"domain:s:CORP",
		"dynamic resolution:i:1",
		"enablecredsspsupport:i:1",
		"administrative session:i:1",
		"redirectclipboard:i:1",
		"redirectdrives:i:0",
		"prompt for credentials:i:0",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("missing %q in %q", want, lines)
		}
	}
	for _, l := range lines {
		if strings.HasPrefix(l, "password") {
			t.Errorf("file holds a password: %q", l)
		}
	}

	lines = decode(t, File(Options{Address: "10.0.0.2:3389", User: `OTHER\bob`, Domain: "CORP", TLS: true, Width: 1280, Height: 720}))
	for _, want := range []string{
		`username:s:OTHER\bob`,
		"desktopwidth:i:1280",
		"desktopheight:i:720",
		"dynamic resolution:i:0",
		"enablecredsspsupport:i:0",
		"administrative session:i:0",
		"redirectclipboard:i:0",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("missing %q in %q", want, lines)
		}
	}

	lines = decode(t, File(Options{Address: "h:3389"}))
	for _, l := range lines {
		if strings.HasPrefix(l, "username:") || strings.HasPrefix(l, "domain:") {
			t.Errorf("no user, yet %q", l)
		}
	}
}

func TestTarget(t *testing.T) {
	for in, want := range map[string]string{
		"srv.example:3390": "TERMSRV/srv.example",
		"127.0.0.1:54321":  "TERMSRV/127.0.0.1",
		"[::1]:3389":       "TERMSRV/::1",
		"bare":             "TERMSRV/bare",
	} {
		if got := Target(in); got != want {
			t.Errorf("Target(%q) = %q, want %q", in, got, want)
		}
	}
}

type fakeEntry struct{ user, password, comment string }

type fakeStore struct {
	mu      sync.Mutex
	entries map[string]fakeEntry
	writes  int
}

func newFakeStore() *fakeStore { return &fakeStore{entries: map[string]fakeEntry{}} }

func (s *fakeStore) Comment(target string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[target]
	return e.comment, ok, nil
}

func (s *fakeStore) Write(target, user, password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	s.entries[target] = fakeEntry{user, password, Marker}
	return nil
}

func (s *fakeStore) Delete(target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, target)
	return nil
}

func (s *fakeStore) get(target string) (fakeEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[target]
	return e, ok
}

func TestCredsLendUntilLastGivesBack(t *testing.T) {
	s := newFakeStore()
	c := NewCreds(s)
	r1, err := c.Lend("TERMSRV/h", `CORP\u`, "pw1")
	if err != nil {
		t.Fatal(err)
	}
	r2, err := c.Lend("TERMSRV/h", `CORP\u`, "pw2")
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := s.get("TERMSRV/h"); e.password != "pw2" || e.user != `CORP\u` {
		t.Fatalf("entry = %+v", e)
	}
	r1()
	r1() // twice is once
	if _, ok := s.get("TERMSRV/h"); !ok {
		t.Fatal("deleted while still lent")
	}
	r2()
	if _, ok := s.get("TERMSRV/h"); ok {
		t.Fatal("kept after the last gave it back")
	}
}

func TestCredsKeepUsersOwn(t *testing.T) {
	s := newFakeStore()
	s.entries["TERMSRV/h"] = fakeEntry{"me", "mine", ""}
	c := NewCreds(s)
	release, err := c.Lend("TERMSRV/h", "u", "pw")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if e, ok := s.get("TERMSRV/h"); !ok || e.password != "mine" || s.writes != 0 {
		t.Fatalf("user's own changed: %+v %v writes=%d", e, ok, s.writes)
	}

	// Saved by the user while lent: theirs stays.
	release, err = c.Lend("TERMSRV/other", "u", "pw")
	if err != nil {
		t.Fatal(err)
	}
	s.entries["TERMSRV/other"] = fakeEntry{"me", "mine", ""}
	release()
	if e, ok := s.get("TERMSRV/other"); !ok || e.password != "mine" {
		t.Fatalf("user's own deleted: %+v %v", e, ok)
	}
}

// echoServer echoes every connection, as the host behind the tunnel.
func echoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	return ln.Addr().String()
}

func TestTunnelCarriesAndCloses(t *testing.T) {
	host := echoServer(t)
	var dials []string
	var mu sync.Mutex
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		dials = append(dials, addr)
		mu.Unlock()
		return (&net.Dialer{}).DialContext(ctx, network, host)
	}
	tn, err := Listen(dial, "desktop.internal:3389")
	if err != nil {
		t.Fatal(err)
	}
	if h, _, _ := net.SplitHostPort(tn.Addr()); h != "127.0.0.1" {
		t.Fatalf("listens on %s", tn.Addr())
	}
	c, err := net.Dial("tcp", tn.Addr())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("read %q, %v", buf, err)
	}
	mu.Lock()
	if len(dials) != 1 || dials[0] != "desktop.internal:3389" {
		t.Errorf("dials = %q", dials)
	}
	mu.Unlock()
	tn.Close()
	if _, err := io.ReadFull(c, buf); err == nil {
		t.Fatal("connection open after Close")
	}
	if _, err := net.DialTimeout("tcp", tn.Addr(), time.Second); err == nil {
		t.Fatal("still listening after Close")
	}
}

func TestOpenTidiesUpWhenClientQuits(t *testing.T) {
	host := echoServer(t)
	s := newFakeStore()
	quit := make(chan struct{})
	var file string
	var lines []string
	var lent fakeEntry
	l := &Launcher{Dir: filepath.Join(t.TempDir(), "rdp"), Creds: NewCreds(s), Start: func(f string) (func() error, error) {
		file = f
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		lines = decode(t, b)
		for target, e := range s.entries {
			if strings.HasPrefix(target, "TERMSRV/127.0.0.1") {
				lent = e
			}
		}
		return func() error { <-quit; return nil }, nil
	}}
	// A file a run that ended left.
	os.MkdirAll(l.Dir, 0o700)
	stale := filepath.Join(l.Dir, "old.rdp")
	os.WriteFile(stale, nil, 0o600)

	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, host)
	}
	done, err := l.Open(context.Background(), Request{Options: Options{Address: "desktop.internal:3389", User: "u", Domain: "CORP"}, Password: "secret", Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("stale file kept")
	}
	var addr string
	for _, l := range lines {
		if a, ok := strings.CutPrefix(l, "full address:s:"); ok {
			addr = a
		}
	}
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("client sent to %q, not the tunnel", addr)
	}
	if lent.password != "secret" || lent.user != `CORP\u` {
		t.Fatalf("lent %+v", lent)
	}
	if c, err := net.DialTimeout("tcp", addr, time.Second); err != nil {
		t.Fatalf("tunnel not open while the client runs: %v", err)
	} else {
		c.Close()
	}

	close(quit)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("done never received")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("connection file kept after the client quit")
	}
	if len(s.entries) != 0 {
		t.Errorf("passwords kept: %v", s.entries)
	}
	if _, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		t.Error("tunnel open after the client quit")
	}
}

func TestOpenFailsEarly(t *testing.T) {
	s := newFakeStore()
	started := false
	l := &Launcher{Dir: t.TempDir(), Creds: NewCreds(s), Start: func(string) (func() error, error) {
		started = true
		return func() error { return nil }, nil
	}}
	unreachable := errors.New("unreachable")
	_, err := l.Open(context.Background(), Request{Options: Options{Address: "h:3389"}, Password: "pw",
		Dial: func(context.Context, string, string) (net.Conn, error) { return nil, unreachable }})
	var de *DialError
	if !errors.As(err, &de) || !errors.Is(err, unreachable) || started {
		t.Fatalf("err = %v, started = %v", err, started)
	}

	// The client failing to start leaves nothing behind.
	boom := errors.New("no client")
	l.Start = func(string) (func() error, error) { return nil, boom }
	if _, err := l.Open(context.Background(), Request{Options: Options{Address: "h:3389"}, Password: "pw"}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(l.Dir, "*.rdp")); len(left) != 0 || len(s.entries) != 0 {
		t.Fatalf("left %v, %v", left, s.entries)
	}

	// No password: none lent, the client asks.
	s.writes = 0
	l.Start = func(string) (func() error, error) { return func() error { return nil }, nil }
	done, err := l.Open(context.Background(), Request{Options: Options{Address: "h:3389"}})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if s.writes != 0 {
		t.Fatalf("lent a password: %d writes", s.writes)
	}
}
