package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// This file is the OpenAI Chat Completions format: POST {base}/chat/completions.

func (c *Client) maxTokens(req Request) int {
	if req.MaxTokens > 0 {
		return req.MaxTokens
	}
	return c.MaxTokens
}

func (c *Client) chatPayload(req Request) ([]byte, error) {
	body := map[string]any{
		"model":    req.Model,
		"messages": chatMessages(req.Messages),
		"stream":   true,
	}
	if c.Temperature != nil {
		body["temperature"] = *c.Temperature
	}
	if c.TopP != nil {
		body["top_p"] = *c.TopP
	}
	if n := c.maxTokens(req); n > 0 {
		if c.LegacyMaxTokens {
			body["max_tokens"] = n
		} else {
			body["max_completion_tokens"] = n
		}
	}
	if req.Effort != "" {
		body["reasoning_effort"] = req.Effort
	}
	if len(req.Tools) > 0 {
		body["tools"] = chatTools(req.Tools)
	}
	return json.Marshal(body)
}

type chatMsg struct {
	Role       string     `json:"role"`
	Content    any        `json:"content,omitempty"`
	ToolCalls  []chatCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type chatCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func chatMessages(in []Message) []chatMsg {
	in = leadSystem(in)
	out := make([]chatMsg, len(in))
	for i, m := range in {
		out[i] = chatMsg{Role: m.Role, ToolCallID: m.ToolCallID}
		switch {
		case len(m.Parts) > 0:
			out[i].Content = chatParts(m)
		case m.Content != "":
			out[i].Content = m.Content
		}
		for _, tc := range m.ToolCalls {
			w := chatCall{ID: tc.ID, Type: "function"}
			w.Function.Name = tc.Name
			w.Function.Arguments = tc.Arguments
			out[i].ToolCalls = append(out[i].ToolCalls, w)
		}
	}
	return out
}

// leadSystem joins the system messages into one and puts it first, as chat
// templates such as Qwen's reject a system message anywhere else.
func leadSystem(in []Message) []Message {
	var system []string
	out := make([]Message, 0, len(in))
	for _, m := range in {
		if m.Role != "system" {
			out = append(out, m)
			continue
		}
		if m.Content != "" {
			system = append(system, m.Content)
		}
	}
	if len(system) == 0 {
		return out
	}
	return append([]Message{{Role: "system", Content: strings.Join(system, "\n\n")}}, out...)
}

func chatParts(m Message) []map[string]any {
	var out []map[string]any
	if m.Content != "" {
		out = append(out, map[string]any{"type": "text", "text": m.Content})
	}
	for _, p := range m.Parts {
		if p.IsImage() {
			out = append(out, map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL(p)}})
			continue
		}
		out = append(out, map[string]any{"type": "file", "file": map[string]any{"filename": p.Name, "file_data": dataURL(p)}})
	}
	return out
}

func chatTools(in []Tool) []map[string]any {
	out := make([]map[string]any, len(in))
	for i, t := range in {
		fn := map[string]any{"name": t.Name}
		if t.Description != "" {
			fn["description"] = t.Description
		}
		if len(t.Parameters) > 0 {
			fn["parameters"] = json.RawMessage(t.Parameters)
		}
		out[i] = map[string]any{"type": "function", "function": fn}
	}
	return out
}

