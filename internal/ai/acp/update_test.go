package acp

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
)

func TestToolUpdatesKeepExecutionDetails(t *testing.T) {
	for _, tc := range []struct {
		name, raw, command, path, dir, output string
	}{
		{
			name:    "command start",
			raw:     `{"sessionUpdate":"tool_call","toolCallId":"1","title":"sshyard: remote_run","rawInput":{"command":"df -h","cwd":"/root"}}`,
			command: "df -h", dir: "/root",
		},
		{
			name: "file path without locations",
			raw:  `{"sessionUpdate":"tool_call","toolCallId":"2","title":"sshyard: remote_write_file","rawInput":{"path":"/root/.hushlogin","content":""}}`,
			path: "/root/.hushlogin",
		},
		{
			name:    "MCP arguments",
			raw:     `{"sessionUpdate":"tool_call","toolCallId":"3","title":"sshyard: remote_run","rawInput":{"arguments":{"command":["ls","folder with spaces"],"cwd":"/tmp"}}}`,
			command: QuoteCommand("ls", []string{"folder with spaces"}), dir: "/tmp",
		},
		{
			name:   "failure content",
			raw:    `{"sessionUpdate":"tool_call_update","toolCallId":"2","status":"failed","content":[{"type":"content","content":{"type":"text","text":"ssh: rejected: connect failed (open failed)"}}]}`,
			output: "ssh: rejected: connect failed (open failed)",
		},
		{
			name:   "MCP failure result",
			raw:    `{"sessionUpdate":"tool_call_update","toolCallId":"2","status":"failed","rawOutput":{"content":[{"type":"text","text":"permission denied"}],"isError":true}}`,
			output: "permission denied",
		},
		{
			name:   "Codex MCP result envelope",
			raw:    `{"sessionUpdate":"tool_call_update","toolCallId":"2","status":"failed","rawOutput":{"result":{"content":[{"type":"text","text":"ssh channel rejected"}],"isError":true},"error":null}}`,
			output: "ssh channel rejected",
		},
		{
			name:   "Claude MCP content array",
			raw:    `{"sessionUpdate":"tool_call_update","toolCallId":"2","status":"failed","rawOutput":[{"type":"text","text":"permission denied"},{"type":"text","text":"read only filesystem"}]}`,
			output: "permission denied\nread only filesystem",
		},
		{
			name:   "structured error",
			raw:    `{"sessionUpdate":"tool_call_update","toolCallId":"2","status":"failed","rawOutput":{"error":{"message":"connection lost"}}}`,
			output: "connection lost",
		},
		{
			name:   "content takes precedence over raw result",
			raw:    `{"sessionUpdate":"tool_call_update","toolCallId":"2","status":"completed","content":[{"type":"content","content":{"type":"text","text":"done"}}],"rawOutput":"done"}`,
			output: "done",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var update sdk.SessionUpdate
			if err := json.Unmarshal([]byte(tc.raw), &update); err != nil {
				t.Fatal(err)
			}
			u, ok := decodeUpdate(update)
			if !ok || u.Tool == nil {
				t.Fatalf("tool event lost: %+v", u)
			}
			path := ""
			if len(u.Tool.Paths) > 0 {
				path = u.Tool.Paths[0]
			}
			if u.Tool.Command != tc.command || path != tc.path || u.Tool.Dir != tc.dir || u.Tool.Output != tc.output {
				t.Fatalf("execution details: %+v", u.Tool)
			}
		})
	}
}

func TestToolOutputIsBounded(t *testing.T) {
	text := strings.Repeat("x", 1<<20) + "error at the end"
	v := toolFromUpdate(&sdk.SessionToolCallUpdate{RawOutput: text})
	if len(v.Output) > 1<<20 || !strings.HasSuffix(v.Output, "error at the end") {
		t.Fatalf("output bytes=%d, missing failure tail=%v", len(v.Output), !strings.HasSuffix(v.Output, "error at the end"))
	}
}
