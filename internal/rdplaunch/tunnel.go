package rdplaunch

import (
	"context"
	"io"
	"net"
	"sync"
)

// Dial opens a connection to addr, as net.Dialer.DialContext.
type Dial func(ctx context.Context, network, addr string) (net.Conn, error)

// Tunnel listens on a port of this computer only and carries each
// connection made to it to a host through dial. Safe for concurrent use.
type Tunnel struct {
	ln     net.Listener
	dial   Dial
	target string
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	conns  map[net.Conn]bool
	wg     sync.WaitGroup
}

// Listen opens a tunnel to target through dial, on a free port of
// 127.0.0.1.
func Listen(dial Dial, target string) (*Tunnel, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &Tunnel{ln: ln, dial: dial, target: target, ctx: ctx, cancel: cancel, conns: map[net.Conn]bool{}}
	t.wg.Add(1)
	go t.accept()
	return t, nil
}

// Addr is where the tunnel listens, host:port.
func (t *Tunnel) Addr() string { return t.ln.Addr().String() }

// Close stops listening and ends every connection carried.
func (t *Tunnel) Close() {
	t.cancel()
	t.ln.Close()
	t.mu.Lock()
	for c := range t.conns {
		c.Close()
	}
	t.mu.Unlock()
	t.wg.Wait()
}

// track keeps c to close with the tunnel; false when it is closing.
func (t *Tunnel) track(c net.Conn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ctx.Err() != nil {
		return false
	}
	t.conns[c] = true
	return true
}

func (t *Tunnel) untrack(c net.Conn) {
	t.mu.Lock()
	delete(t.conns, c)
	t.mu.Unlock()
	c.Close()
}

func (t *Tunnel) accept() {
	defer t.wg.Done()
	for {
		in, err := t.ln.Accept()
		if err != nil {
			return
		}
		if !t.track(in) {
			in.Close()
			return
		}
		t.wg.Add(1)
		go t.carry(in)
	}
}

func (t *Tunnel) carry(in net.Conn) {
	defer t.wg.Done()
	defer t.untrack(in)
	out, err := t.dial(t.ctx, "tcp", t.target)
	if err != nil {
		return
	}
	if !t.track(out) {
		out.Close()
		return
	}
	defer t.untrack(out)
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		io.Copy(dst, src)
		done <- struct{}{}
	}
	go pipe(out, in)
	go pipe(in, out)
	// Either side ending ends both.
	<-done
	in.Close()
	out.Close()
	<-done
}
