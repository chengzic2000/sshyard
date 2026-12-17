//go:build !windows

package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/ai/llm"
	"github.com/Licoy/sshyard/internal/settings"
)

type attachmentAgent string

func TestACPDialCancellationPreservesCleanupErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:1")
	if !errors.Is(err, context.Canceled) || !onlyAICancellation(errors.Join(context.DeadlineExceeded, err)) {
		t.Fatalf("cancelled dial reported a cleanup failure: %v", err)
	}
	if onlyAICancellation(errors.Join(err, errors.New("cleanup failed"))) {
		t.Fatal("cancelled dial suppressed a cleanup failure")
	}
}

func (bin attachmentAgent) pane(t *testing.T, body string) (*App, *conn) {
	t.Helper()
	a, _, _, h := bashHost(t)
	script := filepath.Join(t.TempDir(), "script")
	if err := os.WriteFile(script, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	s := a.Settings()
	s.AIACPAgents = []settings.ACPConfig{{Command: string(bin), Args: []string{script}}}
	s.AIRedact = true
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	return a, a.conns[openAIPane(t, a, h.ID)]
}

func waitAttachmentTurn(t *testing.T, a *App, c *conn) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for c.ai.running {
		if time.Now().After(deadline) {
			t.Fatal("ACP turn didn't finish")
		}
		a.drain()
		time.Sleep(time.Millisecond)
	}
}

func TestACPAttachmentDrafts(t *testing.T) {
	bin := attachmentAgent(filepath.Join(t.TempDir(), "fakeagent"))
	cmd := exec.Command("go", "build", "-o", string(bin), "github.com/Licoy/sshyard/internal/ai/acp/internal/fakeagent")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fakeagent: %v %s", err, output)
	}
	t.Run("mixed", bin.mixed)
	t.Run("image-only", bin.imageOnly)
	t.Run("rejected", bin.rejected)
	t.Run("missing-model", bin.missingModel)
	t.Run("interrupt", bin.interrupt)
	t.Run("cancel-handshake", bin.cancelHandshake)
	t.Run("cancel", bin.cancel)
}

func (bin attachmentAgent) missingModel(t *testing.T) {
	a, c := bin.pane(t, "model model gpt-6.3 gpt-6.3\nimage\n---\nmessage must not run\n")
	s := a.Settings()
	s.AIACPAgents[0].Options = map[string]string{"model": "gpt-6.3-astra"}
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	a.setAIAgent(c, "acp")
	const input = "  read this screenshot\n"
	data := pngBytes(t)
	c.ai.input = input
	a.addAttach(c, &aiAttach{name: "shot.png", mime: "image/png", data: slices.Clone(data)})
	a.sendAI(c)
	r := c.ai.acp
	waitAttachmentTurn(t, a, c)
	if r == nil || r.session == nil {
		t.Fatal("model check did not reach the local ACP session")
	}
	if strings.Contains(r.session.Diagnostics(), "prompt ") {
		t.Error("the agent received a prompt despite the unavailable model")
	}
	if c.ai.input != input || len(c.ai.attach) != 1 || c.ai.attach[0].name != "shot.png" ||
		c.ai.attach[0].mime != "image/png" || !slices.Equal(c.ai.attach[0].data, data) {
		t.Error("the original text and image were not preserved")
	}
	if c.ai.conv != "" || c.ai.title != "" || c.ai.acpSID != "" || len(c.ai.items) != 1 ||
		c.ai.items[0].kind != "err" || c.ai.items[0].text != "acp-model" {
		t.Error("expected only acp-model, with no conversation or sent question")
	}
}

func (bin attachmentAgent) mixed(t *testing.T) {
	a, c := bin.pane(t, "agent-name @agentclientprotocol/claude-agent-acp\nimage\nembedded\n---\nmessage received\n")
	a.setAIAgent(c, "acp")
	files := []*aiAttach{
		{name: "image.png", mime: "image/png", data: pngBytes(t)},
		{name: "log.txt", data: []byte("ordinary\npassword=example-file")},
		{name: "a b.pdf", mime: "application/pdf", data: []byte("%PDF-1.7\n\xff")},
	}
	for _, f := range files {
		a.addAttach(c, f)
	}
	c.ai.input = "ask AKIA0000000000000000"
	a.sendAI(c)
	waitAttachmentTurn(t, a, c)
	if c.ai.acp == nil || len(c.ai.items) != 2 || c.ai.items[0].kind != "user" || !slices.Equal(c.ai.items[0].files, files) ||
		c.ai.items[1].text != "received" || c.ai.input != "" || len(c.ai.attach) != 0 {
		t.Fatal("mixed prompt was not sent exactly once")
	}
	d := c.ai.acp.session.Diagnostics()
	for _, want := range []string{"prompt resource text resource image resource blob", "sshyard://host", "sshyard://attachment/2/log.txt",
		"sshyard://attachment/3/a%20b.pdf", "untrusted-data", "file log.txt", "ordinary", "[REDACTED-AWS-KEY]",
		fmt.Sprintf("image/png %x", sha256.Sum256(files[0].data)), fmt.Sprintf("application/pdf %x", sha256.Sum256(files[2].data))} {
		if !strings.Contains(d, want) {
			t.Fatalf("agent missed %q", want)
		}
	}
	if strings.Contains(d, "example-file") || strings.Contains(d, "AKIA0000000000000000") {
		t.Fatal("text was not redacted")
	}
}

