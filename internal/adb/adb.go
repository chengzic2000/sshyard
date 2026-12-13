// Package adb opens a shell on an Android device through the Android
// Debug Bridge server of this computer: the adb tool's own server, which
// holds the devices on USB and those it has connected to over the
// network. The server is started with the adb tool when none answers.
package adb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultPort is the port of a device debugged over the network.
const DefaultPort = 5555

var (
	// ErrNoADB reports that the adb tool, which starts the server, was
	// found neither on the PATH nor in the usual SDK folders.
	ErrNoADB = errors.New("adb: the adb tool was not found")
	// ErrNoServer reports an adb server that would not start.
	ErrNoServer = errors.New("adb: the adb server could not be started")
	// ErrNoDevice reports a device the server does not have.
	ErrNoDevice = errors.New("adb: device not found")
	// ErrUnauthorized reports a device that has not allowed debugging
	// from this computer yet.
	ErrUnauthorized = errors.New("adb: device unauthorized")
	// ErrOffline reports a device the server has but cannot talk to.
	ErrOffline = errors.New("adb: device offline")
)

// ServerError is a request the adb server refused, with its reason.
type ServerError struct{ Msg string }

func (e *ServerError) Error() string { return "adb: " + e.Msg }

// Is reads the reason: a missing, unauthorized or offline device.
func (e *ServerError) Is(target error) bool {
	low := strings.ToLower(e.Msg)
	switch target {
	case ErrNoDevice:
		return strings.Contains(low, "not found") || strings.Contains(low, "no devices")
	case ErrUnauthorized:
		return strings.Contains(low, "unauthorized") || strings.Contains(low, "authorizing")
	case ErrOffline:
		return strings.Contains(low, "offline") || strings.Contains(low, "still connecting")
	}
	return false
}

// ConnectError is a device on the network the server could not connect
// to, with the server's reason.
type ConnectError struct{ Addr, Msg string }

func (e *ConnectError) Error() string { return "adb: connect " + e.Addr + ": " + e.Msg }

// Target is the device's name as the server knows it, and whether the
// server connects to it over the network first: host:port, or an IP
// address alone on DefaultPort. Anything else is a serial number, as of
// a device on USB or an emulator.
func Target(device string) (serial string, network bool) {
	device = strings.TrimSpace(device)
	if host, port, err := net.SplitHostPort(device); err == nil && host != "" {
		if n, err := strconv.Atoi(port); err == nil && n > 0 && n < 65536 {
			return device, true
		}
	}
	if ip := net.ParseIP(strings.TrimSuffix(strings.TrimPrefix(device, "["), "]")); ip != nil {
		return net.JoinHostPort(ip.String(), strconv.Itoa(DefaultPort)), true
	}
	return device, false
}

// serverAddr is where the server listens: port 5037, or the one adb is
// told to use.
func serverAddr() string {
	port := 5037
	if p, err := strconv.Atoi(os.Getenv("ANDROID_ADB_SERVER_PORT")); err == nil && p > 0 && p < 65536 {
		port = p
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}

// dialServer dials the server; a variable so that tests can stand in.
var dialServer = func(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", serverAddr())
}

// startServer starts the server; a variable so that tests can stand in.
var startServer = runStartServer

// startMu keeps two connections from starting the server at once.
var startMu sync.Mutex

// dial dials the server, starting it once when none answers.
func dial(ctx context.Context) (net.Conn, error) {
	c, err := dialServer(ctx)
	if err == nil {
		return c, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	startMu.Lock()
	defer startMu.Unlock()
	// Another connection may have started it meanwhile.
	if c, err := dialServer(ctx); err == nil {
		return c, nil
	}
	if err := startServer(ctx); err != nil {
		return nil, err
	}
	c, err = dialServer(ctx)
	if err != nil {
		return nil, errors.Join(ErrNoServer, err)
	}
	return c, nil
}

// call dials the server for an exchange bounded by ctx: its end, at its
// deadline or canceled, cuts the connection short, ctx.Err() then being
// set. done lifts the bound, false when ctx cut the connection already.
func call(ctx context.Context) (c net.Conn, done func() bool, err error) {
	c, err = dial(ctx)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Unix(1, 0)) })
	return c, func() bool {
		if !stop() {
			return false
		}
		c.SetDeadline(time.Time{})
		return true
	}, nil
}

