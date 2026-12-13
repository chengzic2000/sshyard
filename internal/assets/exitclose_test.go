package assets

import (
	"path/filepath"
	"testing"
)

// TestHostExitClose: an SSH host keeps its own exit choice, an unknown one
// follows the setting, and a host of another protocol has none.
func TestHostExitClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, mode := range []ExitCloseMode{ExitCloseNever, ExitCloseSuccess, ExitCloseAlways, ExitCloseFollow} {
		h, err := s.Add(Host{Name: string(mode), Address: "10.0.0.1", User: "u", ExitClose: mode})
		if err != nil || h.ExitClose != mode {
			t.Fatalf("%q: %+v %v", mode, h.ExitClose, err)
		}
		ids = append(ids, h.ID)
	}
	bad, err := s.Add(Host{Name: "bad", Address: "10.0.0.2", User: "u", ExitClose: "sometimes"})
	if err != nil || bad.ExitClose != ExitCloseFollow {
		t.Fatalf("bad %+v %v", bad.ExitClose, err)
	}
	telnet, err := s.Add(Host{Name: "telnet", Protocol: ProtoTelnet, Address: "10.0.0.3", ExitClose: ExitCloseAlways})
	if err != nil || telnet.ExitClose != ExitCloseFollow {
		t.Fatalf("telnet %+v %v", telnet.ExitClose, err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, mode := range []ExitCloseMode{ExitCloseNever, ExitCloseSuccess, ExitCloseAlways, ExitCloseFollow} {
		if g, ok := s2.Get(ids[i]); !ok || g.ExitClose != mode {
			t.Errorf("reloaded %q: %+v", mode, g.ExitClose)
		}
	}
}
