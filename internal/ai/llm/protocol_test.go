package llm

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRejectIncompleteAndInvalidResponses(t *testing.T) {
	for name, body := range map[string]string{
		"empty": "", "html": "<html>gateway error</html>",
		"missing finish":      "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n",
		"done without finish": "data: [DONE]\n\n",
		"length":              "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n",
		"broken args":         `{"choices":[{"message":{"tool_calls":[{"id":"x","function":{"name":"run","arguments":"{"}}]},"finish_reason":"tool_calls"}]}`,
		"empty args":          `{"choices":[{"message":{"tool_calls":[{"id":"x","function":{"name":"run","arguments":""}}]},"finish_reason":"tool_calls"}]}`,
		"null args":           `{"choices":[{"message":{"tool_calls":[{"id":"x","function":{"name":"run","arguments":"null"}}]},"finish_reason":"tool_calls"}]}`,
		"missing id":          `{"choices":[{"message":{"tool_calls":[{"function":{"name":"run","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := readChatBody(body); err == nil {
				t.Fatal("accepted invalid response")
			}
		})
	}
}

func TestCompleteResponses(t *testing.T) {
	for _, body := range []string{
		"id\nextension: allowed\ndata: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n",
		"data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n",
		" \n" + `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`,
	} {
		msg, err := readChatBody(body)
		if err != nil || msg.Content != "ok" {
			t.Fatalf("%+v %v", msg, err)
		}
	}
	_, err := readChatBody("data: [DONE]\n\n")
	if !errors.Is(err, ErrIncompleteResponse) {
		t.Fatal(err)
	}
}

func readChatBody(body string) (Message, error) {
	c := &Client{}
	br, err := c.body(strings.NewReader(body))
	if err != nil {
		return Message{}, err
	}
	return c.readChat(br, nil)
}

func ptr[T any](v T) *T { return &v }

func TestChatProtocolCompatibilityAndStrictness(t *testing.T) {
	t.Run("trailing empty usage chunk and repeated finish_reason allowed", func(t *testing.T) {
		body := strings.Join([]string{
			`data: {"choices":[{"delta":{"content":"hello"},"finish_reason":"stop"}]}`,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":null}],"usage":{"total_tokens":12}}`,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`data: [DONE]`,
		}, "\n\n") + "\n\n"
		msg, err := readChatBody(body)
		if err != nil || msg.Content != "hello" || msg.Finish != "stop" {
			t.Fatalf("msg=%+v err=%v", msg, err)
		}
	})

	t.Run("trailing content or conflicting finish after completion rejected", func(t *testing.T) {
		cases := map[string]string{
			"extra content": "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"more\"}}]}\n\ndata: [DONE]\n\n",
			"diff finish":   "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n",
		}
		for name, body := range cases {
			t.Run(name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
					io.WriteString(w, body)
				}))
				defer srv.Close()
				c := &Client{BaseURL: srv.URL, APIKey: "sk-secret-key", Model: "deepseek-v4-flash"}
				_, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "hi"}}}, nil)
				var pe *ProtocolError
				if !errors.As(err, &pe) || !errors.Is(err, ErrProtocol) || pe.Code != ProtoDataAfterCompletion {
					t.Fatalf("err=%v pe=%+v", err, pe)
				}
				if pe.Diag.Format != FormatChat || pe.Diag.Model != "deepseek-v4-flash" || pe.Diag.HTTPStatus != 200 || pe.Diag.ContentType != "text/event-stream" || pe.Diag.Chunks != 2 {
					t.Fatalf("diag=%+v", pe.Diag)
				}
			})
		}
	})

	t.Run("final chunk without delta allowed after valid deltas", func(t *testing.T) {
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: {\"choices\":[{\"delta\":null,\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
		msg, err := readChatBody(body)
		if err != nil || msg.Content != "ok" || msg.Finish != "stop" {
			t.Fatalf("msg=%+v err=%v", msg, err)
		}
	})

	t.Run("omitted tool index assigns slots by new id", func(t *testing.T) {
		body := strings.Join([]string{
			`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_1","function":{"name":"run_command","arguments":"{\"command\":"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"\"uname\"}"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_2","function":{"name":"list_dir","arguments":"{\"path\":\"/\"}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		}, "\n\n") + "\n\n"
		msg, err := readChatBody(body)
		if err != nil || len(msg.ToolCalls) != 2 {
			t.Fatalf("msg=%+v err=%v", msg, err)
		}
		if msg.ToolCalls[0].ID != "call_1" || msg.ToolCalls[0].Arguments != `{"command":"uname"}` ||
			msg.ToolCalls[1].ID != "call_2" || msg.ToolCalls[1].Arguments != `{"path":"/"}` {
			t.Fatalf("calls=%+v", msg.ToolCalls)
		}
	})

	t.Run("explicit same index with conflicting id still rejected", func(t *testing.T) {
		body := strings.Join([]string{
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"run_command","arguments":"{}"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_2","function":{"name":"list_dir","arguments":"{}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		}, "\n\n") + "\n\n"
		_, err := readChatBody(body)
		var pe *ProtocolError
		if !errors.As(err, &pe) || pe.Code != ProtoConflictingToolID {
			t.Fatalf("err=%v pe=%+v", err, pe)
		}
	})

	t.Run("stop finish with valid tool calls normalized when tools declared", func(t *testing.T) {
		body := "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"run_command\",\"arguments\":\"{\\\"command\\\":\\\"df\\\"}\"}}]},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, body)
		}))
		defer srv.Close()

		var warnCode string
		var warnDiag ProtocolDiag
		c := &Client{
			BaseURL: srv.URL,
			APIKey:  "k",
			Model:   "deepseek-v4-flash",
			OnWarning: func(code string, diag ProtocolDiag) {
				warnCode, warnDiag = code, diag
			},
		}
		tools := []Tool{{Name: "run_command", Parameters: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`)}}
		msg, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "disk?"}}, Tools: tools}, nil)
		if err != nil || msg.Finish != "tool_calls" || len(msg.ToolCalls) != 1 {
			t.Fatalf("msg=%+v err=%v", msg, err)
		}
		if warnCode != ProtoToolsWithStop || warnDiag.Model != "deepseek-v4-flash" || warnDiag.Finish != "stop" {
			t.Fatalf("warn=%q diag=%+v", warnCode, warnDiag)
		}

		// Without declared tools (such as probe), stop + tool calls must fail.
		_, err = c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "ping"}}}, nil)
		var pe *ProtocolError
		if !errors.As(err, &pe) || pe.Code != ProtoToolsWithStop {
			t.Fatalf("without tools: err=%v pe=%+v", err, pe)
		}
	})

	t.Run("stop finish with broken tool call still rejected", func(t *testing.T) {
		body := "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"run_command\",\"arguments\":\"{\\\"command\\\":\\\"secret-val\"}}]},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, body)
		}))
		defer srv.Close()
		c := &Client{BaseURL: srv.URL, APIKey: "k", Model: "m"}
		tools := []Tool{{Name: "run_command", Parameters: json.RawMessage(`{"type":"object","required":["command"]}`)}}
		_, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "q"}}, Tools: tools}, nil)
		var pe *ProtocolError
		if !errors.As(err, &pe) || pe.Code != ProtoToolCallInvalidArgs {
			t.Fatalf("err=%v pe=%+v", err, pe)
		}
		b, _ := json.Marshal(pe.Diag)
		if strings.Contains(string(b), "secret-val") {
			t.Fatalf("diag leaked argument content: %s", b)
		}
	})

	t.Run("empty arguments allowed only for tools without required parameters", func(t *testing.T) {
		tools := []Tool{
			{Name: "pane_output", Parameters: json.RawMessage(`{"type":"object","properties":{"lines":{"type":"integer"}},"required":[]}`)},
			{Name: "run_command", Parameters: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`)},
		}
		for name, tc := range map[string]struct {
			body     string
			wantCode string
			wantArgs string
		}{
			"no-required empty stream": {
				body:     "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"pane_output\",\"arguments\":\"\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n",
				wantArgs: "{}",
			},
			"no-required empty json": {
				body:     `{"choices":[{"message":{"tool_calls":[{"id":"call_1","function":{"name":"pane_output","arguments":""}}]},"finish_reason":"tool_calls"}]}`,
				wantArgs: "{}",
			},
			"no-required null still rejected": {
				body:     `{"choices":[{"message":{"tool_calls":[{"id":"call_1","function":{"name":"pane_output","arguments":"null"}}]},"finish_reason":"tool_calls"}]}`,
				wantCode: ProtoToolCallInvalidArgs,
			},
			"required empty rejected": {
				body:     "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"run_command\",\"arguments\":\"\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n",
				wantCode: ProtoToolCallEmptyArgs,
			},
		} {
			t.Run(name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					io.WriteString(w, tc.body)
				}))
				defer srv.Close()
				c := &Client{BaseURL: srv.URL, APIKey: "k", Model: "m"}
				msg, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "q"}}, Tools: tools}, nil)
				if tc.wantCode == "" {
					if err != nil || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Arguments != tc.wantArgs {
						t.Fatalf("msg=%+v err=%v", msg, err)
					}
					return
				}
				var pe *ProtocolError
				if !errors.As(err, &pe) || pe.Code != tc.wantCode {
					t.Fatalf("err=%v pe=%+v want=%s", err, pe, tc.wantCode)
				}
			})
		}
	})

	t.Run("length interrupting tool calls reports incomplete not protocol or token limit", func(t *testing.T) {
		body := "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"write_file\",\"arguments\":\"{\\\"path\\\":\\\"/tmp/a\"}}]},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n"
		_, err := readChatBody(body)
		if !errors.Is(err, ErrIncompleteResponse) || errors.Is(err, ErrProtocol) || errors.Is(err, ErrTokenLimit) {
			t.Fatalf("unexpected err=%v", err)
		}
	})

	t.Run("anthropic ping after message_stop ignored", func(t *testing.T) {
		body := strings.Join([]string{
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"ok"}}`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
			`data: {"type":"message_stop"}`,
			`data: {"type":"ping"}`,
		}, "\n\n") + "\n\n"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, body)
		}))
		defer srv.Close()
		c := &Client{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "claude"}
		msg, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "hi"}}}, nil)
		if err != nil || msg.Content != "ok" {
			t.Fatalf("msg=%+v err=%v", msg, err)
		}
	})
}
