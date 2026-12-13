package settings

import (
	"os"
	"path/filepath"
	"testing"
)

// TestExitClose: what happens to a pane whose shell exited is kept by
// default, saved when chosen, and an unknown value keeps the pane.
func TestExitClose(t *testing.T) {
	if Default().ExitClose != ExitCloseNever {
		t.Fatalf("default %q", Default().ExitClose)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{"theme":"dark","exitClose":"sometimes"}`), 0o600)
	s, err := Load(path)
	if err != nil || s.ExitClose != ExitCloseNever {
		t.Fatalf("unknown value %+v %v", s.ExitClose, err)
	}
	for _, mode := range []string{ExitCloseSuccess, ExitCloseAlways, ExitCloseNever} {
		s.ExitClose = mode
		if err := Save(path, s); err != nil {
			t.Fatal(err)
		}
		if got, _ := Load(path); got.ExitClose != mode {
			t.Errorf("saved %q, loaded %q", mode, got.ExitClose)
		}
	}
}
