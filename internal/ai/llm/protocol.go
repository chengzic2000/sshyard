package llm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Fixed, local protocol error codes. Only these safe enum values are exposed to
// the UI; provider payloads and credentials never enter Code or Diag.
const (
	ProtoMissingDelta          = "missing_delta"
	ProtoMissingMessage        = "missing_message"
	ProtoDataAfterCompletion   = "data_after_completion"
	ProtoToolsWithStop         = "tools_with_stop"
	ProtoNoCompletedTools      = "no_completed_tools"
	ProtoNegativeToolIndex     = "negative_tool_index"
	ProtoConflictingToolID     = "conflicting_tool_id"
	ProtoConflictingToolName   = "conflicting_tool_name"
	ProtoToolCallMissingID     = "tool_call_missing_id"
	ProtoToolCallMissingName   = "tool_call_missing_name"
	ProtoToolCallDuplicateID   = "tool_call_duplicate_id"
	ProtoToolCallEmptyArgs     = "tool_call_empty_args"
	ProtoToolCallInvalidArgs   = "tool_call_invalid_args"
	ProtoBadContentBlock       = "bad_content_block"
	ProtoDeltaWithoutBlock     = "delta_without_block"
	ProtoCompletionWithoutResp = "completion_without_response"
	ProtoInvalidDecisionJSON   = "invalid_decision_json"
	ProtoMissingDecisionAnswer = "missing_decision_answer"
	ProtoUnknownDecisionChoice = "unknown_decision_choice"
	ProtoInvalidDecisionProb   = "invalid_decision_probability"
)

// ToolCallDiag is safe structural metadata about one decoded tool call for
// local diagnostic logs. It never contains raw argument contents.
type ToolCallDiag struct {
	Index         int    `json:"index"`
	HasID         bool   `json:"has_id"`
	Name          string `json:"name,omitempty"`
	ArgsBytes     int    `json:"args_bytes"`
	ArgsShape     string `json:"args_shape,omitempty"`
	ArgsValidJSON bool   `json:"args_valid_json"`
	JSONErrOffset int64  `json:"json_err_offset,omitempty"`
}

// ProtocolDiag is safe structural context attached to a ProtocolError or
// protocol compatibility warning for local logs. It never holds keys, prompts,
// response text, or tool argument contents.
type ProtocolDiag struct {
	Format       string         `json:"format,omitempty"`
	Model        string         `json:"model,omitempty"`
	HTTPStatus   int            `json:"http_status,omitempty"`
	ContentType  string         `json:"content_type,omitempty"`
	JSONBody     bool           `json:"json_body,omitempty"`
	Chunks       int            `json:"chunks,omitempty"`
	Finish       string         `json:"finish,omitempty"`
	EventType    string         `json:"event_type,omitempty"`
	TopKeys      []string       `json:"top_keys,omitempty"`
	ContentBytes int            `json:"content_bytes,omitempty"`
	ToolCalls    []ToolCallDiag `json:"tool_calls,omitempty"`
}

// ProtocolError wraps ErrProtocol with a fixed local code and redacted
// structural diagnostics.
type ProtocolError struct {
	Code   string
	Reason string
	Diag   ProtocolDiag
}

func (e *ProtocolError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("%s: %s", ErrProtocol, e.Reason)
	}
	if e.Code != "" {
		return fmt.Sprintf("%s: %s", ErrProtocol, e.Code)
	}
	return ErrProtocol.Error()
}

func (e *ProtocolError) Unwrap() error { return ErrProtocol }

func protocolErr(code, reason string, diag ProtocolDiag) error {
	return &ProtocolError{Code: code, Reason: reason, Diag: diag}
}

func enrichProtocolErr(err error, format, model string, status int, contentType string, jsonBody bool) error {
	var pe *ProtocolError
	if !errors.As(err, &pe) {
		return err
	}
	if pe.Diag.Format == "" {
		pe.Diag.Format = format
	}
	if pe.Diag.Model == "" {
		pe.Diag.Model = model
	}
	if pe.Diag.HTTPStatus == 0 {
		pe.Diag.HTTPStatus = status
	}
	if pe.Diag.ContentType == "" {
		pe.Diag.ContentType = sanitizeContentType(contentType)
	}
	pe.Diag.JSONBody = pe.Diag.JSONBody || jsonBody
	return err
}

func sanitizeContentType(ct string) string {
	ct = strings.TrimSpace(ct)
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	if len(ct) > 64 {
		ct = ct[:64]
	}
	return ct
}

// topJSONKeys extracts sorted top-level field names of one JSON object for
// safe structural diagnostics without keeping any field values.
func topJSONKeys(raw string) []string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &obj); err != nil || len(obj) == 0 {
		return nil
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		if len(k) > 32 {
			k = k[:32]
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 16 {
		keys = keys[:16]
	}
	return keys
}

func toolCallDiags(calls []ToolCall) []ToolCallDiag {
	if len(calls) == 0 {
		return nil
	}
	out := make([]ToolCallDiag, 0, len(calls))
	for i, tc := range calls {
		raw := bytes.TrimSpace([]byte(tc.Arguments))
		valid := len(raw) > 0 && json.Valid(raw)
		var offset int64
		if len(raw) > 0 && !valid {
			var v any
			var syn *json.SyntaxError
			if err := json.Unmarshal(raw, &v); errors.As(err, &syn) {
				offset = syn.Offset
			}
		}
		name := strings.TrimSpace(tc.Name)
		if len(name) > 64 {
			name = name[:64]
		}
		out = append(out, ToolCallDiag{
			Index:         i,
			HasID:         strings.TrimSpace(tc.ID) != "",
			Name:          name,
			ArgsBytes:     len(tc.Arguments),
			ArgsShape:     argsShape(raw),
			ArgsValidJSON: valid,
			JSONErrOffset: offset,
		})
	}
	return out
}

func argsShape(trimmed []byte) string {
	if len(trimmed) == 0 {
		return "empty"
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return "null"
	}
	switch trimmed[0] {
	case '{':
		return "object"
	case '[':
		return "array"
	case '"':
		return "string"
	default:
		return "other"
	}
}

func msgDiag(chunks int, msg Message, topKeys []string) ProtocolDiag {
	return ProtocolDiag{
		Chunks:       chunks,
		Finish:       msg.Finish,
		TopKeys:      topKeys,
		ContentBytes: len(msg.Content),
		ToolCalls:    toolCallDiags(msg.ToolCalls),
	}
}

// noRequiredTools reports declared tools whose JSON schema has no required
// properties (such as pane_output).
func noRequiredTools(tools []Tool) map[string]bool {
	if len(tools) == 0 {
		return nil
	}
	out := map[string]bool{}
	for _, t := range tools {
		if strings.TrimSpace(t.Name) == "" {
			continue
		}
		if len(bytes.TrimSpace(t.Parameters)) == 0 {
			out[t.Name] = true
			continue
		}
		var schema struct {
			Required []string `json:"required"`
		}
		if json.Unmarshal(t.Parameters, &schema) == nil && len(schema.Required) == 0 {
			out[t.Name] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type streamOpts struct {
	hasTools   bool
	noReqTools map[string]bool
	model      string
	status     int
	ctype      string
}

func (c *Client) warn(code string, diag ProtocolDiag) {
	if c == nil || c.OnWarning == nil {
		return
	}
	if diag.Format == "" {
		diag.Format = c.format()
	}
	c.OnWarning(code, diag)
}
