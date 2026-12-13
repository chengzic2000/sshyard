package adb

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeServer is an adb server: handle answers each connection, which
// reads requests with req and answers with okay, fail and reply.
type fakeServer struct {
	t  *testing.T
	ln net.Listener
	mu sync.Mutex
	// reqs are the requests read, in order.
	reqs []string
}

func newFakeServer(t *testing.T, handle func(fc *fakeConn)) *fakeServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fs := &fakeServer{t: t, ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				handle(&fakeConn{fs: fs, c: c, r: bufio.NewReader(c)})
			}()
		}
	}()
	oldDial, oldStart := dialServer, startServer
	dialServer = func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", ln.Addr().String())
	}
	startServer = func(context.Context) error { t.Error("server started"); return nil }
	t.Cleanup(func() {
		ln.Close()
		dialServer, startServer = oldDial, oldStart
	})
	return fs
}

func (fs *fakeServer) requests() []string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return append([]string(nil), fs.reqs...)
}

type fakeConn struct {
	fs *fakeServer
	c  net.Conn
	r  *bufio.Reader
}

func (fc *fakeConn) req() string {
	var b [4]byte
	if _, err := io.ReadFull(fc.r, b[:]); err != nil {
		return ""
	}
	n, _ := strconv.ParseUint(string(b[:]), 16, 32)
	buf := make([]byte, n)
	io.ReadFull(fc.r, buf)
	fc.fs.mu.Lock()
	fc.fs.reqs = append(fc.fs.reqs, string(buf))
	fc.fs.mu.Unlock()
	return string(buf)
}

func (fc *fakeConn) okay()              { io.WriteString(fc.c, "OKAY") }
func (fc *fakeConn) reply(s string)     { fmt.Fprintf(fc.c, "OKAY%04x%s", len(s), s) }
func (fc *fakeConn) fail(reason string) { fmt.Fprintf(fc.c, "FAIL%04x%s", len(reason), reason) }

// packet reads one shell protocol packet.
func (fc *fakeConn) packet() (byte, string, error) {
	var h [5]byte
	if _, err := io.ReadFull(fc.r, h[:]); err != nil {
		return 0, "", err
	}
	data := make([]byte, binary.LittleEndian.Uint32(h[1:]))
	_, err := io.ReadFull(fc.r, data)
	return h[0], string(data), err
}

func (fc *fakeConn) send(id byte, data string) {
	buf := make([]byte, 5+len(data))
	buf[0] = id
	binary.LittleEndian.PutUint32(buf[1:], uint32(len(data)))
	copy(buf[5:], data)
	fc.c.Write(buf)
}

func TestTarget(t *testing.T) {
	for _, tc := range []struct {
		in      string
		serial  string
		network bool
	}{
		{"R58M123ABC", "R58M123ABC", false},
		{"emulator-5554", "emulator-5554", false},
		{" 192.168.1.20:5555 ", "192.168.1.20:5555", true},
		{"192.168.1.20", "192.168.1.20:5555", true},
		{"phone.lan:37011", "phone.lan:37011", true},
		{"fe80::1", "[fe80::1]:5555", true},
		{"[fe80::1]:5556", "[fe80::1]:5556", true},
		{"adb-R58M-abc._adb-tls-connect._tcp", "adb-R58M-abc._adb-tls-connect._tcp", false},
		{"host:notaport", "host:notaport", false},
	} {
		serial, network := Target(tc.in)
		if serial != tc.serial || network != tc.network {
			t.Errorf("Target(%q) = %q, %v; want %q, %v", tc.in, serial, network, tc.serial, tc.network)
		}
	}
}

