package vt

import "testing"

func TestKittyKeyboardStack(t *testing.T) {
	term := New(20, 5)
	var replies []string
	term.Reply = func(b []byte) { replies = append(replies, string(b)) }
	query := func() string {
		replies = nil
		term.WriteString("\x1b[?u")
		if len(replies) != 1 {
			t.Fatalf("query replies = %q", replies)
		}
		return replies[0]
	}

	if got := query(); got != "\x1b[?0u" {
		t.Fatalf("initial query = %q", got)
	}
	// codex pushes more flags than supported: only disambiguate is kept.
	term.WriteString("\x1b[>7u")
	if got := term.Modes().KittyKeys; got != KittyDisambiguate {
		t.Fatalf("after push KittyKeys = %d", got)
	}
	if got := query(); got != "\x1b[?1u" {
		t.Fatalf("query after push = %q", got)
	}
	term.WriteString("\x1b[>0u")
	if got := term.Modes().KittyKeys; got != 0 {
		t.Fatalf("after second push KittyKeys = %d", got)
	}
	term.WriteString("\x1b[<u")
	if got := term.Modes().KittyKeys; got != 1 {
		t.Fatalf("after pop KittyKeys = %d", got)
	}
	term.WriteString("\x1b[<5u") // popping past the bottom empties it
	if got := term.Modes().KittyKeys; got != 0 {
		t.Fatalf("after over-pop KittyKeys = %d", got)
	}

	term.WriteString("\x1b[=1u")
	if got := term.Modes().KittyKeys; got != 1 {
		t.Fatalf("after set KittyKeys = %d", got)
	}
	term.WriteString("\x1b[=1;3u")
	if got := term.Modes().KittyKeys; got != 0 {
		t.Fatalf("after remove KittyKeys = %d", got)
	}
	term.WriteString("\x1b[=1;2u")
	if got := term.Modes().KittyKeys; got != 1 {
		t.Fatalf("after add KittyKeys = %d", got)
	}
}

func TestKittyKeyboardStackLimit(t *testing.T) {
	term := New(20, 5)
	term.WriteString("\x1b[>1u")
	for range maxKittyKeys {
		term.WriteString("\x1b[>0u")
	}
	// The oldest entry (1) was dropped, so no pop brings it back.
	for i := range maxKittyKeys + 1 {
		term.WriteString("\x1b[<u")
		if got := term.Modes().KittyKeys; got != 0 {
			t.Fatalf("after %d pops KittyKeys = %d, want 0", i+1, got)
		}
	}
}

func TestKittyKeyboardScreensAndReset(t *testing.T) {
	term := New(20, 5)
	term.WriteString("\x1b[>1u")
	term.WriteString("\x1b[?1049h")
	if got := term.Modes().KittyKeys; got != 0 {
		t.Fatalf("alt screen KittyKeys = %d, want its own empty stack", got)
	}
	term.WriteString("\x1b[>1u\x1b[<u")
	term.WriteString("\x1b[?1049l")
	if got := term.Modes().KittyKeys; got != 1 {
		t.Fatalf("primary KittyKeys = %d after the alt screen", got)
	}
	if s := term.Snapshot(0); s.Modes.KittyKeys != 1 {
		t.Fatalf("snapshot KittyKeys = %d", s.Modes.KittyKeys)
	}
	term.WriteString("\x1bc")
	if got := term.Modes().KittyKeys; got != 0 {
		t.Fatalf("KittyKeys = %d after RIS", got)
	}
}

func TestKittyKeyboardKeepsRestoreCursor(t *testing.T) {
	term := New(20, 5)
	term.WriteString("\x1b[2;3H\x1b[s\x1b[5;5H\x1b[u")
	if x, y := term.Cursor(0); x != 2 || y != 1 {
		t.Fatalf("cursor = %d,%d after CSI u, want 2,1", x, y)
	}
	if got := term.Modes().KittyKeys; got != 0 {
		t.Fatalf("CSI u changed KittyKeys to %d", got)
	}
}

func TestModifyOtherKeys(t *testing.T) {
	term := New(20, 5)
	for _, tc := range []struct {
		seq  string
		want int
	}{
		{"\x1b[>4;2m", 2},
		{"\x1b[>4;1m", 1},
		{"\x1b[>4m", 0},
		{"\x1b[>4;2m", 2},
		{"\x1b[>4n", 0},
		{"\x1b[>4;9m", 2},
		{"\x1b[>4;0m", 0},
	} {
		term.WriteString(tc.seq)
		if got := term.Modes().ModifyOtherKeys; got != tc.want {
			t.Fatalf("after %q ModifyOtherKeys = %d, want %d", tc.seq, got, tc.want)
		}
	}
	term.WriteString("\x1b[>4;2m\x1bc")
	if got := term.Modes().ModifyOtherKeys; got != 0 {
		t.Fatalf("ModifyOtherKeys = %d after RIS", got)
	}
	term.WriteString("\x1b[>4;2m")
	if s := term.Snapshot(0); s.Modes.ModifyOtherKeys != 2 {
		t.Fatalf("snapshot ModifyOtherKeys = %d", s.Modes.ModifyOtherKeys)
	}
}
