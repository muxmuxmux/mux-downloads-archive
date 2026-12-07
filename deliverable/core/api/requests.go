package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/networks"
	"most/core/sources/github"
	"most/core/store"
)

// Requests (requests.md): pending message requests, the polled requests that are not chats, and
// the Not in contacts chats; the user's Accept, Decline and Dismiss; and one quiet notification per
// new request.

const (
	requestsEvery = 45 * time.Minute
	// requestsOpenGap is how old the last read must be for the app's coming to the foreground to
	// read again.
	requestsOpenGap = 10 * time.Minute
	// requestsRetry is how soon an account that is not connected yet is tried again.
	requestsRetry   = 5 * time.Minute
	requestsTimeout = time.Minute
	// requestsScope is the most_pref scope of the notification switch ("notify" = "off"), the
	// announced message requests ("notified/<conversation>") and dismissed Not in contacts chats
	// ("dismissed/<conversation>").
	requestsScope = "requests"
	// requestsSeededKey marks, in an account's source state, that its first read was done.
	requestsSeededKey = "requests/seeded"
	// requestKindMessage and requestKindContact are the kinds that are chats.
	requestKindMessage = "message"
	requestKindContact = "contact"
)

// polledKinds are the stored kinds each network's Requests hook answers for.
var polledKinds = map[string][]string{
	"discord": {store.RequestFriend},
	"reddit":  {store.RequestChat},
	"matrix":  {store.RequestChat},
}

// Message requests most may accept, and delete, through the connector (requests.md "What each
// network offers"): wherever the network's own client can. Discord has no delete call.
var (
	acceptMessageRequest = map[string]bool{"signal": true, "x": true, "discord": true, "messenger": true, "instagram": true, "linkedin": true}
	deleteMessageRequest = map[string]bool{"signal": true, "x": true, "messenger": true, "instagram": true, "linkedin": true}
)

// notInContactsNetworks are the networks without a request concept whose unknown senders are
// pointed out (requests.md "Requests view").
var notInContactsNetworks = []string{"whatsapp", "telegram"}

// RequestView is one row of the Requests view.
type RequestView struct {
	// ID is "conv:<conversation id>" for a chat (message or contact), "req:<id>" for a stored one.
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Network        string `json:"network"`
	AccountID      string `json:"account_id"`
	ConversationID int64  `json:"conversation_id,omitempty"`
	Name           string `json:"name"`
	Handle         string `json:"handle,omitempty"`
	Avatar         string `json:"avatar,omitempty"`
	Context        string `json:"context,omitempty"`
	Preview        string `json:"preview,omitempty"`
	TS             int64  `json:"ts"`
	// Accept and Decline are the buttons' labels, empty when most does not offer them.
	Accept  string `json:"accept,omitempty"`
	Decline string `json:"decline,omitempty"`
	OpenURL string `json:"open_url,omitempty"`
	// OpenChat says the request is a chat the user can read in most; Dismiss that it can be hidden.
	OpenChat bool `json:"open_chat,omitempty"`
	Dismiss  bool `json:"dismiss,omitempty"`
}

// requestsRuntime remembers when each account is next read.
type requestsRuntime struct {
	mu       sync.Mutex
	running  bool
	next     map[string]time.Time
	lastRead time.Time
}

func (c *Core) requestPrefs() map[string]string {
	p, err := c.Store.Prefs(c.ctx, requestsScope)
	if err != nil || p == nil {
		return map[string]string{}
	}
	return p
}

func (c *Core) requestsNotify() bool { return c.requestPrefs()["notify"] != "off" }

// messageRequestView builds the row of a pending message request.
func (c *Core) messageRequestView(conv *store.Conversation) *RequestView {
	v := &RequestView{ID: "conv:" + strconv.FormatInt(conv.ID, 10), Kind: requestKindMessage, Network: conv.Network,
		AccountID: conv.AccountID, ConversationID: conv.ID, Name: conv.Title, Avatar: conv.Avatar, TS: conv.LastActivityTS,
		Context: "Message request", OpenChat: true, OpenURL: c.conversationRequestLink(conv)}
	if p, err := c.Store.FirstIncomingSummary(c.ctx, conv.ID); err == nil && p != "" {
		v.Preview = p
	} else {
		v.Preview = conv.Preview
	}
	if acceptMessageRequest[conv.Network] {
		v.Accept = "Accept"
	}
	if deleteMessageRequest[conv.Network] {
		v.Decline = "Delete"
	}
	if invitesAsRequests(conv.Network) {
		// A room the user is only invited to (a Google Chat space): joining accepts, leaving declines.
		v.Context, v.Accept, v.Decline = "Invitation", "Accept", "Decline"
		if conv.Kind == "group" {
			v.Context = "Invitation to a space"
		}
	}
	return v
}

