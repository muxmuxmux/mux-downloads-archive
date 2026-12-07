// Package muxai runs the mux assistant agent loop inside Core (mux-ai.md).
//
// The Store's conversation history is the only state. The loop builds each model request from
// history items, streams the reply, runs tool calls through private in-process registries, yields
// on approvals and compacts old history into in-history summaries. Provider adapters translate the
// provider-neutral items below into OpenAI Responses or Chat Completions requests.
package muxai

import "encoding/json"

// Trust records where an item's text came from. Only TrustUserInstruction is ever treated as an
// instruction; every other value is data or model output and never grants a tool, write or rule.
type Trust string

const (
	// TrustUserInstruction marks a composer submit in the mux assistant conversation, recorded by the
	// host from a verified local user action.
	TrustUserInstruction Trust = "user_instruction"
	// TrustQuotedData marks text the user pasted or attached and chose to mark as quoted data.
	TrustQuotedData Trust = "quoted_data"
	// TrustUntrustedData marks every external record: mail, messages from any network (the
	// user's own words elsewhere included), calendar text, stories, device input and tool output.
	TrustUntrustedData Trust = "untrusted_data"
	// TrustModelOutput marks assistant replies.
	TrustModelOutput Trust = "model_output"
	// TrustModelSummary marks compaction entries.
	TrustModelSummary Trust = "model_summary"
	// TrustHostCard marks cards the host posts (rule runs, approvals, usage limits).
	TrustHostCard Trust = "host_card"
)

// Kind is the type of a history item.
type Kind string

const (
	KindUser       Kind = "user"
	KindAssistant  Kind = "assistant"
	KindToolCall   Kind = "tool_call"
	KindToolResult Kind = "tool_result"
	KindCompaction Kind = "compaction"
	KindCard       Kind = "card"
)

// Item is one provider-neutral history entry. The Store keeps them in conversation order.
type Item struct {
	ID    string `json:"id"`
	Kind  Kind   `json:"kind"`
	Trust Trust  `json:"trust"`
	Text  string `json:"text,omitempty"`

	// Tool calls and results.
	CallID    string          `json:"call_id,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	Args      json.RawMessage `json:"args,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Synthetic bool            `json:"synthetic,omitempty"`

	// Attribution for model-written items: the account and the model the provider reports.
	// ModelWithheld is set when the provider does not name the serving model.
	AccountID     string `json:"account_id,omitempty"`
	Provider      string `json:"provider,omitempty"`
	Model         string `json:"model,omitempty"`
	ModelWithheld bool   `json:"model_withheld,omitempty"`

	// Compaction entries: the last item they replace in the model payload, and the item and
	// record references the summary covers and cites.
	CoversTo string   `json:"covers_to,omitempty"`
	Sources  []string `json:"sources,omitempty"`
	Invalid  bool     `json:"invalid,omitempty"`

	// Usage is the token use the provider reported for the model call that wrote this item: on
	// an assistant reply, or on the first tool call of a call that wrote no text.
	Usage *Usage `json:"usage,omitempty"`

	// Attachment is a file, photo or location the user attached, on a quoted-data user item
	// (mux-ai.md "Attachments").
	Attachment *Attachment `json:"attachment,omitempty"`

	// Hidden items stay in the Store but never reach a model payload (deleted, hidden or
	// out-of-grant messages, restricted tool values).
	Hidden bool `json:"hidden,omitempty"`
}

// Usage is the token use a provider reports for one model call. Cached and reasoning tokens are
// zero when the provider does not report them.
type Usage struct {
	InputTokens     int `json:"input_tokens"`
	OutputTokens    int `json:"output_tokens"`
	TotalTokens     int `json:"total_tokens,omitempty"`
	CachedTokens    int `json:"cached_tokens,omitempty"`
	ReasoningTokens int `json:"reasoning_tokens,omitempty"`
}

func (u *Usage) add(o Usage) {
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
	u.TotalTokens += o.TotalTokens
	u.CachedTokens += o.CachedTokens
	u.ReasoningTokens += o.ReasoningTokens
}

// reported reports whether the provider sent any usage.
func (u Usage) reported() bool {
	return u.InputTokens != 0 || u.OutputTokens != 0 || u.TotalTokens != 0
}

// withTotal fills TotalTokens from input and output when the provider left it out.
func (u Usage) withTotal() Usage {
	if u.TotalTokens == 0 {
		u.TotalTokens = u.InputTokens + u.OutputTokens
	}
	return u
}
