//go:build !windows

package app

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/ai/remote"
	"github.com/Licoy/sshyard/internal/session"
)

func TestACPHandshakeCancellationScope(t *testing.T) {
	closed := errors.Join(session.ErrNoBanner, context.DeadlineExceeded, net.ErrClosed)
	if cancelledSSHHandshake(t.Context(), closed) || onlyAICancellation(closed) {
		t.Fatal("non-cancelled or post-connect failure treated as cancellation")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !cancelledSSHHandshake(ctx, closed) {
		t.Fatal("cancelled SSH greeting mistaken for a cleanup failure")
	}
	for _, err := range []error{
		net.ErrClosed, errors.Join(session.ErrNoBanner, context.DeadlineExceeded),
		errors.Join(closed, &session.HostKeyChangedError{}), errors.Join(closed, &session.UnknownHostError{}),
		errors.Join(closed, io.EOF), errors.Join(closed, remote.ErrStopUnconfirmed),
	} {
		if cancelledSSHHandshake(ctx, err) {
			t.Fatal("masked a connection, host key or cleanup error")
		}
	}
}

func (bin attachmentAgent) cancelHandshake(t *testing.T) {
	for _, action := range []string{"interrupt", "key-exchange", "stop"} {
		t.Run(action, func(t *testing.T) {
			a, c := bin.pane(t, "image\n---\nmessage answered\n")
			a.setAIAgent(c, "acp")
			c.ai.input = "first question"
			a.addAttach(c, &aiAttach{name: "shot.png", mime: "image/png", data: pngBytes(t)})
			peer := waitForSSHHello(t, a, c)
			if action == "key-exchange" {
				if _, err := io.WriteString(peer, "SSH-2.0-test\r\n"); err != nil {
					t.Fatal(err)
				}
				if _, err := io.ReadFull(peer, make([]byte, 1)); err != nil {
					t.Fatalf("client did not start key exchange: %v", err)
				}
			}
			old := c.ai.acp
			if action == "stop" {
				a.StopAI(c.id)
				waitAttachmentTurn(t, a, c)
				if c.ai.input != "first question" || len(c.ai.attach) != 1 || len(c.ai.items) != 0 {
					t.Fatalf("stopping an unsent question changed the draft or history: %v", c.ai.items)
				}
				return
			}
			c.ai.input = "replacement"
			a.sendAI(c)
			waitAttachmentTurn(t, a, c)
			if c.ai.acp == nil || c.ai.acp == old || len(c.ai.items) != 2 ||
				c.ai.items[0].text != "replacement" || c.ai.items[1].text != "answered" {
				t.Fatalf("replacement not handed off once: %v", c.ai.items)
			}
		})
	}
}

// Hold only the first dial after the SSH client has sent its version.
// The replacement connects to the test host through its real dialer.
func waitForSSHHello(t *testing.T, a *App, c *conn) net.Conn {
	t.Helper()
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var dialed atomic.Bool
	a.p.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if !dialed.Swap(true) {
			addr = ln.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	deadline := time.Now().Add(8 * time.Second)
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	a.sendAI(c)
	peer, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close() })
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if hello, err := bufio.NewReader(peer).ReadString('\n'); err != nil || !strings.HasPrefix(hello, "SSH-2.0-") {
		t.Fatalf("client greeting: %q, %v", hello, err)
	}
	return peer
}
