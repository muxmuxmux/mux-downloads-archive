package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"most/core/sources/gmail"
	"most/core/store"
	tb "most/core/toolbroker"
)

// Action tools (mcp-server.md "Actions and approvals"). An action tool's Prepare resolves the exact
// route and content without side effects; Execute runs only after the user's fresh approval in
// Mux, through the same send path as the composer.

const mcpMessageMax = 4000

// mcpSend is the composer's send path; tests replace it.
func (c *Core) mcpSend(convID int64, profileID, text, replyTo string) (*store.Item, error) {
	c.mcp.mu.Lock()
	f := c.mcp.sendText
	c.mcp.mu.Unlock()
	if f != nil {
		return f(convID, profileID, text, replyTo)
	}
	return c.sendDirectText(convID, profileID, text, replyTo)
}

func (c *Core) registerMuxWriteTools(b *tb.Broker) {
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.send_message", Group: tb.GroupSend, Title: "Send a message",
		Description: "Sends one message on an exact route (route_ref from mux_list_routes or a chat) and returns the " +
			"send status, message ID and network. Use it whenever the user asks to send a message." +
			" If the user's approval settings ask for it, the call waits for their decision and returns the outcome; declined or unanswered means nothing was done. Pass a stable request_id; never resend after an unknown outcome.",
		Scopes:      []tb.Scope{tb.ScopeChats, tb.ScopeChatSend},
		Approval:    tb.ApprovalAlways,
		Annotations: tb.Annotations{OpenWorld: true},
		Input: schema(pProfile+`,"route_ref":{"type":"string"},"body":{"type":"string","minLength":1,"maxLength":4000},`+
			`"reply_to_id":{"type":"string","description":"Message ID in the same chat to reply to."},`+
			`"request_id":{"type":"string","description":"Stable ID; repeating the same request returns the same operation."}`,
			"profile_id", "route_ref", "body"),
		Prepare: c.prepareSendMessage,
		Execute: c.executeSendMessage,
	})
}

type sendMessageArgs struct {
	ProfileID string `json:"profile_id"`
	RouteRef  string `json:"route_ref"`
	Body      string `json:"body"`
	ReplyToID string `json:"reply_to_id"`
	RequestID string `json:"request_id"`
}

type sendMessageDetail struct {
	Action    string `json:"action"`
	Network   string `json:"network"`
	AccountID string `json:"account_id"`
	Account   string `json:"account"`
	ChatID    string `json:"chat_id"`
	Chat      string `json:"chat"`
	Body      string `json:"body"`
	ReplyToID string `json:"reply_to_id,omitempty"`
	ReplyTo   string `json:"reply_to,omitempty"` // excerpt of the replied message
	// replyNative is the provider event ID, resolved again on execution.
	replyNative string
}

func (c *Core) resolveSendMessage(ctx context.Context, call *tb.Call) (*sendMessageDetail, *store.Conversation, error) {
	var in sendMessageArgs
	if err := call.Decode(&in); err != nil {
		return nil, nil, err
	}
	body := strings.TrimSpace(in.Body)
	if body == "" || !utf8.ValidString(body) || len([]rune(body)) > mcpMessageMax {
		return nil, nil, tb.Errorf(tb.ErrInvalidArgument, "body must be 1 to %d characters", mcpMessageMax)
	}
	chat, ok := strings.CutPrefix(in.RouteRef, "chat:")
	if !ok {
		return nil, nil, tb.Errorf(tb.ErrInvalidArgument, "route_ref must come from a chat or mux_list_routes")
	}
	s, err := c.mcpScopeFor(ctx, call)
	if err != nil {
		return nil, nil, err
	}
	conv, err := c.scopedConv(ctx, s, chat, tb.ScopeChats)
	if err != nil {
		return nil, nil, err
	}
	if conv.Request {
		return nil, nil, tb.Errorf(tb.ErrUnsupported, "this chat is a pending request; accept it in Mux first")
	}
	if err := c.chatSendAccess(conv, chatSendProfile(call.Profile)); err != nil {
		return nil, nil, tb.Errorf(tb.ErrUnsupported, "Mux cannot send to this chat now")
	}
	label := conv.AccountID
	if a, err := c.reads.GetAccount(ctx, conv.AccountID); err == nil && a != nil {
		if l := accountPrefsIn(ctx, c.reads, a.ID).Label; l != "" {
			label = l
		} else if a.RemoteName != "" {
			label = a.RemoteName
		}
	}
	d := &sendMessageDetail{Action: "send_message", Network: conv.Network, AccountID: conv.AccountID, Account: label,
		ChatID: idStr(conv.ID), Chat: conv.Title, Body: body}
	if in.ReplyToID != "" {
		id, err := parseID(in.ReplyToID, "message")
		if err != nil {
			return nil, nil, err
		}
		it, err := c.reads.GetItem(ctx, id)
		if err != nil || it == nil || it.ConversationID != conv.ID || it.NativeID == "" {
			return nil, nil, tb.Errorf(tb.ErrNotFound, "no such message")
		}
		rec, ok := c.itemRecord(ctx, conv, it, call.Profile)
		if !ok {
			return nil, nil, tb.Errorf(tb.ErrNotFound, "no such message")
		}
		d.ReplyToID, d.replyNative = idStr(it.ID), it.NativeID
		d.ReplyTo, _ = clip(rec.Body, 140)
	}
	return d, conv, nil
}

