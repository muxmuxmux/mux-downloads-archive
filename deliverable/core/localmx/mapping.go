package localmx

import (
	"encoding/json"
	"strings"

	"most/core/store"
)

// Mapped is what an incoming Matrix event becomes in the store.
type Mapped struct {
	Kind         string // item kind: "message", "call" or "pending"
	Summary      string // one-line text for lists
	RelatesTo    string // target event ID for edits, reactions and redactions
	RelationType string // "", "edit", "reaction" or "redaction"
	MediaURL     string // mxc URI of attached media, if any (an edit's: of its new content)
	ReplyTo      string // event ID this message replies to, if any
	// DontRenderEdited marks an edit that replaces content for a technical reason
	// (com.beeper.dont_render_edited): the message is not shown as edited.
	DontRenderEdited bool
}

// Texts of the placeholders mautrix-whatsapp bridges with its undecryptable marker (chat-networks.md
// "WhatsApp messages waiting for decryption").
const (
	PendingSummary = "Waiting for this message from WhatsApp"
	// PendingKeySummary is the Matrix connector's placeholder for a message whose room key has not
	// arrived (matrix.md "Messages waiting for their key").
	PendingKeySummary   = "Waiting for this message's key"
	ViewOnceSummary     = "View once message: open WhatsApp on your phone to see it"
	ViewOnceSentSummary = "View once message sent from another device"
)

type relatesTo struct {
	RelType   string `json:"rel_type"`
	EventID   string `json:"event_id"`
	Key       string `json:"key"`
	InReplyTo *struct {
		EventID string `json:"event_id"`
	} `json:"m.in_reply_to"`
	// IsFallingBack marks a thread message's m.in_reply_to as the fallback to the thread's latest
	// message rather than a real reply.
	IsFallingBack bool `json:"is_falling_back"`
}

type msgContent struct {
	MsgType  string `json:"msgtype"`
	Body     string `json:"body"`
	FileName string `json:"filename"`
	URL      string `json:"url"`
	File     *struct {
		URL string `json:"url"`
	} `json:"file"`
	RelatesTo  *relatesTo      `json:"m.relates_to"`
	NewContent json.RawMessage `json:"m.new_content"`
	Voice      json.RawMessage `json:"org.matrix.msc3245.voice"`
	Redacts    string          `json:"redacts"`
	// A Meta XMA or CTA card (Marketplace offers, shipping updates): mautrix-meta keeps its text in
	// these extra fields and puts a file name or the card's link in the body.
	CardTitle   string `json:"com.beeper.meta.full_post_title"`
	CardCaption string `json:"com.beeper.meta.caption_body_text"`
	// Undecryptable marks mautrix-whatsapp's placeholders: a message not decrypted yet, or a
	// view-once message that only the phone can open.
	Undecryptable bool `json:"fi.mau.whatsapp.undecryptable"`
	// KeyPending marks the Matrix connector's placeholders, whose room key has not arrived.
	KeyPending       bool `json:"io.most.undecryptable"`
	DontRenderEdited bool `json:"com.beeper.dont_render_edited"`
	Poll             *struct {
		Question struct {
			Text string `json:"org.matrix.msc1767.text"`
			Body string `json:"body"`
		} `json:"question"`
	} `json:"org.matrix.msc3381.poll.start"`
}

