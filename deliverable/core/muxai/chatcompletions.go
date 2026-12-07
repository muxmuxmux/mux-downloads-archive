package muxai

import (
	"context"
	"encoding/json"
	"sort"
)

// ChatCompletions streams from an OpenAI-compatible `POST /chat/completions` endpoint. Host
// instructions are the one system message; data reaches the model only in tool messages.
type ChatCompletions struct {
	Label    string
	Endpoint Endpoint
}

func (p *ChatCompletions) Name() string { return p.Label }

func chatMessages(instructions string, items []Item, omitSystem bool) []map[string]any {
	var msgs []map[string]any
	if instructions != "" && !omitSystem {
		msgs = append(msgs, map[string]any{"role": "system", "content": instructions})
	}
	wire := buildWire(items)
	for i := 0; i < len(wire); i++ {
		m := wire[i]
		switch m.role {
		case "user":
			msgs = append(msgs, map[string]any{"role": "user", "content": m.text})
		case "assistant":
			msgs = append(msgs, map[string]any{"role": "assistant", "content": m.text})
		case "call":
			// Consecutive calls form one assistant message.
			var calls []map[string]any
			for ; i < len(wire) && wire[i].role == "call"; i++ {
				calls = append(calls, map[string]any{"id": wire[i].callID, "type": "function",
					"function": map[string]any{"name": wire[i].tool, "arguments": wire[i].args}})
			}
			i--
			msgs = append(msgs, map[string]any{"role": "assistant", "content": nil, "tool_calls": calls})
		case "result":
			msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": m.callID, "content": m.output})
		case "attachment":
			// Only images reach Chat Completions as parts (AttachmentCaps).
			msgs = append(msgs, map[string]any{"role": "user", "content": []map[string]any{
				{"type": "text", "text": m.text},
				{"type": "image_url", "image_url": map[string]any{"url": m.attach.dataURL()}},
			}})
		}
	}
	return msgs
}

func (p *ChatCompletions) body(req Request) map[string]any {
	body := map[string]any{
		"model":          req.Model,
		"messages":       chatMessages(req.Instructions, req.Items, p.Endpoint.OmitSystemRole),
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if len(req.Tools) > 0 {
		var tools []map[string]any
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
				"name": t.Name, "description": t.Description, "parameters": nonEmptyJSON(t.Parameters)}})
		}
		body["tools"] = tools
		// No parallel_tool_calls: some OpenAI-compatible servers reject unknown fields, OpenAI
		// itself is reached through Responses, and models may still return several calls, which
		// the loop handles (mux-ai.md "Several calls in one response").
	}
	if req.MaxOutput > 0 {
		body["max_tokens"] = req.MaxOutput
	}
	return body
}

func (p *ChatCompletions) Stream(ctx context.Context, req Request, emit func(Event)) error {
	resp, err := p.Endpoint.post(ctx, "/chat/completions", p.body(req))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	type partial struct {
		id, name string
		args     []byte
	}
	calls := map[int]*partial{}
	var model string
	var usage Usage
	var finished bool
	var streamErr error
	err = readSSE(resp.Body, func(_, data string) bool {
		var chunk struct {
			Model   string `json:"model"`
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens        int `json:"prompt_tokens"`
				CompletionTokens    int `json:"completion_tokens"`
				TotalTokens         int `json:"total_tokens"`
				PromptTokensDetails struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				CompletionTokensDetails struct {
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
			} `json:"usage"`
			Error *struct {
				Code    any    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			return true
		}
		if chunk.Error != nil {
			b, _ := json.Marshal(map[string]any{"error": chunk.Error})
			streamErr = classify(200, b)
			return false
		}
		if chunk.Model != "" {
			model = chunk.Model
		}
		if chunk.Usage != nil {
			u := chunk.Usage
			usage = Usage{InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens, TotalTokens: u.TotalTokens,
				CachedTokens: u.PromptTokensDetails.CachedTokens, ReasoningTokens: u.CompletionTokensDetails.ReasoningTokens}
			if usage.reported() {
				usage = usage.withTotal()
			} else {
				usage = Usage{}
			}
		}
		for _, c := range chunk.Choices {
			if c.Delta.Content != "" {
				emit(Event{Type: EventTextDelta, Text: c.Delta.Content})
			}
			for _, tc := range c.Delta.ToolCalls {
				pc := calls[tc.Index]
				if pc == nil {
					pc = &partial{}
					calls[tc.Index] = pc
				}
				if tc.ID != "" {
					pc.id = tc.ID
				}
				pc.name += tc.Function.Name
				pc.args = append(pc.args, tc.Function.Arguments...)
			}
			if c.FinishReason != nil {
				finished = true
			}
		}
		return true
	})
	if streamErr != nil {
		return streamErr
	}
	if err != nil || !finished {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &ProviderError{Class: ErrUnavailable, Message: "the stream ended early"}
	}
	idx := make([]int, 0, len(calls))
	for i := range calls {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		pc := calls[i]
		emit(Event{Type: EventToolCall, CallID: pc.id, Tool: registryName(pc.name),
			Args: json.RawMessage(nonEmptyArgs(string(pc.args)))})
	}
	emit(Event{Type: EventDone, Model: model, Usage: usage})
	return nil
}
