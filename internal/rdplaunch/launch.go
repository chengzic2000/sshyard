package rdplaunch

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Request is a desktop to open in the client.
type Request struct {
	// Options are the connection file's; Address is the host's own,
	// replaced by the tunnel's when Dial is set.
	Options
	// Password is lent to the client for the session; empty lets the
	// client ask for one.
	Password string
	// Dial, when set, is how the host is reached (a proxy, jump hosts):
	// the client connects to a tunnel through it instead, after one
	// connection through it shows the host is reached.
	Dial Dial
}

// DialError is the host not reached through Request.Dial, before the
// client starts.
type DialError struct{ Err error }

func (e *DialError) Error() string { return e.Err.Error() }
func (e *DialError) Unwrap() error { return e.Err }

// Launcher opens desktops in the client and tidies up after each when
// the client quits. Safe for concurrent use.
type Launcher struct {
	// Dir holds the connection files while the clients read them.
	Dir string
	// Creds lends the passwords; nil lends none.
	Creds *Creds
	// Start starts the client on a connection file and returns how to
	// wait for it to quit; nil is the system's client.
	Start func(file string) (wait func() error, err error)

	sweep sync.Once
}

// Open starts the client on r. done receives the client's exit, once
// its file, password and tunnel are gone.
func (l *Launcher) Open(ctx context.Context, r Request) (done <-chan error, err error) {
	var undo []func()
	cleanup := func() {
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
	}
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	if r.Dial != nil {
		probe, err := r.Dial(ctx, "tcp", r.Address)
		if err != nil {
			return nil, &DialError{err}
		}
		probe.Close()
		t, err := Listen(r.Dial, r.Address)
		if err != nil {
			return nil, err
		}
		undo = append(undo, t.Close)
		r.Address = t.Addr()
	}
	file, err := l.write(r.Options)
	if err != nil {
		return nil, err
	}
	undo = append(undo, func() { os.Remove(file) })
	if r.Password != "" && l.Creds != nil {
		user := r.User
		if r.Domain != "" && !strings.ContainsAny(user, `\@`) {
			user = r.Domain + `\` + user
		}
		release, err := l.Creds.Lend(Target(r.Address), user, r.Password)
		if err != nil {
			return nil, err
		}
		undo = append(undo, release)
	}
	start := l.Start
	if start == nil {
		start = startClient
	}
	wait, err := start(file)
	if err != nil {
		return nil, err
	}
	ch := make(chan error, 1)
	go func() {
		err := wait()
		cleanup()
		ch <- err
	}()
	return ch, nil
}

// write writes the connection file of o, readable by this user only,
// first deleting those a run that ended left.
func (l *Launcher) write(o Options) (string, error) {
	l.sweep.Do(func() {
		old, _ := filepath.Glob(filepath.Join(l.Dir, "*.rdp"))
		for _, f := range old {
			os.Remove(f)
		}
	})
	if err := os.MkdirAll(l.Dir, 0o700); err != nil {
		return "", err
	}
	var id [8]byte
	rand.Read(id[:])
	file := filepath.Join(l.Dir, hex.EncodeToString(id[:])+".rdp")
	if err := os.WriteFile(file, File(o), 0o600); err != nil {
		return "", err
	}
	return file, nil
}
