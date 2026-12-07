package api

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	metaconnector "go.mau.fi/mautrix-meta/pkg/connector"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-whatsapp/pkg/connector"
	"go.mau.fi/mautrix-whatsapp/pkg/waid"
	"go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/localmx"
	"most/core/store"
)

// Rosters (directory.md "Rosters"): the reads each network's account makes beyond its contact
// directory, run by the directory scheduler.

// rosterSource is one account's roster jobs.
type rosterSource interface {
	jobs() []directory.RosterJob
	step(ctx context.Context, job, cursor string) (directory.RosterStep, error)
}

func (t *bridgeTarget) RosterJobs() []directory.RosterJob {
	if t.roster == nil {
		return nil
	}
	return t.roster.jobs()
}

func (t *bridgeTarget) RosterStep(ctx context.Context, job, cursor string) (directory.RosterStep, error) {
	if t.roster == nil {
		return directory.RosterStep{Done: true}, nil
	}
	return t.roster.step(ctx, job, cursor)
}

// rosterOf is an account's roster source, nil for a network without one.
func (c *Core) rosterOf(network, accountID string, mx *localmx.Connector, br *bridgev2.Bridge, login *bridgev2.UserLogin) rosterSource {
	switch network {
	case "whatsapp":
		if wa, ok := login.Client.(*connector.WhatsAppClient); ok && wa.Client != nil {
			return &whatsappRoster{c: c, accountID: accountID, mx: mx, br: br, login: login, wa: wa}
		}
	case "messenger":
		if m, ok := login.Client.(*metaconnector.MetaClient); ok && m.Client != nil {
			return &messengerRoster{c: c, accountID: accountID, mx: mx, client: m, br: br, login: login}
		}
	}
	if f := rosterFactories[network]; f != nil && login != nil && login.Client != nil {
		return f(c, accountID, mx, br, login)
	}
	return nil
}

// messengerRoster reads the Messenger friends list (directory.md "Rosters"). The first read asks for
// one small page; the whole list is read only after that succeeded.
type messengerRoster struct {
	c         *Core
	accountID string
	mx        *localmx.Connector
	client    *metaconnector.MetaClient
	br        *bridgev2.Bridge
	login     *bridgev2.UserLogin
}

const (
	rosterMessengerFriends = "messenger.friends"
	friendsTestLimit       = 20
	friendsLimit           = 2000
	friendsTestedKey       = "roster/messenger.friends/tested"
)

func (r *messengerRoster) jobs() []directory.RosterJob {
	return []directory.RosterJob{
		{Name: rosterMessengerFriends, Every: 30 * 24 * time.Hour, Pause: 10 * time.Minute, DayBudget: 2},
		{Name: rosterMessengerThreads, Pause: threadsPause, DayBudget: threadsDay, History: true, Night: true},
	}
}

func (r *messengerRoster) step(ctx context.Context, job, cursor string) (directory.RosterStep, error) {
	if job == rosterMessengerThreads {
		return r.threads(ctx, cursor)
	}
	if job != rosterMessengerFriends {
		return directory.RosterStep{Done: true}, nil
	}
	tested, err := r.c.Store.SourceState(ctx, r.accountID, friendsTestedKey)
	if err != nil {
		return directory.RosterStep{}, err
	}
	limit := int64(friendsLimit)
	if tested == "" {
		limit = friendsTestLimit
	}
	resp, err := r.client.Client.ExecuteTasks(ctx, &socket.GetContactsTask{Limit: limit})
	if err != nil {
		return directory.RosterStep{}, directory.Classify(err)
	}
	friends := messengerFriends(resp)
	for _, f := range friends {
		id, err := r.mx.EnsureRosterIdentity(ctx, r.accountID, metaid.MakeUserID(f.id), f.name, "friend")
		if err != nil {
			return directory.RosterStep{}, err
		}
		if err = r.c.Store.SetIdentityExtraField(ctx, id, store.ConnectionDegreeField, 1); err != nil {
			return directory.RosterStep{}, err
		}
	}
	r.c.log.Info().Str("account", r.accountID).Int64("limit", limit).Int("friends", len(friends)).Msg("Read Messenger friends")
	if tested == "" {
		if err = r.c.Store.SetSourceState(ctx, r.accountID, friendsTestedKey, "1"); err != nil {
			return directory.RosterStep{}, err
		}
		// The test page succeeded: the whole list in an hour.
		return directory.RosterStep{Done: true, Changed: len(friends) > 0, Wait: time.Hour}, nil
	}
	return directory.RosterStep{Done: true, Changed: len(friends) > 0}, nil
}