// invitesAsRequests reports whether a network's pending requests are room invitations
// (networks.Network.InvitesAsRequests).
func invitesAsRequests(network string) bool {
	n, err := networks.Get(network)
	return err == nil && n.InvitesAsRequests
}

func storedRequestView(r *store.StoredRequest) *RequestView {
	v := &RequestView{ID: "req:" + strconv.FormatInt(r.ID, 10), Kind: r.Kind, Network: r.Network, AccountID: r.AccountID,
		Name: r.Name, Handle: r.Handle, Avatar: r.Avatar, Context: r.Context, TS: r.TS, OpenURL: r.URL}
	switch r.Kind {
	case store.RequestFriend:
		if r.Network != steamNetwork {
			v.Accept, v.Decline = "Accept", "Ignore"
		}
	case store.RequestRepoInvite:
		v.Accept, v.Decline = "Accept", "Decline"
	case store.RequestOrgInvite:
		v.Accept = "Accept"
	}
	if v.Name == "" {
		v.Name = "Someone"
	}
	return v
}

// scopedRequests is the active profile's share of the requests (requests.md "In the hub and the
// rail"), by the same membership the hub's threads use: a chat request by its conversation, a
// stored one by its account (and a GitHub invitation's repository or organization). "" or
// Everything keeps them all.
type scopedRequests struct {
	convs  []*store.Conversation
	stored []*store.StoredRequest
}

func (c *Core) requestsIn(profileID string) (*scopedRequests, *store.Membership, error) {
	convs, err := c.Store.RequestConversations(c.ctx)
	if err != nil {
		return nil, nil, err
	}
	stored, err := c.Store.ListRequests(c.ctx)
	if err != nil {
		return nil, nil, err
	}
	m, err := c.Store.LoadMembership(c.ctx)
	if err != nil {
		return nil, nil, err
	}
	out := &scopedRequests{}
	for _, conv := range convs {
		if m.In(conv, profileID) {
			out.convs = append(out.convs, conv)
		}
	}
	for _, r := range stored {
		if m.In(r.ScopeConversation(), profileID) {
			out.stored = append(out.stored, r)
		}
	}
	return out, m, nil
}

// listRequests answers requests.list: the profile's pending requests newest first, then its Not in
// contacts chats.
func (c *Core) listRequests(profileID string) (map[string]any, error) {
	sc, m, err := c.requestsIn(profileID)
	if err != nil {
		return nil, err
	}
	pending := make([]*RequestView, 0, len(sc.convs)+len(sc.stored))
	for _, conv := range sc.convs {
		pending = append(pending, c.messageRequestView(conv))
	}
	for _, r := range sc.stored {
		pending = append(pending, storedRequestView(r))
	}
	sort.SliceStable(pending, func(i, j int) bool { return pending[i].TS > pending[j].TS })
	prefs := c.requestPrefs()
	contacts, err := c.Store.NotInContacts(c.ctx, notInContactsNetworks, time.Now().Add(-store.NotInContactsWindow).UnixMilli())
	if err != nil {
		return nil, err
	}
	others := []*RequestView{}
	for _, conv := range contacts {
		if prefs["dismissed/"+strconv.FormatInt(conv.ID, 10)] != "" || !m.In(conv, profileID) {
			continue
		}
		others = append(others, &RequestView{ID: "conv:" + strconv.FormatInt(conv.ID, 10), Kind: requestKindContact,
			Network: conv.Network, AccountID: conv.AccountID, ConversationID: conv.ID, Name: conv.Title, Avatar: conv.Avatar,
			Context: "Not in your contacts", Preview: conv.Preview, TS: conv.LastActivityTS, OpenChat: true, Dismiss: true,
			OpenURL: c.conversationRequestLink(conv)})
	}
	return map[string]any{"requests": pending, "not_in_contacts": others, "count": len(pending),
		"notify": prefs["notify"] != "off"}, nil
}

