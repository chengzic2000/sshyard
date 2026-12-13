package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// ErrAgentUnavailable reports that no SSH agent answers: SSH_AUTH_SOCK is
// unset or dead (macOS, Linux), or the OpenSSH agent service is not
// running (Windows), or the agent did not answer in time.
var ErrAgentUnavailable = errors.New("session: no SSH agent is running")

// ErrAgentEmpty reports an agent that holds no keys.
var ErrAgentEmpty = errors.New("session: the SSH agent has no keys")

// DialAgent connects to the system's SSH agent; a var for tests.
var DialAgent = dialAgent

// agentTimeout bounds each request to the agent, the list of its keys
// and every signature during the handshake: an agent that does not
// answer in time is taken for none. A var for tests.
var agentTimeout = 10 * time.Second

// agentSigners are the agent's keys. The keys never leave the agent:
// SSHYard neither reads nor caches them. The connection to the agent is
// closed with closer once the handshake is done, or as soon as ctx is.
func agentSigners(ctx context.Context) ([]ssh.Signer, io.Closer, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	rw, err := DialAgent()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrAgentUnavailable, err)
	}
	conn := &agentConn{ReadWriteCloser: rw}
	conn.stop = context.AfterFunc(ctx, func() { rw.Close() })
	signers, err := agent.NewClient(conn).Signers()
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, fmt.Errorf("%w: %v", ErrAgentUnavailable, err)
	}
	if len(signers) == 0 {
		conn.Close()
		return nil, nil, ErrAgentEmpty
	}
	return signers, conn, nil
}

// agentConn is a connection to the agent that gives each request
// agentTimeout to be answered, where the connection takes deadlines
// (a socket, and Windows' pipe opened for overlapped I/O).
type agentConn struct {
	io.ReadWriteCloser
	stop func() bool
}

func (c *agentConn) Write(p []byte) (int, error) {
	if d, ok := c.ReadWriteCloser.(interface{ SetDeadline(time.Time) error }); ok {
		d.SetDeadline(time.Now().Add(agentTimeout))
	}
	return c.ReadWriteCloser.Write(p)
}

func (c *agentConn) Close() error {
	c.stop()
	return c.ReadWriteCloser.Close()
}
