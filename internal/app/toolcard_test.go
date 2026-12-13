package app

import (
	"strings"
	"testing"

	"github.com/Licoy/sshyard/internal/ai/agent"
	"github.com/Licoy/sshyard/locales"
)

func TestAIToolCardStates(t *testing.T) {
	a, tt := newTestApp(t)
	h := savedHost(t, a, "web", "10.0.0.8")
	id, err := a.OpenAI(h.ID, openAt{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	cn := a.conns[id]
	for _, tc := range []struct {
		card agent.ToolCard
		want string
	}{
		{agent.ToolCard{Name: "read_file", Phase: "done", Exit: 1}, "Failed"},
		{agent.ToolCard{Name: "read_file", Phase: "open", Exit: -1}, "Running"},
		{agent.ToolCard{Name: "read_file", Phase: "done", Exit: 0}, "Succeeded"},
		{agent.ToolCard{Name: "read_file", Phase: "done", Exit: -1, Verdict: "reject"}, "Rejected"},
		{agent.ToolCard{Name: "read_file", Phase: "done", Exit: -1, Verdict: "cancel"}, "Cancelled"},
		{agent.ToolCard{Name: "read_file", Phase: "done", Exit: -1, Verdict: "timeout"}, "Timed out"},
		{agent.ToolCard{Name: "read_file", Phase: "done", Exit: -1, Verdict: "user", Run: true, Status: "cancel"}, "Cancelled"},
		{agent.ToolCard{Name: "read_file", Phase: "done", Exit: -1, Verdict: "user", Run: true, Status: "timeout"}, "Timed out"},
	} {
		cn.ai.items = []aiItem{{kind: "tool", tool: tc.card}}
		tt.Frame()
		if !tt.HasText(tc.want) {
			t.Fatalf("%+v missing %q in %q", tc.card, tc.want, tt.Texts())
		}
		if tc.card.Status != "" && !tt.HasText("Approved · You") {
			t.Fatalf("interrupted card lost approval: %q", tt.Texts())
		}
		if tc.card.Verdict == "" && tt.HasText(locales.In("en").AiVerdictReject()) {
			t.Fatalf("missing verdict shown as rejection: %q", tt.Texts())
		}
	}
}

func TestToolFailureReason(t *testing.T) {
	long := strings.Repeat("x", 500)
	for _, tc := range []struct{ text, want string }{
		{"exit code: 2\nerror: ssh: rejected: connect failed (open failed)\nmore", "error: ssh: rejected: connect failed (open failed)"},
		{"\n  permission denied  \nread only filesystem", "permission denied"},
		{"exit code: 1\n", "exit code: 1"},
		{"", ""},
		{long + "\nnext", strings.Repeat("x", 200) + "…"},
	} {
		if got := toolFailureReason(tc.text); got != tc.want {
			t.Errorf("toolFailureReason(%.40q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestToolFailureTextOnlyForFailures(t *testing.T) {
	m := locales.In("en")
	for _, tc := range []struct {
		card agent.ToolCard
		want string
	}{
		{agent.ToolCard{Phase: "done", Exit: 1, Output: "disk check failed"}, "disk check failed"},
		{agent.ToolCard{Phase: "done", Exit: 1}, m.AiToolFailureNoDetail()},
		{agent.ToolCard{Phase: "done", Exit: 0, Output: "ok"}, ""},
		{agent.ToolCard{Phase: "open", Exit: -1, Output: "partial"}, ""},
		{agent.ToolCard{Phase: "done", Exit: -1, Verdict: "reject", Output: "refused"}, ""},
		{agent.ToolCard{Phase: "done", Exit: -1, Status: "timeout", Output: "late"}, ""},
	} {
		if got := toolFailureText(m, tc.card); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.card, got, tc.want)
		}
	}
}
