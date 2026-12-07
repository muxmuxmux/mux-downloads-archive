package muxai

import (
	"strings"
	"unicode"
)

// A turn's live state, shown in its reply bubble, the chat header and the hub row
// (mux-ai.md "Replies").
const (
	StateThinking = "thinking"
	StateTool     = "tool"
	StateTyping   = "typing"
	StateApproval = "approval"
	StateWorking  = "working"
	StateIdle     = "idle"
)

// TurnStatus is one change of a turn's live state. ItemID is the history ID the next reply text
// is stored under, or "" when idle. Tool and Args are set for StateTool; Args is the model's own text and is only
// for the host to resolve trusted metadata (a chat ID to its stored title), never for a label.
type TurnStatus struct {
	State  string
	ItemID string
	Tool   string
	Args   []byte
}

// StatusLabel is the text a state shows. chatTitle is the trusted title of the chat a chat-read
// tool reads, resolved by the host from the Store, or "".
func StatusLabel(state, tool, chatTitle string) string {
	switch state {
	case StateThinking:
		return "Thinking…"
	case StateTyping:
		return "Typing…"
	case StateApproval:
		return "Waiting for your approval"
	case StateWorking:
		return "Working…"
	case StateTool:
		return toolLabel(tool, chatTitle)
	}
	return ""
}

// ChatReadTool reports whether a tool reads one chat named by its chat_id, so its label may name
// that chat.
func ChatReadTool(tool string) bool {
	switch tool {
	case "mux.get_chat", "mux.list_messages", "mux.get_message", "mux.list_chat_members":
		return true
	}
	return false
}

func toolLabel(tool, chatTitle string) string {
	switch {
	case ChatReadTool(tool):
		if t := statusTitle(chatTitle); t != "" {
			return "Reading chat with " + t + "…"
		}
		return "Reading a chat…"
	case tool == "mux.search_email":
		return "Searching email…"
	case tool == "mux.get_email":
		return "Reading email…"
	case tool == "mux.search_chats" || tool == "mux.list_chats":
		return "Searching chats…"
	case tool == "mux.search_messages":
		return "Searching messages…"
	case tool == "mux.search_contacts" || tool == "mux.get_person" || tool == "mux.list_routes":
		return "Looking up contacts…"
	case tool == "mux.list_calendar_events" || tool == "mux.get_calendar_event" || tool == "mux.list_calendars":
		return "Checking your calendar…"
	case tool == "mux.search":
		return "Searching…"
	case tool == "mux.list_stories" || tool == "mux.get_story":
		return "Looking at stories…"
	case tool == "mux.list_drafts" || tool == "mux.get_draft" || tool == "mux.save_draft" || tool == "mux.delete_draft":
		return "Working on a draft…"
	case tool == "mux.propose_rule":
		return "Drafting a rule…"
	case tool == "mux.send_message" || tool == "mux.send_email" || tool == "mux.blast_send":
		return "Sending…"
	case tool == "mux.calendar_create":
		return "Adding to your calendar…"
	case tool == "mux.chat_action" || tool == "mux.message_action" || tool == "mux.blast_save":
		return "Updating a chat…"
	case strings.HasPrefix(tool, "phone.") || strings.HasPrefix(tool, "mac."):
		return "Using your device…"
	}
	return "Working…"
}

// statusTitle is a chat title fit for one status line: control characters and line breaks become
// spaces, runs of space collapse, and it is cut to 40 characters.
func statusTitle(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 40 {
		s = strings.TrimSpace(string(r[:39])) + "…"
	}
	return s
}