type messengerFriend struct {
	id   int64
	name string
}

// messengerFriends are the contact rows Messenger marks as the user's Facebook friends.
func messengerFriends(t *table.LSTable) []messengerFriend {
	if t == nil {
		return nil
	}
	seen := map[int64]bool{}
	var out []messengerFriend
	add := func(id int64, name string, rel table.ContactViewerRelationship) {
		if id == 0 || rel != table.FACEBOOK_FRIEND || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, messengerFriend{id: id, name: name})
	}
	for _, c := range t.LSDeleteThenInsertContact {
		if c != nil {
			add(c.GetFBID(), c.GetName(), c.ContactViewerRelationship)
		}
	}
	for _, c := range t.LSVerifyContactRowExists {
		if c != nil {
			add(c.GetFBID(), c.GetName(), c.ContactViewerRelationship)
		}
	}
	return out
}

// whatsappRoster reads the groups a WhatsApp account is in, with their members.
type whatsappRoster struct {
	c         *Core
	accountID string
	mx        *localmx.Connector
	br        *bridgev2.Bridge
	login     *bridgev2.UserLogin
	wa        *connector.WhatsAppClient
}

const (
	rosterWhatsAppGroups  = "whatsapp.groups"
	rosterWhatsAppNumbers = "whatsapp.numbers"
	rosterWhatsAppHistory = "whatsapp.history"
	// numbersBatch numbers per request, numbersDay requests a day, each number asked again only
	// after numbersAgain (directory.md "Rosters").
	numbersBatch = 20
	numbersDay   = 3
	numbersAgain = 30 * 24 * time.Hour
	numbersPause = 10 * time.Minute
	// numbersIdle is how long to wait before looking for new card numbers again.
	numbersIdle = 6 * time.Hour
)

func (r *whatsappRoster) jobs() []directory.RosterJob {
	return []directory.RosterJob{
		{Name: rosterWhatsAppGroups, Every: directory.Weekly, DayBudget: 1},
		{Name: rosterWhatsAppNumbers, Every: numbersIdle, Pause: numbersPause, DayBudget: numbersDay},
		{Name: rosterWhatsAppHistory, Every: 24 * time.Hour, DayBudget: 1},
	}
}

func (r *whatsappRoster) step(ctx context.Context, job, cursor string) (directory.RosterStep, error) {
	switch job {
	case rosterWhatsAppGroups:
		return r.groups(ctx)
	case rosterWhatsAppNumbers:
		return r.numbers(ctx)
	case rosterWhatsAppHistory:
		return r.history(ctx)
	}
	return directory.RosterStep{Done: true}, nil
}

// numbers asks WhatsApp which of up to numbersBatch card numbers have an account, and writes the
// accounts it finds; WhatsApp also records each found account's privacy ID.
func (r *whatsappRoster) numbers(ctx context.Context) (directory.RosterStep, error) {
	now := time.Now()
	asked := map[string]int64{}
	if _, err := r.c.Store.SourceStateJSON(ctx, r.accountID, "roster/whatsapp.numbers/asked", &asked); err != nil {
		return directory.RosterStep{}, err
	}
	phones, err := r.c.Store.CardPhonesNotOn(ctx, "whatsapp")
	if err != nil {
		return directory.RosterStep{}, err
	}
	self := "+" + r.wa.JID.User
	batch, more := numbersToAsk(phones, asked, self, now)
	if len(batch) == 0 {
		return directory.RosterStep{Done: true, Wait: numbersIdle}, nil
	}
	resp, err := r.wa.Client.IsOnWhatsApp(ctx, batch)
	if err != nil {
		return directory.RosterStep{}, directory.Classify(err)
	}
	for _, p := range batch {
		asked[p] = now.UnixMilli()
	}
	for k, ts := range asked {
		if now.Sub(time.UnixMilli(ts)) > numbersAgain {
			delete(asked, k)
		}
	}
	if err = r.c.Store.SetSourceStateJSON(ctx, r.accountID, "roster/whatsapp.numbers/asked", asked); err != nil {
		return directory.RosterStep{}, err
	}
	changed := false
	for _, a := range resp {
		if !a.IsIn {
			continue
		}
		jid := a.PhoneNumber
		if jid.IsEmpty() || jid.Server != types.DefaultUserServer {
			jid = a.JID
		}
		if jid.Server != types.DefaultUserServer {
			continue
		}
		if _, err = r.mx.EnsureRosterIdentity(ctx, r.accountID, waid.MakeUserID(jid), "", "address_book"); err != nil {
			return directory.RosterStep{}, err
		}
		changed = true
	}
	if !more {
		return directory.RosterStep{Done: true, Changed: changed, Wait: numbersIdle}, nil
	}
	return directory.RosterStep{Next: strconv.FormatInt(now.UnixMilli(), 10), Changed: changed}, nil
}

