package muxai

import (
	"encoding/json"
	"strings"
)

// Wire names: OpenAI function names allow only [A-Za-z0-9_-], so the registry's dotted names map
// one-to-one onto double-underscore names ("mux.search_chats" <-> "mux__search_chats").

func wireName(name string) string  { return strings.ReplaceAll(name, ".", "__") }
func registryName(w string) string { return strings.ReplaceAll(w, "__", ".") }

// Host-generated pseudo tools. History items that are data but have no model-issued call (a
// compaction summary, a host card, quoted data the user attached) are sent as a completed call
// and result pair, so they always reach the model in a tool-result role and never as user or
// system text.
const (
	pseudoSummary = "mux.history_summary"
	pseudoCard    = "mux.host_card"
	pseudoQuoted  = "mux.quoted_data"
	// pseudoAttachment carries an attachment's extracted text, location or unreadable note.
	pseudoAttachment = "mux.attachment"
)

// wireMessage is the provider-neutral payload the adapters translate.
type wireMessage struct {
	role   string // user, assistant, call, result, attachment
	text   string
	callID string
	tool   string
	args   string
	output string
	// attach is the image or file part of an attachment message; text holds its envelope.
	attach *wireAttachment
}

// dataEnvelope is how every non-instruction text reaches the model. JSON encoding escapes quotes,
// markup and control characters, so data cannot close the envelope or pose as another role.
type dataEnvelope struct {
	Trust   Trust           `json:"trust"`
	Kind    string          `json:"kind,omitempty"`
	Text    string          `json:"text,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	Sources []string        `json:"sources,omitempty"`
	Model   string          `json:"written_by_model,omitempty"`
	Error   bool            `json:"error,omitempty"`
}

func envelope(e dataEnvelope) string {
	b, _ := json.Marshal(e)
	return string(b)
}

// buildWire turns payload items into wire messages. Only TrustUserInstruction user items become
// user-role text. A user item with any other trust is quoted data.
func buildWire(items []Item) []wireMessage {
	var out []wireMessage
	for _, it := range items {
		switch it.Kind {
		case KindUser:
			if it.Attachment != nil && it.Trust != TrustUserInstruction {
				out = append(out, attachmentWire(it)...)
				continue
			}
			if it.Trust == TrustUserInstruction {
				out = append(out, wireMessage{role: "user", text: it.Text})
				continue
			}
			out = append(out, pseudoPair(it.ID, pseudoQuoted, envelope(dataEnvelope{
				Trust: TrustQuotedData, Kind: "quoted", Text: it.Text}))...)
		case KindAssistant:
			if it.Text != "" {
				out = append(out, wireMessage{role: "assistant", text: it.Text})
			}
		case KindToolCall:
			out = append(out, wireMessage{role: "call", callID: it.CallID, tool: wireName(it.Tool),
				args: string(nonEmptyJSON(it.Args))})
		case KindToolResult:
			out = append(out, wireMessage{role: "result", callID: it.CallID, output: envelope(dataEnvelope{
				Trust: TrustUntrustedData, Kind: "tool_result", Data: nonEmptyJSON(it.Result), Error: it.IsError})})
		case KindCompaction:
			out = append(out, pseudoPair(it.ID, pseudoSummary, envelope(dataEnvelope{
				Trust: TrustModelSummary, Kind: "history_summary", Text: it.Text, Sources: it.Sources,
				Model: it.Model}))...)
		case KindCard:
			out = append(out, pseudoPair(it.ID, pseudoCard, envelope(dataEnvelope{
				Trust: cardTrust(it), Kind: "card", Text: it.Text, Data: it.Result}))...)
		}
	}
	return out
}

func pseudoPair(id, tool, output string) []wireMessage {
	callID := "host_" + id
	return []wireMessage{
		{role: "call", callID: callID, tool: wireName(tool), args: "{}"},
		{role: "result", callID: callID, output: output},
	}
}

func nonEmptyJSON(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("{}")
	}
	return b
}

func cardTrust(it Item) Trust {
	if it.Trust == "" || it.Trust == TrustUserInstruction {
		return TrustHostCard
	}
	return it.Trust
}
