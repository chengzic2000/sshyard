//go:build windows

package sftpsvc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalDrivesWindows(t *testing.T) {
	if !SupportsLocalDrives() {
		t.Fatal("SupportsLocalDrives() = false on Windows")
	}
	fast := LocalDrivesFast()
	if len(fast) == 0 {
		t.Fatal("LocalDrivesFast() returned no drives")
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	wantRoot := filepath.VolumeName(wd) + `\`
	found := false
	for _, d := range fast {
		if d.Root == "" || d.Name == "" || !strings.HasSuffix(d.Root, `\`) {
			t.Errorf("invalid drive entry: %+v", d)
		}
		if strings.EqualFold(d.Root, wantRoot) {
			found = true
		}
	}
	if !found {
		t.Errorf("current volume %q not found in %+v", wantRoot, fast)
	}

	detailed := LocalDrives(context.Background())
	if len(detailed) == 0 {
		t.Fatal("LocalDrives() returned no drives")
	}
	foundDetailed := false
	for _, d := range detailed {
		if strings.EqualFold(d.Root, wantRoot) {
			foundDetailed = true
			if !d.HasSpace || d.Total <= 0 || d.Free < 0 || d.Free > d.Total {
				t.Errorf("unexpected space for %s: %+v", d.Root, d)
			}
		}
	}
	if !foundDetailed {
		t.Errorf("current volume %q not found in detailed %+v", wantRoot, detailed)
	}
}
