package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"most/core/otp"
	"most/core/sources/gmail"
	"most/core/store"
)

// One-time codes (views.md "One-time codes"): a code found in a new incoming message rides on its
// item.added event as "otp", so the app can show it with a Copy button. The code is never logged:
// the event key "otp" is masked by the log redactor, and the log line here names only the item.
// The user's Not a code rules leave a message out before it is read, and each code offered is
// recorded, masked, in the recent detections.

// otpFreshness is how old a message may be when it arrives and still offer its code: backfill and
// lookback mail never does.
const otpFreshness = 10 * time.Minute

// otpDefaultExpiry is how long a code is offered when the message states no validity.
const otpDefaultExpiry = 10 * time.Minute

// otpEvent is the "otp" field of an item.added event.
type otpEvent struct {
	Code       string `json:"code"`
	Display    string `json:"display"`
	Issuer     string `json:"issuer,omitempty"`
	Network    string `json:"network"`
	ExpiresAt  int64  `json:"expires_at"`
	Confidence string `json:"confidence"`
	// AutoCopy is set when the user turned on automatic copying and the code is likely enough;
	// Telegram's own login code is never copied automatically.
	AutoCopy bool `json:"auto_copy,omitempty"`
	// Score and Why say why it was found; Match is the code as the message writes it.
	Score int    `json:"score"`
	Why   string `json:"why"`
	Match string `json:"match,omitempty"`
	// Choices are the Not a code rules the user may add for this message.
	Choices []otpChoice `json:"choices,omitempty"`
}

// otpChoice is one Not a code rule offered for a message.
type otpChoice struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	// Label is the choice's words: "This sender (no-reply@example.com)".
	Label string `json:"label"`
}

// otpSource is a message read for a code: the detector's input and what rules match on.
type otpSource struct {
	in      otp.Input
	email   bool
	html    bool
	sender  string // the address or ID rules match on, lowercased
	domain  string
	subject string // the normalised subject start
	chat    string // the conversation's native ID
	title   string
}

// otpSourceOf reads an item for the detector.
func (c *Core) otpSourceOf(ctx context.Context, it *store.Item, conv *store.Conversation) *otpSource {
	in := otp.Input{Network: conv.Network, Title: conv.Title, Text: it.Summary, SenderName: it.SenderName}
	if it.SenderIdentityID != nil {
		if ident, err := c.Store.GetIdentity(ctx, *it.SenderIdentityID); err == nil && ident != nil {
			in.Sender = ident.NativeID
			if in.SenderName == "" {
				in.SenderName = ident.DisplayName
			}
		}
	}
	src := &otpSource{chat: conv.NativeID, title: conv.Title}
	if it.Kind == "email" {
		src.email = true
		if p, err := gmail.DecodePayload(it.Payload); err == nil {
			in.Text, in.Subject, in.Calendar = p.Text, p.Subject, p.Calendar
			src.html = p.HasHTML
			for _, a := range p.Attachments {
				in.Attachments = append(in.Attachments, a.Name, a.Type)
			}
			if p.From.Addr != "" {
				in.Sender = p.From.Addr
			}
			if p.From.Name != "" {
				in.SenderName = p.From.Name
			}
		}
		src.domain = otp.SenderDomain(in.Sender)
		src.subject = otp.SubjectPattern(in.Subject)
	} else if body := messageBody(it.Payload); body != "" {
		in.Text = body
	}
	src.in = in
	src.sender = strings.ToLower(strings.TrimSpace(in.Sender))
	return src
}

// choices are the rules the user may add for a message (views.md "One-time codes", Not a code).
func (s *otpSource) choices() []otpChoice {
	var out []otpChoice
	if s.sender != "" {
		out = append(out, otpChoice{"sender", s.sender, "This sender (" + s.sender + ")"})
	}
	if s.email && s.domain != "" {
		out = append(out, otpChoice{"domain", s.domain, "This domain (" + s.domain + ")"})
	}
	if s.email && s.subject != "" {
		out = append(out, otpChoice{"subject", s.subject, "Emails starting “" + s.subject + "”"})
	}
	if s.chat != "" {
		label := "This chat"
		if s.title != "" {
			label += " (" + s.title + ")"
		}
		out = append(out, otpChoice{"chat", s.chat, label})
	}
	return out
}

