//go:build !windows

package app

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/ai/acp"
	"github.com/Licoy/sshyard/internal/applog"
	"github.com/Licoy/sshyard/internal/settings"
)

const (
	acpAstra   = "gpt-6.3-astra"
	acpBase    = "gpt-6.3"
	acpChoices = "load\nmodel mdl gpt-6.3 gpt-6.3 gpt-6.3-astra\neffort eff low low high\n"
)

func waitACPOptions(t *testing.T, a *App, s *aiState) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for s.running || s.acpChanging() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for agent")
		}
		time.Sleep(time.Millisecond * 10)
		a.drain()
	}
}

func TestACPModelSwitchLifecycle(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fakeagent")
	cmd := exec.Command("go", "build", "-o", binary, "github.com/Licoy/sshyard/internal/ai/acp/internal/fakeagent")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fakeagent: %v %s", err, out)
	}
	start := func(t *testing.T, script string, want map[string]string) (*App, *conn) {
		t.Helper()
		a, _, _, h := bashHost(t)
		path := filepath.Join(t.TempDir(), "script")
		if err := os.WriteFile(path, []byte(script+"---\nmessage answered\n"), 0600); err != nil {
			t.Fatal(err)
		}
		cfg := a.Settings()
		cfg.AIDefaultAgent = "acp:codex"
		cfg.AIACPAgents = []settings.ACPConfig{{ID: "codex", Agent: "codex", Command: binary, Args: []string{path}, ModelOptionID: "mdl", Options: want}}
		if err := a.ApplySettings(cfg); err != nil {
			t.Fatal(err)
		}
		c := a.conns[openAIPane(t, a, h.ID)]
		a.SendAI(c.id, "first")
		// A probe menu left open at startup cannot race preference application.
		a.chooseACPOption(c, "codex", "mdl", acpAstra)
		waitACPOptions(t, a, c.ai)
		return a, c
	}

	t.Run("commit and send only after confirmation", func(t *testing.T) {
		a, c := start(t, acpChoices, map[string]string{"mdl": acpBase})
		s, r := c.ai, c.ai.acp
		if r == nil {
			t.Fatalf("start: %+v", s.items)
		}
		other := a.conns[openAIPane(t, a, c.host.ID)]
		s.input = "pending"
		a.chooseACPOption(c, "codex", "mdl", acpAstra)
		a.chooseACPOption(c, "codex", "mdl", acpBase)
		a.chooseACPOption(other, "codex", "mdl", acpBase)
		a.SendAI(c.id, s.input)
		if !s.sendBlocked() || s.running || s.input != "pending" || s.acpOpts[0].Current != acpBase || a.settings.AIACPAgents[0].Options["mdl"] != acpBase {
			t.Fatal("unconfirmed selection persisted, displayed or sent")
		}
		waitACPOptions(t, a, s)
		if s.sendBlocked() || s.acpOpts[0].Current != acpAstra || a.settings.AIACPAgents[0].Options["mdl"] != acpAstra {
			t.Fatal("confirmed choice not committed")
		}
		a.SendAI(c.id, s.input)
		waitACPOptions(t, a, s)
		d := r.session.Diagnostics()
		if strings.Count(d, "set_config mdl=") != 1 || !strings.Contains(d, "set_config mdl="+acpAstra+"\n") || strings.Count(d, "prompt-text \"pending\"") != 1 {
			t.Fatalf("wrong request order: %s", d)
		}
	})

	for _, kind := range []string{"reject", "unchanged", "save"} {
		t.Run(kind, func(t *testing.T) {
			a, c := start(t, acpChoices+"config-reply "+kind+"\n", map[string]string{"mdl": acpBase})
			s := c.ai
			if s.acp == nil {
				t.Fatalf("start: %+v", s.items)
			}
			s.input = "keep this draft"
			if kind == "save" {
				path := filepath.Join(a.p.DataDir, "settings.json")
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			a.chooseACPOption(c, "codex", "mdl", acpAstra)
			waitACPOptions(t, a, s)
			a.SendAI(c.id, s.input)
			if s.acp != nil || !s.sendBlocked() || s.running || s.input != "keep this draft" || s.acpOpts[0].Current != acpBase || a.settings.AIACPAgents[0].Options["mdl"] != acpBase {
				t.Fatal("failed switch lost confirmed choice or allowed sending")
			}
			if kind == "save" {
				if err := os.Remove(filepath.Join(a.p.DataDir, "settings.json")); err != nil {
					t.Fatal(err)
				}
			}
			a.chooseACPOption(c, "codex", "mdl", acpBase)
			if s.sendBlocked() {
				t.Fatal("reselecting the same confirmed model did not recover")
			}
			a.SendAI(c.id, s.input)
			waitACPOptions(t, a, s)
			if s.acp == nil || !s.acp.session.Resumed() || !strings.Contains(s.acp.session.Diagnostics(), "keep this draft") {
				t.Fatal("could not resume with the confirmed model")
			}
		})
	}

	t.Run("unavailable before prompt", func(t *testing.T) {
		a, c := start(t, "effort eff low low high\n", map[string]string{"mdl": acpAstra, "eff": "low"})
		s := c.ai
		if !s.sendBlocked() || s.acpRefused.category != acp.CategoryModel || strings.Contains(s.acpLast.session.Diagnostics(), "prompt-text") {
			t.Fatal("missing model did not stop prompt")
		}
		a.clearACPChoice(c, "codex")
		cfg := a.settings.AIACPAgents[0]
		if s.sendBlocked() || cfg.ModelOptionID != "" || !maps.Equal(cfg.Options, map[string]string{"eff": "low"}) {
			t.Fatalf("clearing missing model: %+v", cfg)
		}
	})

	t.Run("renamed selector replaces stale preference", func(t *testing.T) {
		a, c := start(t, "model replacement gpt-6.3 gpt-6.3 gpt-6.3-astra\neffort eff low low high\n", map[string]string{"mdl": acpBase, "eff": "low"})
		if !c.ai.sendBlocked() {
			t.Fatal("missing selector was silently skipped")
		}
		a.chooseACPOption(c, "codex", "replacement", acpAstra)
		cfg := a.settings.AIACPAgents[0]
		if c.ai.sendBlocked() || cfg.ModelOptionID != "replacement" || !maps.Equal(cfg.Options, map[string]string{"replacement": acpAstra, "eff": "low"}) {
			t.Fatalf("stale preference survived a new selection: %+v", cfg)
		}
	})

	t.Run("rejected effort disappears", func(t *testing.T) {
		a, c := start(t, acpChoices+"config-reply reject\n", map[string]string{"mdl": acpBase, "eff": "high"})
		s := c.ai
		if s.acpRefused.category != acp.CategoryThought || strings.Contains(s.acpLast.session.Diagnostics(), "prompt-text") {
			t.Fatal("rejected effort did not prevent prompt")
		}
		a.setACPOptions(c, nil)
		a.clearACPChoice(c, "codex")
		if s.sendBlocked() || !maps.Equal(a.settings.AIACPAgents[0].Options, map[string]string{"mdl": acpBase}) {
			t.Fatal("could not clear only the missing effort")
		}
	})

	t.Run("effort changes model in one pane", func(t *testing.T) {
		a, c := start(t, acpChoices+"config-reply reset-model\n", map[string]string{"mdl": acpAstra})
		s := c.ai
		if s.acp == nil {
			t.Fatalf("start: %+v", s.items)
		}
		other := a.conns[openAIPane(t, a, c.host.ID)]
		a.chooseACPOption(other, "codex", "mdl", acpBase)
		if a.settings.AIACPAgents[0].Options["mdl"] != acpBase {
			t.Fatal("other pane did not change default")
		}
		a.p.LogsDir = t.TempDir()
		a.openAppLog()
		a.chooseACPOption(c, "codex", "eff", "high")
		waitACPOptions(t, a, s)
		if s.acpRefused.category != acp.CategoryModel || !s.sendBlocked() || s.acpOpts[0].Current != acpAstra {
			t.Fatal("model changed silently while choosing effort")
		}
		assertACPLog(t, a)
		a.setPaneMode(c, "ask")
		if s.sendBlocked() {
			t.Fatal("refusal leaked into a new runtime")
		}
	})

	t.Run("successful effort change retains local model", func(t *testing.T) {
		a, c := start(t, acpChoices, map[string]string{"mdl": acpAstra})
		other := a.conns[openAIPane(t, a, c.host.ID)]
		a.chooseACPOption(other, "codex", "mdl", acpBase)
		a.chooseACPOption(c, "codex", "eff", "high")
		waitACPOptions(t, a, c.ai)
		if c.ai.acp == nil || c.ai.acp.config.Options["mdl"] != acpAstra || !maps.Equal(a.settings.AIACPAgents[0].Options, map[string]string{"mdl": acpBase, "eff": "high"}) {
			t.Fatal("effort change confused the local model and global default")
		}
	})

	t.Run("old agent reply", func(t *testing.T) {
		a, c := start(t, acpChoices, map[string]string{"mdl": acpBase})
		a.chooseACPOption(c, "codex", "mdl", acpAstra)
		a.setAIAgent(c, "builtin")
		a.waitACP()
		a.drain()
		if c.ai.sendBlocked() || c.ai.agent != "builtin" || a.settings.AIACPAgents[0].Options["mdl"] != acpBase {
			t.Fatal("old agent callback overwrote current state")
		}
	})
}

