package app

import (
	"bytes"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/locales"
)

// TestIdleSendFor: a host follows the setting unless it chooses on or
// off, its own interval and input override the setting's, and a host
// that is not SSH or Telnet, or a local terminal, gets none.
func TestIdleSendFor(t *testing.T) {
	s := settings.Default()
	ssh := assets.Host{ID: "h1"}
	if got := idleSendFor(s, ssh); got.Every != 0 {
		t.Fatalf("setting off: %+v", got)
	}
	s.AntiIdle, s.AntiIdleSeconds, s.AntiIdleSend, s.AntiIdleAnytime = true, 240, ` \r`, true
	got := idleSendFor(s, ssh)
	if got.Every != 240*time.Second || !bytes.Equal(got.Payload, []byte(" \r")) || !got.Anytime {
		t.Fatalf("following: %+v", got)
	}
	own := ssh
	own.AntiIdleSeconds, own.AntiIdleSend = 60, `\0`
	if got := idleSendFor(s, own); got.Every != time.Minute || !bytes.Equal(got.Payload, []byte{0}) {
		t.Fatalf("own interval and input: %+v", got)
	}
	off := own
	off.AntiIdle = assets.AntiIdleOff
	if got := idleSendFor(s, off); got.Every != 0 {
		t.Fatalf("host off: %+v", got)
	}
	s.AntiIdle, s.AntiIdleSend = false, ""
	on := assets.Host{ID: "h2", Protocol: assets.ProtoTelnet, AntiIdle: assets.AntiIdleOn}
	if got := idleSendFor(s, on); got.Every != 240*time.Second || !bytes.Equal(got.Payload, []byte("\r")) {
		t.Fatalf("telnet host on with the setting off: %+v", got)
	}
	s.AntiIdle = true
	for _, h := range []assets.Host{
		{ID: "h3", Protocol: assets.ProtoSerial, AntiIdle: assets.AntiIdleOn},
		{ID: "h4", Protocol: assets.ProtoADB},
		{ID: "h5", Protocol: assets.ProtoRDP},
		{ID: localID, AntiIdle: assets.AntiIdleOn},
	} {
		if got := idleSendFor(s, h); got.Every != 0 {
			t.Errorf("%s %q: %+v", h.ID, h.Protocol, got)
		}
	}
}

// TestApplyAntiIdle: the editor saves the host's choice with its own
// interval and input, an empty field following the setting; refuses an
// interval out of range or input that does not parse; and keeps none for
// a protocol without anti-idle input.
func TestApplyAntiIdle(t *testing.T) {
	m := locales.In("en")
	f := &hostForm{antiIdleIdx: 1, antiIdleSecs: " 90 ", antiIdleSend: `date\r`}
	h := assets.Host{}
	if msg := f.applyAntiIdle(m, &h); msg != "" || h.AntiIdle != assets.AntiIdleOn || h.AntiIdleSeconds != 90 || h.AntiIdleSend != `date\r` {
		t.Fatalf("on: %q %+v", msg, h)
	}
	f = &hostForm{antiIdleIdx: 0}
	if msg := f.applyAntiIdle(m, &h); msg != "" || h.AntiIdle != assets.AntiIdleFollow || h.AntiIdleSeconds != 0 || h.AntiIdleSend != "" {
		t.Fatalf("follow: %q %+v", msg, h)
	}
	for _, f := range []*hostForm{
		{antiIdleIdx: 1, antiIdleSecs: "10"},
		{antiIdleIdx: 1, antiIdleSecs: "soon"},
		{antiIdleIdx: 2, antiIdleSend: `\x`},
	} {
		if msg := f.applyAntiIdle(m, &assets.Host{}); msg == "" {
			t.Errorf("%+v saved", f)
		}
	}
	f = &hostForm{antiIdleIdx: 1, antiIdleSecs: "90"}
	h = assets.Host{Protocol: assets.ProtoSerial}
	if msg := f.applyAntiIdle(m, &h); msg != "" || h.AntiIdle != assets.AntiIdleFollow || h.AntiIdleSeconds != 0 {
		t.Fatalf("serial: %q %+v", msg, h)
	}
}