// MapEvent turns a Matrix event (as emitted by a bridgev2 connector) into an item, or reports that the
// event is not an item (state, receipts, message status, …). redacts is the event-level redaction target.
func MapEvent(evtType string, content []byte, redacts string) (Mapped, bool) {
	var c msgContent
	if len(content) > 0 {
		if err := json.Unmarshal(content, &c); err != nil {
			return Mapped{}, false
		}
	}
	m := Mapped{Kind: "message"}
	switch evtType {
	case "m.reaction":
		if c.RelatesTo == nil || c.RelatesTo.EventID == "" {
			return Mapped{}, false
		}
		m.RelationType, m.RelatesTo, m.Summary = "reaction", c.RelatesTo.EventID, c.RelatesTo.Key
		return m, true
	case "m.room.redaction":
		target := redacts
		if target == "" {
			target = c.Redacts
		}
		if target == "" {
			return Mapped{}, false
		}
		m.RelationType, m.RelatesTo = "redaction", target
		return m, true
	case "m.room.message", "m.sticker", CallEventType:
		if c.RelatesTo != nil && c.RelatesTo.RelType == "m.replace" && c.RelatesTo.EventID != "" {
			m.RelationType, m.RelatesTo, m.DontRenderEdited = "edit", c.RelatesTo.EventID, c.DontRenderEdited
			var nc msgContent
			if len(c.NewContent) > 0 && json.Unmarshal(c.NewContent, &nc) == nil {
				m.Summary, m.MediaURL = summarize(evtType, &nc), mediaURL(&nc)
				if store.PollOf(c.NewContent) != nil {
					m.Summary = pollSummary(c.NewContent)
				}
			} else {
				m.Summary = summarize(evtType, &c)
			}
			return m, true
		}
		if c.KeyPending {
			m.Kind, m.Summary = store.KindPending, PendingKeySummary
			return m, true
		}
		if c.Undecryptable {
			// The connector's notice text and its link are never shown (chat-networks.md "WhatsApp
			// messages waiting for decryption").
			m.Summary = placeholderSummary(c.Body)
			if m.Summary == PendingSummary {
				m.Kind = store.KindPending
			}
			return m, true
		}
		m.Summary = summarize(evtType, &c)
		if c.Poll != nil {
			m.Summary = pollSummary(content)
		}
		// A live location reads as one, not as the connector's note (location-sharing.md).
		if c.MsgType == "m.location" && store.LiveOf(content, 0) != nil {
			m.Summary = LiveSummary
		}
		if call := CallInfoOf(evtType, content); call != nil {
			m.Kind, m.Summary = "call", CallSummary(call, c.Body)
		}
		m.MediaURL = mediaURL(&c)
		if c.RelatesTo != nil && c.RelatesTo.InReplyTo != nil {
			m.ReplyTo = c.RelatesTo.InReplyTo.EventID
		}
		// A thread message without a real reply quotes the thread's first message, so a Slack
		// thread reads in its channel's timeline (chat-networks.md "Slack").
		if c.RelatesTo != nil && c.RelatesTo.RelType == "m.thread" && c.RelatesTo.EventID != "" &&
			(c.RelatesTo.IsFallingBack || m.ReplyTo == "") {
			m.ReplyTo = c.RelatesTo.EventID
		}
		return m, true
	case "org.matrix.msc3381.poll.start", "m.poll.start":
		// Meta sends each newer snapshot of a poll as an m.replace of its poll.start; it updates
		// the poll in place and is never a new item (chat-networks.md "Polls").
		if c.RelatesTo != nil && c.RelatesTo.RelType == "m.replace" && c.RelatesTo.EventID != "" {
			m.RelationType, m.RelatesTo, m.DontRenderEdited = "edit", c.RelatesTo.EventID, true
			m.Summary = pollSummary(content)
			return m, true
		}
		m.Summary = pollSummary(content)
		return m, true
	case "org.matrix.msc3381.poll.response", "m.poll.response":
		// A vote has no body; it counts toward its poll's results (chat-networks.md "Polls").
		if c.RelatesTo == nil || c.RelatesTo.EventID == "" {
			return Mapped{}, false
		}
		m.RelationType, m.RelatesTo = store.RelationVote, c.RelatesTo.EventID
		return m, true
	case "org.matrix.msc3381.poll.end", "m.poll.end":
		if c.RelatesTo == nil || c.RelatesTo.EventID == "" {
			return Mapped{}, false
		}
		m.RelationType, m.RelatesTo = store.RelationPollEnd, c.RelatesTo.EventID
		return m, true
	default:
		// Unknown timeline events with a text fallback still show up.
		if c.Body != "" && !strings.HasPrefix(evtType, "m.room.") && !strings.Contains(evtType, "message_send_status") {
			m.Summary = oneLine(c.Body)
			return m, true
		}
		return Mapped{}, false
	}
}

