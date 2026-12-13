package session

import (
	"errors"
	"sync"
	"testing"
)

// exits records what OnExit was called with.
type exits struct {
	mu  sync.Mutex
	got []Status
}

func (e *exits) arm(s *Session) {
	s.OnExit = func(st Status) {
		e.mu.Lock()
		e.got = append(e.got, st)
		e.mu.Unlock()
	}
}

func (e *exits) list() []Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]Status(nil), e.got...)
}

// TestShellExitCode: an SSH shell that exits reports its code, to Status
// and OnExit, and a new connection forgets it.
func TestShellExitCode(t *testing.T) {
	srv := server(t)
	s := New(Config{Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: trusted(t, srv).Callback()}, Options{}, 80, 24)
	defer s.Close()
	var ex exits
	ex.arm(s)
	s.Start()
	waitState(t, s, Connected)
	waitText(t, s, "Welcome")
	s.Write([]byte("exit\r"))
	st := waitState(t, s, Exited)
	if !st.HasExitCode || st.ExitCode != 0 || st.Err != nil {
		t.Fatalf("exit: %+v", st)
	}
	waitFor(t, "OnExit", func() bool { return len(ex.list()) == 1 })
	if got := ex.list()[0]; got.State != Exited || !got.HasExitCode || got.ExitCode != 0 || got.Connects != 1 {
		t.Fatalf("OnExit got %+v", got)
	}

	s.Reconnect()
	st = waitState(t, s, Connected)
	if st.HasExitCode || st.ExitCode != 0 {
		t.Fatalf("a new connection kept the old exit: %+v", st)
	}
	waitText(t, s, "Welcome")
	s.Write([]byte("fail\r"))
	st = waitState(t, s, Exited)
	if !st.HasExitCode || st.ExitCode != 3 {
		t.Fatalf("fail: %+v", st)
	}
	waitFor(t, "second OnExit", func() bool { return len(ex.list()) == 2 })
	if got := ex.list()[1]; got.ExitCode != 3 || got.Connects != 2 {
		t.Fatalf("second OnExit got %+v", got)
	}
}

// TestLostConnectionIsNoExit: a dropped connection is not an exit: no
// code, and OnExit is not called.
func TestLostConnectionIsNoExit(t *testing.T) {
	srv := server(t)
	s := New(Config{Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: trusted(t, srv).Callback()}, Options{}, 80, 24)
	defer s.Close()
	var ex exits
	ex.arm(s)
	s.Start()
	waitState(t, s, Connected)
	srv.Drop()
	st := waitState(t, s, Disconnected)
	if st.HasExitCode {
		t.Fatalf("lost connection has an exit code: %+v", st)
	}
	if got := ex.list(); len(got) != 0 {
		t.Fatalf("OnExit called on a lost connection: %+v", got)
	}
}

// TestLocalExit: what a local shell's Wait returns is its exit code: 0
// for nil, a localExitError's code, and none for another error.
func TestLocalExit(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want exitStatus
	}{
		{nil, exitStatus{0, true}},
		{&localExitError{code: 5}, exitStatus{5, true}},
		{errors.New("wait failed"), exitStatus{}},
	} {
		if got := localExit(tc.err); got != tc.want {
			t.Errorf("localExit(%v) = %+v, want %+v", tc.err, got, tc.want)
		}
	}
}
