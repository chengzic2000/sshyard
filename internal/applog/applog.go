// Package applog writes SSHYard's local runtime diagnostic log with size
// rotation and restricted file permissions. Logs carry only structural
// metadata and local error details, never credentials, keys, prompts,
// response bodies, or command output.
package applog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// FileName is the active log file inside the logs directory.
	FileName = "sshyard.log"
	// DefaultMaxBytes caps one log file before rotation.
	DefaultMaxBytes int64 = 2 << 20
	// DefaultMaxBackups is how many rotated files (sshyard.log.1..N) are kept.
	DefaultMaxBackups = 4
)

// Options configures a Logger. Zero values use defaults.
type Options struct {
	MaxBytes   int64
	MaxBackups int
	Now        func() time.Time
}

// Logger appends runtime diagnostics to <dir>/sshyard.log with size rotation.
// It is safe for concurrent use.
type Logger struct {
	dir        string
	maxBytes   int64
	maxBackups int
	now        func() time.Time

	mu     sync.Mutex
	file   *os.File
	size   int64
	closed bool
}

// Open opens or creates the active log file under dir, tightening directory
// permissions to 0700 and file permissions to 0600 on Unix.
func Open(dir string, opts Options) (*Logger, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("applog: directory is empty")
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	maxBackups := opts.MaxBackups
	if maxBackups <= 0 {
		maxBackups = DefaultMaxBackups
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	l := &Logger{
		dir:        dir,
		maxBytes:   maxBytes,
		maxBackups: maxBackups,
		now:        now,
	}
	if err := l.openActive(false); err != nil {
		return nil, err
	}
	return l, nil
}

// Dir returns the directory holding the log files.
func (l *Logger) Dir() string {
	if l == nil {
		return ""
	}
	return l.dir
}

// Path returns the active log file path.
func (l *Logger) Path() string {
	if l == nil {
		return ""
	}
	return filepath.Join(l.dir, FileName)
}

// Write appends p to the active log file, rotating beforehand if adding p
// would exceed MaxBytes.
func (l *Logger) Write(p []byte) (int, error) {
	if l == nil || len(p) == 0 {
		return len(p), nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return 0, os.ErrClosed
	}
	if l.file == nil {
		if err := l.openActive(false); err != nil {
			return 0, err
		}
	}
	if l.size > 0 && l.size+int64(len(p)) > l.maxBytes {
		if err := l.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := l.file.Write(p)
	l.size += int64(n)
	return n, err
}

// Event writes one single-line structured diagnostic entry.
func (l *Logger) Event(level, component, message string, fields map[string]any) {
	if l == nil {
		return
	}
	ts := l.now().Format("2006-01-02T15:04:05.000-07:00")
	lvl := strings.ToUpper(strings.TrimSpace(level))
	if lvl == "" {
		lvl = "INFO"
	}
	comp := singleLine(component)
	msg := singleLine(message)

	var line bytes.Buffer
	fmt.Fprintf(&line, "%s [%s] %s: %s", ts, lvl, comp, msg)
	if len(fields) > 0 {
		var jb bytes.Buffer
		enc := json.NewEncoder(&jb)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(fields); err == nil {
			raw := bytes.TrimRight(jb.Bytes(), "\r\n")
			if len(raw) > 0 {
				line.WriteByte(' ')
				line.Write(raw)
			}
		}
	}
	line.WriteByte('\n')
	_, _ = l.Write(line.Bytes())
}

// Close closes the underlying log file.
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// Clear removes SSHYard's own log files (sshyard.log and sshyard.log.<n>)
// inside dir without touching unrelated files.
func Clear(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() || !isOwnLogFile(e.Name()) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func isOwnLogFile(name string) bool {
	if name == FileName {
		return true
	}
	suffix, ok := strings.CutPrefix(name, FileName+".")
	if !ok || suffix == "" {
		return false
	}
	n, err := strconv.Atoi(suffix)
	return err == nil && n >= 1
}

func (l *Logger) openActive(truncate bool) error {
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	if err := tightenPath(l.dir, 0o700); err != nil {
		return err
	}
	flags := os.O_CREATE | os.O_WRONLY
	if truncate {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_APPEND
	}
	path := filepath.Join(l.dir, FileName)
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return err
	}
	if err := tightenFile(f, 0o600); err != nil {
		f.Close()
		return err
	}
	var size int64
	if !truncate {
		if info, err := f.Stat(); err == nil {
			size = info.Size()
		}
	}
	l.file = f
	l.size = size
	return nil
}

func (l *Logger) rotateLocked() error {
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	base := filepath.Join(l.dir, FileName)
	oldest := fmt.Sprintf("%s.%d", base, l.maxBackups)
	_ = os.Remove(oldest)
	for i := l.maxBackups - 1; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", base, i)
		dst := fmt.Sprintf("%s.%d", base, i+1)
		_ = os.Remove(dst)
		if err := os.Rename(src, dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	dst := base + ".1"
	_ = os.Remove(dst)
	if err := os.Rename(base, dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return l.openActive(true)
}

func tightenFile(f *os.File, mode os.FileMode) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return f.Chmod(mode)
}

func tightenPath(path string, mode os.FileMode) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return os.Chmod(path, mode)
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// SafeEndpoint reduces a base URL to scheme://host[:port] so path tokens,
// query strings, and embedded credentials never reach logs.
func SafeEndpoint(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + u.Host
}

// Tee writes to primary and mirrors to secondary without letting a failing
// secondary writer (such as a detached GUI stderr handle on Windows) abort
// writes to primary.
func Tee(primary, secondary io.Writer) io.Writer {
	if primary == nil {
		return secondary
	}
	if secondary == nil {
		return primary
	}
	return teeWriter{primary: primary, secondary: secondary}
}

type teeWriter struct {
	primary   io.Writer
	secondary io.Writer
}

func (t teeWriter) Write(p []byte) (int, error) {
	n, err := t.primary.Write(p)
	_, _ = t.secondary.Write(p)
	return n, err
}