func (c *Core) prepareSendMessage(ctx context.Context, call *tb.Call) (*tb.Review, error) {
	d, conv, err := c.resolveSendMessage(ctx, call)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(d)
	where := conv.Title
	if where == "" {
		where = "this chat"
	}
	return &tb.Review{Summary: "Send a message to " + where + " on " + networkTitle(conv.Network), Detail: raw,
		ResultClass: "send_status", TTL: 10 * time.Minute,
		Networks: []string{conv.Network}, Conversations: []string{idStr(conv.ID)}}, nil
}

func (c *Core) executeSendMessage(ctx context.Context, call *tb.Call, _ *tb.Review) (*tb.Result, error) {
	if !call.Approved {
		return nil, tb.Errorf(tb.ErrApprovalRequired, "the user has not approved this")
	}
	d, conv, err := c.resolveSendMessage(ctx, call)
	if err != nil {
		return nil, err
	}
	item, err := c.mcpSend(conv.ID, call.Profile, d.Body, d.replyNative)
	r := &tb.Result{}
	if err != nil {
		// The send path reported a failure before handing the message to the network.
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "the message was not sent")
	}
	status := "queued"
	if item != nil && item.SendStatus != "" {
		status = item.SendStatus
	}
	data := map[string]any{"status": status, "chat_id": idStr(conv.ID), "network": conv.Network,
		"note": "Queued is not delivered. Check mux_get_operation or the chat for the provider's result."}
	if item != nil {
		data["message_id"] = idStr(item.ID)
	}
	// Whether the sender can take it back with mux.message_action delete, for an Undo.
	if feat, err := c.mcpFeatures(conv.ID); err == nil && feat != nil {
		data["can_delete"] = feat.Delete
	}
	return r, r.SetData(data)
}

// networkTitle is the network's display name for review text.
func networkTitle(network string) string {
	if network == "" {
		return "its network"
	}
	return strings.ToUpper(network[:1]) + network[1:]
}

func (c *Core) registerMuxChatActionTools(b *tb.Broker) {
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.chat_action", Group: tb.GroupLocal, Title: "Archive or remind",
		Description: "Archives, unarchives or sets a reminder on a chat in Mux. These are Mux's own chat states, " +
			"not provider actions." +
			" If the user's approval settings ask for it, the call waits for their decision and returns the outcome; declined or unanswered means nothing was done.",
		Scopes:   []tb.Scope{tb.ScopeChats},
		Approval: tb.ApprovalAlways,
		Input: schema(pProfile+`,`+pChat+`,"action":{"type":"string","enum":["archive","unarchive","remind"]},`+
			`"remind_at":{"type":"string","format":"date-time","description":"RFC 3339 time for action remind."},`+
			`"request_id":{"type":"string"}`, "profile_id", "chat_id", "action"),
		ActionScopes: func(call *tb.Call) []tb.Scope {
			var in struct {
				Action string `json:"action"`
			}
			_ = json.Unmarshal(call.Args, &in)
			if in.Action == "remind" {
				return []tb.Scope{tb.ScopeChatReminder}
			}
			return []tb.Scope{tb.ScopeChatArchive}
		},
		Prepare: c.prepareChatAction,
		Execute: c.executeChatAction,
	})
}

