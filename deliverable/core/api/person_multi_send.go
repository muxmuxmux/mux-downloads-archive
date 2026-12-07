package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/networks"
	"most/core/outbound"
	"most/core/people"
	"most/core/store"
)

type personMultiSendParams struct {
	PersonID        int64        `json:"person_id"`
	ProfileID       string       `json:"profile_id"`
	Text            string       `json:"text"`
	ConversationIDs []int64      `json:"conversation_ids"`
	ReviewID        string       `json:"review_id"`
	ID              int64        `json:"id"`
	RecipientID     int64        `json:"recipient_id"`
	Attempt         int64        `json:"attempt"`
	SourceItemID    int64        `json:"source_item_id"`
	Networks        []string     `json:"networks"`
	AccountIDs      []string     `json:"account_ids"`
	RequestID       string       `json:"request_id"`
	RouteIDs        []string     `json:"route_ids"`
	Subject         string       `json:"subject"`
	Attachment      *mediaParams `json:"attachment"`
}

type personMultiSendReview struct {
	owner   store.PersonMultiSendOwner
	text    string
	lanes   []*store.BroadcastRecipient
	expires time.Time
}

type personMultiSendReviews struct {
	sync.Mutex
	reviews map[string]personMultiSendReview
}

type personMultiSendPreview struct {
	ReviewID string                       `json:"review_id,omitempty"`
	Text     string                       `json:"text,omitempty"`
	Routes   []store.PersonMultiSendRoute `json:"routes"`
}

var errPersonMultiSendUnavailable = outbound.RouteUnavailable("this person or multi-send is unavailable in the active profile")

func (c *Core) handlePersonMultiSend(method string, params json.RawMessage) (any, error) {
	p, err := parse[personMultiSendParams](params)
	if err != nil {
		return nil, err
	}
	if p.PersonID <= 0 || p.ProfileID == "" {
		return nil, errPersonMultiSendUnavailable
	}
	switch method {
	case "person.multi_send_send":
		return c.sendPersonMultiPayload(p)
	case "person.multi_send_routes":
		_, routes, err := c.personMultiPayloadRoutes(p)
		return &personMultiSendPreview{Routes: routes}, err
	case "person.multi_send_locate":
		return c.reads.LocatePersonMultiSend(c.ctx, p.PersonID, p.ProfileID, p.SourceItemID,
			store.TimelineQuery{Networks: p.Networks, AccountIDs: p.AccountIDs})
	case "person.multi_send_confirm":
		return c.confirmPersonMultiSend(p)
	case "person.multi_send_retry":
		return c.retryPersonMultiSend(p)
	case "person.multi_send_recheck", "person.multi_send_cancel":
		owner, err := c.Store.PersonMultiSendByID(c.ctx, p.ID)
		if err != nil {
			return nil, err
		}
		current, err := c.personMultiSendResult(p, owner)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(current.Routes, func(r store.PersonMultiSendRoute) bool { return r.ID == p.RecipientID }) {
			return nil, errPersonMultiSendUnavailable
		}
		if err := c.leaveRouteAttention(p.ID, p.RecipientID, method == "person.multi_send_recheck"); err != nil {
			return nil, err
		}
		return c.personMultiSendResult(p, owner)
	case "person.multi_send_discard":
		owner, err := c.Store.PersonMultiSendByID(c.ctx, p.ID)
		if err != nil {
			return nil, err
		}
		current, err := c.personMultiSendResult(p, owner)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(current.Routes, func(r store.PersonMultiSendRoute) bool { return r.ID == p.RecipientID && r.CanRetry }) {
			return nil, errPersonMultiSendUnavailable
		}
		return nil, c.discardReviewedRecipient(p.ID, p.RecipientID)
	}
	scope, err := c.Store.PersonMultiSendScope(c.ctx, p.PersonID, p.ProfileID)
	if err != nil {
		return nil, err
	}
	convs, _, err := c.Store.PersonConversations(c.ctx, p.PersonID)
	if err != nil {
		return nil, err
	}
	out := &personMultiSendPreview{Routes: []store.PersonMultiSendRoute{}}
	lanes := map[int64]*store.BroadcastRecipient{}
	routes := map[int64]store.PersonMultiSendRoute{}
	for _, cv := range convs {
		if !scope[cv.ID] {
			continue
		}
		lane, route, err := c.personMultiSendLane(c.ctx, p.PersonID, cv)
		if err != nil {
			return nil, err
		}
		if lane != nil {
			lane.ProfileID = p.ProfileID
			lanes[cv.ID], routes[cv.ID] = lane, route
		}
	}
	out.Text = strings.TrimSpace(p.Text)
	if out.Text == "" || len(p.ConversationIDs) < 2 {
		return nil, errors.New("enter a message and choose at least two different networks")
	}
	review := personMultiSendReview{
		owner: store.PersonMultiSendOwner{PersonID: p.PersonID, ProfileID: p.ProfileID},
		text:  out.Text, expires: time.Now().Add(blastReviewLifetime),
	}
	seen := map[string]bool{}
	for _, selected := range p.ConversationIDs {
		lane := lanes[selected]
		if lane == nil || seen[lane.Network] {
			return nil, errors.New("choose one exact eligible chat per network")
		}
		if strings.HasPrefix(out.Text, "!"+lane.Network) {
			return nil, errors.New("a multi-send cannot send a bridge command")
		}
		seen[lane.Network] = true
		lane.Text = out.Text
		review.lanes = append(review.lanes, lane)
		out.Routes = append(out.Routes, routes[selected])
	}
	cache := &c.personMultiSendReviews
	cache.Lock()
	defer cache.Unlock()
	if cache.reviews == nil {
		cache.reviews = map[string]personMultiSendReview{}
	}
	for key, cached := range cache.reviews {
		if time.Now().After(cached.expires) {
			delete(cache.reviews, key)
		}
	}
	if len(cache.reviews) >= 64 {
		return nil, errors.New("too many unconfirmed multi-send reviews; try again later")
	}
	out.ReviewID = uuid.NewString()
	cache.reviews[out.ReviewID] = review
	return out, nil
}

