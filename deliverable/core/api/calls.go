package api

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"most/core/localmx"
	"most/core/networks"
	"most/core/store"
)

// CallDetails goes with a call item in item.added, so the app can ring and hand the call off to the
// network's own app (chat-networks.md and apps.md, "Incoming calls").
type CallDetails struct {
	localmx.CallInfo
	CallerName   string `json:"caller_name,omitempty"`
	CallerAvatar string `json:"caller_avatar,omitempty"`
	PersonID     int64  `json:"person_id,omitempty"`
	// NetworkUserID is the caller's user ID on the network (Telegram and Messenger user IDs).
	NetworkUserID string `json:"network_user_id,omitempty"`
	// Phone is the caller's phone number, E.164, when known (WhatsApp deep links).
	Phone string `json:"phone,omitempty"`
	// AccountID and AccountLabel name the account the call came to, for the alert and the
	// timeline (chat-networks.md "Incoming calls"): the user's label, else the network's name for it.
	AccountID    string `json:"account_id,omitempty"`
	AccountLabel string `json:"account_label,omitempty"`
	// Alert is whether a ringing call raises the incoming-call alert: the global switch and the
	// account's are on and the call is someone else's.
	Alert bool `json:"alert,omitempty"`
}

// callAlertsKey holds "off" when the global incoming-call alerts switch is off; on by default.
const callAlertsKey = "calls.alerts"

func (c *Core) callAlertsOn(ctx context.Context) bool {
	v, _ := c.Store.Meta(ctx, callAlertsKey)
	return v != "off"
}

// callAlertFor reports whether a ringing call on this account alerts: both switches are on.
func (c *Core) callAlertFor(ctx context.Context, accountID string) bool {
	return c.callAlertsOn(ctx) && !c.accountPrefs(ctx, accountID).CallAlertsOff
}

