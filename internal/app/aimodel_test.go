package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Licoy/sshyard/internal/keychain"
	"github.com/Licoy/sshyard/internal/settings"
)

func setPaneTestProvider(t *testing.T, a *App, p settings.AIProvider) *settings.AIProvider {
	t.Helper()
	s := a.Settings()
	s.AIProviders = []settings.AIProvider{p}
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	return a.providerByID(p.ID)
}

func TestAIUnlistedModelLayout(t *testing.T) {
	dir, system := t.TempDir(), keychain.NewMemory()
	rememberLayoutIn(t, dir)
	a, _ := appIn(t, dir, system)
	h := savedHost(t, a, "web", "127.0.0.1")
	setPaneTestProvider(t, a, settings.AIProvider{ID: "p", Model: "series-pro", Models: []string{"series-pro", "series-pro-plus"}})
	c := a.conns[openAIPane(t, a, h.ID)]
	// A layout saved before the custom ID marker, with ACP active.
	c.ai.model = "series"
	a.setAIAgent(c, "acp:claude")
	a.Close()

	b, _ := appIn(t, dir, system)
	c = b.focused()
	if c == nil || c.ai == nil || c.ai.agent != "acp:claude" || b.unlistedModel(c) != nil {
		t.Fatal("restored built-in model interfered with ACP")
	}
	b.setAIAgent(c, "builtin")
	b.NewChat(c.id)
	c.ai.input = "question"
	b.SendAI(c.id, c.ai.input)
	p := b.unlistedModel(c)
	if p == nil || p.ID != "p" || c.ai.model != "series" || c.ai.input != "question" || b.consent != nil || len(c.ai.items) != 0 {
		t.Fatal("unconfirmed ID advanced the turn or lost its draft")
	}
	b.chooseModel(c, p, c.ai.model)
	b.Close()

	again, _ := appIn(t, dir, system)
	c = again.focused()
	if c == nil || c.ai == nil || c.ai.model != "series" || !c.ai.customModel || again.unlistedModel(c) != nil {
		t.Fatal("explicit choice did not survive restart")
	}
}

func TestAIUnlistedModelHistory(t *testing.T) {
	a, _ := newTestApp(t)
	h := savedHost(t, a, "web", "127.0.0.1")
	p := setPaneTestProvider(t, a, settings.AIProvider{ID: "p", Model: "old", Models: []string{"listed"}})
	c := a.conns[openAIPane(t, a, h.ID)]
	a.noteQuestion(c, "question", nil)
	c.ai.items = []aiItem{{kind: "user", text: "question"}}
	id := c.ai.conv
	a.NewChat(c.id)
	a.OpenChat(c.id, id)
	if c.ai.model != p.Model || a.unlistedModel(c) != nil || c.ai.customModel {
		t.Fatal("the saved default was treated as a custom model")
	}
	a.NewChat(c.id)
	p = setPaneTestProvider(t, a, settings.AIProvider{ID: "p", Model: "new", Models: []string{"listed"}})
	a.chooseModel(c, p, "manual")
	if !c.ai.customModel || a.unlistedModel(c) != nil {
		t.Fatal("manual ID was rejected")
	}
	a.OpenChat(c.id, id)
	if c.ai.model != "old" || a.unlistedModel(c) != p {
		t.Fatal("a different custom ID authorized an old default")
	}
	a.chooseModel(c, p, c.ai.model)
	a.NewChat(c.id)
	if c.ai.model != "old" || a.unlistedModel(c) != nil {
		t.Fatal("new chat forgot the confirmed ID")
	}
	a.chooseModel(c, p, p.Model)
	a.OpenChat(c.id, id)
	if c.ai.model != "old" || a.unlistedModel(c) != nil {
		t.Fatal("history forgot the confirmed ID")
	}
	a.chooseModel(c, p, "listed")
	if c.ai.customModel || a.unlistedModel(c) != nil || paneModel(c, p) != "listed" {
		t.Fatal("listed choice retained the previous confirmation")
	}
}

