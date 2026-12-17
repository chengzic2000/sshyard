//go:build !windows

package remote

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestRunScriptViaStdin(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "one ' \"\n$(echo x) `pwd` $HOME \\")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	banner := "SSHYARD_PID 1234\n" + strings.Repeat("!", 200)
	r := New(dialBash(t, func(ch ssh.Channel, line string) int {
		if line != "sh -s" {
			t.Errorf("login shell expected sh -s, got %q", line)
			return 127
		}
		if _, err := io.WriteString(ch.Stderr(), banner); err != nil {
			t.Error(err)
			return 1
		}
		return bashExec(ch, line)
	}), Options{})
	cmd := "pwd\nprintf '%s' \"it's\" ' $HOME `pwd` \\'\ncat\nprintf 'SSHYARD_PGID 9876\\nwarning' >&2"
	var out, diag bytes.Buffer
	code, err := r.Run(t.Context(), cmd, dir, &out, &diag)
	if code != 0 || err != nil || out.String() != dir+"\nit's $HOME `pwd` \\" || diag.String() != banner+"SSHYARD_PGID 9876\nwarning" {
		t.Fatalf("exit %d err %v stdout %q stderr %q", code, err, &out, &diag)
	}
}

func TestRunMissingMarker(t *testing.T) {
	for _, tc := range []struct {
		name, diag string
		status     int
	}{
		{"silent", "", 0},
		{"syntax error", "fish: syntax error", 0},
		{"unrelated pid", "SSHYARD_PID 1234\n", 0},
		{"nonzero", "sh: command not found", 127},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New(dialBash(t, func(ch ssh.Channel, _ string) int {
				if _, err := io.Copy(io.Discard, ch); err != nil {
					t.Error(err)
				}
				io.WriteString(ch, "stdout")
				io.WriteString(ch.Stderr(), tc.diag)
				return tc.status
			}), Options{})
			var out, diag bytes.Buffer
			code, err := r.Run(t.Context(), "true", "", &out, &diag)
			if tc.status == 0 && (code != 1 || !errors.Is(err, ErrStartUnconfirmed)) || tc.status != 0 && (code != tc.status || err != nil) {
				t.Errorf("exit %d err %v", code, err)
			}
			if out.String() != "stdout" || diag.String() != tc.diag {
				t.Errorf("stdout %q stderr %q", &out, &diag)
			}
		})
	}
}

func TestRunRejectsNUL(t *testing.T) {
	r := New(dialBash(t, func(ssh.Channel, string) int {
		t.Error("invalid input reached the login shell")
		return 1
	}), Options{})
	for _, args := range [][2]string{{"echo\x00hi", ""}, {"pwd", "/tmp/\x00"}} {
		code, err := r.Run(t.Context(), args[0], args[1], nil, nil)
		if code != 1 || !errors.Is(err, ErrInvalidCommand) {
			t.Errorf("exit %d err %v", code, err)
		}
	}
}
