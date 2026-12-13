package assets

import (
	"path/filepath"
	"testing"
)

// TestHostAntiIdle: an SSH or Telnet host keeps its anti-idle choice,
// interval and input; an unknown choice follows the setting, an interval
// out of range or input that does not parse is dropped, and a host of
// another protocol keeps none.
func TestHostAntiIdle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ssh, err := s.Add(Host{Name: "ssh", Address: "10.0.0.1", User: "u", AntiIdle: AntiIdleOn, AntiIdleSeconds: 120, AntiIdleSend: `\0`})
	if err != nil {
		t.Fatal(err)
	}
	telnet, err := s.Add(Host{Name: "telnet", Protocol: ProtoTelnet, Address: "10.0.0.2", AntiIdle: AntiIdleOff, AntiIdleSend: ` \r`})
	if err != nil {
		t.Fatal(err)
	}
	bad, err := s.Add(Host{Name: "bad", Address: "10.0.0.3", User: "u", AntiIdle: "sometimes", AntiIdleSeconds: 5, AntiIdleSend: `\q`})
	if err != nil || bad.AntiIdle != AntiIdleFollow || bad.AntiIdleSeconds != 0 || bad.AntiIdleSend != "" {
		t.Fatalf("bad %+v %v", bad, err)
	}
	serial, err := s.Add(Host{Name: "serial", Protocol: ProtoSerial, Address: "/dev/ttyUSB0", Serial: &SerialLine{Device: "/dev/ttyUSB0"}, AntiIdle: AntiIdleOn, AntiIdleSeconds: 120, AntiIdleSend: `\r`})
	if err != nil || serial.AntiIdle != AntiIdleFollow || serial.AntiIdleSeconds != 0 || serial.AntiIdleSend != "" {
		t.Fatalf("serial %+v %v", serial, err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := s2.Get(ssh.ID); g.AntiIdle != AntiIdleOn || g.AntiIdleSeconds != 120 || g.AntiIdleSend != `\0` {
		t.Errorf("reloaded ssh %q %d %q", g.AntiIdle, g.AntiIdleSeconds, g.AntiIdleSend)
	}
	if g, _ := s2.Get(telnet.ID); g.AntiIdle != AntiIdleOff || g.AntiIdleSeconds != 0 || g.AntiIdleSend != ` \r` {
		t.Errorf("reloaded telnet %q %d %q", g.AntiIdle, g.AntiIdleSeconds, g.AntiIdleSend)
	}
}