func TestAIModelSearchSubmission(t *testing.T) {
	a, _ := newTestApp(t)
	s := a.Settings()
	s.AIProviders = []settings.AIProvider{
		{ID: "other", Model: "series-other", Models: []string{"series-pro"}},
		{ID: "current", Model: "series-pro-plus", Models: []string{"series-pro"}},
	}
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	p := a.providerByID("current")
	for _, tc := range []struct{ query, want string }{
		{"series", "series-pro-plus"},
		{"series-pro", "series-pro"},
		{"SERIES-PRO-P", "series-pro-plus"},
	} {
		got := submittedModel(a.modelChoices(tc.query), p, tc.query)
		if got.p != p || got.model != tc.want {
			t.Errorf("query %q selected %+v", tc.query, got)
		}
	}
	if got := submittedModel(a.modelChoices("unknown"), p, "unknown"); got.p != nil || got.model != "" {
		t.Fatalf("unmatched search became a custom selection %+v", got)
	}
}

func TestAIUnlistedModelKeepsRunningTurn(t *testing.T) {
	a, _ := newTestApp(t)
	h := savedHost(t, a, "web", "127.0.0.1")
	setPaneTestProvider(t, a, settings.AIProvider{ID: "p", Model: "current", Models: []string{"current"}})
	c := a.conns[openAIPane(t, a, h.ID)]
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.ai.running, c.ai.cancel = true, cancel
	c.ai.model, c.ai.input = "old", "next question"
	c.ai.attach = []*aiAttach{{name: "note.txt"}}
	a.sendAI(c)
	if ctx.Err() != nil || c.ai.steer != nil || c.ai.interrupting || c.ai.input != "next question" || len(c.ai.attach) != 1 {
		t.Fatal("sending an unconfirmed model interrupted the turn or changed the draft")
	}
}

func paneResponses(t *testing.T) (string, <-chan string) {
	t.Helper()
	models := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.URL.Path != "/v1/responses" {
			t.Errorf("Responses request path %q, decode error %v", r.URL.Path, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		models <- body.Model
		if body.Model == "retired" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: "+`{"type":"response.output_text.delta","delta":"reply"}`+"\n\n"+
			"data: "+`{"type":"response.completed","response":{"status":"completed","output":[]}}`+"\n\n")
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1", models
}

func TestAIUnlistedModelResponsesAndRetry(t *testing.T) {
	url, models := paneResponses(t)
	a, tt := newTestApp(t)
	h := savedHost(t, a, "web", "127.0.0.1")
	consentHost(t, a, h.ID)
	provider := settings.AIProvider{ID: "p", BaseURL: url, Format: settings.AIFormatResponses, Model: "series-pro", Proxy: settings.ProxyDirect}
	p := setPaneTestProvider(t, a, provider)
	if err := a.kc.Set(keychain.AIKey(p.ID), []byte("test-key-not-real")); err != nil {
		t.Fatal(err)
	}
	c := a.conns[openAIPane(t, a, h.ID)]
	c.ai.model = "retired" // carry a saved ID through a provider with no list
	a.SendAI(c.id, "question")
	waitFor(t, tt, "failure", func() bool { return !c.ai.running })
	if len(c.ai.items) != 2 || !c.ai.items[1].retry || len(models) != 1 || <-models != "retired" {
		t.Fatal("provider without a list did not receive the original model")
	}
	provider.Models = []string{"series-pro", "series-pro-plus"}
	p = setPaneTestProvider(t, a, provider)
	a.RetryAI(c.id, 1)
	if a.unlistedModel(c) != p || c.ai.running || len(c.ai.items) != 2 || !c.ai.items[1].retry || len(models) != 0 {
		t.Fatal("provider update retried an unlisted ID or lost the retry action")
	}
	a.chooseModel(c, p, p.Model)
	a.RetryAI(c.id, 1)
	waitFor(t, tt, "retry", func() bool { return !c.ai.running })
	if trailingText(c.ai.items) != "reply" || len(models) != 1 || <-models != "series-pro" || c.ai.model != "" || c.ai.customModel {
		t.Fatal("retry did not use the complete default ID")
	}
	a.NewChat(c.id)
	a.SendAI(c.id, "next")
	waitFor(t, tt, "next turn", func() bool { return !c.ai.running })
	if trailingText(c.ai.items) != "reply" || len(models) != 1 || <-models != "series-pro" {
		t.Fatal("new chat did not use the complete default ID")
	}
	a.chooseModel(c, p, "private-alias")
	a.SendAI(c.id, "custom")
	waitFor(t, tt, "custom ID", func() bool { return !c.ai.running })
	if trailingText(c.ai.items) != "reply" || len(models) != 1 || <-models != "private-alias" {
		t.Fatal("manual selection did not send its exact ID")
	}
}
