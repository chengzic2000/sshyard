package app

import (
	"testing"

	"github.com/Licoy/sshyard/internal/ai/acp"
)

func TestACPToolCardRetainsCommandAndFailure(t *testing.T) {
	a, _ := newTestApp(t)
	h := savedHost(t, a, "tools", "127.0.0.1")
	c := a.conns[openAIPane(t, a, h.ID)]
	a.onACPUpdate(c, acp.Update{Kind: "tool", Tool: &acp.ToolView{
		ID: "cmd", Title: "sshyard: remote_run", Kind: "execute", Status: "in_progress",
		Command: "df -h", Dir: "/root",
	}})
	const failure = `ssh: rejected: connect failed ("open failed")`
	a.onACPUpdate(c, acp.Update{Kind: "tool", Tool: &acp.ToolView{ID: "cmd", Status: "failed", Output: failure}})
	// A later content-only event must not reset the execution status or input.
	a.onACPUpdate(c, acp.Update{Kind: "tool", Tool: &acp.ToolView{ID: "cmd", Output: failure + "\nchannel unavailable"}})
	if len(c.ai.items) != 1 {
		t.Fatalf("one call became %d items", len(c.ai.items))
	}
	card := c.ai.items[0].tool
	if card.Command != "df -h" || card.Dir != "/root" || card.Name != "sshyard: remote_run" || card.Where != "remote" ||
		card.Output != failure+"\nchannel unavailable" || card.Phase != "done" || card.Exit != 1 {
		t.Fatalf("execution details lost: %+v", card)
	}
}

func TestACPToolCardRetainsFilePathAndOutput(t *testing.T) {
	a, _ := newTestApp(t)
	h := savedHost(t, a, "tools", "127.0.0.1")
	c := a.conns[openAIPane(t, a, h.ID)]
	a.onACPUpdate(c, acp.Update{Kind: "tool", Tool: &acp.ToolView{
		ID: "write", Title: "sshyard: remote_write_file", Paths: []string{"/root/.hushlogin"}, Status: "pending",
	}})
	a.onACPUpdate(c, acp.Update{Kind: "tool", Tool: &acp.ToolView{ID: "write", Status: "failed", Output: "permission denied"}})
	a.onACPUpdate(c, acp.Update{Kind: "tool", Tool: &acp.ToolView{ID: "write", Status: "failed"}})
	card := c.ai.items[0].tool
	if card.Path != "/root/.hushlogin" || card.Output != "permission denied" || card.Exit != 1 {
		t.Fatalf("file failure lost: %+v", card)
	}
}
