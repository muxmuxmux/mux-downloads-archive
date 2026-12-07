//go:build !no_telegram

package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	telegram "go.mau.fi/mautrix-telegram/pkg/connector"
	"go.mau.fi/mautrix-telegram/pkg/connector/ids"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgerr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/localmx"
	"most/core/networks"
	"most/core/store"
)

// Telegram's roster (directory.md "Rosters"): every dialog, 100 per page, then the members of each
// group of at most 50. Never contacts.importContacts.

const (
	rosterTelegramGroups = "telegram.groups"
	telegramDialogPage   = 100
)

func init() {
	rosterFactories["telegram"] = func(c *Core, accountID string, mx *localmx.Connector, br *bridgev2.Bridge, login *bridgev2.UserLogin) rosterSource {
		if _, ok := login.Client.(*telegram.TelegramClient); !ok {
			return nil
		}
		self, _ := ids.ParseUserLoginID(login.ID)
		r := &telegramRoster{c: c, accountID: accountID, mx: mx, br: br, login: login, self: self}
		r.q = &queuedRoster{c: c, accountID: accountID, job: rosterTelegramGroups, batch: 1, list: r.list, read: r.read}
		return r
	}
}

type telegramRoster struct {
	c         *Core
	accountID string
	mx        *localmx.Connector
	br        *bridgev2.Bridge
	login     *bridgev2.UserLogin
	self      int64
	q         *queuedRoster
}

func (r *telegramRoster) jobs() []directory.RosterJob {
	return []directory.RosterJob{{Name: rosterTelegramGroups, Every: directory.Weekly, Pause: 20 * time.Second, DayBudget: 100}}
}

func (r *telegramRoster) step(ctx context.Context, job, cursor string) (directory.RosterStep, error) {
	if job != rosterTelegramGroups {
		return directory.RosterStep{Done: true}, nil
	}
	return r.q.step(ctx, cursor)
}

// telegramOffset is where the next dialog page starts: the last dialog of the previous page.
type telegramOffset struct {
	Date int    `json:"date"`
	ID   int    `json:"id"`
	Type string `json:"type"`
	Peer int64  `json:"peer"`
	Hash int64  `json:"hash,omitempty"`
}

func (o telegramOffset) inputPeer() tg.InputPeerClass {
	switch o.Type {
	case "user":
		return &tg.InputPeerUser{UserID: o.Peer, AccessHash: o.Hash}
	case "chat":
		return &tg.InputPeerChat{ChatID: o.Peer}
	case "channel":
		return &tg.InputPeerChannel{ChannelID: o.Peer, AccessHash: o.Hash}
	}
	return &tg.InputPeerEmpty{}
}

func telegramRosterErr(err error) error {
	if d, ok := tgerr.AsFloodWait(err); ok {
		return &directory.RateLimitError{Wait: d, Err: err}
	}
	if tgerr.Is(err, "AUTH_KEY_UNREGISTERED", "SESSION_REVOKED", "USER_DEACTIVATED") {
		return errors.Join(directory.ErrAuth, err)
	}
	return err
}

func (r *telegramRoster) list(ctx context.Context, cursor string) (rosterListPage, error) {
	api, err := networks.TelegramAPI(r.login)
	if err != nil {
		return rosterListPage{}, err
	}
	req := &tg.MessagesGetDialogsRequest{OffsetPeer: &tg.InputPeerEmpty{}, Limit: telegramDialogPage}
	if cursor != "" {
		var o telegramOffset
		if err = json.Unmarshal([]byte(cursor), &o); err == nil {
			req.OffsetDate, req.OffsetID, req.OffsetPeer = o.Date, o.ID, o.inputPeer()
		}
	}
	res, err := api.MessagesGetDialogs(ctx, req)
	if err != nil {
		return rosterListPage{}, telegramRosterErr(err)
	}
	dialogs, ok := res.AsModified()
	if !ok {
		return rosterListPage{Done: true}, nil
	}
	_, all := res.(*tg.MessagesDialogs)
	page, next := telegramDialogGroups(dialogs.GetDialogs(), dialogs.GetChats(), dialogs.GetMessages(), dialogs.GetUsers())
	for i := range page.Groups {
		page.Groups[i].ConversationID = r.conversationOf(ctx, page.Groups[i].NativeID)
	}
	if all || len(dialogs.GetDialogs()) < telegramDialogPage || next == nil {
		page.Done = true
		return page, nil
	}
	b, _ := json.Marshal(next)
	page.Next = string(b)
	if page.Next == cursor {
		page.Done, page.Next = true, ""
	}
	return page, nil
}