func (c *Core) personMultiSendLane(ctx context.Context, personID int64, conv *store.Conversation) (*store.BroadcastRecipient, store.PersonMultiSendRoute, error) {
	empty := store.PersonMultiSendRoute{}
	if conv.Kind != "dm" || isEmailNetwork(conv.Network) {
		return nil, empty, nil
	}
	if conv.Request || conv.ThreadKind != "person" || conv.ThreadPersonID == nil || *conv.ThreadPersonID != personID {
		return nil, empty, nil
	}
	var self bool
	if err := c.Store.DB.QueryRowContext(ctx, `SELECT is_self FROM most_person WHERE id = ?`, personID).Scan(&self); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, empty, nil
		}
		return nil, empty, err
	}
	if self && (kdeconnectConversation(conv) || localsendConversation(conv)) {
		device, err := c.readNearbyContactProfile(ctx, conv.ID, store.EverythingProfile, false)
		if err != nil || device == nil || !device.MarkedSelf || device.PersonID != personID {
			return nil, empty, err
		}
		return c.personMultiExistingRoute(ctx, personID, conv, strconv.FormatInt(device.IdentityID, 10), device.Name)
	}
	if _, err := networks.Get(conv.Network); err != nil {
		return nil, empty, nil
	}
	bridge, portal, ok := localmx.ParseRoomID(id.RoomID(conv.NativeID))
	receiver := portal.Receiver
	if receiver == "" && bridge == "googlechat" {
		receiver = localmx.LoginOfAccount(bridge, conv.AccountID)
	}
	if !ok || bridge != conv.Network || receiver == "" || localmx.AccountID(bridge, receiver) != conv.AccountID {
		return nil, empty, nil
	}
	if self {
		exact, err := people.IsOwnDirectChat(ctx, c.Store.DB, conv.ID)
		if err != nil || !exact {
			return nil, empty, err
		}
		return c.personMultiExistingRoute(ctx, personID, conv, "self:"+string(receiver), "")
	}
	// The canonical join identifies the person. An unambiguous peer identity also protects
	// the exact route against later membership changes.
	rows, err := c.Store.DB.QueryContext(ctx, `
		SELECT i.id, (SELECT COUNT(*) FROM most_person_identity pi WHERE pi.identity_id = i.id),
			EXISTS (SELECT 1 FROM most_person_identity pi WHERE pi.identity_id = i.id AND pi.person_id = ?),
			i.network, i.native_id
		FROM most_conversation_identity ci JOIN most_identity i ON i.id = ci.identity_id
		WHERE ci.conversation_id = ?`, personID, conv.ID)
	if err != nil {
		return nil, empty, err
	}
	defer rows.Close()
	var peer int64
	for rows.Next() {
		var identityID int64
		var links int
		var linked bool
		var network, native string
		if err := rows.Scan(&identityID, &links, &linked, &network, &native); err != nil {
			return nil, empty, err
		}
		if network == conv.Network && native == string(receiver) {
			continue
		}
		if peer != 0 || network != conv.Network || links != 1 || !linked {
			return nil, empty, nil
		}
		peer = identityID
	}
	if err := rows.Err(); err != nil || peer == 0 {
		return nil, empty, err
	}
	if err := rows.Close(); err != nil {
		return nil, empty, err
	}
	var label string
	if conv.Title == "" {
		err := c.Store.DB.QueryRowContext(ctx, `SELECT display_name FROM most_identity WHERE id = ?`, peer).Scan(&label)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, empty, err
		}
	}
	return c.personMultiExistingRoute(ctx, personID, conv, strconv.FormatInt(peer, 10), label)
}