// ruled reports a Not a code rule that matches the message.
func (s *otpSource) ruled(rules []store.OTPRule) *store.OTPRule {
	for i, r := range rules {
		switch r.Kind {
		case "sender":
			if s.sender != "" && strings.EqualFold(r.Value, s.sender) {
				return &rules[i]
			}
		case "domain":
			if s.domain != "" && (s.domain == r.Value || strings.HasSuffix(s.domain, "."+r.Value)) {
				return &rules[i]
			}
		case "subject":
			if s.subject != "" && r.Value != "" && strings.HasPrefix(s.subject, r.Value) {
				return &rules[i]
			}
		case "chat":
			if s.chat != "" && r.Value == s.chat {
				return &rules[i]
			}
		}
	}
	return nil
}

// scoreOTP reads the cached HTML only when it can confirm digits fused to prose in the plain text.
func (c *Core) scoreOTP(it *store.Item, src *otpSource) *otp.Code {
	code := otp.Score(src.in)
	if code != nil || !src.html || it.BlobRef == "" {
		return code
	}
	text, code := otp.ConfirmEmailAlternative(src.in, func() string {
		path, err := c.blobs.PathFor(c.blobs.URI(it.BlobRef))
		if err != nil {
			return ""
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return ""
		}
		parsed, err := gmail.Parse(raw)
		if err != nil || parsed.HTML == "" {
			return ""
		}
		body, _ := gmail.Strip("", parsed.HTML)
		return body
	})
	if code != nil {
		src.in.Text = text
	}
	return code
}

// detectOTP finds a one-time code in a new incoming message, or returns nil.
func (c *Core) detectOTP(ctx context.Context, it *store.Item, conv *store.Conversation, now time.Time) *otpEvent {
	c.mu.Lock()
	off, autoCopy := c.settings.OTPOff, c.settings.OTPAutoCopy
	c.mu.Unlock()
	if off || it.FromMe || (it.Kind != "message" && it.Kind != "email") {
		return nil
	}
	if it.TS < now.Add(-otpFreshness).UnixMilli() {
		return nil
	}
	src := c.otpSourceOf(ctx, it, conv)
	if rules, err := c.Store.OTPRules(ctx); err == nil && src.ruled(rules) != nil {
		return nil
	}
	code := c.scoreOTP(it, src)
	if code == nil || code.Score < otp.Threshold {
		return nil
	}
	expiry := otpDefaultExpiry
	if code.ExpiresIn > 0 {
		expiry = time.Duration(code.ExpiresIn) * time.Second
	}
	expires := time.UnixMilli(it.TS).Add(expiry)
	if !expires.After(now) {
		return nil
	}
	c.log.Info().Int64("item_id", it.ID).Str("network", conv.Network).Str("confidence", code.Confidence).
		Int("score", code.Score).Int("length", len(code.Value)).Msg("One-time code detected")
	why := code.Why(src.in.Sender)
	if err := c.Store.AddOTPDetection(ctx, &store.OTPDetection{ItemID: it.ID, ConversationID: conv.ID, Network: conv.Network,
		Sender: src.in.Sender, SenderName: src.in.SenderName, Subject: src.in.Subject, Masked: otp.Mask(code.Value),
		Why: why, Score: code.Score, TS: now.UnixMilli()}); err != nil {
		c.log.Warn().Err(err).Msg("Could not record a one-time code detection")
	}
	return &otpEvent{
		Code: code.Value, Display: code.Display, Issuer: code.Issuer, Network: conv.Network,
		ExpiresAt: expires.UnixMilli(), Confidence: code.Confidence,
		AutoCopy: autoCopy && code.Confidence == otp.High && !code.TelegramLogin,
		Score:    code.Score, Why: why, Match: code.Match, Choices: src.choices(),
	}
}

// otpExplanation is the source view of a code (views.md "One-time codes", Why?).
type otpExplanation struct {
	ItemID         int64  `json:"item_id"`
	ConversationID int64  `json:"conversation_id"`
	Title          string `json:"title"`
	Network        string `json:"network"`
	Email          bool   `json:"email"`
	Sender         string `json:"sender,omitempty"`
	SenderName     string `json:"sender_name,omitempty"`
	Subject        string `json:"subject,omitempty"`
	// Text is the message's text: a chat message's body, an email's plain text.
	Text string `json:"text"`
	TS   int64  `json:"ts"`
	// Code is what the detector finds now, whatever the score; nil when nothing.
	Code      *otp.Code `json:"code,omitempty"`
	Why       string    `json:"why,omitempty"`
	Threshold int       `json:"threshold"`
	// Ruled names the Not a code rule that matches, if any.
	Ruled   *store.OTPRule `json:"ruled,omitempty"`
	Choices []otpChoice    `json:"choices"`
}

