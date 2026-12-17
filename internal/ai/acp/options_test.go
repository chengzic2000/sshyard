package acp

import (
	"errors"
	"strings"
	"testing"
)

const modelScript = "model mdl gpt-6.3 gpt-6.3 gpt-6.3-astra\neffort eff low low high\n"

func TestACPConfirmModelBeforeThinking(t *testing.T) {
	want := map[string]string{"mdl": "gpt-6.3-astra", "eff": "high"}
	for _, tc := range []struct {
		name, reply string
	}{
		{"confirmed", ""},
		{"missing", "omit"},
		{"empty", "empty"},
		{"rejected", "reject"},
		{"unchanged", "unchanged"},
		{"effort resets model", "reset-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := modelScript
			if tc.reply != "" {
				script += "config-reply " + tc.reply + "\n"
			}
			s := mustStart(t, script, Config{Gate: &fixedGate{}, ModelOptionID: "mdl"})
			err := s.Prefer(t.Context(), want)
			if tc.reply != "" {
				if !errors.Is(err, ErrModel) {
					t.Fatalf("unconfirmed model accepted: %v", err)
				}
				if tc.reply != "reset-model" && strings.Contains(s.Diagnostics(), "set_config eff=") {
					t.Fatal("effort set after model failure")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			d := waitDiag(t, s, "set_config eff=high")
			if !strings.Contains(d, "set_config mdl=gpt-6.3-astra\nset_config eff=high") {
				t.Fatalf("wrong choice or order: %s", d)
			}
			// A later agent-initiated fallback must stop the next prompt.
			s.mu.Lock()
			s.options[0].Current = "gpt-6.3"
			s.mu.Unlock()
			if _, err := s.Prompt(t.Context(), "do not send", nil); !errors.Is(err, ErrModel) {
				t.Fatalf("prompt after agent changed models: %v", err)
			}
		})
	}
}

func TestACPUnavailableModel(t *testing.T) {
	for _, tc := range []struct {
		name, script, id, key string
	}{
		{"offered list changed", "model mdl gpt-6.3 gpt-6.3\n", "", "mdl"},
		{"missing after upgrade", "effort eff low low high\n", "mdl", "mdl"},
		{"legacy model removed", "", "", "model"},
		{"selector changed category", "effort mdl low low gpt-6.3-astra\n", "mdl", "mdl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := mustStart(t, tc.script, Config{Gate: &fixedGate{}, ModelOptionID: tc.id})
			if err := s.Prefer(t.Context(), map[string]string{tc.key: "gpt-6.3-astra"}); !errors.Is(err, ErrModel) {
				t.Fatalf("missing model preference accepted: %v", err)
			}
			if strings.Contains(s.Diagnostics(), "set_config") {
				t.Fatal("attempted to set unavailable value")
			}
		})
	}
}

func TestACPModelIDSurvivesResume(t *testing.T) {
	fullID := strings.Repeat("provider-", 25) + "gpt-6.3-astra"
	script := "load\nmodel mdl other other " + fullID + "\n"
	first := mustStart(t, script, Config{Gate: &fixedGate{}})
	r := Resume{ID: first.ID(), Cwd: first.Sandbox()}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	s := mustStart(t, script, Config{Gate: &fixedGate{}, Resume: r, ModelOptionID: "mdl"})
	if !s.Resumed() {
		t.Fatal("session was not resumed")
	}
	if err := s.Prefer(t.Context(), map[string]string{"mdl": fullID}); err != nil {
		t.Fatal(err)
	}
	if m, _ := Find(s.Options(), "mdl"); m.Current != fullID {
		t.Fatalf("changed model ID on resume: %q", m.Current)
	}
}
