package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/ai/llm"
	"github.com/Licoy/sshyard/internal/cmdline"
	"github.com/Licoy/sshyard/internal/keychain"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

func TestCommandHistoryBeforeAI(t *testing.T) {
	var hits commandMatches
	hits.add("git s", "", []string{"git s", "git status", "git status"}, []string{"git show", "git stash\nnext"})
	hits.add("git s", "another", []string{"git show", "git stash"})
	want := []commandMatch{{"git status", ""}, {"git show", ""}, {"git stash", "another"}}
	if !hits.shell || !slices.Equal(hits.items, want) {
		t.Fatalf("history matches = %+v", hits)
	}

	r := newSuggestRig(settings.CompletionAuto)
	r.src.cmds = []string{"git status", "git stash"}
	r.text("git s")
	r.frame(false)
	if r.tv.suggest.offersCommand(r.term) {
		t.Fatal("AI offered despite history")
	}
	r.key(ui.KeyDown, 0)
	r.key(ui.KeyDown, 0)
	n := len(r.out)
	r.key(ui.KeyEnter, 0)
	if got := r.sentSince(n); got != "tash" {
		t.Fatalf("history acceptance wrote %q", got)
	}
	r.frame(false)
	if r.tv.suggest.offersCommand(r.term) {
		t.Fatal("AI offered for an exact historical command")
	}
}

func TestDescriptionHistoryStillOffersAI(t *testing.T) {
	for _, tc := range []struct {
		input, saved string
		history, ai  bool
	}{
		{"查询内核有几个", "查询内核有几个", false, true},
		{"查询内核", "查询内核有几个", false, true},
		{"查询 /boot/", "查询 /boot/ 有几个内核", false, true},
		{"How many kernels", "How many kernels are installed?", false, true},
		{"ls 中文", "ls 中文目录", true, false},
		{"./发布", "./发布.sh staging", true, false},
		{"mytool st", "mytool status", true, true},
	} {
		t.Run(tc.input, func(t *testing.T) {
			r := newSuggestRig(settings.CompletionAuto)
			r.src.cmds = []string{tc.saved}
			r.src.es = []cmdline.Entry{{Name: "vmlinuz"}}
			r.text(tc.input)
			r.frame(false)
			s := &r.tv.suggest
			if got := s.showsHistory(); got != tc.history {
				t.Errorf("history visible = %v, want %v", got, tc.history)
			}
			if got := s.offersCommand(r.term); got != tc.ai {
				t.Errorf("AI available = %v, want %v", got, tc.ai)
			}
		})
	}
}

func TestCommandAIRequiresSettledPromptAndMiss(t *testing.T) {
	r := newSuggestRig(settings.CompletionAuto)
	r.src.es = []cmdline.Entry{{Name: "testing"}}
	r.text("cat ./test")
	r.frame(false)
	s := &r.tv.suggest
	if !s.list.shows() || s.offersCommand(r.term) {
		t.Fatal("AI took over path completion")
	}
	s.list.open = false
	s.history.loading = true
	if s.offersCommand(r.term) {
		t.Fatal("AI offered before the initial history read finished")
	}
	s.history.loading, s.history.unavailable = false, true
	if !s.offersCommand(r.term) {
		t.Fatal("missing AI fallback after a history read failure")
	}
	r.echo = false
	r.text("x")
	r.frame(false)
	if s.offersCommand(r.term) {
		t.Fatal("AI offered on an input the shell has not echoed")
	}
}

func TestCommandAIValidatesGeneratedLine(t *testing.T) {
	for _, command := range []string{"", "pwd\nls", "pwd\r", "\x1b[201~pwd", "a\tb", "a\u202eb", "a\u2028b"} {
		body, _ := json.Marshal(generatedCommand{Summary: "Show directory", Command: command})
		_, err := readGeneratedCommand(llm.Message{Role: "assistant", Content: string(body)})
		if err == nil {
			t.Errorf("accepted %q", command)
		}
	}
	body := `{"summary":"Show directory","command":"pwd"}`
	if result, err := readGeneratedCommand(llm.Message{Role: "assistant", Content: body}); err != nil || result.Command != "pwd" {
		t.Fatalf("valid command = %+v, %v", result, err)
	}
	if _, err := readGeneratedCommand(llm.Message{
		Role: "assistant", Content: body, ToolCalls: []llm.ToolCall{{Name: "unexpected"}},
	}); err == nil {
		t.Fatal("accepted a tool call")
	}
}