// numbersToAsk picks the next batch of numbers not asked within numbersAgain, without the user's
// own, and reports whether more remain.
func numbersToAsk(phones []string, asked map[string]int64, self string, now time.Time) ([]string, bool) {
	var out []string
	for _, p := range phones {
		if p == self || !strings.HasPrefix(p, "+") {
			continue
		}
		if ts, ok := asked[p]; ok && now.Sub(time.UnixMilli(ts)) < numbersAgain {
			continue
		}
		if len(out) == numbersBatch {
			return out, true
		}
		out = append(out, p)
	}
	return out, false
}

// groups reads every group the account is in, with its members, in one request.
func (r *whatsappRoster) groups(ctx context.Context) (directory.RosterStep, error) {
	groups, err := r.wa.Client.GetJoinedGroups(ctx)
	if err != nil {
		return directory.RosterStep{}, directory.Classify(err)
	}
	read, err := whatsappRosterRead(r.accountID, time.Now().UnixMilli(), groups, []string{r.wa.JID.User, r.wa.LID.User},
		func(group types.JID) int64 { return r.conversationOf(ctx, group) },
		func(user networkid.UserID, p types.GroupParticipant) (int64, error) {
			return r.mx.EnsureRosterIdentity(ctx, r.accountID, user, r.nameOf(ctx, p), "member")
		})
	if err != nil {
		return directory.RosterStep{}, err
	}
	if err = r.c.Store.ApplyRoster(ctx, read); err != nil {
		return directory.RosterStep{}, err
	}
	return directory.RosterStep{Done: true, Changed: len(read.Groups) > 0}, nil
}

// conversationOf is the group's chat in mux, 0 when the group has no portal.
func (r *whatsappRoster) conversationOf(ctx context.Context, group types.JID) int64 {
	key := networkid.PortalKey{ID: waid.MakePortalID(group)}
	if r.br.Config.SplitPortals {
		key.Receiver = r.login.ID
	}
	portal, err := r.br.GetExistingPortalByKey(ctx, key)
	if err != nil || portal == nil || portal.MXID == "" {
		return 0
	}
	id, _, err := r.c.Store.ConversationIDByNativeID(ctx, string(portal.MXID))
	if err != nil {
		return 0
	}
	return id
}

// nameOf is a member's name from the account's own contact store, read locally.
func (r *whatsappRoster) nameOf(ctx context.Context, p types.GroupParticipant) string {
	for _, jid := range []types.JID{p.PhoneNumber, p.LID, p.JID} {
		if jid.IsEmpty() {
			continue
		}
		if ci, err := r.wa.Client.Store.Contacts.GetContact(ctx, jid); err == nil && ci.Found {
			for _, n := range []string{ci.FullName, ci.FirstName, ci.PushName, ci.BusinessName} {
				if n != "" {
					return n
				}
			}
		}
	}
	return ""
}

