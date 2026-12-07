package muxai

import (
	"context"
	"encoding/json"
)

// Responses streams from the OpenAI Responses API (`POST /responses`), used by the ChatGPT
// sign-in and OpenAI API keys. Requests are `stream:true, store:false` with no
// previous_response_id, so no provider-held context crosses accounts. Host instructions go in the
// top-level `instructions` field; the ChatGPT sign-in rejects system-role items.
type Responses struct {
	Label    string
	Endpoint Endpoint
}

func (p *Responses) Name() string { return p.Label }

func responsesInput(items []Item) []map[string]any {
	var in []map[string]any
	for _, m := range buildWire(items) {
		switch m.role {
		case "user":
			in = append(in, map[string]any{"type": "message", "role": "user",
				"content": []map[string]any{{"type": "input_text", "text": m.text}}})
		case "assistant":
			in = append(in, map[string]any{"type": "message", "role": "assistant",
				"content": []map[string]any{{"type": "output_text", "text": m.text}}})
		case "call":
			in = append(in, map[string]any{"type": "function_call", "call_id": m.callID,
				"name": m.tool, "arguments": m.args})
		case "result":
			in = append(in, map[string]any{"type": "function_call_output", "call_id": m.callID,
				"output": m.output})
		case "attachment":
			part := map[string]any{"type": "input_image", "image_url": m.attach.dataURL(), "detail": "auto"}
			if !m.attach.image {
				part = map[string]any{"type": "input_file", "filename": m.attach.name, "file_data": m.attach.dataURL()}
			}
			in = append(in, map[string]any{"type": "message", "role": "user",
				"content": []map[string]any{{"type": "input_text", "text": m.text}, part}})
		}
	}
	return in
}

func (p *Responses) body(req Request) map[string]any {
	body := map[string]any{
		"model":        req.Model,
		"input":        responsesInput(req.Items),
		"instructions": req.Instructions,
		"stream":       true,
		"store":        false,
	}
	if len(req.Tools) > 0 {
		var tools []map[string]any
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{"type": "function", "name": t.Name,
				"description": t.Description, "parameters": nonEmptyJSON(t.Parameters), "strict": false})
		}
		body["tools"] = tools
		// One response may carry several calls; the loop runs plain reads among them concurrently
		// (mux-ai.md "Several calls in one response").
		body["parallel_tool_calls"] = true
	}
	if req.MaxOutput > 0 && !p.Endpoint.SubscriptionPreview {
		body["max_output_tokens"] = req.MaxOutput
	}
	return body
}

func (p *Responses) Stream(ctx context.Context, req Request, emit func(Event)) error {
	resp, err := p.Endpoint.post(ctx, "/responses", p.body(req))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var done bool
	var streamErr error
	err = readSSE(resp.Body, func(event, data string) bool {
		var ev struct {
			Type  string `json:"type"`
			Delta string `json:"delta"`
			Item  struct {
				Type      string `json:"type"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"item"`
			Response struct {
				Model string         `json:"model"`
				Usage responsesUsage `json:"usage"`
				Error *struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			} `json:"response"`
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			return true
		}
		if ev.Type == "" {
			ev.Type = event
		}
		switch ev.Type {
		case "response.output_text.delta":
			emit(Event{Type: EventTextDelta, Text: ev.Delta})
		case "response.output_item.done":
			if ev.Item.Type == "function_call" {
				emit(Event{Type: EventToolCall, CallID: ev.Item.CallID, Tool: registryName(ev.Item.Name),
					Args: json.RawMessage(nonEmptyArgs(ev.Item.Arguments))})
			}
		case "response.incomplete":
			streamErr = &ProviderError{Class: ErrBadRequest, Code: "incomplete", Message: "the reply was cut short"}
			return false
		case "response.completed":
			emit(Event{Type: EventDone, Model: ev.Response.Model, Usage: ev.Response.Usage.usage()})
			done = true
			return false
		case "response.failed":
			code, msg := "", "the response failed"
			if ev.Response.Error != nil {
				code, msg = ev.Response.Error.Code, ev.Response.Error.Message
			}
			streamErr = classifyStream(code, msg)
			return false
		case "error":
			streamErr = classifyStream(ev.Code, ev.Message)
			return false
		}
		return true
	})
	if streamErr != nil {
		return streamErr
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &ProviderError{Class: ErrUnavailable, Message: "the stream was interrupted"}
	}
	if !done {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &ProviderError{Class: ErrUnavailable, Message: "the stream ended early"}
	}
	return nil
}

func classifyStream(code, msg string) error {
	b, _ := json.Marshal(map[string]any{"error": map[string]string{"code": code, "message": msg}})
	return classify(200, b)
}

func nonEmptyArgs(s string) string {
	if s == "" {
		return "{}"
	}
	return s
}

// responsesUsage is the Responses API's usage object.
type responsesUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func (u responsesUsage) usage() Usage {
	out := Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, TotalTokens: u.TotalTokens,
		CachedTokens: u.InputTokensDetails.CachedTokens, ReasoningTokens: u.OutputTokensDetails.ReasoningTokens}
	if !out.reported() {
		return Usage{}
	}
	return out.withTotal()
}