// telegramDialogGroups sorts one dialog page's groups: basic groups and supergroups of at most 50
// members to read, larger ones to record with their count. Broadcast channels, deactivated, left,
// migrated and forbidden groups are skipped. It also returns the next page's offset, nil when the
// page cannot give one.
func telegramDialogGroups(dialogs []tg.DialogClass, chats []tg.ChatClass, messages []tg.MessageClass, users []tg.UserClass) (rosterListPage, *telegramOffset) {
	var page rosterListPage
	byChat := map[int64]*tg.Chat{}
	byChannel := map[int64]*tg.Channel{}
	for _, c := range chats {
		switch v := c.(type) {
		case *tg.Chat:
			byChat[v.ID] = v
		case *tg.Channel:
			byChannel[v.ID] = v
		}
	}
	add := func(p rosterPending) {
		// A count of 0 is unknown: the read itself shows the size.
		if p.Size <= rosterSmall {
			page.Read = append(page.Read, p)
			return
		}
		page.Groups = append(page.Groups, store.RosterGroup{NativeID: p.ID, Kind: p.Kind, Title: p.Title, Size: p.Size})
	}
	for _, d := range dialogs {
		dialog, ok := d.(*tg.Dialog)
		if !ok {
			continue
		}
		switch peer := dialog.Peer.(type) {
		case *tg.PeerChat:
			c := byChat[peer.ChatID]
			if c == nil || c.Deactivated || c.Left || c.MigratedTo != nil {
				continue
			}
			add(rosterPending{ID: string(ids.MakePortalID(ids.PeerTypeChat, c.ID)), Kind: "group", Title: c.Title, Size: c.ParticipantsCount})
		case *tg.PeerChannel:
			c := byChannel[peer.ChannelID]
			if c == nil || c.Broadcast || !c.Megagroup || c.Left || c.Min {
				continue
			}
			size, _ := c.GetParticipantsCount()
			hash, _ := c.GetAccessHash()
			add(rosterPending{ID: string(ids.MakePortalID(ids.PeerTypeChannel, c.ID)), Kind: "group", Title: c.Title, Size: size, Hash: hash})
		}
	}
	return page, telegramNextOffset(dialogs, messages, users, byChannel)
}

// telegramNextOffset is the offset after the page's last dialog.
func telegramNextOffset(dialogs []tg.DialogClass, messages []tg.MessageClass, users []tg.UserClass, channels map[int64]*tg.Channel) *telegramOffset {
	if len(dialogs) == 0 {
		return nil
	}
	last, ok := dialogs[len(dialogs)-1].(*tg.Dialog)
	if !ok {
		return nil
	}
	o := &telegramOffset{ID: last.TopMessage}
	for _, m := range messages {
		if m.GetID() != last.TopMessage {
			continue
		}
		var peer tg.PeerClass
		var date int
		switch v := m.(type) {
		case *tg.Message:
			peer, date = v.PeerID, v.Date
		case *tg.MessageService:
			peer, date = v.PeerID, v.Date
		default:
			continue
		}
		if telegramSamePeer(peer, last.Peer) {
			o.Date = date
			break
		}
	}
	switch p := last.Peer.(type) {
	case *tg.PeerUser:
		o.Type, o.Peer = "user", p.UserID
		for _, u := range users {
			if v, ok := u.(*tg.User); ok && v.ID == p.UserID {
				o.Hash, _ = v.GetAccessHash()
			}
		}
	case *tg.PeerChat:
		o.Type, o.Peer = "chat", p.ChatID
	case *tg.PeerChannel:
		o.Type, o.Peer = "channel", p.ChannelID
		if c := channels[p.ChannelID]; c != nil {
			o.Hash, _ = c.GetAccessHash()
		}
	}
	return o
}

func telegramSamePeer(a, b tg.PeerClass) bool {
	switch x := a.(type) {
	case *tg.PeerUser:
		y, ok := b.(*tg.PeerUser)
		return ok && x.UserID == y.UserID
	case *tg.PeerChat:
		y, ok := b.(*tg.PeerChat)
		return ok && x.ChatID == y.ChatID
	case *tg.PeerChannel:
		y, ok := b.(*tg.PeerChannel)
		return ok && x.ChannelID == y.ChannelID
	}
	return false
}

