package session

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// silentAgent is an agent that takes the connection and never answers.
func silentAgent(t *testing.T) {
	t.Helper()
	old := DialAgent
	t.Cleanup(func() { DialAgent = old })
	DialAgent = func() (io.ReadWriteCloser, error) {
		c1, c2 := net.Pipe()
		t.Cleanup(func() { c2.Close() })
		return c1, nil
	}
}

func shortAgentTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := agentTimeout
	t.Cleanup(func() { agentTimeout = old })
	agentTimeout = d
}

// dialWithin dials cfg and fails the test unless the dial returns
// within d.
func dialWithin(t *testing.T, ctx context.Context, cfg Config, d time.Duration) error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		c, err := Dial(ctx, cfg)
		if c != nil {
			c.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		t.Fatal("the dial hangs on an agent that does not answer")
		return nil
	}
}

// TestAgentNoAnswer: an agent that does not answer fails an agent login
// as unavailable once agentTimeout passes, and an "ask" login goes on
// without it, instead of either waiting for good.
func TestAgentNoAnswer(t *testing.T) {
	srv := server(t)
	kh := trusted(t, srv)
	silentAgent(t)
	shortAgentTimeout(t, 100*time.Millisecond)
	cfg := Config{Addr: srv.Addr, User: "demo", HostKey: kh.Callback(), Timeout: time.Minute,
		Credentials: func(context.Context) (Credentials, error) { return Credentials{Agent: true}, nil }}
	err := dialWithin(t, context.Background(), cfg, 5*time.Second)
	if !errors.Is(err, ErrAgentUnavailable) || Classify(err) != KindAgent {
		t.Errorf("agent login with a silent agent: %v", err)
	}
	cfg.Credentials = func(context.Context) (Credentials, error) {
		return Credentials{TryAgent: true, Password: "secret"}, nil
	}
	if err := dialWithin(t, context.Background(), cfg, 5*time.Second); err != nil {
		t.Errorf("ask login with a silent agent: %v", err)
	}
}

// TestAgentCanceled: canceling the dial stops waiting for an agent that
// does not answer.
func TestAgentCanceled(t *testing.T) {
	srv := server(t)
	kh := trusted(t, srv)
	silentAgent(t)
	shortAgentTimeout(t, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	cfg := Config{Addr: srv.Addr, User: "demo", HostKey: kh.Callback(), Timeout: time.Minute,
		Credentials: func(context.Context) (Credentials, error) { return Credentials{Agent: true}, nil }}
	if err := dialWithin(t, ctx, cfg, 5*time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled agent login: %v", err)
	}
}

// stuckSigner lists its keys but never signs.
type stuckSigner struct {
	agent.Agent
	stop chan struct{}
}

func (s stuckSigner) Sign(ssh.PublicKey, []byte) (*ssh.Signature, error) {
	<-s.stop
	return nil, errors.New("stopped")
}

// TestAgentSignNoAnswer: an agent that lists its keys but does not sign
// during the handshake fails the login once agentTimeout passes.
func TestAgentSignNoAnswer(t *testing.T) {
	srv := server(t)
	kh := trusted(t, srv)
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	kr := agent.NewKeyring()
	if err := kr.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	signers, _ := kr.Signers()
	srv.AuthorizedKey = signers[0].PublicKey()
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	old := DialAgent
	t.Cleanup(func() { DialAgent = old })
	DialAgent = func() (io.ReadWriteCloser, error) {
		c1, c2 := net.Pipe()
		go agent.ServeAgent(stuckSigner{kr, stop}, c2)
		return c1, nil
	}
	shortAgentTimeout(t, 200*time.Millisecond)
	cfg := Config{Addr: srv.Addr, User: "demo", HostKey: kh.Callback(), Timeout: time.Minute,
		Credentials: func(context.Context) (Credentials, error) { return Credentials{Agent: true}, nil }}
	if err := dialWithin(t, context.Background(), cfg, 5*time.Second); err == nil {
		t.Error("an agent that does not sign logged in")
	}
}