type chatChunk struct {
	Choices []struct {
		Delta *struct {
			Content   string `json:"content"`
			Reasoning string `json:"reasoning_content"`
			Reason    string `json:"reasoning"`
			ToolCalls []struct {
				Index    *int   `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type callAcc struct {
	id, name string
	args     strings.Builder
}

func (c *Client) readChat(br *bufioReader, emit func(Event)) (Message, error) {
	return c.readChatWith(br, emit, streamOpts{})
}

func (c *Client) readChatWith(br *bufioReader, emit func(Event), opts streamOpts) (Message, error) {
	if br.JSON {
		b, err := br.all()
		if err != nil {
			return Message{}, err
		}
		return c.decodeChatJSON(b, emit, opts)
	}
	var msg Message
	calls := map[int]*callAcc{}
	var order []int
	chunks := 0
	sawDelta := false
	lastIdx := -1
	nextAutoIdx := 0
	err := consumeSSE(br.Reader, func(data string) error {
		chunks++
		var ch chatChunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return fmt.Errorf("llm: stream: %w", err)
		}
		if ch.Error != nil && ch.Error.Message != "" {
			return c.streamError(ch.Error.Message)
		}
		if len(ch.Choices) == 0 {
			return nil
		}
		d := ch.Choices[0]
		hasDeltaContent := d.Delta != nil && (d.Delta.Content != "" || d.Delta.Reasoning != "" || d.Delta.Reason != "" || len(d.Delta.ToolCalls) > 0)
		if msg.Finish != "" {
			// Allow trailing metadata/usage chunks after finish_reason when
			// they add no new content, tool deltas, or conflicting finish.
			if !hasDeltaContent && (d.FinishReason == "" || d.FinishReason == msg.Finish) {
				return nil
			}
			return protocolErr(ProtoDataAfterCompletion, "data after completion", msgDiag(chunks, msg, topJSONKeys(data)))
		}
		if d.Delta == nil {
			// Some gateways omit delta (or send null) on the final chunk that
			// only carries finish_reason after earlier delta chunks.
			if sawDelta && d.FinishReason != "" {
				msg.Finish = d.FinishReason
				return nil
			}
			return protocolErr(ProtoMissingDelta, "choice has no delta", msgDiag(chunks, msg, topJSONKeys(data)))
		}
		sawDelta = true
		if d.FinishReason != "" {
			msg.Finish = d.FinishReason
		}
		think := d.Delta.Reasoning
		if think == "" {
			think = d.Delta.Reason
		}
		if d.Delta.Content != "" || think != "" {
			msg.Content += d.Delta.Content
			if emit != nil {
				emit(Event{Content: d.Delta.Content, Thinking: think})
			}
		}
		for _, tc := range d.Delta.ToolCalls {
			var idx int
			if tc.Index != nil {
				idx = *tc.Index
				if idx < 0 {
					return protocolErr(ProtoNegativeToolIndex, "negative tool index", msgDiag(chunks, msg, topJSONKeys(data)))
				}
				if idx >= nextAutoIdx {
					nextAutoIdx = idx + 1
				}
			} else if lastIdx < 0 {
				idx = nextAutoIdx
				nextAutoIdx++
			} else if cur := calls[lastIdx]; tc.ID != "" && cur != nil && cur.id != "" && cur.id != tc.ID {
				idx = nextAutoIdx
				nextAutoIdx++
			} else {
				idx = lastIdx
			}
			lastIdx = idx
			acc := calls[idx]
			if acc == nil {
				acc = &callAcc{}
				calls[idx] = acc
				order = append(order, idx)
			}
			if tc.ID != "" {
				if acc.id != "" && acc.id != tc.ID {
					return protocolErr(ProtoConflictingToolID, "conflicting tool id", msgDiag(chunks, msg, topJSONKeys(data)))
				}
				acc.id = tc.ID
			}
			if tc.Function.Name != "" {
				if acc.name != "" && acc.name != tc.Function.Name {
					return protocolErr(ProtoConflictingToolName, "conflicting tool name", msgDiag(chunks, msg, topJSONKeys(data)))
				}
				acc.name = tc.Function.Name
			}
			acc.args.WriteString(tc.Function.Arguments)
		}
		return nil
	})
	if err != nil {
		return Message{}, err
	}
	for _, i := range order {
		acc := calls[i]
		msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: acc.id, Name: acc.name, Arguments: acc.args.String()})
	}
	normalizeNoReqToolArgs(&msg, opts)
	if err := validateMessage(c, &msg, msgDiag(chunks, msg, nil), opts); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// normalizeNoReqToolArgs turns empty arguments into "{}" only for declared
// tools without required parameters on a complete turn, so models invoking
// parameterless tools (like pane_output) with "" succeed without relaxing
// validation for tools that require arguments.
func normalizeNoReqToolArgs(msg *Message, opts streamOpts) {
	if len(opts.noReqTools) == 0 || len(msg.ToolCalls) == 0 {
		return
	}
	if msg.Finish != "tool_calls" && !(msg.Finish == "stop" && opts.hasTools) {
		return
	}
	for i := range msg.ToolCalls {
		if strings.TrimSpace(msg.ToolCalls[i].Arguments) == "" && opts.noReqTools[strings.TrimSpace(msg.ToolCalls[i].Name)] {
			msg.ToolCalls[i].Arguments = "{}"
		}
	}
}

func (c *Client) decodeChatJSON(b []byte, emit func(Event), opts streamOpts) (Message, error) {
	var parsed struct {
		Choices []struct {
			Message *struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return Message{}, fmt.Errorf("llm: response: %w", err)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return Message{}, c.streamError(parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return Message{}, errors.New("llm: response has no choices")
	}
	ch := parsed.Choices[0]
	if ch.Message == nil {
		return Message{}, protocolErr(ProtoMissingMessage, "choice has no message", ProtocolDiag{JSONBody: true, Finish: ch.FinishReason, TopKeys: topJSONKeys(string(b))})
	}
	msg := Message{Content: ch.Message.Content, Finish: ch.FinishReason}
	for _, tc := range ch.Message.ToolCalls {
		msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
	}
	normalizeNoReqToolArgs(&msg, opts)
	if err := validateMessage(c, &msg, ProtocolDiag{JSONBody: true}, opts); err != nil {
		return Message{}, err
	}
	if emit != nil && msg.Content != "" {
		emit(Event{Content: msg.Content})
	}
	return msg, nil
}