func TestACPFailureLogIsolation(t *testing.T) {
	a, _ := newTestApp(t)
	a.p.LogsDir = t.TempDir()
	a.openAppLog()
	c := a.conns[openAIPane(t, a, savedHost(t, a, "log", "127.0.0.1").ID)]
	c.ai.agent, c.ai.model, c.ai.provider = "acp:codex", "wrong-model", "wrong-provider"
	c.ai.input = "untrusted-prompt"
	c.ai.acpLast = &acpRuntime{config: settings.ACPConfig{Agent: "codex", Options: map[string]string{"model": acpAstra}}}
	c.ai.acpOpts = []acp.Option{{Category: acp.CategoryModel, ID: "model", Current: acpBase}}
	a.onAIDone(c.id, &acpFailure{"model", errors.New("untrusted-agent-message")})
	if !c.ai.sendBlocked() || c.ai.items[len(c.ai.items)-1].text != "acp-model" {
		t.Fatal("missing typed error")
	}
	a.setAIAgent(c, "builtin")
	if c.ai.sendBlocked() {
		t.Fatal("ACP refusal blocked built-in backend")
	}
	a.logACPFailure(settings.ACPConfig{Agent: "untrusted-agent", Command: "untrusted-command", Options: map[string]string{"model": "sk-untrusted-key"}}, []acp.Option{{Category: acp.CategoryModel, Current: "https://example.com/untrusted-token"}}, "session")
	assertACPLog(t, a)
}

func assertACPLog(t *testing.T, a *App) {
	t.Helper()
	a.closeAppLog()
	raw, err := os.ReadFile(filepath.Join(a.p.LogsDir, applog.FileName))
	if err != nil {
		t.Fatal(err)
	}
	log := string(raw)
	for _, want := range []string{"[ERROR] ai.acp: request failed", `"agent":"codex"`, `"requested_model":"gpt-6.3-astra"`, `"effective_model":"gpt-6.3"`, `"acp_stage":"model"`} {
		if !strings.Contains(log, want) {
			t.Fatalf("missing %s in %s", want, log)
		}
	}
	for _, bad := range []string{"untrusted", "wrong-model", "wrong-provider", "ai.llm", "endpoint"} {
		if strings.Contains(log, bad) {
			t.Fatalf("leaked %s in %s", bad, log)
		}
	}
}
