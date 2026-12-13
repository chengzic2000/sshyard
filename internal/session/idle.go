package session

import (
	"context"
	"strings"
	"time"

	"github.com/Licoy/sshyard/internal/cmdline"
	"github.com/Licoy/sshyard/internal/vt"
)

// IdleSend is what a terminal types by itself while the user types
// nothing, so a server that ends idle sessions (a shell's TMOUT, a
// bastion's idle timeout) keeps it: unlike keepalives, which only keep
// the connection, this is input the shell reads.
type IdleSend struct {
	// Every is how long the user types nothing before Payload goes, and
	// then again each time; 0 sends nothing.
	Every time.Duration
	// Payload is what goes; empty is an Enter ("\r", which a Telnet or
	// serial host's newline replaces).
	Payload []byte
	// Anytime sends it whenever the user types nothing, whatever runs,
	// except a full-screen program; otherwise only while the shell waits
	// at an empty prompt.
	Anytime bool
}

// idleRetry bounds how long a send that could not go (a command runs,
// the line holds text) waits to look again.
const idleRetry = 15 * time.Second

// SetIdleSend sets the anti-idle input, which takes effect at once,
// on this connection and the next ones.
func (s *Session) SetIdleSend(c IdleSend) {
	c.Payload = append([]byte(nil), c.Payload...)
	s.mu.Lock()
	s.idle = c
	s.mu.Unlock()
	select {
	case s.idleNote <- struct{}{}:
	default:
	}
}

// IdleSent is when the anti-idle input last went, and how many times it
// did; the zero Time before it ever did.
func (s *Session) IdleSent() (time.Time, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idleSent, s.idleCount
}

// idleLoop sends the anti-idle input on the shell's input of now, until
// ctx ends or the shell changes: Every after the connection came, the
// user's last input or the last anti-idle input, whichever is latest,
// once the terminal is ready for it (idleReady).
func (s *Session) idleLoop(ctx context.Context) {
	s.mu.Lock()
	in := s.stdin
	s.mu.Unlock()
	if in == nil {
		return
	}
	since := time.Now()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		s.mu.Lock()
		c, cur := s.idle, s.stdin
		s.mu.Unlock()
		if cur != in {
			return
		}
		wait := time.Duration(-1)
		if c.Every > 0 {
			last := since
			if t := s.LastInput(); t.After(last) {
				last = t
			}
			wait = time.Until(last.Add(c.Every))
			if wait <= 0 {
				p := c.Payload
				if len(p) == 0 {
					p = []byte{'\r'}
				}
				if s.idleReady(c.Anytime) && in.sendIdle(p) == nil {
					now := time.Now()
					since = now
					s.mu.Lock()
					s.idleSent = now
					s.idleCount++
					s.mu.Unlock()
					s.changed()
					continue
				}
				wait = min(c.Every/4, idleRetry)
			}
		}
		if wait >= 0 {
			timer.Reset(wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.idleNote:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
}

// idleReady reports whether anti-idle input may go now: the shell is
// connected and has the stream (no transfer took it over), no
// full-screen or mouse program runs (an editor, a pager, top, tmux), and
// unless anytime, the shell waits at a prompt with nothing typed on it
// and no command runs.
func (s *Session) idleReady(anytime bool) bool {
	if s.Status().State != Connected || s.TakenOver() {
		return false
	}
	m := s.Term.Modes()
	if m.AltScreen || m.Mouse != vt.MouseOff {
		return false
	}
	if anytime {
		return true
	}
	if s.Term.PromptSignal().CmdRunning {
		return false
	}
	return AtPrompt(s.Term)
}

// AtPrompt reports whether t's cursor sits after what looks like a
// shell's prompt with nothing typed after it (a right prompt, two
// blanks away, aside): for a terminal whose shell gives no other sign
// of reading a line.
func AtPrompt(t *vt.Terminal) bool {
	snap := t.Snapshot(0)
	before, after, ok := snap.CursorText()
	return ok && (after == "" || strings.HasPrefix(after, "  ")) && cmdline.LooksLikePrompt(before)
}