func TestCommandAIInsertAndRetry(t *testing.T) {
	r := newSuggestRig(settings.CompletionInline)
	r.text("list files here")
	r.frame(false)
	s := &r.tv.suggest
	request := &commandSuggestion{input: s.input, result: generatedCommand{Command: "ls -la"}}
	s.command = request
	now := time.Now()
	n := len(r.out)
	if r.tv.eraseCommandInput(request, now, "") || len(r.out) != n {
		t.Fatal("unidentified SSH shell should not send input")
	}
	if !r.tv.eraseCommandInput(request, now, "bash") || r.sentSince(n) != "\x15" {
		t.Fatalf("unexpected erase bytes %q", r.sentSince(n))
	}
	if r.tv.insertAfterErase(request, now, "bash") {
		t.Fatal("inserted before the empty shell echo")
	}
	r.term.WriteString("\r\x1b[2Kuser@web:~$ ")
	if r.tv.insertAfterErase(request, now, "bash") {
		t.Fatal("inserted before the empty echo settled")
	}
	if !r.tv.insertAfterErase(request, now.Add(commandEraseSettle), "bash") {
		t.Fatal("did not fill after confirming the empty shell prompt")
	}
	if got := r.sentSince(n); got != "\x15\x1b[200~ls -la\x1b[201~" {
		t.Fatalf("insertion wrote unexpected input %q", got)
	}

	r = newSuggestRig(settings.CompletionInline)
	r.text("list files")
	r.frame(false)
	s = &r.tv.suggest
	request = &commandSuggestion{input: s.input, result: generatedCommand{Command: "ls"}}
	s.command = request
	if !r.tv.eraseCommandInput(request, now, "zsh") {
		t.Fatal("could not start erasing")
	}
	n = len(r.out)
	r.term.WriteString("\r\x1b[2Kuser@web:~$ ")
	if r.tv.insertAfterErase(request, now, "zsh") {
		t.Fatal("inserted during a transient erase")
	}
	r.term.WriteString("list files")
	if r.tv.insertAfterErase(request, now.Add(commandEraseSettle), "zsh") || len(r.out) != n {
		t.Fatal("inserted after the shell redrew the original line")
	}
	if r.tv.insertAfterErase(request, now.Add(commandEraseTimeout), "zsh") || !request.replaceFailed || len(r.out) != n {
		t.Fatal("erase timeout should allow retry without sending the model's command")
	}
	r.frame(false)
	if s.command != request || !r.tv.eraseCommandInput(request, now.Add(commandEraseTimeout), "zsh") {
		t.Fatal("retry should retain the result and start a new erase")
	}
	r.term.WriteString("\r\x1b[2Kuser@web:~$ ")
	retryAt := now.Add(commandEraseTimeout)
	r.tv.insertAfterErase(request, retryAt, "zsh")
	if !r.tv.insertAfterErase(request, retryAt.Add(commandEraseSettle), "zsh") {
		t.Fatal("retry did not succeed after a verified erase")
	}
	if got := r.sentSince(n); got != "\x15\x1b[200~ls\x1b[201~" {
		t.Fatalf("retry wrote unexpected bytes %q", got)
	}
}

func TestCommandAIRefusesUnverifiedTextAfterCursor(t *testing.T) {
	r := newSuggestRig(settings.CompletionInline)
	r.text("list files")
	r.term.WriteString("  trailing\x1b[10D")
	r.frame(false)
	s := &r.tv.suggest
	request := &commandSuggestion{input: s.input, result: generatedCommand{Command: "ls"}}
	s.command = request
	n := len(r.out)
	if r.tv.eraseCommandInput(request, time.Now(), "bash") || len(r.out) != n || !request.replaceFailed {
		t.Fatal("replacement changed a line with unverified text after the cursor")
	}
}

func TestCommandEditCancelsReplacement(t *testing.T) {
	r := newSuggestRig(settings.CompletionInline)
	r.text("list files")
	r.frame(false)
	s := &r.tv.suggest
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := &commandSuggestion{
		input: s.input, result: generatedCommand{Command: "ls"}, probeCancel: cancel,
	}
	s.command = request
	r.text(" now")
	if ctx.Err() == nil || s.command != nil {
		t.Fatal("editing did not cancel the editor probe and discard the old suggestion")
	}
	n := len(r.out)
	if r.tv.eraseCommandInput(request, time.Now(), "bash") || len(r.out) != n {
		t.Fatal("a completed stale probe could send a clear to the edited draft")
	}
}