// requestCount is the rail badge in a profile: its pending requests, without Not in contacts.
func (c *Core) requestCount(profileID string) int {
	sc, _, err := c.requestsIn(profileID)
	if err != nil {
		return 0
	}
	return len(sc.convs) + len(sc.stored)
}

// publishRequestsChanged tells the UI the requests changed; it reads the count of the profile it
// shows. The event's count is Everything's.
func (c *Core) publishRequestsChanged() {
	c.publish(map[string]any{"type": "requests.changed", "count": c.requestCount("")})
}

// announceRequest publishes request.new. It notifies when the switch is on and the profiles the
// request belongs to deliver it now, as a message in that conversation would be (views.md "Profile
// notifications"); the event carries the same profile fields as item.added.
func (c *Core) announceRequest(v *RequestView, scope *store.Conversation) {
	category := conversationNoticeCategory(scope)
	evt := map[string]any{"type": "request.new", "request": v, "notify": false, "category": category, "notice_ts": v.TS}
	if c.requestsNotify() && c.noticeAllowed(c.ctx, category, v.TS) {
		d, m, err := c.deliveryOf(c.ctx, scope, time.Now(), false)
		fields, deliver := c.deliveryFieldsOf(d, m, err)
		for k, val := range fields {
			evt[k] = val
		}
		evt["notify"] = deliver
	}
	c.publish(evt)
}

// announceStoredRequest announces a new stored request with its requester's picture.
func (c *Core) announceStoredRequest(r *store.StoredRequest) {
	v := storedRequestView(r)
	v.Avatar = c.storedRequestPicture(c.ctx, r)
	c.announceRequest(v, r.ScopeConversation())
}

// requestChanged follows a chat becoming, or no longer being, a pending message request.
func (c *Core) requestChanged(ctx context.Context, convID int64, request bool) {
	c.log.Info().Int64("conversation", convID).Bool("request", request).Msg("Message request flag changed")
	c.publishRequestsChanged()
	c.publishHubChanged()
}

// noteMessageRequestItem announces a message request at its first message that would have notified
// (requests.md "Notifications"), once per conversation.
func (c *Core) noteMessageRequestItem(conv *store.Conversation) {
	key := "notified/" + strconv.FormatInt(conv.ID, 10)
	prefs := c.requestPrefs()
	if prefs[key] != "" {
		return
	}
	if err := c.Store.SetPref(c.ctx, requestsScope, key, "1"); err != nil {
		return
	}
	v := c.messageRequestView(conv)
	v.Avatar = c.messageRequestPicture(c.ctx, conv)
	c.announceRequest(v, conv)
}

// ---- reading the polled sources ----

func (c *Core) nextRequestsDue() int64 {
	r := &c.requests
	r.mu.Lock()
	defer r.mu.Unlock()
	var next int64
	for _, t := range r.next {
		if ms := t.UnixMilli(); next == 0 || ms < next {
			next = ms
		}
	}
	return next
}

// requestsOnOpen reads again when the app comes to the foreground and the last read is old.
func (c *Core) requestsOnOpen() {
	r := &c.requests
	r.mu.Lock()
	stale := time.Since(r.lastRead) > requestsOpenGap
	if stale {
		r.next = map[string]time.Time{}
	}
	r.mu.Unlock()
	if stale {
		c.pollRequests()
	}
}

// pollRequests reads the accounts whose read is due, one run at a time, off the caller's goroutine.
func (c *Core) pollRequests() {
	r := &c.requests
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return
	}
	r.running = true
	if r.next == nil {
		r.next = map[string]time.Time{}
	}
	r.mu.Unlock()
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		defer func() { r.mu.Lock(); r.running = false; r.mu.Unlock() }()
		c.readRequests()
		c.publishNextTimer()
	}()
}

