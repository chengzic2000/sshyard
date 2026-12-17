// Package ghcli reads the token GitHub CLI (gh) keeps for github.com, once,
// so that a gist backup place can be given it without one being typed. The
// token is only returned: it is never logged nor put in an error.
package ghcli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Licoy/sshyard/internal/ai/acp/detect"
)

// Timeout bounds one run of gh, a keyring it reads from included.
const Timeout = 20 * time.Second

var (
	// ErrNotFound is gh missing from the search path.
	ErrNotFound = errors.New("ghcli: gh not found")
	// ErrTimeout is gh not answering within Timeout.
	ErrTimeout = errors.New("ghcli: gh timed out")
	// ErrInvalid is gh succeeding without printing a usable token.
	ErrInvalid = errors.New("ghcli: gh printed no valid token")
)

// FailedError is gh failing, as when it is not logged in to github.com.
// Hint is a short line of what gh printed on its error output, or how it
// exited; never anything it printed on its standard output.
type FailedError struct{ Hint string }

func (e *FailedError) Error() string { return "ghcli: gh failed: " + e.Hint }

// Runner runs bin with args and env, and returns what it printed on its
// standard and error outputs.
type Runner func(ctx context.Context, bin string, args, env []string) (stdout, stderr []byte, err error)

// args ask gh for the token of github.com, whatever host it defaults to.
var args = []string{"auth", "token", "--hostname", "github.com"}

// Read finds gh on the login shell's search path, which an app started from
// the desktop lacks, and returns its token. It blocks for seconds at most;
// call it off the UI thread.
func Read(ctx context.Context) (string, error) {
	sh := detect.LoginShell(ctx, false)
	return Token(ctx, sh.Path, env(os.Environ(), sh), nil)
}

// Token finds gh on path, a PATH list, runs it with env through run (nil
// runs it as a process without a window) and returns the token it printed.
func Token(ctx context.Context, path string, env []string, run Runner) (string, error) {
	bin := detect.LookPath(path, "gh")
	if bin == "" {
		return "", ErrNotFound
	}
	if run == nil {
		run = Exec
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	stdout, stderr, err := run(ctx, bin, args, env)
	tok := strings.TrimSpace(string(stdout))
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", ErrTimeout
	case ctx.Err() != nil:
		return "", ctx.Err()
	case err != nil:
		return "", &FailedError{Hint: hint(stderr, tok, err)}
	case !valid(tok):
		return "", ErrInvalid
	}
	return tok, nil
}

// valid is the gist place's own rule for a token: something, and no space.
func valid(tok string) bool {
	return tok != "" && !strings.ContainsAny(tok, " \t\r\n\x00")
}

// hintMax bounds the hint shown of gh's error output, in runes.
const hintMax = 120

var (
	ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	// tokenLike are GitHub's token prefixes: a line holding one is not shown.
	tokenLike = regexp.MustCompile(`\b(?:gh[opusr]_|github_pat_)[A-Za-z0-9_]+`)
)

// hint is the first line gh printed on its error output, cut short, or how
// it exited; never a line with the token, or with something like one.
func hint(stderr []byte, tok string, err error) string {
	for _, line := range strings.Split(ansi.ReplaceAllString(string(stderr), ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if tok != "" && strings.Contains(line, tok) || tokenLike.MatchString(line) {
			break
		}
		if utf8.RuneCountInString(line) > hintMax {
			line = string([]rune(line)[:hintMax]) + "…"
		}
		return line
	}
	return err.Error()
}

// outputCap bounds what is kept of each of gh's outputs.
const outputCap = 64 << 10

type capped struct{ bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if room := outputCap - c.Len(); room > 0 {
		c.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// Exec runs bin with no input and no window of its own.
func Exec(ctx context.Context, bin string, args, env []string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	detect.HideWindow(cmd)
	cmd.Env = env
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = time.Second
	var stdout, stderr capped
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// fromShell are gh's own variables, taken from the login shell when this
// process lacks them: where its configuration is, or a token it is given.
var fromShell = []string{"GH_CONFIG_DIR", "XDG_CONFIG_HOME", "GH_TOKEN", "GITHUB_TOKEN"}

// env is environ with the login shell's search path and gh's variables,
// and gh kept from prompting, checking for updates or colouring.
func env(environ []string, sh detect.Shell) []string {
	set := map[string]string{"GH_PROMPT_DISABLED": "1", "GH_NO_UPDATE_NOTIFIER": "1", "NO_COLOR": "1"}
	if sh.Path != "" {
		set["PATH"] = sh.Path
	}
	has := map[string]bool{}
	for _, kv := range environ {
		if name, _, ok := strings.Cut(kv, "="); ok {
			has[name] = true
		}
	}
	for _, name := range fromShell {
		if v, ok := sh.Env[name]; ok && !has[name] {
			set[name] = v
		}
	}
	out := make([]string, 0, len(environ)+len(set))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if _, ok := set[name]; !ok {
			out = append(out, kv)
		}
	}
	for name, v := range set {
		out = append(out, name+"="+v)
	}
	return out
}
