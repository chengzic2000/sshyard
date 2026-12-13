package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/sshyard/internal/ai/llm"
	"github.com/Licoy/sshyard/internal/applog"
	"github.com/Licoy/sshyard/internal/keychain"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/locales"
)

func TestAIProtocolErrorTextAndTranslation(t *testing.T) {
	en := locales.In("en")
	zh := locales.In("zh-Hans")

	pe := &llm.ProtocolError{Code: llm.ProtoDataAfterCompletion, Reason: "data after completion"}
	if got := aiErrText(fmt.Errorf("wrap: %w", pe)); got != "protocol:data_after_completion" {
		t.Fatalf("aiErrText = %q", got)
	}
	if got := aiErrLine(en, "protocol:data_after_completion"); got != en.AiFailureProtocolDetail(en.AiProtoDataAfterCompletion()) {
		t.Fatalf("en detail = %q", got)
	}
	if got := aiErrLine(zh, "protocol:data_after_completion"); got != zh.AiFailureProtocolDetail(zh.AiProtoDataAfterCompletion()) {
		t.Fatalf("zh detail = %q", got)
	}

	// Unknown or arbitrary codes never leak into the UI.
	evil := &llm.ProtocolError{Code: "secret-leaked-token", Reason: "raw"}
	if got := aiErrText(evil); got != "protocol" {
		t.Fatalf("unknown code leaked: %q", got)
	}
	if got := aiErrLine(zh, "protocol:not-in-allowlist"); got != zh.AiFailureProtocol() {
		t.Fatalf("unknown suffix = %q", got)
	}
	// Legacy persisted "protocol" items remain compatible.
	if got := aiErrLine(zh, "protocol"); got != zh.AiFailureProtocol() {
		t.Fatalf("legacy protocol = %q", got)
	}
	// Review error notes stay concise.
	if got := reviewErrorNote(pe); got != "review-error:protocol" {
		t.Fatalf("reviewErrorNote = %q", got)
	}
}

func TestAppRuntimeLogRecordsAIFailureAndWarningWithoutSecrets(t *testing.T) {
	const (
		secretKey    = "sk-super-secret-deepseek-key"
		secretPrompt = "SUPER_SECRET_USER_PROMPT_VALUE"
		secretArg    = "SUPER_SECRET_CMD_VALUE"
	)
	mode := "invalid_args"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		switch mode {
		case "invalid_args":
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"run_command\",\"arguments\":\"{\\\"command\\\":\\\""+secretArg+"\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
		case "stop_compat":
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"run_command\",\"arguments\":\"{\\\"command\\\":\\\""+secretArg+"\\\"}\"}}]},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	logsDir := filepath.Join(t.TempDir(), "logs")
	a, err := New(Platform{
		DataDir: dataDir,
		LogsDir: logsDir,
		Secrets: keychain.NewMemory(),
		HomeDir: dataDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)

	prov := settings.AIProvider{
		ID:      "p-deepseek",
		Name:    "DeepSeek",
		Format:  settings.AIFormatChat,
		BaseURL: srv.URL + "/v1?token=" + secretKey,
		Model:   "deepseek-v4-flash",
	}
	cl := a.llmClient(prov, secretKey)
	tools := []llm.Tool{{Name: "run_command", Parameters: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`)}}
	req := llm.Request{
		Messages: []llm.Message{{Role: "user", Content: secretPrompt}},
		Tools:    tools,
	}

	// 1. Protocol failure is logged with structured metadata and code.
	_, streamErr := cl.Stream(context.Background(), req, nil)
	if !errors.Is(streamErr, llm.ErrProtocol) {
		t.Fatalf("expected protocol error, got %v", streamErr)
	}
	a.logAIFailure("chat", &prov, prov.Model, streamErr)

	// 2. Recoverable finish_reason="stop" with valid tool_calls logs a warning.
	mode = "stop_compat"
	msg, err := cl.Stream(context.Background(), req, nil)
	if err != nil || msg.Finish != "tool_calls" {
		t.Fatalf("stop_compat msg=%+v err=%v", msg, err)
	}

	a.Close()
	raw, err := os.ReadFile(filepath.Join(logsDir, applog.FileName))
	if err != nil {
		t.Fatal(err)
	}
	logText := string(raw)
	for _, want := range []string{
		"[ERROR] ai.llm: request failed",
		`"protocol_code":"tool_call_invalid_args"`,
		`"model":"deepseek-v4-flash"`,
		`"args_shape":"object"`,
		"[WARN] ai.llm: protocol compatibility fallback",
		`"code":"tools_with_stop"`,
	} {
		if !strings.Contains(logText, want) {
			t.Fatalf("log missing %q:\n%s", want, logText)
		}
	}
	for _, forbidden := range []string{secretKey, secretPrompt, secretArg, "?token="} {
		if strings.Contains(logText, forbidden) {
			t.Fatalf("log leaked %q:\n%s", forbidden, logText)
		}
	}
}

func TestFinishResetClearsLogs(t *testing.T) {
	dataDir := t.TempDir()
	extLogs := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, resetFile), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "logs", applog.FileName), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extLogs, applog.FileName), []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extLogs, applog.FileName+".1"), []byte("c"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extLogs, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	done, err := finishReset(dataDir, extLogs)
	if !done || err != nil {
		t.Fatalf("finishReset = %v, %v", done, err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "logs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dataDir/logs kept: %v", err)
	}
	for _, gone := range []string{applog.FileName, applog.FileName + ".1"} {
		if _, err := os.Stat(filepath.Join(extLogs, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("extLogs/%s kept: %v", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Join(extLogs, "keep.txt")); err != nil {
		t.Fatalf("unrelated file deleted: %v", err)
	}
}
