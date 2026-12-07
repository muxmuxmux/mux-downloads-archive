package muxfollowup

import (
	"context"
	"encoding/json"
	"slices"
	"sync"

	"most/core/muxai"
)

// ToolNeedsTap is the host tool a follow-up's background run calls when its instruction needs an
// action that needs the user's approval. A background turn can show no approval card, so the run
// does nothing and the chat tells the user plainly what needs their tap (mux-ai.md "Running").
const ToolNeedsTap = "mux.needs_tap"

// tapActions are the action kinds the model may name, with the host's words for them. The card
// never quotes the model.
var tapActions = map[string]string{
	"send_message": "send a message",
	"send_email":   "send or reply to an email",
	"draft":        "save a draft",
	"chat_action":  "archive, react to or set a reminder on a chat",
	"calendar":     "change your calendar",
	"contacts":     "change your contacts",
	"delete":       "delete something",
	"device":       "use a phone or Mac tool",
	"settings":     "change a setting or a rule",
	"followup":     "change your scheduled follow-ups",
	"other_change": "make a change",
}

// TapActions lists the action kinds in a stable order.
func TapActions() []string {
	out := make([]string, 0, len(tapActions))
	for k := range tapActions {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// TapPhrase is the host's words for an action kind.
func TapPhrase(action string) string {
	if p, ok := tapActions[action]; ok {
		return p
	}
	return tapActions["other_change"]
}

// TapCardText is the needs-tap card's text.
func TapCardText(action string) string {
	return "This needs your tap: mux wanted to " + TapPhrase(action) + ". Nothing was done. Reply here to ask for it."
}

// TapRegistry is an in-process registry with the one host tool ToolNeedsTap, for a follow-up's
// run. It records which action kinds the run wanted; it has no other effect.
type TapRegistry struct {
	mu     sync.Mutex
	wanted []string
}

func tapSchema() json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"action"},
		"properties": map[string]any{"action": map[string]any{"enum": TapActions()}},
	})
	return b
}

// List offers ToolNeedsTap as a read: it changes nothing outside this run.
func (r *TapRegistry) List(context.Context, muxai.Principal) ([]muxai.ToolDescriptor, error) {
	return []muxai.ToolDescriptor{{Name: ToolNeedsTap, Class: muxai.ClassRead, Sequential: true, Schema: tapSchema(),
		Description: "Call this when the user's instruction needs an action you have no tool for in this " +
			"scheduled run, such as sending, drafting or changing something. Name the kind of action; the user " +
			"is told in the chat and can ask for it. Nothing is done."}}, nil
}

// Invoke records the wanted action kind.
func (r *TapRegistry) Invoke(_ context.Context, _ muxai.Principal, name string, args json.RawMessage, _ *muxai.ApprovalRef) (muxai.ToolResult, error) {
	if name != ToolNeedsTap {
		return muxai.ToolResult{ErrorClass: "not_found"}, nil
	}
	var in struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(args, &in)
	if _, ok := tapActions[in.Action]; !ok {
		in.Action = "other_change"
	}
	r.mu.Lock()
	if !slices.Contains(r.wanted, in.Action) {
		r.wanted = append(r.wanted, in.Action)
	}
	r.mu.Unlock()
	b, _ := json.Marshal(map[string]string{"status": "noted",
		"message": "Nothing was done. The user is told in the chat that this needs their tap."})
	return muxai.ToolResult{Data: b}, nil
}

// Wanted returns the action kinds the run asked the user's tap for, in order.
func (r *TapRegistry) Wanted() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.wanted)
}