func (c *Core) readRequests() {
	accounts, err := c.Store.ListAccounts(c.ctx)
	if err != nil {
		return
	}
	r := &c.requests
	changed := false
	read := false
	for _, acc := range accounts {
		now := time.Now()
		r.mu.Lock()
		due := !now.Before(r.next[acc.ID])
		r.mu.Unlock()
		if !due {
			continue
		}
		reqs, kinds, wait, err := c.fetchRequests(acc)
		next := now.Add(requestsEvery)
		if wait {
			next = now.Add(requestsRetry)
		}
		if kinds == nil {
			// Nothing to read on this account's network.
			r.mu.Lock()
			delete(r.next, acc.ID)
			r.mu.Unlock()
			continue
		}
		r.mu.Lock()
		r.next[acc.ID] = next
		r.mu.Unlock()
		if wait {
			continue
		}
		read = true
		if err != nil {
			c.log.Warn().Err(err).Str("account", acc.ID).Msg("Could not read requests")
			continue
		}
		c.localRequestAvatars(c.ctx, acc.ID, reqs)
		seeded, _ := c.Store.SourceState(c.ctx, acc.ID, requestsSeededKey)
		fresh, ch, err := c.Store.ReplaceRequests(c.ctx, acc.ID, kinds, reqs, seeded == "")
		if err != nil {
			c.log.Err(err).Str("account", acc.ID).Msg("Failed to store requests")
			continue
		}
		if seeded == "" {
			_ = c.Store.SetSourceState(c.ctx, acc.ID, requestsSeededKey, "1")
		}
		c.log.Info().Str("account", acc.ID).Int("requests", len(reqs)).Int("new", len(fresh)).Bool("changed", ch).
			Dur("took", time.Since(now)).Msg("Read requests")
		changed = changed || ch
		for _, f := range fresh {
			f.Network = acc.Network
			_ = c.Store.MarkRequestNotified(c.ctx, f.ID)
			c.announceStoredRequest(f)
		}
	}
	if read {
		r.mu.Lock()
		r.lastRead = time.Now()
		r.mu.Unlock()
	}
	if changed {
		c.publishRequestsChanged()
	}
}

// fetchRequests reads one account's polled requests. kinds is nil when its network has none; wait
// is set when the account is not connected yet.
func (c *Core) fetchRequests(acc *store.Account) (reqs []*store.StoredRequest, kinds []string, wait bool, err error) {
	ctx, cancel := context.WithTimeout(c.ctx, requestsTimeout)
	defer cancel()
	if acc.Network == github.Network {
		ga := c.githubAccountByID(acc.ID)
		if ga == nil {
			return nil, []string{store.RequestRepoInvite, store.RequestOrgInvite}, true, nil
		}
		invs, err := ga.Invitations(ctx)
		if err != nil {
			return nil, []string{store.RequestRepoInvite, store.RequestOrgInvite}, false, err
		}
		return githubRequests(invs), []string{store.RequestRepoInvite, store.RequestOrgInvite}, false, nil
	}
	kinds = polledKinds[acc.Network]
	if kinds == nil || acc.BridgeID == "" {
		return nil, nil, false, nil
	}
	h, err := c.bridge(acc.BridgeID)
	if err != nil || h.net.Requests == nil {
		return nil, nil, false, nil
	}
	login, err := c.bridgeLogin(acc)
	if err != nil {
		return nil, kinds, true, nil
	}
	polled, err := h.net.Requests(ctx, login)
	if err != nil {
		// A Discord session that has not finished connecting has no state yet.
		return nil, kinds, true, nil
	}
	for _, p := range polled {
		reqs = append(reqs, &store.StoredRequest{Kind: p.Kind, NativeID: p.NativeID, Name: p.Name, Handle: p.Handle,
			Avatar: p.Avatar, Context: p.Context, URL: p.URL, TS: p.TS})
	}
	return reqs, kinds, false, nil
}

func githubRequests(invs []github.Invitation) []*store.StoredRequest {
	out := make([]*store.StoredRequest, 0, len(invs))
	for _, inv := range invs {
		r := &store.StoredRequest{Kind: inv.Kind, NativeID: inv.Key, Avatar: inv.Avatar, URL: inv.URL, TS: inv.TS}
		switch inv.Kind {
		case github.InviteRepo:
			r.Name, r.Handle = inv.Inviter, inv.Inviter
			r.Context = "Invited you to " + inv.Target
			if inv.Permission != "" {
				r.Context += " (" + inv.Permission + ")"
			}
		case github.InviteOrg:
			r.Name = inv.Target
			r.Context = "Invited you to join the " + inv.Target + " organization"
		}
		if r.Name == "" {
			r.Name = inv.Target
		}
		out = append(out, r)
	}
	return out
}