func (c *Core) explainOTP(ctx context.Context, itemID int64) (*otpExplanation, error) {
	it, err := c.Store.GetItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if it == nil {
		return nil, errors.New("this message is gone")
	}
	conv, err := c.Store.GetConversation(ctx, it.ConversationID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, errors.New("this chat is gone")
	}
	src := c.otpSourceOf(ctx, it, conv)
	code := c.scoreOTP(it, src)
	ex := &otpExplanation{ItemID: it.ID, ConversationID: conv.ID, Title: conv.Title, Network: conv.Network, Email: src.email,
		Sender: src.in.Sender, SenderName: src.in.SenderName, Subject: src.in.Subject, Text: src.in.Text, TS: it.TS,
		Threshold: otp.Threshold, Choices: src.choices()}
	if ex.Choices == nil {
		ex.Choices = []otpChoice{}
	}
	if code != nil {
		ex.Code = code
		ex.Why = code.Why(src.in.Sender)
	}
	if rules, err := c.Store.OTPRules(ctx); err == nil {
		ex.Ruled = src.ruled(rules)
	}
	return ex, nil
}

// addOTPRule adds a Not a code rule: a kind and value, or a kind and the item it is for.
func (c *Core) addOTPRule(ctx context.Context, kind, value, label string, itemID int64) error {
	switch kind {
	case "sender", "domain", "subject", "chat":
	default:
		return errors.New("unknown rule kind " + strconv.Quote(kind))
	}
	if itemID != 0 && value == "" {
		it, err := c.Store.GetItem(ctx, itemID)
		if err != nil || it == nil {
			return errors.New("this message is gone")
		}
		conv, err := c.Store.GetConversation(ctx, it.ConversationID)
		if err != nil || conv == nil {
			return errors.New("this chat is gone")
		}
		for _, ch := range c.otpSourceOf(ctx, it, conv).choices() {
			if ch.Kind == kind {
				value = ch.Value
			}
		}
		if kind == "chat" && label == "" {
			label = conv.Title
		}
	}
	value = strings.TrimSpace(value)
	switch kind {
	case "sender", "domain":
		value = strings.ToLower(value)
	case "subject":
		value = otp.SubjectPattern(value)
	}
	if value == "" {
		return errors.New("nothing to rule out for this message")
	}
	return c.Store.AddOTPRule(ctx, kind, value, label)
}

// handleOTP routes the one-time code methods (core-api.md); ok is false for any other method.
func (c *Core) handleOTP(method string, params json.RawMessage) (result any, ok bool, err error) {
	if !strings.HasPrefix(method, "otp.") {
		return nil, false, nil
	}
	ctx := c.ctx
	switch method {
	case "otp.explain":
		p, err := parse[struct {
			ItemID int64 `json:"item_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		ex, err := c.explainOTP(ctx, p.ItemID)
		return ex, true, err
	case "otp.rules":
		rules, err := c.Store.OTPRules(ctx)
		return map[string]any{"rules": rules}, true, err
	case "otp.rule_add":
		p, err := parse[struct {
			Kind   string `json:"kind"`
			Value  string `json:"value"`
			Label  string `json:"label"`
			ItemID int64  `json:"item_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if err := c.addOTPRule(ctx, p.Kind, p.Value, p.Label, p.ItemID); err != nil {
			return nil, true, err
		}
		rules, err := c.Store.OTPRules(ctx)
		return map[string]any{"rules": rules}, true, err
	case "otp.rule_delete":
		p, err := parse[struct {
			ID int64 `json:"id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if err := c.Store.DeleteOTPRule(ctx, p.ID); err != nil {
			return nil, true, err
		}
		rules, err := c.Store.OTPRules(ctx)
		return map[string]any{"rules": rules}, true, err
	case "otp.recent":
		ds, err := c.Store.OTPDetections(ctx)
		return map[string]any{"detections": ds}, true, err
	}
	return nil, false, nil
}

// messageBody is a chat message's full text from its Matrix content, which keeps the line breaks
// the one-line summary drops; "" for anything but text.
func messageBody(payload json.RawMessage) string {
	var m struct {
		MsgType string `json:"msgtype"`
		Body    string `json:"body"`
	}
	if json.Unmarshal(payload, &m) != nil {
		return ""
	}
	switch m.MsgType {
	case "m.text", "m.notice", "":
		return m.Body
	}
	return ""
}