// whatsappRosterRead turns WhatsApp's group list into a complete roster read: each member by phone
// number when WhatsApp gives it, else by privacy ID, without the user.
func whatsappRosterRead(accountID string, now int64, groups []*types.GroupInfo, self []string,
	conversation func(types.JID) int64, member func(networkid.UserID, types.GroupParticipant) (int64, error)) (store.RosterRead, error) {
	read := store.RosterRead{AccountID: accountID, Full: true, Now: now}
	for _, gi := range groups {
		if gi == nil {
			continue
		}
		g := store.RosterGroup{NativeID: gi.JID.String(), Title: gi.Name, Size: len(gi.Participants), Complete: true,
			ConversationID: conversation(gi.JID)}
		for _, p := range gi.Participants {
			jid := p.JID
			if jid.Server == types.HiddenUserServer && !p.PhoneNumber.IsEmpty() {
				jid = p.PhoneNumber
			}
			if jid.User == "" || slices.Contains(self, jid.User) {
				continue // the user
			}
			id, err := member(waid.MakeUserID(jid), p)
			if err != nil {
				return read, err
			}
			g.Members = append(g.Members, id)
		}
		read.Groups = append(read.Groups, g)
	}
	return read, nil
}

// historySenders counts, per group and sender, the messages in the history WhatsApp sent at linking
// that the bridge still keeps, with the first and last time, in seconds. It never reads the text.
const historySenders = `SELECT chat_jid, sender_jid, COUNT(*), MIN(timestamp), MAX(timestamp)
	FROM whatsapp_history_sync_message
	WHERE bridge_id = $1 AND user_login_id = $2 AND chat_jid LIKE '%@g.us'
	GROUP BY chat_jid, sender_jid ORDER BY chat_jid, sender_jid`

// historySender is one sender's messages in one group's history.
type historySender struct {
	chat, sender string
	count        int
	first, last  int64 // Unix seconds
}

// history records who wrote in each group and when from the bridge's kept history, read locally
// (directory.md "Rosters"). It makes no network request.
func (r *whatsappRoster) history(ctx context.Context) (directory.RosterStep, error) {
	rows, err := r.br.DB.Database.Query(ctx, historySenders, r.br.ID, r.login.ID)
	if err != nil {
		return directory.RosterStep{}, err
	}
	var senders []historySender
	for rows.Next() {
		var h historySender
		if err = rows.Scan(&h.chat, &h.sender, &h.count, &h.first, &h.last); err != nil {
			rows.Close()
			return directory.RosterStep{}, err
		}
		senders = append(senders, h)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return directory.RosterStep{}, err
	}
	groups, err := whatsappHistoryActivity(senders, []string{r.wa.JID.User, r.wa.LID.User},
		func(group types.JID) int64 { return r.conversationOf(ctx, group) },
		func(user networkid.UserID, jid types.JID) (int64, error) {
			return r.mx.EnsureRosterIdentity(ctx, r.accountID, user, r.nameOf(ctx, types.GroupParticipant{JID: jid}), "member")
		})
	if err != nil {
		return directory.RosterStep{}, err
	}
	if err = r.c.Store.ApplyRosterActivity(ctx, r.accountID, groups); err != nil {
		return directory.RosterStep{}, err
	}
	return directory.RosterStep{Done: true, Changed: len(groups) > 0}, nil
}

// whatsappHistoryActivity turns history counts into roster activity, without the user and
// without senders WhatsApp gave no account for.
func whatsappHistoryActivity(senders []historySender, self []string, conversation func(types.JID) int64,
	member func(networkid.UserID, types.JID) (int64, error)) ([]store.RosterActivity, error) {
	var out []store.RosterActivity
	for _, h := range senders {
		chat, err := types.ParseJID(h.chat)
		if err != nil || chat.Server != types.GroupServer {
			continue
		}
		jid, err := types.ParseJID(h.sender)
		if err != nil || jid.User == "" || slices.Contains(self, jid.User) ||
			(jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer) {
			continue
		}
		if len(out) == 0 || out[len(out)-1].NativeID != h.chat {
			out = append(out, store.RosterActivity{NativeID: h.chat, ConversationID: conversation(chat)})
		}
		id, err := member(waid.MakeUserID(jid), jid)
		if err != nil {
			return nil, err
		}
		g := &out[len(out)-1]
		g.Members = append(g.Members, store.RosterMemberActivity{IdentityID: id, Messages: h.count,
			FirstTS: h.first * 1000, LastTS: h.last * 1000})
	}
	return out, nil
}