// read asks for one group's members: getFullChat for a basic group, one getParticipants page for a
// supergroup.
func (r *telegramRoster) read(ctx context.Context, groups []rosterPending) ([]store.RosterGroup, error) {
	api, err := networks.TelegramAPI(r.login)
	if err != nil {
		return nil, err
	}
	var out []store.RosterGroup
	for _, p := range groups {
		pt, id, _, err := ids.ParsePortalID(networkid.PortalID(p.ID))
		if err != nil {
			continue
		}
		var members []int64
		var users []tg.UserClass
		count := p.Size
		readable := true
		switch pt {
		case ids.PeerTypeChat:
			full, err := api.MessagesGetFullChat(ctx, id)
			if err != nil {
				return nil, telegramRosterErr(err)
			}
			users = full.Users
			cf, ok := full.FullChat.(*tg.ChatFull)
			if !ok || cf == nil {
				readable = false
				break
			}
			parts, ok := cf.Participants.(*tg.ChatParticipants)
			if !ok {
				readable = false
				break
			}
			for _, part := range parts.Participants {
				members = append(members, part.GetUserID())
			}
			count = max(count, len(members))
		case ids.PeerTypeChannel:
			res, err := api.ChannelsGetParticipants(ctx, &tg.ChannelsGetParticipantsRequest{
				Channel: &tg.InputChannel{ChannelID: id, AccessHash: p.Hash},
				Filter:  &tg.ChannelParticipantsRecent{},
				Limit:   rosterSmall + 1,
			})
			if err != nil {
				return nil, telegramRosterErr(err)
			}
			parts, ok := res.(*tg.ChannelsChannelParticipants)
			if !ok {
				readable = false
				break
			}
			users, count = parts.Users, parts.Count
			members = telegramChannelMembers(parts.Participants)
		default:
			continue
		}
		g, err := telegramRosterGroup(p, members, users, count, readable, r.self,
			func(u networkid.UserID, name string) (int64, error) {
				return r.mx.EnsureRosterIdentity(ctx, r.accountID, u, name, "member")
			})
		if err != nil {
			return nil, err
		}
		g.ConversationID = r.conversationOf(ctx, p.ID)
		out = append(out, g)
	}
	return out, nil
}

// telegramChannelMembers are the user IDs of a supergroup's current participants.
func telegramChannelMembers(parts []tg.ChannelParticipantClass) []int64 {
	var out []int64
	for _, part := range parts {
		switch v := part.(type) {
		case *tg.ChannelParticipant:
			out = append(out, v.UserID)
		case *tg.ChannelParticipantSelf:
			out = append(out, v.UserID)
		case *tg.ChannelParticipantCreator:
			out = append(out, v.UserID)
		case *tg.ChannelParticipantAdmin:
			out = append(out, v.UserID)
		}
	}
	return out
}

// telegramRosterGroup is one group's read: its members by Telegram user ID, named from the
// response's users, without the user, deleted accounts or bots. A group whose answer lists fewer
// members than its count (hidden members) or more than 50 keeps only its count.
func telegramRosterGroup(p rosterPending, members []int64, users []tg.UserClass, count int, readable bool, self int64,
	ensure func(networkid.UserID, string) (int64, error)) (store.RosterGroup, error) {
	g := store.RosterGroup{NativeID: p.ID, Kind: "group", Title: p.Title, Size: max(count, p.Size)}
	if !readable || count > rosterSmall || len(members) < count {
		return g, nil
	}
	byID := map[int64]*tg.User{}
	for _, u := range users {
		if v, ok := u.(*tg.User); ok {
			byID[v.ID] = v
		}
	}
	var list []rosterUser
	for _, id := range members {
		u := byID[id]
		if u != nil && (u.Deleted || u.Bot) {
			continue
		}
		name := ""
		if u != nil {
			name = strings.TrimSpace(u.FirstName + " " + u.LastName)
		}
		list = append(list, rosterUser{ID: ids.MakeUserID(id), Name: name})
	}
	ms, err := rosterMembers(list, func(u networkid.UserID) bool { return u == ids.MakeUserID(self) }, ensure)
	if err != nil {
		return g, err
	}
	g.Members, g.Complete = ms, true
	return g, nil
}

// conversationOf is a group's chat in mux, 0 when it has none.
func (r *telegramRoster) conversationOf(ctx context.Context, nativeID string) int64 {
	pt, id, _, err := ids.ParsePortalID(networkid.PortalID(nativeID))
	if err != nil {
		return 0
	}
	key := ids.InternalMakePortalKey(pt, id, 0, r.login.ID)
	if r.br.Config.SplitPortals {
		key.Receiver = r.login.ID
	}
	return r.c.portalConversation(ctx, r.br, key)
}