type chatActionArgs struct {
	ProfileID string `json:"profile_id"`
	ChatID    string `json:"chat_id"`
	Action    string `json:"action"`
	RemindAt  string `json:"remind_at"`
	RequestID string `json:"request_id"`
}

type chatAction struct {
	args     chatActionArgs
	threadID string
	conv     *store.Conversation
	dueMS    int64
}

// resolveChatAction checks the action grant and that the whole Mux thread is inside the grant:
// archiving a merged thread changes every conversation in it.
func (c *Core) resolveChatAction(ctx context.Context, call *tb.Call) (*chatAction, error) {
	var in chatActionArgs
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	need := map[string]tb.Scope{"archive": tb.ScopeChatArchive, "unarchive": tb.ScopeChatArchive, "remind": tb.ScopeChatReminder}[in.Action]
	if need == "" {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "action must be archive, unarchive or remind")
	}
	if !call.Grant.HasScope(need) {
		return nil, tb.Errorf(tb.ErrNotFound, "no such tool action")
	}
	s, err := c.mcpScopeFor(ctx, call)
	if err != nil {
		return nil, err
	}
	conv, err := c.scopedConv(ctx, s, in.ChatID)
	if err != nil {
		return nil, err
	}
	tid := store.ThreadIDOf(conv)
	kind, id, _ := store.ParseThreadID(tid)
	switch {
	case kind == 'p':
		convs, _, err := c.reads.PersonConversations(ctx, id)
		if err != nil {
			return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "chat is unavailable")
		}
		for _, cv := range convs {
			if !s.conv(cv) {
				return nil, tb.Errorf(tb.ErrUnsupported, "this chat is merged with chats outside the client's access")
			}
		}
	case id != conv.ID:
		return nil, tb.Errorf(tb.ErrUnsupported, "this chat is merged with other chats")
	}
	a := &chatAction{args: in, threadID: tid, conv: conv}
	if in.Action == "remind" {
		t, err := time.Parse(time.RFC3339, in.RemindAt)
		if err != nil || !t.After(c.now()) {
			return nil, tb.Errorf(tb.ErrInvalidArgument, "remind_at must be a future RFC 3339 time")
		}
		a.dueMS = t.UnixMilli()
	}
	return a, nil
}

func (c *Core) prepareChatAction(ctx context.Context, call *tb.Call) (*tb.Review, error) {
	a, err := c.resolveChatAction(ctx, call)
	if err != nil {
		return nil, err
	}
	d, _ := json.Marshal(map[string]any{"action": a.args.Action, "chat_id": idStr(a.conv.ID), "chat": a.conv.Title,
		"network": a.conv.Network, "account_id": a.conv.AccountID, "remind_at": a.args.RemindAt})
	verb := map[string]string{"archive": "Archive", "unarchive": "Unarchive", "remind": "Set a reminder on"}[a.args.Action]
	return &tb.Review{Summary: verb + " " + strings.TrimSpace(a.conv.Title+" in Mux"), Detail: d}, nil
}

func (c *Core) executeChatAction(ctx context.Context, call *tb.Call, _ *tb.Review) (*tb.Result, error) {
	if !call.Approved {
		return nil, tb.Errorf(tb.ErrApprovalRequired, "the user has not approved this")
	}
	a, err := c.resolveChatAction(ctx, call)
	if err != nil {
		return nil, err
	}
	now := c.now().UnixMilli()
	switch a.args.Action {
	case "archive":
		err = c.Store.ArchiveThreadAt(ctx, a.threadID, now)
	case "unarchive":
		err = c.Store.UnarchiveThread(ctx, a.threadID)
	case "remind":
		if _, err = c.Store.ClearReminder(ctx, a.threadID); err == nil {
			if err = c.Store.SetReminderAt(ctx, a.threadID, a.dueMS, true, true, now); err == nil {
				err = c.Store.ArchiveThreadAt(ctx, a.threadID, now)
			}
		}
		if err == nil {
			c.remindersChanged()
		}
	}
	if err != nil {
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "the change was not saved")
	}
	c.publishHubChanged()
	r := &tb.Result{}
	return r, r.SetData(map[string]any{"status": "done", "action": a.args.Action, "chat_id": idStr(a.conv.ID)})
}

