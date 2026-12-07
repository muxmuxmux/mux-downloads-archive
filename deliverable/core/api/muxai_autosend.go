package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"

	"most/core/muxai"
	"most/core/store"
	tb "most/core/toolbroker"
)

// The log of sends a background turn makes without the user's tap (mux-ai.md "Sending from
// background turns"): one host card in the mux chat per attempted send, with the chat and network
// from mux's own data, never from the model's text.

const (
	cardAutoSent      = "auto_sent"
	cardAutoNotSent   = "auto_not_sent"
	cardAutoUncertain = "auto_uncertain"
	cardAutoNeedsTap  = "auto_needs_tap"

	autoSentExcerpt = 120
)

// bgSendTools are the tools whose calls the log follows.
var bgSendTools = map[string]bool{"mux.send_message": true, "mux.send_email": true}

// bgSendLog wraps a background turn's Mux registry. After each send call it posts the outcome in
// the mux chat, and it refuses another send to a destination whose earlier send may not have
// finished, so an uncertain send is never repeated.
type bgSendLog struct {
	c     *Core
	h     *muxai.History
	inner muxai.Registry
	// source names the run in the card's data: "rule" or "followup".
	source, sourceID string

	mu        sync.Mutex
	uncertain map[string]bool
	logged    int // cards posted for send calls
}

func (l *bgSendLog) List(ctx context.Context, p muxai.Principal) ([]muxai.ToolDescriptor, error) {
	return l.inner.List(ctx, p)
}

func (l *bgSendLog) Invoke(ctx context.Context, p muxai.Principal, name string, args json.RawMessage, a *muxai.ApprovalRef) (muxai.ToolResult, error) {
	if !bgSendTools[name] {
		return l.inner.Invoke(ctx, p, name, args, a)
	}
	dest := l.c.bgSendDest(ctx, name, args)
	l.mu.Lock()
	again := l.uncertain[dest.key]
	l.mu.Unlock()
	if again {
		b, _ := json.Marshal(map[string]string{"status": "not_sent",
			"message": "An earlier send to this chat may not have finished. mux never sends it again; the user checks the chat."})
		return muxai.ToolResult{Data: b, ErrorClass: string(tb.ErrDenied)}, nil
	}
	r, err := l.inner.Invoke(ctx, p, name, args, a)
	out := bgSendOutcome(r, err)
	if out == outcomeUncertain {
		l.mu.Lock()
		if l.uncertain == nil {
			l.uncertain = map[string]bool{}
		}
		l.uncertain[dest.key] = true
		l.mu.Unlock()
	}
	var in struct {
		Body string `json:"body"`
	}
	_ = json.Unmarshal(args, &in)
	l.post(context.WithoutCancel(ctx), dest, out, r, in.Body)
	if err != nil {
		// The call's effect is unknown; the loop records it as such and never repeats it.
		return muxai.ToolResult{ErrorClass: "unknown_outcome"}, nil
	}
	return r, nil
}

// Logged reports how many send cards the run posted.
func (l *bgSendLog) Logged() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.logged
}

type bgOutcome int

const (
	outcomeSent bgOutcome = iota
	outcomeNotSent
	outcomeUncertain
	outcomeNeedsTap
)

// bgSendOutcome classifies a send call's result. Anything that may have reached the network
// without a confirmed result is uncertain.
func bgSendOutcome(r muxai.ToolResult, err error) bgOutcome {
	if err != nil {
		return outcomeUncertain
	}
	switch tb.ErrorClass(r.ErrorClass) {
	case "":
		return outcomeSent
	case tb.ErrApprovalRequired, "not_permitted":
		return outcomeNeedsTap
	case tb.ErrInternal, tb.ErrTimeout, tb.ErrCancelled, "unknown_outcome":
		return outcomeUncertain
	}
	return outcomeNotSent
}

// bgDest is a send's destination as mux knows it.
type bgDest struct {
	key     string // stable per destination within a run
	convID  int64
	title   string
	network string
}

// bgSendDest resolves where a send call goes from the Store: the chat's title and network, never
// the model's text. A new email has no chat yet and is named by its recipients.
func (c *Core) bgSendDest(ctx context.Context, tool string, args json.RawMessage) bgDest {
	var in struct {
		RouteRef  string   `json:"route_ref"`
		AccountID string   `json:"account_id"`
		To        []string `json:"to"`
		ReplyToID string   `json:"reply_to_id"`
	}
	_ = json.Unmarshal(args, &in)
	var conv *store.Conversation
	switch tool {
	case "mux.send_message":
		if id, err := strconv.ParseInt(strings.TrimPrefix(in.RouteRef, "chat:"), 10, 64); err == nil {
			conv, _ = c.reads.GetConversation(ctx, id)
		}
	case "mux.send_email":
		if id, err := strconv.ParseInt(in.ReplyToID, 10, 64); err == nil {
			if it, err := c.reads.GetItem(ctx, id); err == nil && it != nil {
				conv, _ = c.reads.GetConversation(ctx, it.ConversationID)
			}
		}
	}
	if conv != nil {
		title := strings.TrimSpace(conv.Title)
		if title == "" {
			title = "a chat"
		}
		return bgDest{key: "conv:" + idStr(conv.ID), convID: conv.ID, title: title, network: conv.Network}
	}
	d := bgDest{key: "unknown:" + tool, title: "a chat"}
	if tool == "mux.send_email" {
		if a, err := c.reads.GetAccount(ctx, in.AccountID); err == nil && a != nil {
			d.network = a.Network
		}
		if to, err := cleanAddresses(in.To); err == nil && len(to) > 0 {
			d.title = strings.Join(to, ", ")
			d.key = "email:" + d.title
		} else {
			d.title = "an email"
		}
	}
	return d
}

