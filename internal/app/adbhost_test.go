package app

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

	"github.com/Licoy/sshyard/internal/adb"
	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/locales"
)

// fakeADB is an adb server for the app's ADB hosts, listening where
// ANDROID_ADB_SERVER_PORT points: fail, when set, refuses every device
// with that reason; otherwise a shell prints a prompt and keeps what is
// typed.
type fakeADB struct {
	fail  string
	mu    sync.Mutex
	typed []byte
}

func startFakeADB(t *testing.T, f *fakeADB) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	t.Setenv("ANDROID_ADB_SERVER_PORT", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
}

func (f *fakeADB) typedText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.typed)
}

func (f *fakeADB) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	req := func() string {
		var b [4]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return ""
		}
		n, _ := strconv.ParseUint(string(b[:]), 16, 32)
		buf := make([]byte, n)
		io.ReadFull(r, buf)
		return string(buf)
	}
	switch q := req(); {
	case f.fail != "":
		fmt.Fprintf(c, "FAIL%04x%s", len(f.fail), f.fail)
	case q == "host:devices-l":
		s := "emulator-5554 offline\nR58M123ABC device usb:1-1 model:Pixel_7\n"
		fmt.Fprintf(c, "OKAY%04x%s", len(s), s)
	case strings.HasSuffix(q, ":features"):
		fmt.Fprintf(c, "OKAY%04x%s", len("shell_v2"), "shell_v2")
	case strings.HasPrefix(q, "host:transport:"):
		io.WriteString(c, "OKAY")
		req()
		io.WriteString(c, "OKAY")
		prompt := "panther:/ $ "
		hdr := []byte{1, 0, 0, 0, 0}
		binary.LittleEndian.PutUint32(hdr[1:], uint32(len(prompt)))
		c.Write(append(hdr, prompt...))
		for {
			var h [5]byte
			if _, err := io.ReadFull(r, h[:]); err != nil {
				return
			}
			data := make([]byte, binary.LittleEndian.Uint32(h[1:]))
			if _, err := io.ReadFull(r, data); err != nil {
				return
			}
			if h[0] == 0 {
				f.mu.Lock()
				f.typed = append(f.typed, data...)
				f.mu.Unlock()
			}
		}
	default:
		fmt.Fprintf(c, "FAIL%04x%s", len("unknown"), "unknown")
	}
}