// ---- email ----

const mcpMaxRecipients = 20

// mcpEmailSenders lists the profile's verified sending accounts; tests replace it.
func (c *Core) mcpEmailSenders(profileID string) ([]emailAccountInfo, error) {
	c.mcp.mu.Lock()
	f := c.mcp.emailSenders
	c.mcp.mu.Unlock()
	if f != nil {
		return f(profileID)
	}
	return c.emailComposeAccounts(profileID)
}

// mcpSendEmail runs the compose path; tests replace it.
func (c *Core) mcpSendEmail(ctx context.Context, e *emailDetail) (*store.Item, error) {
	c.mcp.mu.Lock()
	f := c.mcp.sendEmail
	c.mcp.mu.Unlock()
	if f != nil {
		return f(ctx, e)
	}
	acc := c.gmailByID(e.AccountID)
	if acc == nil {
		return nil, errors.New("the account is not connected")
	}
	if e.replyItem != 0 {
		return acc.ReplyTo(ctx, e.replyItem, false, e.Body)
	}
	addrs := func(list []string) []gmail.Address {
		out := make([]gmail.Address, 0, len(list))
		for _, a := range list {
			out = append(out, gmail.Address{Addr: a})
		}
		return out
	}
	return acc.SendNewWithBCC(ctx, addrs(e.To), addrs(e.Cc), addrs(e.Bcc), e.Subject, e.Body)
}

type emailDetail struct {
	Action    string   `json:"action"`
	AccountID string   `json:"account_id"`
	From      string   `json:"from"`
	To        []string `json:"to,omitempty"`
	Cc        []string `json:"cc,omitempty"`
	Bcc       []string `json:"bcc,omitempty"`
	Subject   string   `json:"subject,omitempty"`
	Body      string   `json:"body"`
	ReplyToID string   `json:"reply_to_id,omitempty"`
	ReplyTo   string   `json:"reply_to_sender,omitempty"`
	replyItem int64
}

func (c *Core) registerMuxEmailWriteTools(b *tb.Broker) {
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.send_email", Group: tb.GroupSend, Title: "Send an email",
		Description: "Sends an email from one of the user's verified sending accounts. For a reply, pass reply_to_id " +
			"and omit to, cc, bcc and subject: it replies to the sender of that email." +
			" If the user's approval settings ask for it, the call waits for their decision and returns the outcome; declined or unanswered means nothing was done.",
		Scopes:      []tb.Scope{tb.ScopeEmailSend},
		Approval:    tb.ApprovalAlways,
		Annotations: tb.Annotations{OpenWorld: true},
		Input: schema(pProfile+`,"account_id":{"type":"string"},"to":{"type":"array","items":{"type":"string"}},`+
			`"cc":{"type":"array","items":{"type":"string"}},"bcc":{"type":"array","items":{"type":"string"}},`+
			`"subject":{"type":"string"},"body":{"type":"string","minLength":1},"reply_to_id":{"type":"string"},"request_id":{"type":"string"}`,
			"profile_id", "account_id", "body"),
		Prepare: func(ctx context.Context, call *tb.Call) (*tb.Review, error) {
			e, err := c.resolveEmail(ctx, call)
			if err != nil {
				return nil, err
			}
			raw, _ := json.Marshal(e)
			sum := "Send an email from " + e.From
			if e.replyItem != 0 {
				sum = "Reply from " + e.From + " to " + e.ReplyTo
			} else {
				sum += " to " + strings.Join(e.To, ", ")
			}
			rv := &tb.Review{Summary: sum, Detail: raw, ResultClass: "send_status"}
			if a, err := c.reads.GetAccount(ctx, e.AccountID); err == nil && a != nil {
				rv.Networks = []string{a.Network}
			}
			if e.replyItem != 0 {
				if it, err := c.reads.GetItem(ctx, e.replyItem); err == nil && it != nil {
					rv.Conversations = []string{idStr(it.ConversationID)}
				}
			}
			return rv, nil
		},
		Execute: func(ctx context.Context, call *tb.Call, _ *tb.Review) (*tb.Result, error) {
			if !call.Approved {
				return nil, tb.Errorf(tb.ErrApprovalRequired, "the user has not approved this")
			}
			e, err := c.resolveEmail(ctx, call)
			if err != nil {
				return nil, err
			}
			it, err := c.mcpSendEmail(store.WithNativeSendProfile(c.ctx, chatSendProfile(call.Profile)), e)
			if err != nil {
				return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "the email was not sent")
			}
			data := map[string]any{"status": "queued", "note": "Queued is not delivered.", "can_delete": false}
			if a, err := c.reads.GetAccount(ctx, e.AccountID); err == nil && a != nil {
				data["network"] = a.Network
			}
			if it != nil {
				data["message_id"] = idStr(it.ID)
				data["chat_id"] = idStr(it.ConversationID)
				if it.SendStatus != "" {
					data["status"] = it.SendStatus
				}
			}
			r := &tb.Result{}
			return r, r.SetData(data)
		},
	})
}

