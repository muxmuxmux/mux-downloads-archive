package irc

import (
	"context"
	"strconv"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// FetchMessages backfills a conversation from the server's chathistory (irc.md "History"): the
// latest messages of a new conversation, the messages after the last stored one (catch-up), or
// older messages before a cursor or anchor.
func (c *IRCClient) FetchMessages(ctx context.Context, p bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
	resp := &bridgev2.FetchMessagesResponse{Forward: p.Forward}
	key, folded := splitPortalID(p.Portal.ID)
	l := c.linkByKey(key)
	if l == nil {
		return resp, nil
	}
	conn := l.connected()
	if conn == nil || !l.hasHistory(conn) {
		return resp, nil
	}
	_, _, target, err := c.target(p.Portal)
	if err != nil {
		return resp, nil
	}
	count := p.Count
	if count <= 0 || count > 100 {
		count = 50
	}
	if most, err := strconv.Atoi(conn.ISupport()["CHATHISTORY"]); err == nil && most > 0 && count > most {
		count = most
	}
	n := strconv.Itoa(count)
	var params []string
	var after time.Time
	switch {
	case p.Forward && p.AnchorMessage == nil:
		params = []string{"LATEST", target, "*", n}
	case p.Forward:
		after = p.AnchorMessage.Timestamp
		params = []string{"AFTER", target, "timestamp=" + serverTime(after), n}
	default:
		ref := string(p.Cursor)
		if ref == "" && p.AnchorMessage != nil {
			ref = "timestamp=" + serverTime(p.AnchorMessage.Timestamp)
		}
		if ref == "" {
			ref = "*"
			params = []string{"LATEST", target, ref, n}
		} else {
			params = []string{"BEFORE", target, ref, n}
		}
	}
	b, err := l.request(ctx, conn, "h:"+folded, "CHATHISTORY", params...)
	if err != nil {
		return nil, err
	}
	byID := map[networkid.MessageID]*bridgev2.BackfillMessage{}
	var oldest time.Time
	lines := 0
	for _, msg := range flatten(b, nil) {
		pm := l.parse(conn, msg)
		if pm == nil || pm.folded != folded || pm.typing != "" {
			continue
		}
		lines++
		if oldest.IsZero() || pm.ts.Before(oldest) {
			oldest = pm.ts
		}
		if pm.react != "" && pm.replyTo != "" {
			if bm := byID[networkid.MessageID(pm.replyTo)]; bm != nil {
				bm.Reactions = append(bm.Reactions, &bridgev2.BackfillReaction{
					Sender: l.sender(conn, pm.nick), Timestamp: pm.ts,
					EmojiID: networkid.EmojiID(pm.react), Emoji: pm.react,
				})
			}
			continue
		}
		if pm.body == "" || (!after.IsZero() && !pm.ts.After(after)) || byID[pm.id] != nil {
			continue
		}
		bm := &bridgev2.BackfillMessage{ConvertedMessage: convert(pm), Sender: l.sender(conn, pm.nick), ID: pm.id, Timestamp: pm.ts}
		byID[pm.id] = bm
		resp.Messages = append(resp.Messages, bm)
	}
	if !p.Forward {
		resp.HasMore = lines >= count && !oldest.IsZero()
		if !oldest.IsZero() {
			resp.Cursor = networkid.PaginationCursor("timestamp=" + serverTime(oldest))
		}
	}
	return resp, nil
}