// send writes a request: its length in four hex digits, then itself.
func send(w io.Writer, req string) error {
	_, err := fmt.Fprintf(w, "%04x%s", len(req), req)
	return err
}

// readStatus reads the server's answer to a request: OKAY, or FAIL and
// its reason.
func readStatus(r io.Reader) error {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return err
	}
	switch string(b[:]) {
	case "OKAY":
		return nil
	case "FAIL":
		msg, err := readString(r)
		if err != nil {
			return err
		}
		return &ServerError{Msg: msg}
	}
	return fmt.Errorf("adb: unexpected reply %q", b[:])
}

// maxString bounds a reply of the server.
const maxString = 1 << 20

// readString reads a reply: its length in four hex digits, then itself.
func readString(r io.Reader) (string, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", err
	}
	n, err := strconv.ParseUint(string(b[:]), 16, 32)
	if err != nil || n > maxString {
		return "", fmt.Errorf("adb: bad reply length %q", b[:])
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

// query asks the server req and reads its reply.
func query(ctx context.Context, req string) (string, error) {
	c, done, err := call(ctx)
	if err != nil {
		return "", err
	}
	defer c.Close()
	defer done()
	s, err := "", send(c, req)
	if err == nil {
		err = readStatus(c)
	}
	if err == nil {
		s, err = readString(c)
	}
	if err != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	return s, err
}

// Device is a device the server has.
type Device struct {
	Serial string
	// State is "device" when it can be used, else as "unauthorized",
	// "offline" or "no permissions".
	State string
	// Model is the device's model, as "Pixel 7", where it is known.
	Model string
}

// Ready reports whether a shell can open on the device.
func (d Device) Ready() bool { return d.State == "device" }

// Devices lists the devices the server has, starting it if need be.
func Devices(ctx context.Context) ([]Device, error) {
	s, err := query(ctx, "host:devices-l")
	if err != nil {
		return nil, err
	}
	return parseDevices(s), nil
}

// parseDevices reads the server's device list, one device a line: its
// serial number, its state, then key:value facts.
func parseDevices(s string) []Device {
	var out []Device
	for line := range strings.Lines(s) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		d := Device{Serial: f[0], State: f[1]}
		rest := f[2:]
		if d.State == "no" && len(rest) > 0 && rest[0] == "permissions" {
			d.State, rest = "no permissions", rest[1:]
		}
		for _, kv := range rest {
			if v, ok := strings.CutPrefix(kv, "model:"); ok {
				d.Model = strings.ReplaceAll(v, "_", " ")
			}
		}
		out = append(out, d)
	}
	return out
}

// connect has the server connect to the device at addr over the
// network; a device it is connected to already is no error.
func connect(ctx context.Context, addr string) error {
	msg, err := query(ctx, "host:connect:"+addr)
	if err != nil {
		var se *ServerError
		if errors.As(err, &se) {
			return &ConnectError{Addr: addr, Msg: se.Msg}
		}
		return err
	}
	low := strings.ToLower(strings.TrimSpace(msg))
	if strings.HasPrefix(low, "connected to") || strings.HasPrefix(low, "already connected") {
		return nil
	}
	return &ConnectError{Addr: addr, Msg: connectReason(msg)}
}

// connectReason is the reason in the server's "failed to connect to
// 'host:port': reason" or "cannot connect to host:port: reason", which
// already names the device.
func connectReason(msg string) string {
	msg = strings.TrimSpace(msg)
	if i := strings.Index(msg, ": "); i >= 0 && strings.Contains(strings.ToLower(msg[:i]), "connect to") {
		return strings.TrimSpace(msg[i+2:])
	}
	return msg
}

// settle is how long a device just connected over the network may stay
// connecting or authorizing before its state is the answer.
const settle = 3 * time.Second

// features are what the device's adb daemon can do. A device just
// connected over the network is given a moment to come online.
func features(ctx context.Context, serial string, network bool) ([]string, error) {
	until := time.Now().Add(settle)
	for {
		s, err := query(ctx, "host-serial:"+serial+":features")
		if err == nil {
			return strings.Split(strings.TrimSpace(s), ","), nil
		}
		var se *ServerError
		if !network || !errors.As(err, &se) || errors.Is(err, ErrNoDevice) || time.Now().After(until) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}
