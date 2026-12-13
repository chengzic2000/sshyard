//go:build windows

package acp

import (
	"strings"
	"testing"
)

func TestAgentProcessWithoutConsoleWindow(t *testing.T) {
	b := &bag{}
	s := mustStart(t, "---\nmessage pong\n", Config{Gate: &fixedGate{run: true}, OnUpdate: b.add})
	if d := waitDiag(t, s, "console-window"); !strings.Contains(d, "console-window 0\n") {
		t.Fatalf("agent must run without a console window: %s", d)
	}
	if _, err := s.Prompt(t.Context(), "ping", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.texts(), "pong") {
		t.Fatalf("agent stdio must still carry ACP messages: %q", b.texts())
	}
}
