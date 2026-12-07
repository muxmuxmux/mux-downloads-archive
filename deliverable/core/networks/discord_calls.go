//go:build !no_discord

package networks

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	"go.mau.fi/mautrix-discord/pkg/connector"
	"go.mau.fi/mautrix-discord/pkg/discordid"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
)

// discordCall is a user-gateway CALL_CREATE or CALL_UPDATE dispatch: a DM or group DM call and
// whom it rings. discordgo has no struct for these, so they arrive as raw events.
type discordCall struct {
	ChannelID   string   `json:"channel_id"`
	MessageID   string   `json:"message_id"`
	Ringing     []string `json:"ringing"`
	VoiceStates []struct {
		UserID string `json:"user_id"`
	} `json:"voice_states"`
}

// discordCallFeed rings for a Discord call to the user and stops when it no longer rings them
// (chat-networks.md "Incoming calls"). It only reads the gateway; it never joins or declines.
type discordCallFeed struct {
	dc    *connector.DiscordClient
	login *bridgev2.UserLogin
	split bool

	mu      sync.Mutex
	ringing map[string]bool // channel IDs ringing the user now
}

func discordCallID(channelID string) string { return "dc:" + channelID }

var discordCallHandlers = struct {
	sync.Mutex
	remove map[networkid.UserLoginID]func()
}{remove: map[networkid.UserLoginID]func(){}}

// addDiscordCallHandler keeps one call handler per login: a login loaded again replaces its old one.
func addDiscordCallHandler(id networkid.UserLoginID, remove func()) {
	discordCallHandlers.Lock()
	defer discordCallHandlers.Unlock()
	if old := discordCallHandlers.remove[id]; old != nil {
		old()
	}
	discordCallHandlers.remove[id] = remove
}

func (f *discordCallFeed) self() string {
	if f.dc.Session != nil && f.dc.Session.State != nil && f.dc.Session.State.User != nil {
		return f.dc.Session.State.User.ID
	}
	return ""
}

func (f *discordCallFeed) handle(_ *discordgo.Session, e *discordgo.Event) {
	switch e.Type {
	case "CALL_CREATE", "CALL_UPDATE":
		var call discordCall
		if json.Unmarshal(e.RawData, &call) != nil || call.ChannelID == "" {
			return
		}
		f.observe(call, time.Now())
	case "CALL_DELETE":
		var call discordCall
		if json.Unmarshal(e.RawData, &call) != nil || call.ChannelID == "" {
			return
		}
		f.stop(call.ChannelID, "ended")
	}
}

// observe starts ringing when the call rings the user, and stops when it no longer does:
// "answered" once the user is in the call, else "ended".
func (f *discordCallFeed) observe(call discordCall, now time.Time) {
	self := f.self()
	if self == "" {
		return
	}
	rings := slices.Contains(call.Ringing, self)
	f.mu.Lock()
	if f.ringing == nil {
		f.ringing = map[string]bool{}
	}
	was := f.ringing[call.ChannelID]
	if rings {
		f.ringing[call.ChannelID] = true
	}
	f.mu.Unlock()
	switch {
	case rings && !was:
		f.queueRing(call, self, now)
	case !rings && was:
		joined := slices.ContainsFunc(call.VoiceStates, func(v struct {
			UserID string `json:"user_id"`
		}) bool {
			return v.UserID == self
		})
		state := "ended"
		if joined {
			state = "answered"
		}
		f.stop(call.ChannelID, state)
	}
}

func (f *discordCallFeed) stop(channelID, state string) {
	f.mu.Lock()
	was := f.ringing[channelID]
	delete(f.ringing, channelID)
	f.mu.Unlock()
	if was {
		emitCall(CallEvent{Network: "discord", Login: f.login, Kind: state, CallID: discordCallID(channelID), TS: time.Now()})
	}
}

// portalKey is the call's chat: a DM always has a receiver; a group DM has one only with split
// portals, as the connector keys them. Guild channels never ring.
func (f *discordCallFeed) portalKey(channelID string) (networkid.PortalKey, bool) {
	if f.dc.Session == nil || f.dc.Session.State == nil {
		return networkid.PortalKey{}, false
	}
	ch, err := f.dc.Session.State.Channel(channelID)
	if err != nil || ch == nil {
		return networkid.PortalKey{}, false
	}
	switch ch.Type {
	case discordgo.ChannelTypeDM:
		return discordid.MakeChannelPortalKey(channelID, f.login.ID, true), true
	case discordgo.ChannelTypeGroupDM:
		return discordid.MakeChannelPortalKey(channelID, f.login.ID, f.split), true
	}
	return networkid.PortalKey{}, false
}

// caller is who started the call: the first other person already in it.
func discordCaller(call discordCall, self string) string {
	for _, v := range call.VoiceStates {
		if v.UserID != "" && v.UserID != self {
			return v.UserID
		}
	}
	return ""
}

func (f *discordCallFeed) queueRing(call discordCall, self string, now time.Time) {
	key, ok := f.portalKey(call.ChannelID)
	caller := discordCaller(call, self)
	if !ok || caller == "" {
		return
	}
	id := call.MessageID
	if id == "" {
		id = call.ChannelID + "-" + now.Format("20060102150405")
	}
	f.login.QueueRemoteEvent(&simplevent.Message[discordCall]{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventMessage,
			PortalKey: key,
			Sender:    bridgev2.EventSender{Sender: discordid.MakeUserID(caller)},
			Timestamp: now,
		},
		ID:   networkid.MessageID("most-call-" + id),
		Data: call,
		ConvertMessageFunc: func(context.Context, *bridgev2.Portal, bridgev2.MatrixAPI, discordCall) (*bridgev2.ConvertedMessage, error) {
			return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{discordRingPart(call.ChannelID)}}, nil
		},
	})
}

// discordRingPart is the ringing call message: Discord does not say voice or video while ringing.
func discordRingPart(channelID string) *bridgev2.ConvertedMessagePart {
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgNotice,
			Body:    "Incoming call",
			BeeperActionMessage: &event.BeeperActionMessage{
				Type: event.BeeperActionMessageCall, CallType: event.BeeperActionMessageCallTypeVoice,
			},
		},
		Extra: map[string]any{"most.call_state": "ringing", "most.call_id": discordCallID(channelID)},
	}
}
