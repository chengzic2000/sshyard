package session

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// mute listens and takes connections without ever sending the SSH
// greeting, as an sshd too slow to answer does.
func mute(t *testing.T) string {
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
			t.Cleanup(func() { c.Close() })
		}
	}()
	return ln.Addr().String()
}

// TestDialHostTimeout: the target and each jump host are given up on
// after their own timeout, not the default one.
func TestDialHostTimeout(t *testing.T) {
	addr := mute(t)
	creds := func(context.Context) (Credentials, error) { return Credentials{Password: "pw"}, nil }
	cfg := Config{Addr: addr, User: "u", HostKey: ssh.InsecureIgnoreHostKey(), Credentials: creds, Timeout: 300 * time.Millisecond}
	if err := dialWithin(t, context.Background(), cfg, 3*time.Second); !errors.Is(err, ErrNoBanner) {
		t.Fatalf("target: %v", err)
	}

	cfg.Timeout = time.Minute
	cfg.Jumps = []Hop{{Name: "jump", ID: "j", Addr: addr, User: "u", HostKey: ssh.InsecureIgnoreHostKey(), Credentials: creds, Timeout: 300 * time.Millisecond}}
	err := dialWithin(t, context.Background(), cfg, 3*time.Second)
	var he *HopError
	if !errors.As(err, &he) || he.Index != 0 || !errors.Is(err, ErrNoBanner) {
		t.Fatalf("jump: %v", err)
	}
}
