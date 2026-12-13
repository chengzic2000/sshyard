package vt

import (
	"strings"
	"sync"
	"testing"
)

func TestPromptSignalOSC133(t *testing.T) {
	// Zero value before any signal.
	term := New(40, 4)
	if got := term.PromptSignal(); got != (PromptSignal{}) {
		t.Fatalf("initial signal %+v, want zero", got)
	}

	// Unknown or empty OSC 133 marks are ignored without setting OSC133Seen.
	for _, seq := range []string{
		"\x1b]133\x07",
		"\x1b]133;\x07",
		"\x1b]133;E\x07",
		"\x1b]133;P;k=i\x1b\\",
		"\x1b]133;a\x07",
		"\x1b]133;FTCS\x07",
	} {
		term.WriteString(seq)
		if got := term.PromptSignal(); got != (PromptSignal{}) {
			t.Fatalf("after unknown %q: got %+v, want zero", seq, got)
		}
	}

	// Mark B sets OSC133Seen without incrementing prompt/command counters.
	term.WriteString("\x1b]133;B\x07")
	if got := term.PromptSignal(); !got.OSC133Seen || !got.AtPrompt || got.PromptSeq != 0 || got.CmdStartSeq != 0 || got.CmdDoneSeq != 0 {
		t.Fatalf("after B: %+v", got)
	}

	// Full A/B/C/D cycle with both BEL and ST terminators.
	for _, end := range []string{"\x07", "\x1b\\"} {
		term := New(40, 4)
		term.WriteString("pre\x1b]133;A" + end + "\x1b]133;A;cl=m;aid=1" + end)
		got := term.PromptSignal()
		if !got.OSC133Seen || !got.AtPrompt || got.PromptSeq != 2 || got.CmdStartSeq != 0 || got.CmdDoneSeq != 0 {
			t.Fatalf("end %q after A: %+v", end, got)
		}

		term.WriteString("\x1b]133;C" + end)
		got = term.PromptSignal()
		if got.AtPrompt || got.CmdStartSeq != 1 || got.CmdDoneSeq != 0 {
			t.Fatalf("end %q after C: %+v", end, got)
		}

		// Exit code 0.
		term.WriteString("\x1b]133;D;0" + end)
		got = term.PromptSignal()
		if got.CmdDoneSeq != 1 || !got.HasExitCode || got.ExitCode != 0 {
			t.Fatalf("end %q after D;0: %+v", end, got)
		}

		// Non-zero exit code.
		term.WriteString("\x1b]133;D;42" + end)
		got = term.PromptSignal()
		if got.CmdDoneSeq != 2 || !got.HasExitCode || got.ExitCode != 42 {
			t.Fatalf("end %q after D;42: %+v", end, got)
		}

		// Extra parameters after exit code.
		term.WriteString("\x1b]133;D;127;aid=1" + end)
		got = term.PromptSignal()
		if got.CmdDoneSeq != 3 || !got.HasExitCode || got.ExitCode != 127 {
			t.Fatalf("end %q after D;127;aid=1: %+v", end, got)
		}

		// Next prompt mark A preserves the exit code from the last D.
		term.WriteString("\x1b]133;A" + end)
		got = term.PromptSignal()
		if got.PromptSeq != 3 || !got.HasExitCode || got.ExitCode != 127 {
			t.Fatalf("end %q after trailing A: %+v", end, got)
		}

		// Missing exit code clears previous HasExitCode/ExitCode.
		term.WriteString("\x1b]133;D" + end)
		got = term.PromptSignal()
		if got.CmdDoneSeq != 4 || got.HasExitCode || got.ExitCode != 0 {
			t.Fatalf("end %q after D: %+v", end, got)
		}

		// Empty exit code parameter clears HasExitCode.
		term.WriteString("\x1b]133;D;5" + end + "\x1b]133;D;;aid=1" + end)
		got = term.PromptSignal()
		if got.CmdDoneSeq != 6 || got.HasExitCode || got.ExitCode != 0 {
			t.Fatalf("end %q after D;;aid=1: %+v", end, got)
		}

		// Invalid exit code clears HasExitCode.
		term.WriteString("\x1b]133;D;9" + end + "\x1b]133;D;bad;aid=1" + end + "post")
		got = term.PromptSignal()
		if got.CmdDoneSeq != 8 || got.HasExitCode || got.ExitCode != 0 {
			t.Fatalf("end %q after D;bad: %+v", end, got)
		}

		if text := term.ScreenText(); !strings.Contains(text, "prepost") {
			t.Fatalf("end %q screen %q", end, text)
		}
	}

	// Byte-by-byte writes parse identically.
	chunked := New(40, 4)
	stream := "\x1b]133;A\x07\x1b]133;C\x1b\\\x1b]133;D;130;aid=9\x1b\\"
	for i := 0; i < len(stream); i++ {
		chunked.Write([]byte{stream[i]})
	}
	got := chunked.PromptSignal()
	if !got.OSC133Seen || got.PromptSeq != 1 || got.CmdStartSeq != 1 || got.CmdDoneSeq != 1 || !got.HasExitCode || got.ExitCode != 130 {
		t.Fatalf("chunked: %+v", got)
	}
}