func TestDevices(t *testing.T) {
	newFakeServer(t, func(fc *fakeConn) {
		if fc.req() != "host:devices-l" {
			fc.fail("unknown")
			return
		}
		fc.reply("R58M123ABC             device usb:1-1 product:panther model:Pixel_7 device:panther transport_id:1\n" +
			"192.168.1.20:5555      unauthorized transport_id:2\n" +
			"0123456789ABCDEF       no permissions (missing udev rules? user is in the plugdev group); see [http://developer.android.com/tools/device.html] usb:1-2 transport_id:3\n")
	})
	got, err := Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Device{
		{Serial: "R58M123ABC", State: "device", Model: "Pixel 7"},
		{Serial: "192.168.1.20:5555", State: "unauthorized"},
		{Serial: "0123456789ABCDEF", State: "no permissions"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Devices = %v, want %v", got, want)
	}
	if !got[0].Ready() || got[1].Ready() {
		t.Fatal("Ready is wrong")
	}
}

// shellServer answers features with feats, and serves a shell that
// echoes what is typed and exits on "exit".
func shellServer(t *testing.T, feats string, sizes chan<- string) *fakeServer {
	return newFakeServer(t, func(fc *fakeConn) {
		req := fc.req()
		switch {
		case strings.HasPrefix(req, "host:connect:"):
			fc.reply("connected to " + strings.TrimPrefix(req, "host:connect:"))
		case strings.HasSuffix(req, ":features"):
			fc.reply(feats)
		case strings.HasPrefix(req, "host:transport:"):
			fc.okay()
			svc := fc.req()
			fc.okay()
			if svc == "shell:" {
				buf := make([]byte, 64)
				n, _ := fc.r.Read(buf)
				fc.c.Write(buf[:n])
				return
			}
			for {
				id, data, err := fc.packet()
				if err != nil {
					return
				}
				switch id {
				case idWindowSize:
					sizes <- data
				case idStdin:
					if data == "exit\r" {
						fc.send(idExit, "\x00")
						return
					}
					fc.send(idStdout, data)
				}
			}
		default:
			fc.fail("unknown request")
		}
	})
}

func TestOpenShellV2(t *testing.T) {
	sizes := make(chan string, 4)
	fs := shellServer(t, "cmd,shell_v2,stat_v2", sizes)
	s, err := Open(context.Background(), "R58M123ABC", "xterm-256color", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := <-sizes; got != "24x80,0x0\x00" {
		t.Fatalf("first size = %q", got)
	}
	if err := s.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	if got := <-sizes; got != "40x120,0x0\x00" {
		t.Fatalf("resize = %q", got)
	}
	if _, err := s.Write([]byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	got := ""
	for len(got) < 3 {
		n, err := s.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		got += string(buf[:n])
	}
	if got != "ls\r" {
		t.Fatalf("read %q", got)
	}
	s.Write([]byte("exit\r"))
	if _, err := s.Read(buf); err != io.EOF {
		t.Fatalf("after exit: %v, want EOF", err)
	}
	reqs := fs.requests()
	want := []string{"host-serial:R58M123ABC:features", "host:transport:R58M123ABC", "shell,v2,TERM=xterm-256color,pty:"}
	if fmt.Sprint(reqs) != fmt.Sprint(want) {
		t.Fatalf("requests = %q, want %q", reqs, want)
	}
}

func TestOpenNetworkConnectsFirst(t *testing.T) {
	fs := shellServer(t, "shell_v2", make(chan string, 4))
	s, err := Open(context.Background(), "192.168.1.20", "xterm", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	reqs := fs.requests()
	if len(reqs) < 2 || reqs[0] != "host:connect:192.168.1.20:5555" || reqs[1] != "host-serial:192.168.1.20:5555:features" {
		t.Fatalf("requests = %q", reqs)
	}
}

func TestOpenPlainShell(t *testing.T) {
	fs := shellServer(t, "cmd", nil)
	s, err := Open(context.Background(), "emulator-5554", "xterm", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	s.Write([]byte("id\r"))
	buf := make([]byte, 16)
	n, err := s.Read(buf)
	if err != nil || string(buf[:n]) != "id\r" {
		t.Fatalf("read %q, %v", buf[:n], err)
	}
	if reqs := fs.requests(); reqs[len(reqs)-1] != "shell:" {
		t.Fatalf("requests = %q", reqs)
	}
}

func TestOpenErrors(t *testing.T) {
	for _, tc := range []struct {
		reason string
		want   error
	}{
		{"device 'R58M' not found", ErrNoDevice},
		{"device unauthorized.\nThis adb server's $ADB_VENDOR_KEYS is not set", ErrUnauthorized},
		{"device offline", ErrOffline},
	} {
		newFakeServer(t, func(fc *fakeConn) {
			fc.req()
			fc.fail(tc.reason)
		})
		_, err := Open(context.Background(), "R58M", "xterm", 80, 24)
		if !errors.Is(err, tc.want) {
			t.Errorf("%q: err = %v, want %v", tc.reason, err, tc.want)
		}
	}
}

// TestOpenConnectFails: a device the server cannot connect to is a
// ConnectError holding the server's reason alone.
func TestOpenConnectFails(t *testing.T) {
	newFakeServer(t, func(fc *fakeConn) {
		fc.req()
		fc.reply("failed to connect to '192.168.1.20:5555': Connection refused")
	})
	_, err := Open(context.Background(), "192.168.1.20:5555", "xterm", 80, 24)
	var ce *ConnectError
	if !errors.As(err, &ce) || ce.Addr != "192.168.1.20:5555" || ce.Msg != "Connection refused" {
		t.Fatalf("err = %v, want a ConnectError", err)
	}
}

func TestShellLostBeforeExit(t *testing.T) {
	newFakeServer(t, func(fc *fakeConn) {
		switch req := fc.req(); {
		case strings.HasSuffix(req, ":features"):
			fc.reply("shell_v2")
		default:
			fc.okay()
			fc.req()
			fc.okay()
			fc.packet() // the size
			fc.send(idStdout, "$ ")
		}
	})
	s, err := Open(context.Background(), "R58M", "xterm", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	buf := make([]byte, 8)
	if n, err := s.Read(buf); err != nil || string(buf[:n]) != "$ " {
		t.Fatalf("read %q, %v", buf[:n], err)
	}
	if _, err := s.Read(buf); err == nil || err == io.EOF {
		t.Fatalf("lost connection read %v, want an error other than EOF", err)
	}
}

func TestDialStartsServerOnce(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	oldDial, oldStart := dialServer, startServer
	t.Cleanup(func() { dialServer, startServer = oldDial, oldStart })
	dialServer = func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	starts := 0
	startServer = func(context.Context) error {
		starts++
		return ErrNoADB
	}
	_, err = Devices(context.Background())
	if !errors.Is(err, ErrNoADB) || starts != 1 {
		t.Fatalf("err = %v after %d starts, want ErrNoADB after 1", err, starts)
	}

	var srv net.Listener
	startServer = func(context.Context) error {
		starts++
		srv, err = net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		go func() {
			c, err := srv.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			fc := &fakeConn{fs: &fakeServer{t: t}, c: c, r: bufio.NewReader(c)}
			fc.req()
			fc.reply("")
		}()
		return nil
	}
	starts = 0
	devs, err := Devices(context.Background())
	if err != nil || len(devs) != 0 || starts != 1 {
		t.Fatalf("Devices = %v, %v after %d starts", devs, err, starts)
	}
	srv.Close()
}

func TestOpenTimesOut(t *testing.T) {
	newFakeServer(t, func(fc *fakeConn) {
		fc.req()
		time.Sleep(time.Second) // never answers in time
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Open(ctx, "R58M", "xterm", 80, 24)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 900*time.Millisecond {
		t.Fatalf("err = %v after %v", err, time.Since(start))
	}
}
