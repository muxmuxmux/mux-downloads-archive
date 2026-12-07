package irc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ergochat/irc-go/ircevent"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
)

// echoWait is how long a send waits for its echo before it uses its own ID.
const echoWait = 10 * time.Second

// target is the live connection and the IRC name of a portal.
func (c *IRCClient) target(portal *bridgev2.Portal) (*link, *ircevent.Connection, string, error) {
	key, folded := splitPortalID(portal.ID)
	l := c.linkByKey(key)
	if l == nil {
		return nil, nil, "", fmt.Errorf("no IRC network %q on this account", key)
	}
	conn := l.connected()
	if conn == nil {
		return nil, nil, "", errors.New("IRC is not connected")
	}
	name := folded
	l.mu.Lock()
	if ch := l.chans[folded]; ch != "" {
		name = ch
	} else if nick := l.names[folded]; nick != "" {
		name = nick
	}
	l.mu.Unlock()
	return l, conn, name, nil
}

// lineLimit is how many bytes of text fit in one PRIVMSG to target: 512 less the command, the
// target, the source prefix the server adds (up to about 100 bytes) and CRLF.
func lineLimit(target string) int {
	return 512 - len("PRIVMSG  :\r\n") - len(target) - 100
}

// HandleMatrixMessage sends what the user typed: one PRIVMSG per line, /me as an action
// (irc.md "Capabilities").
func (c *IRCClient) HandleMatrixMessage(ctx context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	in := msg.Content
	l, conn, target, err := c.target(msg.Portal)
	if err != nil {
		return nil, err
	}
	command, action := "PRIVMSG", false
	body := in.Body
	switch in.MsgType {
	case event.MsgText:
		if rest, ok := strings.CutPrefix(body, "/me "); ok {
			body, action = rest, true
		}
	case event.MsgEmote:
		action = true
	case event.MsgNotice:
		command = "NOTICE"
	default:
		return nil, fmt.Errorf("%w: IRC can't send files", bridgev2.ErrUnsupportedMessageType)
	}
	limit := lineLimit(target)
	if action {
		limit -= len("\x01ACTION \x01")
	}
	lines := splitText(body, limit)
	if len(lines) == 0 {
		return nil, errors.New("nothing to send")
	}
	tags := map[string]string{}
	if msg.ReplyTo != nil && isServerMsgID(msg.ReplyTo.ID) && l.clientTags(conn, "+draft/reply") {
		tags["+draft/reply"] = string(msg.ReplyTo.ID)
	}
	echo := l.hasCap(conn, "echo-message")
	folded := l.fold(conn, target)
	var first chan *parsed
	now := time.Now()
	for i, line := range lines {
		text := line
		if action {
			text = "\x01ACTION " + line + "\x01"
		}
		if echo {
			ps := &pendingSend{chat: folded, text: text, at: now}
			if i == 0 {
				first = make(chan *parsed, 1)
				ps.echo = first
			}
			l.mu.Lock()
			l.pending = append(l.pending, ps)
			l.mu.Unlock()
		}
		var sendErr error
		if i == 0 && len(tags) > 0 {
			sendErr = conn.SendWithTags(tags, command, target, text)
		} else {
			sendErr = conn.Send(command, target, text)
		}
		if sendErr != nil {
			return nil, sendErr
		}
	}
	own := l.ownSender()
	firstText := lines[0]
	if action {
		firstText = "\x01ACTION " + firstText + "\x01"
	}
	db := &database.Message{
		ID:        messageID("", now, string(splitGhostNick(own.Sender)), folded, command+":"+firstText),
		SenderID:  own.Sender,
		Timestamp: now,
	}
	if first != nil {
		select {
		case p := <-first:
			db.ID, db.Timestamp = p.id, p.ts
		case <-time.After(echoWait):
		case <-ctx.Done():
		}
	}
	return &bridgev2.MatrixMessageResponse{DB: db}, nil
}

func splitGhostNick(id networkid.UserID) string {
	_, nick := splitGhostID(id)
	return nick
}

func (c *IRCClient) PreHandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (bridgev2.MatrixReactionPreResponse, error) {
	key, _ := splitPortalID(msg.Portal.ID)
	sender := networkid.UserID("")
	if l := c.linkByKey(key); l != nil {
		sender = l.ownSender().Sender
	}
	emoji := msg.Content.RelatesTo.Key
	return bridgev2.MatrixReactionPreResponse{SenderID: sender, EmojiID: networkid.EmojiID(emoji), Emoji: emoji}, nil
}

// HandleMatrixReaction sends a +draft/react TAGMSG to the reacted message.
func (c *IRCClient) HandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (*database.Reaction, error) {
	return nil, c.sendReaction(msg.Portal, msg.TargetMessage.ID, "+draft/react", msg.Content.RelatesTo.Key)
}

// HandleMatrixReactionRemove sends +draft/unreact.
func (c *IRCClient) HandleMatrixReactionRemove(ctx context.Context, msg *bridgev2.MatrixReactionRemove) error {
	return c.sendReaction(msg.Portal, msg.TargetReaction.MessageID, "+draft/unreact", string(msg.TargetReaction.EmojiID))
}

func (c *IRCClient) sendReaction(portal *bridgev2.Portal, target networkid.MessageID, tag, emoji string) error {
	l, conn, name, err := c.target(portal)
	if err != nil {
		return err
	}
	if !isServerMsgID(target) {
		return errors.New("this IRC message has no server ID to react to")
	}
	if !l.clientTags(conn, tag) {
		return errors.New("this IRC server doesn't allow reactions")
	}
	return conn.SendWithTags(map[string]string{tag: emoji, "+draft/reply": string(target)}, "TAGMSG", name)
}

// HandleMatrixReadReceipt sends MARKREAD where the server keeps read markers (irc.md "Bouncers").
func (c *IRCClient) HandleMatrixReadReceipt(ctx context.Context, msg *bridgev2.MatrixReadReceipt) error {
	ts := msg.ReadUpTo
	if msg.ExactMessage != nil {
		ts = msg.ExactMessage.Timestamp
	}
	if ts.IsZero() {
		return nil
	}
	key, _ := splitPortalID(msg.Portal.ID)
	l := c.linkByKey(key)
	if l == nil {
		return nil
	}
	conn := l.connected()
	if conn == nil || !l.hasCap(conn, "draft/read-marker") {
		return nil
	}
	_, _, name, err := c.target(msg.Portal)
	if err != nil {
		return err
	}
	return conn.Send("MARKREAD", name, "timestamp="+serverTime(ts))
}

// HandleMatrixTyping sends +typing where the server allows client tags.
func (c *IRCClient) HandleMatrixTyping(ctx context.Context, msg *bridgev2.MatrixTyping) error {
	if msg.Type != bridgev2.TypingTypeText {
		return nil
	}
	l, conn, name, err := c.target(msg.Portal)
	if err != nil || !l.clientTags(conn, "+typing") {
		return nil
	}
	state := "done"
	if msg.IsTyping {
		state = "active"
	}
	return conn.SendWithTags(map[string]string{"+typing": state}, "TAGMSG", name)
}