func TestPromptSignalTmuxPassthrough(t *testing.T) {
	term := New(40, 4)
	term.WriteString("\x1b]7;file://box/home\x07")

	// Unknown OSC 133 mark through tmux does not set OSC133Seen.
	term.WriteString(tmuxWrap("\x1b]133;Z\x07"))
	if got := term.PromptSignal(); got.OSC133Seen {
		t.Fatalf("unknown tmux OSC 133 set OSC133Seen: %+v", got)
	}

	// OSC 133 C (BEL) and D (ST) through tmux passthrough.
	term.WriteString("A" + tmuxWrap("\x1b]133;C\x07") + "B")
	got := term.PromptSignal()
	if !got.OSC133Seen || got.CmdStartSeq != 1 || got.CmdDoneSeq != 0 {
		t.Fatalf("after tmux C: %+v", got)
	}

	term.WriteString(tmuxWrap("\x1b]133;D;130;aid=2\x1b\\") + "C")
	got = term.PromptSignal()
	if got.CmdDoneSeq != 1 || !got.HasExitCode || got.ExitCode != 130 {
		t.Fatalf("after tmux D;130: %+v", got)
	}

	// Trailing text or disallowed OSC 7 inside the same passthrough does not take effect.
	term.WriteString(tmuxWrap("\x1b]133;D;0\x07\x1b]7;file://box/tmp\x07leaked"))
	got = term.PromptSignal()
	if got.CmdDoneSeq != 2 || !got.HasExitCode || got.ExitCode != 0 {
		t.Fatalf("after tmux D;0: %+v", got)
	}
	if term.Cwd() != "/home" || got.CwdReports != 1 {
		t.Fatalf("tmux passthrough mutated cwd %q reports %d", term.Cwd(), got.CwdReports)
	}
	if text := term.ScreenText(); !strings.Contains(text, "ABC") || strings.Contains(text, "leaked") {
		t.Fatalf("screen %q", text)
	}
}

func TestPromptSignalBracketedPaste(t *testing.T) {
	term := New(40, 4)

	// Enabling on primary screen sets PasteSeen and increments PasteEnable once.
	term.WriteString("\x1b[?2004h")
	got := term.PromptSignal()
	if !got.PasteSeen || got.PasteEnable != 1 || got.PasteDisable != 0 {
		t.Fatalf("first ?2004h: %+v", got)
	}

	// Idempotent repeat does not count again.
	term.WriteString("\x1b[?2004h")
	got = term.PromptSignal()
	if got.PasteEnable != 1 || got.PasteDisable != 0 {
		t.Fatalf("repeat ?2004h: %+v", got)
	}

	// Disabling on primary screen increments PasteDisable once.
	term.WriteString("\x1b[?2004l")
	got = term.PromptSignal()
	if got.PasteEnable != 1 || got.PasteDisable != 1 {
		t.Fatalf("first ?2004l: %+v", got)
	}

	// Idempotent disable repeat does not count again.
	term.WriteString("\x1b[?2004l")
	got = term.PromptSignal()
	if got.PasteEnable != 1 || got.PasteDisable != 1 {
		t.Fatalf("repeat ?2004l: %+v", got)
	}

	// Transitions on alternate screen (?1049h) are ignored.
	term.WriteString("\x1b[?1049h\x1b[?2004h\x1b[?2004l\x1b[?1049l")
	got = term.PromptSignal()
	if got.PasteEnable != 1 || got.PasteDisable != 1 {
		t.Fatalf("alt screen transitions counted: %+v", got)
	}

	// Back on primary screen, transitions resume counting.
	term.WriteString("\x1b[?2004h")
	got = term.PromptSignal()
	if got.PasteEnable != 2 || got.PasteDisable != 1 {
		t.Fatalf("primary after alt: %+v", got)
	}

	// On a fresh terminal, ?2004h only on alternate screen does not set PasteSeen.
	fresh := New(40, 4)
	fresh.WriteString("\x1b[?1049;2004h\x1b[?2004;1049l")
	got = fresh.PromptSignal()
	if got.PasteSeen || got.PasteEnable != 0 || got.PasteDisable != 0 {
		t.Fatalf("alt-only terminal: %+v", got)
	}
}