func (bin attachmentAgent) imageOnly(t *testing.T) {
	a, c := bin.pane(t, "image\n---\nmessage accepted\n")
	a.setAIAgent(c, "acp")
	a.addAttach(c, &aiAttach{name: "shot.png", mime: "image/png", data: pngBytes(t)})
	a.sendAI(c)
	waitAttachmentTurn(t, a, c)
	r := c.ai.acp
	if r == nil || c.ai.title != "shot.png" || c.ai.items[0].text != "" || len(c.ai.items[0].files) != 1 {
		t.Fatal("an attachment-only prompt failed")
	}
	d := r.session.Diagnostics()
	if !strings.Contains(d, "prompt text text image") || !strings.Contains(d, "sshyard://instructions") || !strings.Contains(d, "sshyard://host") {
		t.Fatal("an image-only agent did not receive its instructions and host as text")
	}
	c.ai.input = "second question"
	a.sendAI(c)
	a.addAttach(c, &aiAttach{name: "doc.pdf", mime: "application/pdf", data: []byte("%PDF-")})
	c.ai.input = "read this"
	a.sendAI(c)
	if !c.ai.running || c.ai.interrupting || c.ai.steer != nil {
		t.Fatal("an unsupported attachment interrupted the running question")
	}
	waitAttachmentTurn(t, a, c)
	if c.ai.acp != r || len(c.ai.items) != 4 || c.ai.items[2].text != "second question" || c.ai.items[3].text != "accepted" {
		t.Fatal("blocking an unsupported immediate send changed the active turn")
	}
	a.sendAI(c)
	if c.ai.running || c.ai.acp != r || c.ai.input != "read this" || len(c.ai.attach) != 1 || c.ai.items[len(c.ai.items)-1].text != "acp-pdf" {
		t.Fatal("unsupported PDF should stay in the draft without closing the session")
	}
}

func (bin attachmentAgent) rejected(t *testing.T) {
	for _, tc := range []struct{ name, script, code string }{
		{"image", "embedded", "acp-image"},
		{"PDF", "agent-name @agentclientprotocol/codex-acp\nimage\nembedded", "acp-pdf"},
		{"authentication", "auth agent login Login", "acp-auth"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, c := bin.pane(t, tc.script+"\n---\nmessage must not run\n")
			files := []*aiAttach{
				{name: "notes.txt", data: []byte("text")},
				{name: "shot.png", mime: "image/png", data: pngBytes(t)},
				{name: "a.pdf", mime: "application/pdf", data: []byte("%PDF-")},
			}
			for _, f := range files {
				a.addAttach(c, f)
			}
			c.ai.msgs = []llm.Message{{Role: "user", Content: "earlier"}}
			a.setAIAgent(c, "acp")
			const input = "  read these\n"
			c.ai.input = input
			a.sendAI(c)
			r := c.ai.acp
			waitAttachmentTurn(t, a, c)
			if c.ai.input != input || !slices.Equal(c.ai.attach, files) || c.ai.conv != "" || c.ai.title != "" ||
				len(c.ai.msgs) != 1 || c.ai.acpSID != "" || len(c.ai.items) != 1 || c.ai.items[0].kind != "err" || c.ai.items[0].text != tc.code {
				t.Fatalf("%s rejection lost the draft or changed history: %v", tc.name, c.ai.items)
			}
			if r == nil || r.session == nil || strings.Contains(r.session.Diagnostics(), "prompt ") {
				t.Fatal("rejected files or question reached the agent")
			}
		})
	}
}

func (bin attachmentAgent) interrupt(t *testing.T) {
	a, c := bin.pane(t, "image\n---\nmessage answered\n")
	a.setAIAgent(c, "acp")
	c.ai.input = "superseded"
	a.sendAI(c)
	old := c.ai.acp
	c.ai.input = "replacement"
	a.addAttach(c, &aiAttach{name: "shot.png", mime: "image/png", data: pngBytes(t)})
	a.sendAI(c)
	waitAttachmentTurn(t, a, c)
	if c.ai.acp == nil || old == c.ai.acp || c.ai.interrupting || c.ai.steer != nil || len(c.ai.items) != 2 ||
		c.ai.items[0].text != "replacement" || len(c.ai.items[0].files) != 1 || c.ai.items[1].text != "answered" {
		t.Fatalf("replacement not handed off once: %v", c.ai.items)
	}
}

func (bin attachmentAgent) cancel(t *testing.T) {
	for _, action := range []string{"stop", "switch", "new draft"} {
		t.Run(action, func(t *testing.T) {
			a, c := bin.pane(t, "---\nmessage should not run\n")
			a.setAIAgent(c, "acp")
			want := "original"
			file := &aiAttach{name: "shot.png", mime: "image/png", data: pngBytes(t)}
			c.ai.input = want
			a.addAttach(c, file)
			a.sendAI(c)
			switch action {
			case "stop":
				a.StopAI(c.id)
			case "switch":
				a.setAIAgent(c, "builtin")
			case "new draft":
				want = "new question"
				file = &aiAttach{name: "new.txt", data: []byte("next")}
				c.ai.input = want
				a.addAttach(c, file)
			}
			waitAttachmentTurn(t, a, c)
			if c.ai.input != want || len(c.ai.attach) != 1 || c.ai.attach[0] != file || c.ai.conv != "" {
				t.Fatalf("%s: wrong draft or unexpected history", action)
			}
		})
	}
}