func (c *Core) personMultiExistingRoute(ctx context.Context, personID int64, conv *store.Conversation, key, label string) (*store.BroadcastRecipient, store.PersonMultiSendRoute, error) {
	account, err := c.Store.GetAccount(ctx, conv.AccountID)
	if err != nil || account == nil {
		return nil, store.PersonMultiSendRoute{}, err
	}
	if label == "" {
		label = conv.Title
	}
	if label == "" {
		label = conv.Network
	}
	lane := &store.BroadcastRecipient{PersonID: &personID, ConversationID: conv.ID, Network: conv.Network,
		FrozenAccountID: conv.AccountID, FrozenConversationNativeID: conv.NativeID, ThreadKey: key, Name: label, PersonMultiSend: true}
	route := store.PersonMultiSendRoute{ConversationID: conv.ID, Network: conv.Network, AccountID: conv.AccountID, Label: label, AccountLabel: personMultiSendAccountLabel(account)}
	return lane, route, nil
}

func personMultiSendAccountLabel(account *store.Account) string {
	if account.RemoteName != "" {
		return account.RemoteName
	}
	return account.LoginID
}

func (c *Core) confirmPersonMultiSend(p personMultiSendParams) (*store.PersonMultiSend, error) {
	cache := &c.personMultiSendReviews
	cache.Lock()
	defer cache.Unlock()
	owner, err := c.Store.PersonMultiSendByReview(c.ctx, p.ReviewID)
	if err != nil {
		return nil, err
	}
	if owner != nil {
		return c.personMultiSendResult(p, owner)
	}
	review, ok := cache.reviews[p.ReviewID]
	if !ok || review.owner.PersonID != p.PersonID || review.owner.ProfileID != p.ProfileID || time.Now().After(review.expires) {
		return nil, errPersonMultiSendUnavailable
	}
	for _, lane := range review.lanes {
		if err := c.validatePersonMultiSendLane(c.ctx, &review.owner, lane); err != nil {
			return nil, err
		}
	}
	review.owner.ID, err = c.Store.CreatePersonMultiSend(c.ctx, review.owner, p.ReviewID, review.text, review.lanes)
	if err != nil {
		if existing, lookupErr := c.Store.PersonMultiSendByReview(c.ctx, p.ReviewID); lookupErr == nil && existing != nil {
			return c.personMultiSendResult(p, existing)
		}
		return nil, err
	}
	delete(cache.reviews, p.ReviewID)
	c.wakeBroadcasts()
	c.publish(map[string]any{"type": "broadcasts.changed"})
	return c.personMultiSendResult(p, &review.owner)
}

