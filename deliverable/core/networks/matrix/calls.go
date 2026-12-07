//go:build goolm

package matrix

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
)

// Calls (matrix.md "Calls"): call signalling becomes call items in the chat, the content localmx
// stores as kind "call" (chat-networks.md "Incoming calls"). mux never answers, declines or joins.

// Call event types: 1:1 VoIP, and MatrixRTC (Element Call), stable and unstable names.
const (
	callInvite          = "m.call.invite"
	callAnswer          = "m.call.answer"
	callHangup          = "m.call.hangup"
	callReject          = "m.call.reject"
	callNotify          = "m.call.notify"
	callNotifyUnstable  = "org.matrix.msc4075.call.notify"
	rtcNotify           = "m.rtc.notification"
	rtcNotifyUnstable   = "org.matrix.msc4075.rtc.notification"
	callMember          = "m.call.member"
	callMemberUnstable  = "org.matrix.msc3401.call.member"
	defaultCallLifetime = 60 * time.Second
	// voipForget drops 1:1 calls whose end never came.
	voipForget = 2 * time.Hour
)

func isCallEvent(t string) bool {
	switch t {
	case callInvite, callAnswer, callHangup, callReject, callNotify, callNotifyUnstable, rtcNotify, rtcNotifyUnstable:
		return true
	}
	return false
}

func isCallMember(t string) bool { return t == callMember || t == callMemberUnstable }

// callItem is one call item to add: its message ID is the event that made it.
type callItem struct {
	id     id.EventID
	sender id.UserID
	state  string // "ringing", "missed", "rejected" or "ended"
	video  bool
	ts     int64
}

type voipCall struct {
	caller   id.UserID
	video    bool
	answered bool
	done     bool
	seen     time.Time
}

type rtcCall struct {
	members   map[string]id.UserID // by state key
	starter   id.UserID
	rang      bool
	notified  bool
	ownJoined bool
}

// callTracker follows calls across events: the live sync keeps one per client, a backfilled batch
// uses its own.
type callTracker struct {
	mu   sync.Mutex
	voip map[string]*voipCall
	rtc  map[id.RoomID]*rtcCall
}

// observe takes one call event and returns the call item it makes, if any. live is set for the
// live sync: only live events ring, and only live MatrixRTC membership ends a call.
func (t *callTracker) observe(evt *event.Event, own id.UserID, live bool, now time.Time) *callItem {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.voip == nil {
		t.voip, t.rtc = map[string]*voipCall{}, map[id.RoomID]*rtcCall{}
	}
	raw := contentJSON(evt)
	switch evt.Type.Type {
	case callInvite, callAnswer, callHangup, callReject:
		return t.observeVoIP(evt, raw, own, live, now)
	case callNotify, callNotifyUnstable, rtcNotify, rtcNotifyUnstable:
		return t.observeNotify(evt, raw, own, live, now)
	case callMember, callMemberUnstable:
		return t.observeMember(evt, raw, own, live)
	}
	return nil
}

func fresh(ts int64, lifetime time.Duration, now time.Time) bool {
	if lifetime <= 0 {
		lifetime = defaultCallLifetime
	}
	return now.Sub(time.UnixMilli(ts)) < lifetime
}

func (t *callTracker) observeVoIP(evt *event.Event, raw []byte, own id.UserID, live bool, now time.Time) *callItem {
	var v struct {
		CallID   string `json:"call_id"`
		Lifetime int64  `json:"lifetime"`
		Offer    *struct {
			SDP string `json:"sdp"`
		} `json:"offer"`
		Reason string `json:"reason"`
	}
	if json.Unmarshal(raw, &v) != nil || v.CallID == "" {
		return nil
	}
	for callID, call := range t.voip {
		if now.Sub(call.seen) > voipForget {
			delete(t.voip, callID)
		}
	}
	call := t.voip[v.CallID]
	if call == nil {
		call = &voipCall{seen: now}
		t.voip[v.CallID] = call
	}
	switch evt.Type.Type {
	case callInvite:
		call.caller = evt.Sender
		call.video = v.Offer != nil && strings.Contains(v.Offer.SDP, "m=video")
		if live && evt.Sender != own && !call.done && !call.answered && fresh(evt.Timestamp, time.Duration(v.Lifetime)*time.Millisecond, now) {
			return &callItem{id: evt.ID, sender: evt.Sender, state: "ringing", video: call.video, ts: evt.Timestamp}
		}
	case callAnswer:
		call.answered = true
	case callReject:
		if call.done {
			return nil
		}
		call.done = true
		return &callItem{id: evt.ID, sender: evt.Sender, state: "rejected", video: call.video, ts: evt.Timestamp}
	case callHangup:
		if call.done {
			return nil
		}
		call.done = true
		caller := call.caller
		if caller == "" && v.Reason == "invite_timeout" {
			// The caller gives up with invite_timeout; the invite itself was not seen.
			caller = evt.Sender
		}
		item := &callItem{id: evt.ID, sender: evt.Sender, state: "ended", video: call.video, ts: evt.Timestamp}
		switch {
		case call.answered || caller == "" || caller == own:
		case evt.Sender == caller:
			item.state, item.sender = "missed", caller
		default:
			// The callee hung up without answering: declined.
			item.state = "rejected"
		}
		return item
	}
	return nil
}