// TestADBHostShell: an ADB host opens its device's shell through the adb
// server, types into it, opens terminals and an assistant only, offers
// no Break, and is never measured.
func TestADBHostShell(t *testing.T) {
	fa := &fakeADB{}
	startFakeADB(t, fa)
	a, tt := newTestApp(t)
	m := locales.In("en")
	h, err := a.store.Add(assets.Host{Name: "phone", Protocol: assets.ProtoADB, Address: "R58M123ABC"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.OpenFiles(h.ID, openAt{}, nil); !errors.Is(err, errTerminalOnly) {
		t.Fatalf("files on adb: %v", err)
	}
	if _, ok := a.pingAddr(h); ok {
		t.Fatal("an adb host is pinged")
	}
	for _, e := range a.hostEntries(m, h) {
		if e.Label == m.OpenFiles() && !e.Disabled {
			t.Error("files enabled on an adb host")
		}
	}
	id, err := a.Connect(h.ID, openAt{})
	if err != nil {
		t.Fatal(err)
	}
	cn := a.conns[id]
	waitFor(t, tt, "adb connected", func() bool { return cn.s.Status().State == session.Connected })
	waitFor(t, tt, "the prompt", func() bool { return strings.Contains(cn.s.Term.ScreenText(), "panther:/ $") })
	if hasBreak(cn.host) || canBreak(cn) || remoteOnly(cn) || !canAI(cn) {
		t.Fatal("an adb pane breaks, opens files, or has no assistant")
	}
	cn.s.Write([]byte("ls\r"))
	waitFor(t, tt, "typed reaching the device", func() bool { return fa.typedText() == "ls\r" })
}

// TestADBHostErrors: a device the adb server refuses says why.
func TestADBHostErrors(t *testing.T) {
	m := locales.In("en")
	for _, tc := range []struct {
		reason string
		want   string
	}{
		{"device unauthorized.\nPlease check the confirmation dialog on your device.", m.ErrAdbUnauthorized("R58M")},
		{"device 'R58M' not found", m.ErrAdbNoDevice("R58M")},
		{"device offline", m.ErrAdbOffline("R58M")},
	} {
		startFakeADB(t, &fakeADB{fail: tc.reason})
		a, tt := newTestApp(t)
		h, err := a.store.Add(assets.Host{Protocol: assets.ProtoADB, Address: "R58M"})
		if err != nil {
			t.Fatal(err)
		}
		id, err := a.Connect(h.ID, openAt{})
		if err != nil {
			t.Fatal(err)
		}
		cn := a.conns[id]
		waitFor(t, tt, "the device refused", func() bool { return cn.s.Status().State == session.Failed })
		if got := a.errText(m, cn.host, cn.s.Status().Err); got != tc.want {
			t.Errorf("%q: error text %q, want %q", tc.reason, got, tc.want)
		}
	}
	h := assets.Host{Protocol: assets.ProtoADB, Address: "10.0.0.5:5555"}
	for err, want := range map[error]string{
		adb.ErrNoADB:    m.ErrAdbMissing(),
		adb.ErrNoServer: m.ErrAdbServer(),
		&adb.ConnectError{Addr: "10.0.0.5:5555", Msg: "Connection refused"}: m.ErrAdbConnect("10.0.0.5:5555", "Connection refused"),
	} {
		if got := adbErrText(m, h, err); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
	if got := adbErrText(m, assets.Host{Protocol: assets.ProtoTelnet}, adb.ErrNoDevice); got != "" {
		t.Errorf("a telnet host's error explained as adb: %q", got)
	}
}

// TestADBHostEditor: switched to ADB, the editor lists the adb server's
// devices, picks the first ready one, and saves the device alone: no
// port, user or login, whatever the form held for another protocol.
func TestADBHostEditor(t *testing.T) {
	a, tt := newTestApp(t)
	m := locales.In("en")
	defer func(old func(context.Context) ([]adb.Device, error)) { adbDevices = old }(adbDevices)
	adbDevices = func(context.Context) ([]adb.Device, error) {
		return []adb.Device{{Serial: "emulator-5554", State: "offline"}, {Serial: "R58M123ABC", State: "device", Model: "Pixel 7"}}, nil
	}
	a.openEditor(nil)
	tt.Frame()
	f := a.form
	f.user, f.auth, f.secret.password = "admin", m.CredKindPassword(), "pw"
	prev := f.proto
	f.proto = len(protocols) - 1
	a.setProtocol(m, f, prev)
	if f.protocol() != assets.ProtoADB {
		t.Fatalf("protocol %v", f.protocol())
	}
	tt.Frame()
	waitFor(t, tt, "the devices", func() bool { return f.adb.read && !f.adb.busy })
	if f.address != "R58M123ABC" || len(f.adb.devices) != 2 {
		t.Fatalf("device %q of %v", f.address, f.adb.devices)
	}
	if !a.SaveForm(m) {
		t.Fatalf("adb not saved: %q", f.err)
	}
	h, _ := a.store.Get(a.selected)
	if h.Protocol != assets.ProtoADB || h.Address != "R58M123ABC" || h.Port != 0 || h.User != "" || h.Auth != assets.AuthNone {
		t.Fatalf("saved adb %+v", h)
	}

	// Saving with no device says the device is required.
	a.openEditor(&h)
	tt.Frame()
	a.form.address = ""
	if a.SaveForm(m) || a.form.err != m.RequiredField(m.FieldAdbDevice()) {
		t.Fatalf("no device: %q", a.form.err)
	}

	// The adb tool missing is said in the list's place.
	adbDevices = func(context.Context) ([]adb.Device, error) { return nil, adb.ErrNoADB }
	a.readADBDevices(a.form)
	waitFor(t, tt, "the devices again", func() bool { return !a.form.adb.busy })
	if !errors.Is(a.form.adb.err, adb.ErrNoADB) || adbListErrText(m, a.form.adb.err) != m.ErrAdbMissing() {
		t.Fatalf("list error %v", a.form.adb.err)
	}
}

// TestQuickConnectADB: quick connect takes adb:// to a temporary ADB
// host.
func TestQuickConnectADB(t *testing.T) {
	startFakeADB(t, &fakeADB{})
	a, _ := newTestApp(t)
	m := locales.In("en")
	a.OpenQuickConnect()
	a.quick.target = "adb://192.168.1.20:5555"
	if !a.QuickConnect(m) {
		t.Fatalf("adb: %q", a.quick.err)
	}
	var tmp assets.Host
	for _, h := range a.temps {
		tmp = h
	}
	if tmp.Protocol != assets.ProtoADB || tmp.Address != "192.168.1.20:5555" || tmp.Auth != assets.AuthNone || tmp.Target() != "adb://192.168.1.20:5555" {
		t.Fatalf("temp %+v", tmp)
	}
}