func (c *Core) githubAccountByID(accountID string) *github.Account {
	for _, a := range c.githubAccounts() {
		if a.ID() == accountID {
			return a
		}
	}
	return nil
}

// ---- the user's actions ----

func parseRequestID(raw string) (kind string, id int64, err error) {
	kind, num, ok := strings.Cut(raw, ":")
	if !ok || (kind != "conv" && kind != "req") {
		return "", 0, errors.New("no such request")
	}
	id, err = strconv.ParseInt(num, 10, 64)
	if err != nil {
		return "", 0, errors.New("no such request")
	}
	return kind, id, nil
}

// answerRequest accepts or declines one request on the user's tap.
func (c *Core) answerRequest(raw string, accept bool) error {
	kind, num, err := parseRequestID(raw)
	if err != nil {
		return err
	}
	if kind == "conv" {
		return c.answerMessageRequest(num, accept)
	}
	r, err := c.Store.GetRequest(c.ctx, num)
	if err != nil {
		return err
	} else if r == nil {
		return errors.New("this request is no longer pending")
	}
	v := storedRequestView(r)
	if accept && v.Accept == "" || !accept && v.Decline == "" {
		return errors.New("open this request in the network's app")
	}
	acc, err := c.Store.GetAccount(c.ctx, r.AccountID)
	if err != nil {
		return err
	} else if acc == nil {
		return errors.New("no such account")
	}
	ctx, cancel := context.WithTimeout(c.ctx, requestsTimeout)
	defer cancel()
	switch r.Kind {
	case store.RequestRepoInvite, store.RequestOrgInvite:
		ga := c.githubAccountByID(acc.ID)
		if ga == nil {
			return errors.New("GitHub is not connected")
		}
		err = ga.AnswerInvitation(ctx, r.Kind, r.NativeID, accept)
	default:
		h, herr := c.bridge(acc.BridgeID)
		if herr != nil {
			return herr
		}
		if h.net.AnswerRequest == nil {
			return errors.New("open this request in the network's app")
		}
		login, lerr := c.bridgeLogin(acc)
		if lerr != nil {
			return lerr
		}
		err = h.net.AnswerRequest(ctx, login, r.Kind, r.NativeID, accept)
	}
	if err != nil {
		return err
	}
	c.log.Info().Str("account", acc.ID).Str("kind", r.Kind).Bool("accept", accept).Msg("Answered a request")
	if err = c.Store.DeleteRequest(c.ctx, r.ID); err != nil {
		return err
	}
	c.publishRequestsChanged()
	return nil
}

// answerMessageRequest accepts a pending message request (its chat moves into the hub) or deletes
// it on the network and here.
func (c *Core) answerMessageRequest(convID int64, accept bool) error {
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return err
	} else if conv == nil || !conv.Request {
		return errors.New("this request is no longer pending")
	}
	if invitesAsRequests(conv.Network) {
		return c.answerInvite(conv, accept)
	}
	if accept && !acceptMessageRequest[conv.Network] || !accept && !deleteMessageRequest[conv.Network] {
		return errors.New("open this request in the network's app")
	}
	room, err := c.chatRoom(convID)
	if err != nil {
		return err
	}
	if room.portal == nil || room.login == nil {
		return errors.New("this network is not connected right now")
	}
	if accept {
		if room.h.net.AcceptMessageRequest != nil {
			// A connector without an accept call (LinkedIn): most's own call, then the portal's flag
			// is cleared as bridgev2 does after an accept.
			ctx, cancel := context.WithTimeout(c.ctx, requestsTimeout)
			err := room.h.net.AcceptMessageRequest(ctx, room.login, room.portal)
			cancel()
			if err != nil {
				return err
			}
			if room.portal.MessageRequest {
				room.portal.MessageRequest = false
				room.portal.UpdateBridgeInfo(c.ctx)
				if err = room.portal.Save(c.ctx); err != nil {
					c.log.Err(err).Msg("Failed to save the portal after accepting a message request")
				}
			}
		} else if _, ok := room.login.Client.(bridgev2.MessageRequestAcceptingNetworkAPI); !ok {
			return errors.New("open this request in the network's app")
		} else if res := room.h.br.QueueMatrixEvent(c.ctx, localmx.AcceptMessageRequestEvent(room.roomID)); res.Error != nil {
			return res.Error
		}
		c.log.Info().Int64("conversation", convID).Str("network", conv.Network).Msg("Accepted a message request")
		// bridgev2 clears the portal's flag and resends m.bridge; this covers a connector that
		// cleared it on its own.
		if ch, err := c.Store.SetConversationRequest(c.ctx, convID, false); err == nil && ch {
			c.requestChanged(c.ctx, convID, false)
		}
		(*sink)(c).ConversationChanged(c.ctx, convID)
		return nil
	}
	if res := room.h.br.QueueMatrixEvent(c.ctx, localmx.DeleteRequestChatEvent(id.RoomID(conv.NativeID))); res.Error != nil {
		return res.Error
	}
	c.log.Info().Int64("conversation", convID).Str("network", conv.Network).Msg("Deleted a message request")
	if err = c.Store.DeleteConversation(c.ctx, convID); err != nil {
		return err
	}
	c.publish(map[string]any{"type": "conversation.deleted", "conversation_id": convID})
	c.publishRequestsChanged()
	return nil
}