// autoSentText is the card for a send that ran.
func autoSentText(title, network, body string) string {
	excerpt, cut := clip(strings.Join(strings.Fields(body), " "), autoSentExcerpt)
	if cut {
		excerpt += "…"
	}
	return "Sent to " + title + " on " + networkDisplayName(network) + ": " + excerpt
}

// autoNotSentText is the card for a send that was refused or over a limit.
func autoNotSentText(title, reason string) string { return "Not sent to " + title + ": " + reason }

// autoUncertainText is the card for a send whose outcome is unknown.
func autoUncertainText(title string) string {
	return "Sending to " + title + " may not have finished. Check the chat before sending again."
}

// autoNeedsTapText is the card for a send that needs the user's tap.
func autoNeedsTapText(title string) string {
	return "This needs your tap: mux wanted to send a message to " + title + ". Nothing was done. Reply here to ask for it."
}

// notSentReason is the host's words for a refused send.
func notSentReason(r muxai.ToolResult) string {
	switch tb.ErrorClass(r.ErrorClass) {
	case tb.ErrRateLimited:
		if m := strings.TrimSpace(r.ErrorMessage); m != "" {
			return "the limit for sends without your tap was reached (" + m + ")"
		}
		return "the limit for sends without your tap was reached"
	case tb.ErrDenied:
		if strings.Contains(r.ErrorMessage, "its own chat") {
			return "this rule can only send in the chat that started it"
		}
		return "your approval settings block it"
	case tb.ErrNotFound:
		return "mux could not reach that chat"
	case tb.ErrInvalidArgument:
		return "the message was not valid"
	case tb.ErrUnsupported:
		return "mux cannot send to this chat now"
	case tb.ErrTemporarilyUnavailable:
		return "the send failed before it reached the network"
	}
	return "it could not be sent"
}

func (l *bgSendLog) post(ctx context.Context, d bgDest, out bgOutcome, r muxai.ToolResult, body string) {
	card := muxai.Item{ID: "aus_" + newMuxAIRandom(), Kind: muxai.KindCard, Trust: muxai.TrustHostCard}
	data := map[string]any{"source": l.source, "source_id": l.sourceID, "chat": d.title,
		"network": d.network}
	if d.convID != 0 {
		data["conversation_id"] = d.convID
	}
	notify := false
	switch out {
	case outcomeSent:
		var res struct {
			Data struct {
				ChatID    string `json:"chat_id"`
				MessageID string `json:"message_id"`
				Network   string `json:"network"`
				CanDelete bool   `json:"can_delete"`
			} `json:"data"`
		}
		_ = json.Unmarshal(r.Data, &res)
		card.Text = autoSentText(d.title, d.network, body)
		data["card"] = cardAutoSent
		if res.Data.MessageID != "" {
			data["message_id"] = res.Data.MessageID
		}
		// Delete for everyone goes through the chat's normal delete, which needs the message's
		// native ID in that same chat.
		if res.Data.CanDelete && d.convID != 0 {
			if id, err := strconv.ParseInt(res.Data.MessageID, 10, 64); err == nil {
				if it, err := l.c.reads.GetItem(ctx, id); err == nil && it != nil && it.ConversationID == d.convID && it.NativeID != "" {
					data["can_delete"] = true
					data["native_id"] = it.NativeID
				}
			}
		}
		notify = true
	case outcomeUncertain:
		card.Text = autoUncertainText(d.title)
		data["card"] = cardAutoUncertain
		notify = true
	case outcomeNeedsTap:
		card.Text = autoNeedsTapText(d.title)
		data["card"] = cardAutoNeedsTap
	default:
		card.Text = autoNotSentText(d.title, notSentReason(r))
		data["card"] = cardAutoNotSent
	}
	card.Result, _ = json.Marshal(data)
	var err error
	if notify {
		err = l.h.AppendNotify(ctx, card)
	} else {
		err = l.h.Append(ctx, card)
	}
	if err == nil {
		l.mu.Lock()
		l.logged++
		l.mu.Unlock()
	}
}