func cleanAddresses(list []string) ([]string, error) {
	out := make([]string, 0, len(list))
	for _, a := range list {
		addr, err := mail.ParseAddress(strings.TrimSpace(a))
		if err != nil || strings.ContainsAny(addr.Address, "\r\n") {
			return nil, tb.Errorf(tb.ErrInvalidArgument, "invalid email address")
		}
		out = append(out, strings.ToLower(addr.Address))
	}
	return out, nil
}

func (c *Core) resolveEmail(ctx context.Context, call *tb.Call) (*emailDetail, error) {
	var in struct {
		ProfileID string   `json:"profile_id"`
		AccountID string   `json:"account_id"`
		To        []string `json:"to"`
		Cc        []string `json:"cc"`
		Bcc       []string `json:"bcc"`
		Subject   string   `json:"subject"`
		Body      string   `json:"body"`
		ReplyToID string   `json:"reply_to_id"`
		RequestID string   `json:"request_id"`
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	body := strings.TrimSpace(in.Body)
	if body == "" || !utf8.ValidString(body) || len([]rune(body)) > mcpDraftMax {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "body must be 1 to %d characters", mcpDraftMax)
	}
	a, err := c.reads.GetAccount(ctx, in.AccountID)
	if err != nil || a == nil || !call.AccountAllowed(a.Network, a.ID) {
		return nil, tb.Errorf(tb.ErrNotFound, "no such account")
	}
	senders, err := c.mcpEmailSenders(chatSendProfile(call.Profile))
	if err != nil {
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "email accounts are unavailable")
	}
	from := ""
	for _, s := range senders {
		if s.ID == a.ID {
			from = s.Address
		}
	}
	if from == "" {
		return nil, tb.Errorf(tb.ErrUnsupported, "this account cannot send email in this profile")
	}
	e := &emailDetail{Action: "send_email", AccountID: a.ID, From: from, Body: body}
	if in.ReplyToID != "" {
		if len(in.To)+len(in.Cc)+len(in.Bcc) > 0 || in.Subject != "" {
			return nil, tb.Errorf(tb.ErrInvalidArgument, "a reply takes only reply_to_id and body")
		}
		id, err := parseID(in.ReplyToID, "email")
		if err != nil {
			return nil, err
		}
		it, err := c.reads.GetItem(ctx, id)
		if err != nil || it == nil || it.Kind != "email" || it.AccountID != a.ID {
			return nil, tb.Errorf(tb.ErrNotFound, "no such email")
		}
		s, err := c.mcpScopeFor(ctx, call)
		if err != nil {
			return nil, err
		}
		cv, err := c.reads.GetConversation(ctx, it.ConversationID)
		if err != nil || cv == nil || !s.conv(cv, tb.ScopeEmail) {
			return nil, tb.Errorf(tb.ErrNotFound, "no such email")
		}
		p, err := gmail.DecodePayload(it.Payload)
		if err != nil || p.From.Addr == "" {
			return nil, tb.Errorf(tb.ErrUnsupported, "that email has no sender to reply to")
		}
		e.ReplyToID, e.replyItem, e.ReplyTo = idStr(it.ID), it.ID, strings.ToLower(p.From.Addr)
		return e, nil
	}
	if len(in.To) == 0 {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "add a recipient")
	}
	if len(in.To)+len(in.Cc)+len(in.Bcc) > mcpMaxRecipients {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "at most %d recipients", mcpMaxRecipients)
	}
	if e.To, err = cleanAddresses(in.To); err != nil {
		return nil, err
	}
	if e.Cc, err = cleanAddresses(in.Cc); err != nil {
		return nil, err
	}
	if e.Bcc, err = cleanAddresses(in.Bcc); err != nil {
		return nil, err
	}
	e.Subject = strings.TrimSpace(in.Subject)
	if strings.ContainsAny(e.Subject, "\r\n") || len([]rune(e.Subject)) > 300 {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "invalid subject")
	}
	return e, nil
}