func TestPromptSignalCwdReports(t *testing.T) {
	term := New(40, 4)
	term.WriteString("\x1b]7;file://box/var/log\x07")
	term.WriteString("\x1b]7;not-a-url\x07")
	term.WriteString("\x1b]1337;RemoteHost=u@box\x07")
	term.WriteString("\x1b]1337;CurrentDir=/var/log\x07")

	got := term.PromptSignal()
	if got.CwdReports != 2 || got.CwdReports != term.CwdReports() {
		t.Fatalf("CwdReports=%d, term.CwdReports()=%d, want 2", got.CwdReports, term.CwdReports())
	}
}

func TestPromptSignalResetAndResetInputModes(t *testing.T) {
	term := New(40, 4)
	term.WriteString("\x1b]7;file://box/home\x07")
	term.WriteString("\x1b]133;A\x07\x1b]133;C\x07\x1b]133;D;7\x07")
	term.WriteString("\x1b[?2004h")
	before := term.PromptSignal()

	// Full reset (ESC c) preserves monotonic counters/seen flags and resets
	// BracketedPaste without counting a PasteDisable transition.
	term.WriteString("\x1bc")
	after := term.PromptSignal()
	if after != before {
		t.Fatalf("ESC c changed PromptSignal: before=%+v after=%+v", before, after)
	}
	if term.Modes().BracketedPaste {
		t.Fatalf("ESC c left BracketedPaste enabled")
	}

	// Re-enabling ?2004h after ESC c counts cleanly as a new enable transition.
	term.WriteString("\x1b[?2004h")
	afterEnable := term.PromptSignal()
	if afterEnable.PasteEnable != before.PasteEnable+1 || afterEnable.PasteDisable != before.PasteDisable {
		t.Fatalf("after ESC c + ?2004h: %+v (before %+v)", afterEnable, before)
	}

	// ResetInputModes clears BracketedPaste without firing a bogus PasteDisable.
	term.ResetInputModes(false)
	if term.Modes().BracketedPaste {
		t.Fatalf("ResetInputModes left BracketedPaste enabled")
	}
	if got := term.PromptSignal(); got != afterEnable {
		t.Fatalf("ResetInputModes changed PromptSignal: got=%+v want=%+v", got, afterEnable)
	}

	// Leaving alt screen via ResetInputModes(true) also fires no bogus transition.
	term.WriteString("\x1b[?1049h\x1b[?2004h")
	term.ResetInputModes(true)
	if term.Modes().AltScreen || term.Modes().BracketedPaste {
		t.Fatalf("ResetInputModes(true) modes=%+v", term.Modes())
	}
	if got := term.PromptSignal(); got != afterEnable {
		t.Fatalf("ResetInputModes(true) changed PromptSignal: got=%+v want=%+v", got, afterEnable)
	}
}

func TestPromptSignalConcurrent(t *testing.T) {
	term := New(40, 4)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 50 {
			term.WriteString("\x1b]133;A\x07\x1b[?2004h\x1b[?2004l\x1b]133;C\x07\x1b]133;D;0\x07\x1b]7;file://h/tmp\x07")
		}
	}()
	go func() {
		defer wg.Done()
		var prev PromptSignal
		for range 100 {
			cur := term.PromptSignal()
			if cur.PromptSeq < prev.PromptSeq || cur.CmdStartSeq < prev.CmdStartSeq ||
				cur.CmdDoneSeq < prev.CmdDoneSeq || cur.PasteEnable < prev.PasteEnable ||
				cur.PasteDisable < prev.PasteDisable || cur.CwdReports < prev.CwdReports {
				t.Errorf("non-monotonic PromptSignal: prev=%+v cur=%+v", prev, cur)
				return
			}
			prev = cur
		}
	}()
	wg.Wait()

	got := term.PromptSignal()
	if !got.OSC133Seen || !got.PasteSeen || got.PromptSeq != 50 || got.CmdStartSeq != 50 ||
		got.CmdDoneSeq != 50 || got.PasteEnable != 50 || got.PasteDisable != 50 || got.CwdReports != 50 {
		t.Fatalf("final concurrent state: %+v", got)
	}
}

// TestPromptSignalCmdRunning: a command runs from its C mark until a D,
// A or B mark follows, whatever the counts.
func TestPromptSignalCmdRunning(t *testing.T) {
	term := New(40, 4)
	for _, step := range []struct {
		seq  string
		want bool
	}{
		{"\x1b]133;A\x07$ \x1b]133;B\x07", false},
		{"\x1b]133;D\x07", false},
		{"\x1b]133;C\x07", true},
		{"output\r\n", true},
		{"\x1b]133;D;0\x07", false},
		{"\x1b]133;C\x07", true},
		{"\x1b]133;A\x07", false},
		{"\x1b]133;C\x07", true},
		{"\x1b]133;B\x07", false},
	} {
		term.WriteString(step.seq)
		if got := term.PromptSignal().CmdRunning; got != step.want {
			t.Fatalf("after %q: running %v, want %v", step.seq, got, step.want)
		}
	}
}