func TestCommandAIUsesConfiguredModelAfterExplicitAction(t *testing.T) {
	a, _ := newTestApp(t)
	p := openCmdTestPane(t, a, "completion", openAt{})
	cn, w := p.cn, a.main
	a.focusWin = w
	w.page = pageWorkspace
	tm := cn.s.Term
	r := newSuggestRig(settings.CompletionInline)
	r.term = tm
	r.tv.target = echoTarget{tm, &r.out, &r.echo}
	cn.tv = r.tv
	tm.WriteString("\x1b[?2004hprivate-host:~$ ")
	r.src.cmds = []string{"pwd"}
	r.text("describe CPU usage")
	r.frame(false)

	type payload struct {
		Host     string
		Model    string        `json:"model"`
		Messages []llm.Message `json:"messages"`
		Tools    []llm.Tool    `json:"tools"`
	}
	requests := make(chan payload, 2)
	blockNext := make(chan struct{}, 1)
	cancelled := make(chan struct{})
	a.mu.Lock()
	a.proxyClients = map[string]*http.Client{"": {Transport: commandTestTransport(func(req *http.Request) (*http.Response, error) {
		var body payload
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		body.Host = req.URL.Host
		requests <- body
		select {
		case <-blockNext:
			<-req.Context().Done()
			close(cancelled)
			return nil, req.Context().Err()
		default:
		}
		result := `{"summary":"Show CPU usage","command":"top -b -n 1"}`
		reply, err := json.Marshal(map[string]any{"choices": []any{
			map[string]any{"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": result}},
		}})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(reply)))}, nil
	})}}
	a.mu.Unlock()
	a.settings.AIProviders = []settings.AIProvider{
		{ID: "other", BaseURL: "https://other.example.test/v1", Model: "other"},
		{ID: "configured", BaseURL: "https://provider.example.test/v1", Model: "configured-model"},
	}
	a.settings.AIDefaultProvider = "configured"
	if err := a.kc.Set(keychain.AIKey("configured"), []byte("test-key-not-real")); err != nil {
		t.Fatal(err)
	}

	s := &r.tv.suggest
	n := len(r.out)
	if s.command != nil {
		t.Fatal("typing started AI work")
	}
	// The keychain is available, but model the UI's locked state and the
	// credential dialog taking keyboard focus until authorization returns.
	a.focusReq = 0
	a.unlock.secretsReady.Store(false)
	a.beginCommandSuggestion(w, cn, "en")
	request := s.command
	if request == nil || !request.waiting {
		t.Fatal("explicit conversion did not wait for authorization")
	}
	a.suggestFrame(nil, cn, false, ui.Rect{}, locales.In("en"))
	unlockDeadline := time.Now().Add(5 * time.Second)
	for !a.unlocked() && time.Now().Before(unlockDeadline) {
		a.drain()
		time.Sleep(time.Millisecond)
	}
	if !a.unlocked() || request.cancel == nil {
		t.Fatal("authorization did not resume the model request")
	}
	a.suggestFrame(nil, cn, false, ui.Rect{}, locales.In("en"))
	if s.command != request || a.focusReq != cn.id {
		t.Fatal("authorization lost the request before the terminal regained focus")
	}
	select {
	case body := <-requests:
		if body.Host != "provider.example.test" || body.Model != "configured-model" || len(body.Tools) != 0 || len(body.Messages) != 2 ||
			body.Messages[1].Content != "describe CPU usage" || strings.Contains(body.Messages[0].Content, "private-host") {
			t.Fatalf("unexpected model request: %+v", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no request reached the configured provider")
	}
	deadline := time.Now().Add(5 * time.Second)
	for request.cancel != nil && time.Now().Before(deadline) {
		a.drain()
		time.Sleep(time.Millisecond)
	}
	if s.command != request || request.result.Command != "top -b -n 1" || request.err != nil || len(r.out) != n {
		t.Fatalf("unexpected conversion result %+v, error %v, terminal wrote %q", request, request.err, r.sentSince(n))
	}
	a.suggestFrame(nil, cn, false, ui.Rect{}, locales.In("en"))
	if s.command != request {
		t.Fatal("switching apps discarded the result from the still-selected terminal")
	}
	r.text(" now")
	if s.command != nil || a.currentCommand(w, cn, request) {
		t.Fatal("an edit left a result attached to the previous input")
	}
	blockNext <- struct{}{}
	a.beginCommandSuggestion(w, cn, "en")
	select {
	case <-requests:
	case <-time.After(5 * time.Second):
		t.Fatal("second conversion did not reach the provider")
	}
	r.text(" please")
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("editing the terminal did not cancel the in-flight request")
	}
	a.drain()
	if s.command != nil {
		t.Fatal("the cancelled request restored its suggestion")
	}
}

type commandTestTransport func(*http.Request) (*http.Response, error)

func (f commandTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCommandAIRejectsChangedPrompt(t *testing.T) {
	r := newSuggestRig(settings.CompletionInline)
	r.term.WriteString("\x1b]133;A\x07")
	r.text("list files")
	r.frame(false)
	s := &r.tv.suggest
	if !s.offersCommand(r.term) || !s.canReplaceCommand(r.term, "") {
		t.Fatal("the integrated SSH shell should allow conversion and filling")
	}
	r.term.WriteString("\x1b]133;C\x07")
	r.frame(false)
	if s.offersCommand(r.term) || s.canReplaceCommand(r.term, "") {
		t.Fatal("offered conversion or filling after the command started")
	}
	r.term.WriteString("\x1b]133;D;0\x07\x1b]133;A\x07")
	r.frame(false)
	if s.offersCommand(r.term) || s.canReplaceCommand(r.term, "") {
		t.Fatal("the same screen line belongs to an earlier prompt")
	}
}