// handleCalls answers calls.settings and calls.set_settings, the global incoming-call alerts switch.
func (c *Core) handleCalls(method string, params json.RawMessage) (result any, ok bool, err error) {
	switch method {
	case "calls.settings":
		return map[string]any{"alerts": c.callAlertsOn(c.ctx)}, true, nil
	case "calls.set_settings":
		p, err := parse[struct {
			Alerts *bool `json:"alerts"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if p.Alerts != nil {
			v := "on"
			if !*p.Alerts {
				v = "off"
			}
			if err := c.Store.SetMeta(c.ctx, callAlertsKey, v); err != nil {
				return nil, true, err
			}
		}
		return map[string]any{"alerts": c.callAlertsOn(c.ctx)}, true, nil
	}
	return nil, false, nil
}

// ringWindow is how long after a WhatsApp ring a CallTerminate still belongs to it.
const ringWindow = 2 * time.Minute

// offerMatch is how far a ringing item's time may be from its CallOffer's: the connector stamps
// the item with the offer's own time, so they normally agree to the millisecond.
const offerMatch = 2 * time.Second

type pendingRing struct {
	convID   int64
	itemID   int64
	sender   *int64
	callType string
	ts       time.Time
	accepted bool
}

// waOffer is a WhatsApp CallOffer or CallOfferNotice, kept until its ringing item arrives.
type waOffer struct {
	callID string
	video  bool
	group  bool
	ts     time.Time
}

type callTracker struct {
	mu sync.Mutex
	// rings are the WhatsApp calls ringing now, by account and call ID; a ring whose offer was not
	// seen has the call ID "".
	rings  map[string]*pendingRing
	offers map[string][]waOffer // by account ID
	// live is every network's ringing call with a known call ID, by account and call ID: the
	// conversation whose alert stops when the call is answered elsewhere or ends.
	live map[string]int64
}

// callIDOf is the call ID a connector put on a ringing call message (most.call_id), or "".
func callIDOf(payload []byte) string {
	var v struct {
		ID string `json:"most.call_id"`
	}
	_ = json.Unmarshal(payload, &v)
	return v.ID
}

// noteRinging remembers a ringing call by its call ID, so it can stop ringing.
func (c *Core) noteRinging(accountID, callID string, convID int64) {
	if callID == "" {
		return
	}
	c.calls.mu.Lock()
	defer c.calls.mu.Unlock()
	if c.calls.live == nil {
		c.calls.live = map[string]int64{}
	}
	c.calls.live[ringKey(accountID, callID)] = convID
}

// stopRinging tells the app a call stopped ringing: answered elsewhere ("answered"), or over.
func (c *Core) stopRinging(accountID, callID, state string) {
	c.calls.mu.Lock()
	key := ringKey(accountID, callID)
	convID, ok := c.calls.live[key]
	delete(c.calls.live, key)
	c.calls.mu.Unlock()
	if ok && callID != "" {
		c.publish(map[string]any{"type": "call.stopped", "conversation_id": convID, "account_id": accountID, "state": state})
	}
}

func ringKey(accountID, callID string) string { return accountID + "\x1f" + callID }

func (c *Core) callDetails(ctx context.Context, it *store.Item, conv *store.Conversation) *CallDetails {
	info := localmx.CallInfoOf(it.EventType, it.Payload)
	if info == nil {
		return nil
	}
	d := &CallDetails{CallInfo: *info, CallerName: it.SenderName, AccountID: it.AccountID}
	if acc, err := c.Store.GetAccount(ctx, it.AccountID); err == nil && acc != nil {
		d.AccountLabel = strings.TrimSpace(c.accountPrefs(ctx, acc.ID).Label)
		if d.AccountLabel == "" {
			d.AccountLabel = acc.RemoteName
		}
	}
	d.Alert = d.State == "ringing" && !it.FromMe && c.callAlertFor(ctx, it.AccountID)
	if conv != nil && conv.Kind != "dm" {
		d.CallerName = conv.Title
	}
	if it.SenderIdentityID == nil {
		return d
	}
	identityID := *it.SenderIdentityID
	if ident, err := c.Store.GetIdentity(ctx, identityID); err == nil && ident != nil {
		d.NetworkUserID = ident.NativeID
		if d.CallerName == "" {
			d.CallerName = ident.DisplayName
		}
		d.CallerAvatar = ident.Avatar
	}
	if keys, err := c.Store.IdentityKeys(ctx, identityID); err == nil {
		for _, k := range keys {
			if k[0] == "phone" && d.Phone == "" {
				d.Phone = k[1]
			}
		}
	}
	var personID int64
	if err := c.Store.DB.QueryRowContext(ctx, `SELECT person_id FROM most_person_identity WHERE identity_id = ?`, identityID).Scan(&personID); err == nil {
		d.PersonID = personID
		if sums, err := c.people.Summaries(ctx, []int64{personID}); err == nil && sums[personID] != nil {
			s := sums[personID]
			if conv == nil || conv.Kind == "dm" {
				if s.DisplayName != "" {
					d.CallerName = s.DisplayName
				}
				if s.Avatar != "" {
					d.CallerAvatar = s.Avatar
				}
			}
		}
	}
	return d
}

// noteCall keeps track of a WhatsApp ring, so its CallTerminate can become a missed-call item. A
// ring matched to its CallOffer takes the offer's call ID and, when the offer says so, video: the
// connector writes every 1:1 offer as a voice call.
func (c *Core) noteCall(ctx context.Context, it *store.Item, conv *store.Conversation, d *CallDetails) {
	if conv == nil || it.FromMe || d.State != "ringing" {
		return
	}
	if conv.Network != "whatsapp" {
		c.noteRinging(conv.AccountID, callIDOf(it.Payload), conv.ID)
		return
	}
	c.calls.mu.Lock()
	if c.calls.rings == nil {
		c.calls.rings = map[string]*pendingRing{}
	}
	ts := time.UnixMilli(it.TS)
	var offer *waOffer
	offers := c.calls.offers[conv.AccountID]
	for i := range offers {
		if diff := offers[i].ts.Sub(ts); diff <= offerMatch && diff >= -offerMatch {
			o := offers[i]
			offer = &o
			c.calls.offers[conv.AccountID] = append(offers[:i:i], offers[i+1:]...)
			break
		}
	}
	callID := ""
	if offer != nil {
		callID = offer.callID
		if offer.video {
			d.Type = "video"
		}
	}
	c.calls.rings[ringKey(conv.AccountID, callID)] = &pendingRing{
		convID: conv.ID, itemID: it.ID, sender: it.SenderIdentityID, callType: d.Type, ts: ts,
	}
	c.calls.mu.Unlock()
	c.noteRinging(conv.AccountID, callID, conv.ID)
	if offer != nil && offer.video {
		// The timeline's ringing row says video too (views.md "Bubbles").
		var m map[string]any
		if json.Unmarshal(it.Payload, &m) == nil && m != nil {
			m["com.beeper.action_message"] = map[string]string{"type": "call", "call_type": "video"}
			m["most.call_id"] = offer.callID
			if payload, err := json.Marshal(m); err == nil {
				summary := localmx.CallSummary(&d.CallInfo, "")
				if c.Store.UpdateItemContent(ctx, it.ID, summary, payload, it.BlobRef) == nil {
					it.Payload, it.Summary = payload, summary
				}
			}
		}
	}
}

// onCallEvent follows WhatsApp's call signals: an offer is kept for its ringing item, and a
// CallTerminate without CallAccept becomes a missed-call item, one after CallReject a declined one.
func (c *Core) onCallEvent(e networks.CallEvent) {
	if e.Login == nil {
		return
	}
	accountID := localmx.AccountID(e.Network, e.Login.ID)
	// Enum-only, for checking what a linked device receives (chat-networks.md "Incoming calls"):
	// never IDs, numbers or names.
	c.log.Info().Str("network", e.Network).Str("kind", e.Kind).Bool("video", e.Video).Bool("group", e.Group).
		Str("reason", e.Reason).Strs("offer_tags", e.Tags).Msg("Call signal")
	if e.Network != "whatsapp" {
		// Another network's call answered in another session or ended: stop ringing. Its record
		// comes from the network's own call message.
		if e.Kind == "answered" || e.Kind == "ended" {
			c.stopRinging(accountID, e.CallID, e.Kind)
		}
		return
	}
	c.calls.mu.Lock()
	if e.Kind == "offer" {
		if c.calls.offers == nil {
			c.calls.offers = map[string][]waOffer{}
		}
		kept := c.calls.offers[accountID][:0]
		for _, o := range c.calls.offers[accountID] {
			if time.Since(o.ts) < ringWindow {
				kept = append(kept, o)
			}
		}
		c.calls.offers[accountID] = append(kept, waOffer{callID: e.CallID, video: e.Video, group: e.Group, ts: e.TS})
		c.calls.mu.Unlock()
		return
	}
	key := ringKey(accountID, e.CallID)
	ring := c.calls.rings[key]
	if ring == nil {
		// A ring whose offer was not seen ends with any call of its account.
		key = ringKey(accountID, "")
		ring = c.calls.rings[key]
	}
	if ring == nil || time.Since(ring.ts) > ringWindow {
		delete(c.calls.rings, key)
		c.calls.mu.Unlock()
		return
	}
	state := ""
	switch e.Kind {
	case "accept":
		// Answered, on the phone or another device: the call goes on there, so stop ringing.
		ring.accepted = true
		c.calls.mu.Unlock()
		c.stopRinging(accountID, e.CallID, "answered")
		return
	case "reject":
		state = "rejected"
	case "terminate":
		// The terminate's reason says when the user declined on another device, as in the
		// WhatsApp app: that call was declined, not missed.
		switch {
		case ring.accepted || e.Reason == "accepted_elsewhere":
			state = "ended"
		case e.Reason == "rejected_elsewhere":
			state = "rejected"
		default:
			state = "missed"
		}
	default:
		c.calls.mu.Unlock()
		return
	}
	delete(c.calls.rings, key)
	c.calls.mu.Unlock()
	c.stopRinging(accountID, e.CallID, "ended")
	c.log.Info().Str("network", e.Network).Str("reason", e.Reason).Str("state", state).Msg("Call ended")
	c.addCallItem(accountID, ring, e.CallID, state, e.TS)
}

func (c *Core) addCallItem(accountID string, ring *pendingRing, callID, state string, ts time.Time) {
	if ts.IsZero() {
		ts = time.Now()
	}
	info := &localmx.CallInfo{State: state, Type: ring.callType}
	summary := localmx.CallSummary(info, "")
	if state == "ended" {
		summary = map[string]string{"voice": "Voice call ended", "video": "Video call ended"}[ring.callType]
	}
	callType := ring.callType
	if callType == "" {
		callType = "voice"
	}
	payload, _ := json.Marshal(map[string]any{
		"msgtype": "m.notice", "body": summary, "most.call_state": state,
		"com.beeper.action_message": map[string]string{"type": "call", "call_type": callType},
	})
	it := &store.Item{
		AccountID: accountID, ConversationID: ring.convID, Kind: "call", NativeID: "most.call." + state + ":" + callID,
		EventType: localmx.CallEventType, SenderIdentityID: ring.sender, TS: ts.UnixMilli(), Summary: summary, Payload: payload,
	}
	inserted, err := c.Store.InsertItem(c.ctx, it, state == "missed")
	if err != nil {
		c.log.Err(err).Msg("Failed to save the call item")
		return
	} else if !inserted {
		return
	}
	if full, err := c.Store.GetItem(c.ctx, it.ID); err == nil && full != nil {
		it = full
	}
	(*sink)(c).ItemAdded(c.ctx, it, state == "missed")
	(*sink)(c).ConversationChanged(c.ctx, ring.convID)
}