// ---- message actions ----

// mcpMessageAction runs the composer's react, edit or delete path; tests replace it.
func (c *Core) mcpMessageAction(action string, convID int64, nativeID, value string) error {
	c.mcp.mu.Lock()
	f := c.mcp.messageAction
	c.mcp.mu.Unlock()
	if f != nil {
		return f(action, convID, nativeID, value)
	}
	var err error
	switch action {
	case "react":
		_, err = c.react(convID, nativeID, value)
	case "edit":
		_, err = c.editMessage(convID, nativeID, value)
	case "delete":
		err = c.deleteMessage(convID, nativeID)
	}
	return err
}

// mcpFeatures reads the chat's message features; tests replace it.
func (c *Core) mcpFeatures(convID int64) (*Features, error) {
	c.mcp.mu.Lock()
	f := c.mcp.features
	c.mcp.mu.Unlock()
	if f != nil {
		return f(convID)
	}
	return c.features(convID)
}

var messageActionScope = map[string]tb.Scope{"react": tb.ScopeChatReact, "edit": tb.ScopeChatEdit, "delete": tb.ScopeChatDelete}

func (c *Core) registerMuxMessageActionTools(b *tb.Broker) {
	b.MustRegister(tb.RegistryMux, tb.Tool{
		Name: "mux.message_action", Group: tb.GroupOrganize, OtherGroups: []tb.Group{tb.GroupDelete},
		Title: "React, edit or delete a message",
		// Deleting for everyone is a Delete; reactions and edits organize (mux-ai.md "Approval settings").
		GroupOf: func(call *tb.Call) tb.Group {
			var in struct {
				Action string `json:"action"`
			}
			_ = json.Unmarshal(call.Args, &in)
			if in.Action == "delete" {
				return tb.GroupDelete
			}
			return tb.GroupOrganize
		},
		Description: "Carries out one provider action on a message: a reaction, an edit of the user's own message, or " +
			"deleting the user's own message for everyone, where the network supports it. If the user's approval settings " +
			"ask for it, the call waits for their decision and returns the outcome; declined or unanswered means nothing was done.",
		Scopes:      []tb.Scope{tb.ScopeChats},
		Approval:    tb.ApprovalAlways,
		Annotations: tb.Annotations{OpenWorld: true, Destructive: true},
		Input: schema(pProfile+`,`+pChat+`,"message_id":{"type":"string"},"action":{"type":"string","enum":["react","edit","delete"]},`+
			`"emoji":{"type":"string"},"replacement_body":{"type":"string"},"request_id":{"type":"string"}`,
			"profile_id", "chat_id", "message_id", "action"),
		ActionScopes: func(call *tb.Call) []tb.Scope {
			var in struct {
				Action string `json:"action"`
			}
			_ = json.Unmarshal(call.Args, &in)
			if sc, ok := messageActionScope[in.Action]; ok {
				return []tb.Scope{sc}
			}
			return nil
		},
		Prepare: func(ctx context.Context, call *tb.Call) (*tb.Review, error) {
			a, err := c.resolveMessageAction(ctx, call)
			if err != nil {
				return nil, err
			}
			raw, _ := json.Marshal(a)
			verb := map[string]string{"react": "React " + a.Emoji + " to", "edit": "Edit", "delete": "Delete for everyone"}[a.Action]
			return &tb.Review{Summary: verb + " a message in " + strings.TrimSpace(a.Chat+" on "+networkTitle(a.Network)), Detail: raw,
				Networks: []string{a.Network}, Conversations: []string{a.ChatID}}, nil
		},
		Execute: func(ctx context.Context, call *tb.Call, _ *tb.Review) (*tb.Result, error) {
			if !call.Approved {
				return nil, tb.Errorf(tb.ErrApprovalRequired, "the user has not approved this")
			}
			a, err := c.resolveMessageAction(ctx, call)
			if err != nil {
				return nil, err
			}
			value := a.Emoji
			if a.Action == "edit" {
				value = a.Replacement
			}
			if err := c.mcpMessageAction(a.Action, a.convID, a.nativeID, value); err != nil {
				return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "the network did not accept the action")
			}
			r := &tb.Result{}
			return r, r.SetData(map[string]any{"status": "requested", "action": a.Action,
				"note": "The network confirms the change separately; check the chat."})
		},
	})
}