// answerInvite accepts (joins) or declines (leaves) a room the user is only invited to, through
// the connector's own invitation answer (requests.md). Accepting keeps the conversation, which the
// connector then fills; declining removes it here too.
func (c *Core) answerInvite(conv *store.Conversation, accept bool) error {
	room, err := c.chatRoom(conv.ID)
	if err != nil {
		return err
	}
	if room.portal == nil || room.login == nil {
		return errors.New("this network is not connected right now")
	}
	if res := room.h.br.QueueMatrixEvent(c.ctx, localmx.AnswerInviteEvent(room.roomID, accept)); res.Error != nil {
		return res.Error
	}
	if accept {
		c.log.Info().Int64("conversation", conv.ID).Str("network", conv.Network).Msg("Accepted an invitation")
		if ch, err := c.Store.SetConversationRequest(c.ctx, conv.ID, false); err == nil && ch {
			c.requestChanged(c.ctx, conv.ID, false)
		}
		(*sink)(c).ConversationChanged(c.ctx, conv.ID)
		return nil
	}
	c.log.Info().Int64("conversation", conv.ID).Str("network", conv.Network).Msg("Declined an invitation")
	if err = c.Store.DeleteConversation(c.ctx, conv.ID); err != nil {
		return err
	}
	c.publish(map[string]any{"type": "conversation.deleted", "conversation_id": conv.ID})
	c.publishRequestsChanged()
	return nil
}

// dismissRequest hides one Not in contacts chat from Requests.
func (c *Core) dismissRequest(raw string) error {
	kind, num, err := parseRequestID(raw)
	if err != nil {
		return err
	}
	if kind != "conv" {
		return errors.New("only Not in contacts chats can be dismissed")
	}
	if err = c.Store.SetPref(c.ctx, requestsScope, "dismissed/"+strconv.FormatInt(num, 10), "1"); err != nil {
		return err
	}
	c.publishRequestsChanged()
	return nil
}

// handleRequests answers the requests.* methods (core-api.md).
func (c *Core) handleRequests(method string, params json.RawMessage) (any, bool, error) {
	if !strings.HasPrefix(method, "requests.") {
		return nil, false, nil
	}
	p, err := parse[struct {
		ID string `json:"id"`
		// ProfileID scopes the list and the count to a profile, as the hub's (requests.md).
		ProfileID string `json:"profile_id"`
		On        bool   `json:"on"`
	}](params)
	if err != nil {
		return nil, true, err
	}
	switch method {
	case "requests.list":
		res, err := c.listRequests(p.ProfileID)
		return res, true, err
	case "requests.count":
		return map[string]int{"count": c.requestCount(p.ProfileID)}, true, nil
	case "requests.accept", "requests.decline":
		return nil, true, c.answerRequest(p.ID, method == "requests.accept")
	case "requests.dismiss":
		return nil, true, c.dismissRequest(p.ID)
	case "requests.refresh":
		c.requests.mu.Lock()
		c.requests.next = map[string]time.Time{}
		c.requests.mu.Unlock()
		c.pollRequests()
		return nil, true, nil
	case "requests.set_notify":
		v := ""
		if !p.On {
			v = "off"
		}
		return map[string]bool{"notify": p.On}, true, c.Store.SetPref(c.ctx, requestsScope, "notify", v)
	}
	return nil, true, fmt.Errorf("unknown method %q", method)
}