// pollSummary is a poll's one-line summary, "Poll: <question>", from its content or the edit's
// new content.
func pollSummary(content []byte) string {
	if p := store.PollOf(content); p != nil && p.Question != "" {
		return oneLine("Poll: " + p.Question)
	}
	var c msgContent
	_ = json.Unmarshal(content, &c)
	if len(c.NewContent) > 0 {
		_ = json.Unmarshal(c.NewContent, &c)
	}
	question, _, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(c.Body, "Poll: ")), "\n")
	return oneLine("Poll: " + question)
}

// LiveSummary is a live location's summary, whatever note the connector put in its body.
const LiveSummary = "Live location"

// NewContentOf is an edit's m.new_content, the content that replaces the message, or nil.
func NewContentOf(content []byte) json.RawMessage {
	var c struct {
		NewContent json.RawMessage `json:"m.new_content"`
	}
	if json.Unmarshal(content, &c) != nil || len(c.NewContent) == 0 || c.NewContent[0] != '{' {
		return nil
	}
	return c.NewContent
}

func mediaURL(c *msgContent) string {
	if c.URL == "" && c.File != nil {
		return c.File.URL
	}
	return c.URL
}

// placeholderSummary is the text of a mautrix-whatsapp placeholder. A view-once notice ("You received
// a view once message…", "You sent a view once message from another device.") is final; anything
// else with the marker is a message waiting for decryption.
func placeholderSummary(body string) string {
	lower := strings.ToLower(body)
	switch {
	case !strings.Contains(lower, "view once"):
		return PendingSummary
	case strings.HasPrefix(lower, "you sent"):
		return ViewOnceSentSummary
	default:
		return ViewOnceSummary
	}
}

func summarize(evtType string, c *msgContent) string {
	if card := CardText(c.CardTitle, c.CardCaption); card != "" {
		return card
	}
	caption := ""
	if c.FileName != "" && c.Body != c.FileName {
		caption = oneLine(c.Body)
	}
	withCaption := func(label string) string {
		if caption != "" {
			return label + ": " + caption
		}
		return label
	}
	if evtType == "m.sticker" {
		if c.Body != "" {
			return "Sticker " + oneLine(c.Body)
		}
		return "Sticker"
	}
	switch c.MsgType {
	case "m.emote":
		return "* " + oneLine(c.Body)
	case "m.image":
		return withCaption("Photo")
	case "m.video":
		return withCaption("Video")
	case "m.audio":
		if len(c.Voice) > 0 {
			return "Voice message"
		}
		return withCaption("Audio")
	case "m.file":
		name := c.FileName
		if name == "" {
			name = c.Body
		}
		return strings.TrimSpace("File: " + oneLine(name))
	case "m.location":
		// The body is the place's name or address when the sender gave one.
		if body := oneLine(c.Body); body != "" && body != "Location" && !strings.HasPrefix(body, "geo:") {
			return "Location: " + body
		}
		return withCaption("Location")
	default:
		return oneLine(c.Body)
	}
}

// CardText is the readable text of a Meta card: its title and its caption, or "" when it has none.
func CardText(title, caption string) string {
	title, caption = strings.TrimSpace(title), strings.TrimSpace(caption)
	switch {
	case title != "" && caption != "" && caption != title:
		return title + "\n" + caption
	case title != "":
		return title
	default:
		return caption
	}
}

// oneLine trims the text; list rows clip it to one line themselves.
func oneLine(s string) string {
	return strings.TrimSpace(s)
}