func (c *Core) retryPersonMultiSend(p personMultiSendParams) (*store.PersonMultiSend, error) {
	owner, err := c.Store.PersonMultiSendByID(c.ctx, p.ID)
	if err != nil {
		return nil, err
	}
	current, err := c.personMultiSendResult(p, owner)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(current.Routes, func(r store.PersonMultiSendRoute) bool { return r.ID == p.RecipientID }) {
		return nil, errPersonMultiSendUnavailable
	}
	b, err := c.Store.GetBroadcast(c.ctx, owner.ID)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, errPersonMultiSendUnavailable
	}
	for _, lane := range b.Recipients {
		if lane.ID != p.RecipientID {
			continue
		}
		if err := c.validatePersonMultiSendLane(c.ctx, owner, lane); err != nil {
			return nil, err
		}
		if err := c.Store.RetryPersonMultiSendRecipient(c.ctx, owner.ID, lane.ID, p.Attempt); err != nil {
			return nil, err
		}
		c.wakeBroadcasts()
		c.publish(map[string]any{"type": "broadcasts.changed"})
		return c.personMultiSendResult(p, owner)
	}
	return nil, errPersonMultiSendUnavailable
}

func (c *Core) personMultiSendResult(p personMultiSendParams, owner *store.PersonMultiSendOwner) (*store.PersonMultiSend, error) {
	if owner == nil || owner.PersonID != p.PersonID || owner.ProfileID != p.ProfileID {
		return nil, errPersonMultiSendUnavailable
	}
	out, err := c.reads.GetPersonMultiSend(c.ctx, *owner, store.TimelineQuery{})
	if err == nil && out == nil {
		err = errPersonMultiSendUnavailable
	}
	return out, err
}

func (c *Core) validateQueuedPersonMultiSend(ctx context.Context, lane *store.BroadcastRecipient) error {
	owner, err := c.Store.PersonMultiSendByID(ctx, lane.BroadcastID)
	if err != nil {
		return err
	}
	if owner == nil || lane.PersonID == nil || *lane.PersonID != owner.PersonID {
		return errPersonMultiSendUnavailable
	}
	// The aggregate timeline has an all-routes privacy check. Submission verifies just the
	// selected route so a different route changing cannot reject an otherwise valid send.
	displayable, err := c.Store.PersonMultiSendLaneDisplayable(ctx, lane.ID)
	if err != nil {
		return err
	}
	if !displayable {
		return errPersonMultiSendUnavailable
	}
	return c.validatePersonMultiSendLane(ctx, owner, lane)
}

func (c *Core) validatePersonMultiSendLane(ctx context.Context, owner *store.PersonMultiSendOwner, lane *store.BroadcastRecipient) error {
	if lane.AddressRoute != "" {
		if lane.ProfileID != owner.ProfileID {
			return errPersonMultiSendUnavailable
		}
		route, ok := parsePersonMultiAddress(lane.AddressRoute)
		if _, err := c.validateExactBlastAddress(ctx, lane, store.PersonThreadID(owner.PersonID), route, ok); err != nil {
			return err
		}
		if lane.ConversationID == 0 {
			return nil
		}
		// A previously bound address route may be retried only in its exact original chat.
		scope, err := c.Store.PersonMultiSendScope(ctx, owner.PersonID, owner.ProfileID)
		if err != nil {
			return err
		}
		if !scope[lane.ConversationID] {
			return errPersonMultiSendUnavailable
		}
		conv, err := c.Store.GetConversation(ctx, lane.ConversationID)
		if err != nil {
			return err
		}
		kind := "dm"
		if isEmailNetwork(route.Network) {
			kind = "email_thread"
		}
		if conv == nil || conv.Network != route.Network || conv.AccountID != route.AccountID ||
			conv.Kind != kind || conv.Request || conv.ThreadKind != "person" ||
			conv.ThreadPersonID == nil || *conv.ThreadPersonID != owner.PersonID {
			return errPersonMultiSendUnavailable
		}
		return nil
	}
	scope, err := c.Store.PersonMultiSendScope(ctx, owner.PersonID, owner.ProfileID)
	if err != nil {
		return err
	}
	if !scope[lane.ConversationID] {
		return errPersonMultiSendUnavailable
	}
	conv, err := c.Store.GetConversation(ctx, lane.ConversationID)
	if err != nil {
		return err
	}
	if conv == nil || conv.AccountID != lane.FrozenAccountID || conv.NativeID != lane.FrozenConversationNativeID || conv.Network != lane.Network {
		return errPersonMultiSendUnavailable
	}
	fresh, _, err := c.personMultiSendLane(ctx, owner.PersonID, conv)
	if err != nil {
		return err
	}
	if fresh == nil || fresh.ThreadKey != lane.ThreadKey {
		return errPersonMultiSendUnavailable
	}
	return nil
}
