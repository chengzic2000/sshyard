package session

import (
	"strings"
	"testing"
	"time"
)

// idleQuiet is how long a test waits to see anti-idle input not sent:
// many times the interval the tests use.
const idleQuiet = 300 * time.Millisecond

// idleStream is a connected stream session showing prompt.
func idleStream(t *testing.T, opts Options, prompt string) (*Session, *fakeStream) {
	t.Helper()
	f := newFakeStream()
	opts.Open = opener(f)
	s := New(Config{}, opts, 80, 24)
	t.Cleanup(s.Close)
	s.Start()
	waitState(t, s, Connected)
	f.say(prompt)
	waitFor(t, "output", func() bool { return !s.LastOutput().IsZero() })
	return s, f
}

// TestIdleSendAtPrompt: at an empty prompt the input goes once the user
// typed nothing for the interval, again after each interval, as the
// host's Enter, and counts as no Enter nor input of the user's.
func TestIdleSendAtPrompt(t *testing.T) {
	s, f := idleStream(t, Options{NewLine: "\r\n"}, "$ ")
	waitText(t, s, "$")
	s.SetIdleSend(IdleSend{Every: 20 * time.Millisecond})
	waitTyped(t, f, "\r\n\r\n")
	if s.Enters() != 0 || s.UserEnters() != 0 || !s.LastInput().IsZero() {
		t.Fatalf("anti-idle input counted: enters %d, user enters %d, last input %v", s.Enters(), s.UserEnters(), s.LastInput())
	}
	if at, n := s.IdleSent(); n < 2 || at.IsZero() {
		t.Fatalf("IdleSent %v, %d", at, n)
	}
}

// TestIdleSendWaitsForUser: the user's input starts the interval again.
func TestIdleSendWaitsForUser(t *testing.T) {
	s, f := idleStream(t, Options{}, "$ ")
	waitText(t, s, "$")
	every := 400 * time.Millisecond
	s.SetIdleSend(IdleSend{Every: every, Payload: []byte("\x00")})
	time.Sleep(every / 2)
	if err := s.Send([]byte("\x1b")); err != nil {
		t.Fatal(err)
	}
	typed := time.Now()
	waitTyped(t, f, "\x1b\x00")
	if waited := time.Since(typed); waited < every {
		t.Fatalf("sent %v after the user's input, before the interval of %v", waited, every)
	}
}

// TestIdleSendHolds: nothing goes while a full-screen program, a mouse
// program or a command runs, or something is typed on the line; it goes
// once the shell is back at an empty prompt.
func TestIdleSendHolds(t *testing.T) {
	cases := []struct{ name, hold, back string }{
		{"alt screen", "\x1b[?1049h", "\x1b[?1049l"},
		{"mouse", "\x1b[?1000h", "\x1b[?1000l"},
		{"osc 133 command", "\x1b]133;C\x07", "\x1b]133;D;0\x07\r\n$ "},
		{"typed text", "ls -l", "\r\n$ "},
		{"no prompt", "\r\nContinue?", "\r\n$ "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, f := idleStream(t, Options{}, "$ ")
			waitText(t, s, "$")
			f.say(tc.hold)
			// The terminal took the output once a mark after it shows.
			f.say("\x1b]0;held\x07")
			waitFor(t, "title", func() bool { return s.Term.Title() == "held" })
			s.SetIdleSend(IdleSend{Every: 10 * time.Millisecond})
			time.Sleep(idleQuiet)
			if got := f.typed(); got != "" {
				t.Fatalf("sent %q", got)
			}
			f.say(tc.back)
			waitFor(t, "anti-idle input", func() bool { return strings.HasPrefix(f.typed(), "\r") })
		})
	}
}

// TestIdleSendAnytime: anytime sends while a command runs, but never to
// a full-screen program.
func TestIdleSendAnytime(t *testing.T) {
	s, f := idleStream(t, Options{}, "$ \x1b]133;C\x07tail -f log")
	waitText(t, s, "tail")
	s.SetIdleSend(IdleSend{Every: 10 * time.Millisecond, Anytime: true, Payload: []byte(" \r")})
	waitFor(t, "anti-idle input", func() bool { return strings.HasPrefix(f.typed(), " \r") })

	s2, f2 := idleStream(t, Options{}, "\x1b[?1049h")
	waitFor(t, "alt screen", func() bool { return s2.Term.Modes().AltScreen })
	s2.SetIdleSend(IdleSend{Every: 10 * time.Millisecond, Anytime: true})
	time.Sleep(idleQuiet)
	if got := f2.typed(); got != "" {
		t.Fatalf("sent %q to a full-screen program", got)
	}
}

// TestIdleSendOff: none is sent until it is set, and setting it off
// stops it at once.
func TestIdleSendOff(t *testing.T) {
	s, f := idleStream(t, Options{}, "$ ")
	waitText(t, s, "$")
	time.Sleep(50 * time.Millisecond)
	if got := f.typed(); got != "" {
		t.Fatalf("sent %q while off", got)
	}
	s.SetIdleSend(IdleSend{Every: 10 * time.Millisecond})
	waitFor(t, "anti-idle input", func() bool { return f.typed() != "" })
	s.SetIdleSend(IdleSend{})
	time.Sleep(50 * time.Millisecond)
	before := f.typed()
	time.Sleep(idleQuiet)
	if got := f.typed(); got != before {
		t.Fatalf("sent %q after it was set off", strings.TrimPrefix(got, before))
	}
}

// TestIdleSendSSH: over SSH the shell reads the Enter at its prompt,
// nothing goes while the user's text is on the line, and it goes again
// once the line is empty.
func TestIdleSendSSH(t *testing.T) {
	srv := server(t)
	s := New(Config{Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: trusted(t, srv).Callback()}, Options{}, 80, 24)
	defer s.Close()
	s.Start()
	waitState(t, s, Connected)
	waitText(t, s, "$")
	prompts := func() int { return strings.Count(s.Term.ScreenText(), "$") }
	s.SetIdleSend(IdleSend{Every: 20 * time.Millisecond})
	waitFor(t, "a prompt per Enter", func() bool { return prompts() >= 3 })
	if s.Enters() != 0 || s.UserEnters() != 0 {
		t.Fatalf("counted as Enters: %d, %d", s.Enters(), s.UserEnters())
	}

	s.SetIdleSend(IdleSend{})
	s.Write([]byte("ec"))
	waitText(t, s, "$ ec")
	n := prompts()
	s.SetIdleSend(IdleSend{Every: 20 * time.Millisecond})
	time.Sleep(idleQuiet)
	if got := prompts(); got != n {
		t.Fatalf("an Enter ran the typed line: %d prompts, then %d", n, got)
	}
	s.Write([]byte("\x7f\x7f"))
	waitFor(t, "a prompt after the line is empty", func() bool { return prompts() > n })
	if strings.Contains(s.Term.ScreenText(), "you said") {
		t.Fatal("the typed line ran")
	}
}
