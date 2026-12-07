package api

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"slices"
	"strings"
	"unicode/utf8"

	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/store"
)

type mentionCandidate struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Handle string `json:"handle,omitempty"`
	Avatar string `json:"avatar,omitempty"`
}

type mentionRecipient struct {
	mentionCandidate
	mxid id.UserID
}

type mentionSpan struct {
	ID    string `json:"id"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

var errMentionUnavailable = errors.New("mention unavailable in this chat; choose the person again")
var errMentionSpan = errors.New("mention no longer matches the message text; choose the person again")

// Each enabled connector's pinned outgoing converter encodes native user mentions.
// Check the room's own capabilities as well, because connectors distinguish room types.
func supportsNativeMentions(network string) bool {
	switch network {
	case "whatsapp", "slack", "telegram", "signal", "discord", "messenger", "instagram", "linkedin":
		return true
	}
	return false
}

func (c *Core) mentionRoom(conversationID int64, profileID string) (*chatRoom, error) {
	ctx := c.ctx
	conv, err := c.Store.GetConversation(ctx, conversationID)
	if err != nil || conv == nil {
		return nil, err
	}
	if !supportsNativeMentions(conv.Network) || conv.Request || (conv.Kind != "group" && conv.Kind != "dm") {
		return nil, nil
	}
	accounts, all, err := c.reads.ProfileAccounts(ctx, profileID)
	if err != nil || (!all && !accounts[conv.AccountID]) {
		return nil, err
	}
	if !all {
		scope, err := c.reads.LoadMembership(ctx)
		if err != nil || !scope.In(conv, profileID) {
			return nil, err
		}
	}
	bridgeID, key, valid := localmx.ParseRoomID(id.RoomID(conv.NativeID))
	loginID := localmx.LoginOfAccount(bridgeID, conv.AccountID)
	if !valid || bridgeID != conv.Network || key.ID == "" || loginID == "" || (key.Receiver != "" && key.Receiver != loginID) {
		return nil, nil
	}
	if _, err := c.bridge(bridgeID); err != nil {
		return nil, nil
	}
	r, err := c.chatRoomFor(conv)
	if err != nil {
		return nil, err
	}
	if r.portal == nil || r.portal.MXID != r.roomID || r.portal.UserBlocked || r.portal.MessageRequest ||
		r.login == nil || r.login.ID != loginID || r.login.UserMXID != localmx.OwnerMXID ||
		r.login.Client == nil || !r.login.Client.IsLoggedIn() {
		return nil, nil
	}
	// A shared portal's queue may choose any usable login linked to it. Mentions require
	// a unique exact link so its roster cannot authorize a send through a different account.
	if key.Receiver == "" {
		links, err := r.h.br.DB.UserPortal.GetAllForUserInPortal(ctx, localmx.OwnerMXID, key)
		if err != nil || len(links) != 1 || links[0].LoginID != loginID {
			return nil, err
		}
	}
	owner, err := c.Store.GetState(ctx, conv.NativeID, event.StateMember.Type, localmx.OwnerMXID.String())
	if err != nil || owner == nil {
		return nil, err
	}
	var member event.MemberEventContent
	if json.Unmarshal(owner.Content, &member) != nil || member.Membership != event.MembershipJoin {
		return nil, nil
	}
	caps := roomCaps(ctx, r.login.Client, r.portal)
	if caps == nil || caps.Formatting[event.FmtUserLink] != event.CapLevelFullySupported {
		return nil, nil
	}
	return r, nil
}

func (c *Core) joinedMentionRecipients(room *chatRoom) ([]mentionRecipient, error) {
	conv := room.conv
	roster, err := c.calendarRoster(conv)
	if err != nil || roster == nil {
		return nil, err
	}
	result := make([]mentionRecipient, 0, len(roster.Members))
	for _, m := range roster.Members {
		native := m.native
		if m.joinedNative != "" {
			native = m.joinedNative
		}
		handle := strings.TrimSpace(m.handle)
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = strings.TrimPrefix(handle, "@")
		}
		target := networkid.UserID(native)
		if m.Self || m.selfLinked || target == "" || name == "" {
			continue
		}
		if room.login != nil && room.login.Client.IsThisUser(c.ctx, target) {
			continue
		}
		if room.h != nil && room.h.net.CanMentionUser != nil && !room.h.net.CanMentionUser(c.ctx, room.login.Client, target) {
			continue
		}
		mxid := localmx.GhostMXID(conv.Network, target)
		token := sha256.Sum256([]byte(conv.AccountID + "\x00" + conv.NativeID + "\x00" + mxid.String()))
		candidate := mentionCandidate{ID: fmt.Sprintf("%x", token), Name: name, Handle: handle}
		if strings.HasPrefix(m.Avatar, "mxc://most.local/") {
			candidate.Avatar = m.Avatar
		}
		result = append(result, mentionRecipient{mentionCandidate: candidate, mxid: mxid})
	}
	slices.SortFunc(result, func(a, b mentionRecipient) int {
		if n := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})
	return result, nil
}

func (c *Core) mentionCandidates(conversationID int64, profileID string) ([]mentionCandidate, error) {
	out := []mentionCandidate{}
	room, err := c.mentionRoom(conversationID, profileID)
	if err != nil || room == nil {
		return out, err
	}
	rows, err := c.joinedMentionRecipients(room)
	for _, row := range rows {
		out = append(out, row.mentionCandidate)
	}
	return out, err
}

func (c *Core) sendMentionText(conversationID int64, profileID, text, replyTo string, spans []mentionSpan) (*store.Item, error) {
	if len(spans) > maxMentionSpans {
		return nil, errMentionSpan
	}
	room, err := c.mentionRoom(conversationID, profileID)
	if err != nil {
		return nil, err
	}
	if room == nil {
		return nil, errMentionUnavailable
	}
	recipients, err := c.joinedMentionRecipients(room)
	if err != nil {
		return nil, err
	}
	evt, err := mentionTextEvent(room.roomID, text, id.EventID(replyTo), spans, recipients)
	if err != nil {
		return nil, err
	}
	it, err := c.sendDirectBridgeEvent(room.conv, profileID, evt)
	if err == nil {
		c.clearConversationDraft(conversationID)
	}
	return it, err
}

const maxMentionSpans = 32

func mentionTextEvent(room id.RoomID, text string, replyTo id.EventID, spans []mentionSpan, recipients []mentionRecipient) (*event.Event, error) {
	if !utf8.ValidString(text) || len(spans) == 0 || len(spans) > maxMentionSpans || len(spans) > len(text)/2 {
		return nil, errMentionSpan
	}
	targets := make(map[string]id.UserID, len(recipients))
	for _, recipient := range recipients {
		targets[recipient.ID] = recipient.mxid
	}
	// UTF-16 indices in the composer cannot address half of a surrogate pair.
	offsets := make(map[int]int, utf8.RuneCountInString(text)+1)
	units := 0
	for pos, r := range text {
		offsets[units] = pos
		units++
		if r > 0xFFFF {
			units++
		}
	}
	offsets[units] = len(text)
	spans = slices.Clone(spans)
	slices.SortFunc(spans, func(a, b mentionSpan) int { return cmp.Compare(a.Start, b.Start) })
	var body strings.Builder
	escaped := func(text string) string { return strings.ReplaceAll(html.EscapeString(text), "\n", "<br>") }
	mentions := &event.Mentions{}
	last := 0
	for _, span := range spans {
		start, startOK := offsets[span.Start]
		end, endOK := offsets[span.End]
		if !startOK || !endOK || start < last || end <= start+1 || text[start] != '@' || strings.ContainsAny(text[start:end], "\r\n") {
			return nil, errMentionSpan
		}
		target, ok := targets[span.ID]
		if !ok {
			return nil, errMentionUnavailable
		}
		body.WriteString(escaped(text[last:start]))
		fmt.Fprintf(&body, `<a href="%s">%s</a>`, html.EscapeString(target.URI().MatrixToURL()), escaped(text[start:end]))
		if !slices.Contains(mentions.UserIDs, target) {
			mentions.UserIDs = append(mentions.UserIDs, target)
		}
		last = end
	}
	body.WriteString(escaped(text[last:]))
	evt := localmx.TextEvent(room, text, replyTo)
	content := evt.Content.AsMessage()
	content.Format, content.FormattedBody, content.Mentions = event.FormatHTML, body.String(), mentions
	return evt, nil
}