func (t *callTracker) observeNotify(evt *event.Event, raw []byte, own id.UserID, live bool, now time.Time) *callItem {
	var v struct {
		NotifyType       string `json:"notify_type"`
		NotificationType string `json:"notification_type"`
		Lifetime         int64  `json:"lifetime"`
		SenderTS         int64  `json:"sender_ts"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	call := t.rtc[evt.RoomID]
	if call == nil {
		call = &rtcCall{members: map[string]id.UserID{}}
		t.rtc[evt.RoomID] = call
	}
	if call.starter == "" {
		call.starter = evt.Sender
	}
	if evt.Sender == own {
		return nil
	}
	call.notified = true
	ts := v.SenderTS
	if ts <= 0 || ts > evt.Timestamp {
		ts = evt.Timestamp
	}
	ring := v.NotifyType == "ring" || v.NotificationType == "ring"
	if !live || !ring || call.rang || !fresh(ts, time.Duration(v.Lifetime)*time.Millisecond, now) {
		return nil
	}
	call.rang = true
	return &callItem{id: evt.ID, sender: evt.Sender, state: "ringing", video: true, ts: evt.Timestamp}
}

// callMemberActive reports whether an m.call.member state holds a membership: an empty content is
// a leave, as is the older form's empty memberships list.
func callMemberActive(raw []byte) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return false
	}
	if list, ok := m["memberships"]; ok {
		var arr []json.RawMessage
		return json.Unmarshal(list, &arr) == nil && len(arr) > 0
	}
	return true
}

func (t *callTracker) observeMember(evt *event.Event, raw []byte, own id.UserID, live bool) *callItem {
	if evt.StateKey == nil {
		return nil
	}
	call := t.rtc[evt.RoomID]
	active := callMemberActive(raw)
	if call == nil {
		if !active {
			return nil
		}
		call = &rtcCall{members: map[string]id.UserID{}}
		t.rtc[evt.RoomID] = call
	}
	before := len(call.members)
	if active {
		if before == 0 && call.starter == "" {
			call.starter = evt.Sender
		}
		call.members[*evt.StateKey] = evt.Sender
		if evt.Sender == own {
			call.ownJoined = true
		}
		return nil
	}
	delete(call.members, *evt.StateKey)
	if len(call.members) > 0 {
		return nil
	}
	delete(t.rtc, evt.RoomID)
	if before == 0 || !live {
		return nil
	}
	item := &callItem{id: evt.ID, sender: evt.Sender, state: "ended", video: true, ts: evt.Timestamp}
	if (call.rang || call.notified) && !call.ownJoined && call.starter != own && call.starter != "" {
		item.state, item.sender = "missed", call.starter
	}
	return item
}

// callMessage is the message localmx stores as a call item.
func callMessage(item *callItem) *bridgev2.ConvertedMessage {
	kind := "voice"
	if item.video {
		kind = "video"
	}
	body := localmx.CallSummary(&localmx.CallInfo{State: item.state, Type: kind}, "")
	if item.state == "ended" {
		body = map[string]string{"voice": "Voice call ended", "video": "Video call ended"}[kind]
	}
	return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
		Type:    event.EventMessage,
		Content: &event.MessageEventContent{MsgType: event.MsgNotice, Body: body},
		Extra: map[string]any{
			"com.beeper.action_message": map[string]string{"type": "call", "call_type": kind},
			"most.call_state":           item.state,
		},
	}}}
}

// handleCall turns a live call event into a call item.
func (c *MatrixClient) handleCall(key networkid.PortalKey, evt *event.Event, live bool) {
	item := c.calls.observe(evt, c.ownID(), live, time.Now())
	if item == nil {
		return
	}
	c.queue(&simplevent.Message[*event.Event]{
		EventMeta: simplevent.EventMeta{
			Type: bridgev2.RemoteEventMessage, PortalKey: key, Sender: c.sender(item.sender),
			Timestamp: time.UnixMilli(item.ts), CreatePortal: true,
		},
		ID: networkid.MessageID(item.id), Data: evt,
		ConvertMessageFunc: func(context.Context, *bridgev2.Portal, bridgev2.MatrixAPI, *event.Event) (*bridgev2.ConvertedMessage, error) {
			return callMessage(item), nil
		},
	})
}
