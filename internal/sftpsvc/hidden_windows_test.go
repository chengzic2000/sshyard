//go:build windows

package sftpsvc

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A local file Windows marks hidden lists as Hidden; others do not.
func TestListLocalMarksWindowsHidden(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"shown.txt", "marked.txt"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := syscall.UTF16PtrFromString(filepath.Join(dir, "marked.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetFileAttributes(p, syscall.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
	es, err := ListLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if want := e.Name == "marked.txt"; e.Hidden != want || e.IsHidden() != want {
			t.Fatalf("%s: Hidden %v, IsHidden %v", e.Name, e.Hidden, e.IsHidden())
		}
	}
}
