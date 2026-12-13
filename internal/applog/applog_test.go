package applog

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLoggerPermissionsAndRotation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	fixed := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	lg, err := Open(dir, Options{
		MaxBytes:   120,
		MaxBackups: 2,
		Now:        func() time.Time { return fixed },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()

	if runtime.GOOS != "windows" {
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("dir perm = %v err = %v", info.Mode().Perm(), err)
		}
		if info, err := os.Stat(lg.Path()); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("file perm = %v err = %v", info.Mode().Perm(), err)
		}
	}

	for i := range 8 {
		lg.Event("error", "ai.llm", "protocol\nfailed", map[string]any{"seq": i, "code": "data_after_completion"})
	}
	if err := lg.Close(); err != nil {
		t.Fatal(err)
	}

	active, err := os.ReadFile(lg.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(active), "[ERROR] ai.llm: protocol failed") {
		t.Fatalf("unexpected active log content: %q", string(active))
	}
	for _, name := range []string{FileName + ".1", FileName + ".2"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("expected rotated file %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, FileName+".3")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("exceeded MaxBackups: %v", err)
	}
}

func TestClearOnlyRemovesOwnLogs(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{FileName, FileName + ".1", FileName + ".2", "unrelated.txt", "sshyard.log.bak"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Clear(dir); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{FileName, FileName + ".1", FileName + ".2"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s still exists: %v", gone, err)
		}
	}
	for _, kept := range []string{"unrelated.txt", "sshyard.log.bak"} {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Fatalf("%s was removed: %v", kept, err)
		}
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("detached stderr") }

func TestSafeEndpointAndTee(t *testing.T) {
	if got := SafeEndpoint("HTTPS://user:secret@api.deepseek.com:8443/v1/chat?api_key=sk-123#frag"); got != "https://api.deepseek.com:8443" {
		t.Fatalf("SafeEndpoint = %q", got)
	}
	if got := SafeEndpoint("not-a-url"); got != "" {
		t.Fatalf("SafeEndpoint invalid = %q", got)
	}
	var buf strings.Builder
	w := Tee(&buf, failWriter{})
	n, err := w.Write([]byte("hello"))
	if err != nil || n != 5 || buf.String() != "hello" {
		t.Fatalf("Tee n=%d err=%v buf=%q", n, err, buf.String())
	}
}