type messageAction struct {
	Action      string `json:"action"`
	Network     string `json:"network"`
	AccountID   string `json:"account_id"`
	ChatID      string `json:"chat_id"`
	Chat        string `json:"chat"`
	MessageID   string `json:"message_id"`
	Message     string `json:"message"` // excerpt of the target message
	Emoji       string `json:"emoji,omitempty"`
	Replacement string `json:"replacement_body,omitempty"`
	convID      int64
	nativeID    string
}

func (c *Core) resolveMessageAction(ctx context.Context, call *tb.Call) (*messageAction, error) {
	var in struct {
		ProfileID       string `json:"profile_id"`
		ChatID          string `json:"chat_id"`
		MessageID       string `json:"message_id"`
		Action          string `json:"action"`
		Emoji           string `json:"emoji"`
		ReplacementBody string `json:"replacement_body"`
		RequestID       string `json:"request_id"`
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	if _, ok := messageActionScope[in.Action]; !ok {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "action must be react, edit or delete")
	}
	s, err := c.mcpScopeFor(ctx, call)
	if err != nil {
		return nil, err
	}
	conv, err := c.scopedConv(ctx, s, in.ChatID, tb.ScopeChats)
	if err != nil {
		return nil, err
	}
	id, err := parseID(in.MessageID, "message")
	if err != nil {
		return nil, err
	}
	it, err := c.reads.GetItem(ctx, id)
	if err != nil || it == nil || it.ConversationID != conv.ID || it.NativeID == "" || it.RelationType != "" {
		return nil, tb.Errorf(tb.ErrNotFound, "no such message")
	}
	rec, ok := c.itemRecord(ctx, conv, it, call.Profile)
	if !ok {
		return nil, tb.Errorf(tb.ErrNotFound, "no such message")
	}
	feat, err := c.mcpFeatures(conv.ID)
	if err != nil {
		return nil, tb.Errorf(tb.ErrTemporarilyUnavailable, "chat is unavailable")
	}
	a := &messageAction{Action: in.Action, Network: conv.Network, AccountID: conv.AccountID, ChatID: idStr(conv.ID),
		Chat: conv.Title, MessageID: idStr(it.ID), convID: conv.ID, nativeID: it.NativeID}
	a.Message, _ = clip(rec.Body, 140)
	age := c.now().UnixMilli() - it.TS
	switch in.Action {
	case "react":
		e := strings.TrimSpace(in.Emoji)
		if !feat.React || e == "" || utf8.RuneCountInString(e) > 16 {
			return nil, tb.Errorf(tb.ErrUnsupported, "reactions are not available here")
		}
		if len(feat.AllowedReactions) > 0 && !slices.Contains(feat.AllowedReactions, e) {
			return nil, tb.Errorf(tb.ErrUnsupported, "the network does not allow that reaction")
		}
		a.Emoji = e
	case "edit":
		body := strings.TrimSpace(in.ReplacementBody)
		if !it.FromMe || !feat.Edit || (feat.EditMaxAgeMS > 0 && age > feat.EditMaxAgeMS) ||
			(feat.EditMaxCount > 0 && it.EditCount >= feat.EditMaxCount) {
			return nil, tb.Errorf(tb.ErrUnsupported, "this message cannot be edited")
		}
		if body == "" || len([]rune(body)) > mcpMessageMax {
			return nil, tb.Errorf(tb.ErrInvalidArgument, "replacement_body must be 1 to %d characters", mcpMessageMax)
		}
		a.Replacement = body
	case "delete":
		if !it.FromMe || !feat.Delete || (feat.DeleteMaxAgeMS > 0 && age > feat.DeleteMaxAgeMS) {
			return nil, tb.Errorf(tb.ErrUnsupported, "this message cannot be deleted for everyone")
		}
	}
	return a, nil
}
