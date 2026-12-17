package ghcli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/ai/acp/detect"
)

// fakeToken looks like a token without being one; failures never print it.
const fakeToken = "gho_FAKEtoken0123456789"

// fakeGH is a directory holding an executable named gh, and its path.
func fakeGH(t *testing.T) (dir, bin string) {
	t.Helper()
	dir = t.TempDir()
	name := "gh"
	if runtime.GOOS == "windows" {
		name = "gh.exe"
	}
	bin = filepath.Join(dir, name)
	if err := os.WriteFile(bin, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, bin
}

// prints is a Runner that checks it runs gh for github.com's token and
// returns stdout, stderr and err.
func prints(t *testing.T, want, stdout, stderr string, err error) Runner {
	return func(_ context.Context, bin string, args, env []string) ([]byte, []byte, error) {
		if bin != want {
			t.Errorf("ran %q, want %q", bin, want)
		}
		if !slices.Equal(args, []string{"auth", "token", "--hostname", "github.com"}) {
			t.Errorf("args = %q", args)
		}
		if !slices.Contains(env, "MARK=1") {
			t.Error("env not passed on")
		}
		return []byte(stdout), []byte(stderr), err
	}
}

// noToken fails the test without printing the token.
func noToken(t *testing.T, err error) {
	t.Helper()
	if err != nil && strings.Contains(err.Error(), fakeToken) {
		t.Fatal("error holds the token")
	}
}

func TestTokenReadsTrimmedOutput(t *testing.T) {
	dir, bin := fakeGH(t)
	for _, out := range []string{fakeToken, fakeToken + "\n", "  " + fakeToken + "\r\n"} {
		tok, err := Token(t.Context(), dir, []string{"MARK=1"}, prints(t, bin, out, "", nil))
		if err != nil || tok != fakeToken {
			t.Fatalf("token not read from %d bytes of output (err %v)", len(out), err)
		}
	}
}

func TestTokenRejectsInvalidOutput(t *testing.T) {
	dir, bin := fakeGH(t)
	for _, out := range []string{"", " \n", "two words\n", "a\nb\n"} {
		tok, err := Token(t.Context(), dir, []string{"MARK=1"}, prints(t, bin, out, "", nil))
		if tok != "" || !errors.Is(err, ErrInvalid) {
			t.Fatalf("output %q: got %d bytes, err %v; want ErrInvalid", out, len(tok), err)
		}
	}
}

func TestTokenFailedExitHint(t *testing.T) {
	dir, bin := fakeGH(t)
	exit := errors.New("exit status 1")
	cases := []struct{ stderr, stdout, hint string }{
		{"\x1b[31mno oauth token found for github.com\x1b[0m\nmore\n", "", "no oauth token found for github.com"},
		{"", "", "exit status 1"},
		// A line with the token, or what looks like one, is not shown.
		{"bad " + fakeToken + "\n", "", "exit status 1"},
		{"oops " + "partial" + "\n", "partial", "exit status 1"},
		{strings.Repeat("x", 300), "", strings.Repeat("x", hintMax) + "…"},
	}
	for i, c := range cases {
		tok, err := Token(t.Context(), dir, []string{"MARK=1"}, prints(t, bin, c.stdout, c.stderr, exit))
		noToken(t, err)
		var fe *FailedError
		if tok != "" || !errors.As(err, &fe) {
			t.Fatalf("case %d: want FailedError, got %v", i, err)
		}
		if fe.Hint != c.hint {
			t.Fatalf("case %d: hint %q, want %q", i, fe.Hint, c.hint)
		}
	}
}

func TestTokenNotFound(t *testing.T) {
	ran := false
	run := func(context.Context, string, []string, []string) ([]byte, []byte, error) {
		ran = true
		return nil, nil, nil
	}
	if _, err := Token(t.Context(), t.TempDir(), nil, run); !errors.Is(err, ErrNotFound) || ran {
		t.Fatalf("want ErrNotFound without running anything, got %v (ran %v)", err, ran)
	}
	if _, err := Token(t.Context(), "", nil, run); !errors.Is(err, ErrNotFound) || ran {
		t.Fatalf("empty path: want ErrNotFound, got %v", err)
	}
}

func TestTokenTimeout(t *testing.T) {
	dir, _ := fakeGH(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	run := func(ctx context.Context, _ string, _, _ []string) ([]byte, []byte, error) {
		<-ctx.Done()
		// A killed gh may still have printed a token.
		return []byte(fakeToken), nil, errors.New("signal: killed")
	}
	tok, err := Token(ctx, dir, nil, run)
	noToken(t, err)
	if tok != "" || !errors.Is(err, ErrTimeout) {
		t.Fatalf("want ErrTimeout, got %v", err)
	}
}

func TestTokenCanceled(t *testing.T) {
	dir, _ := fakeGH(t)
	ctx, cancel := context.WithCancel(t.Context())
	run := func(context.Context, string, []string, []string) ([]byte, []byte, error) {
		cancel()
		return []byte(fakeToken), nil, nil
	}
	if tok, err := Token(ctx, dir, nil, run); tok != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func TestEnvTakesShellPathAndGHVariables(t *testing.T) {
	sh := detect.Shell{Path: "/shell/bin", Env: map[string]string{"GH_CONFIG_DIR": "/shell/gh", "XDG_CONFIG_HOME": "/shell/xdg", "OTHER": "x"}}
	got := env([]string{"PATH=/usr/bin", "XDG_CONFIG_HOME=/mine", "HOME=/home/me", "NO_COLOR=0"}, sh)
	slices.Sort(got)
	want := []string{"GH_CONFIG_DIR=/shell/gh", "GH_NO_UPDATE_NOTIFIER=1", "GH_PROMPT_DISABLED=1", "HOME=/home/me",
		"NO_COLOR=1", "PATH=/shell/bin", "XDG_CONFIG_HOME=/mine"}
	if !slices.Equal(got, want) {
		t.Fatalf("env = %q, want %q", got, want)
	}
}
