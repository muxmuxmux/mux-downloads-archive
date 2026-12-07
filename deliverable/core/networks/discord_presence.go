//go:build !no_discord

package networks

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	"go.mau.fi/mautrix-discord/pkg/connector"
	"go.mau.fi/mautrix-discord/pkg/discordid"
	"maunium.net/go/mautrix/bridgev2"
)

type discordPresenceConnector struct {
	*connector.DiscordConnector
	publish func(ProfileAboutEvent)
}

// discordTypingRepeat is how often a typing user is announced again on Discord. The connector's
// 5 seconds is faster than Discord's own client, which repeats about every 10 seconds while its
// 10 second indicator lasts; mux keeps to the official pace (chat-networks.md "Typing indicators").
const discordTypingRepeat = 10 * time.Second

// GetCapabilities is the connector's, with typing repeated at Discord's own pace.
func (c *discordPresenceConnector) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	caps := *c.DiscordConnector.GetCapabilities()
	caps.TypingRepeatInterval = discordTypingRepeat
	return &caps
}

func (c *discordPresenceConnector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	if err := c.DiscordConnector.LoadUserLogin(ctx, login); err != nil {
		return err
	}
	if dc, ok := login.Client.(*connector.DiscordClient); ok && dc.Session != nil {
		// Calls ringing the user (chat-networks.md "Incoming calls"): raw gateway events.
		calls := &discordCallFeed{dc: dc, login: login, split: c.DiscordConnector.Bridge != nil && c.DiscordConnector.Bridge.Config.SplitPortals}
		addDiscordCallHandler(login.ID, dc.Session.AddHandler(calls.handle))
		polls := &discordPollFeed{dc: dc, login: login}
		dc.Session.DispatchObserver = polls.observe
		if c.publish != nil {
			queue := discordPresenceQueue{publish: c.publish, login: login}
			feed := discordPresenceFeed{publish: queue.enqueue}
			dc.Session.DispatchObserver = func(evt *discordgo.Event) {
				feed.observe(evt)
				polls.observe(evt)
			}
			dc.Session.DisconnectObserver = feed.disconnect
		}
	}
	return nil
}

// Keep SQLite work outside the gateway reader. The queue retains the newest
// snapshot per friend and drains batches in order with at most one worker.
type discordPresenceQueue struct {
	mu      sync.Mutex
	updates map[string]ProfileAboutEvent
	running bool
	login   *bridgev2.UserLogin
	publish func(ProfileAboutEvent)
}

func (q *discordPresenceQueue) enqueue(user string, status discordPresenceValue) {
	body := ""
	if status != (discordPresenceValue{}) {
		data, err := json.Marshal(status)
		if err != nil {
			return
		}
		body = string(data)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.updates == nil {
		q.updates = make(map[string]ProfileAboutEvent)
	}
	q.updates[user] = ProfileAboutEvent{Network: "discord", Login: q.login, Text: body, Updated: time.Now(),
		NativeIDs: []string{string(discordid.MakeUserID(user))}}
	if !q.running {
		q.running = true
		go q.drain()
	}
}

func (q *discordPresenceQueue) drain() {
	for {
		q.mu.Lock()
		batch := q.updates
		q.updates = nil
		if len(batch) == 0 {
			q.running = false
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
		for _, update := range batch {
			q.publish(update)
		}
	}
}

type discordPresenceValue struct {
	Custom   string    `json:"custom,omitempty"`
	Expires  time.Time `json:"expires,omitempty"`
	Presence string    `json:"presence,omitempty"`
	Activity string    `json:"activity,omitempty"`
}

type discordPresenceFeed struct {
	mu        sync.Mutex
	connected bool
	self      string
	friends   map[string]discordPresenceValue
	publish   func(string, discordPresenceValue)
}

type discordFriendPresence struct {
	User       discordgo.User   `json:"user"`
	UserID     string           `json:"user_id"`
	GuildID    string           `json:"guild_id"`
	Status     discordgo.Status `json:"status"`
	Activities *[]struct {
		Type    discordgo.ActivityType `json:"type"`
		Name    string                 `json:"name"`
		State   string                 `json:"state"`
		Details string                 `json:"details"`
		Emoji   discordgo.Emoji        `json:"emoji"`
		Expires json.RawMessage        `json:"expires_at"`
	} `json:"activities"`
}

type discordFriendRelationship struct {
	ID       string                     `json:"id"`
	Type     discordgo.RelationshipType `json:"type"`
	Presence *discordFriendPresence     `json:"presence"`
}

func (f *discordPresenceFeed) disconnect() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected = false
	for user := range f.friends {
		f.publish(user, discordPresenceValue{})
	}
}

func (f *discordPresenceFeed) observe(event *discordgo.Event) {
	switch event.Type {
	case "READY", "RESUMED", "READY_SUPPLEMENTAL", "PRESENCE_UPDATE", "RELATIONSHIP_ADD", "RELATIONSHIP_UPDATE", "RELATIONSHIP_REMOVE":
	default:
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch event.Type {
	case "READY":
		var ready struct {
			User          discordgo.User              `json:"user"`
			Relationships []discordFriendRelationship `json:"relationships"`
			Presences     []discordFriendPresence     `json:"presences"`
		}
		if json.Unmarshal(event.RawData, &ready) != nil || ready.User.ID == "" {
			return
		}
		for user := range f.friends {
			f.publish(user, discordPresenceValue{})
		}
		f.connected, f.self = true, ready.User.ID
		f.friends = make(map[string]discordPresenceValue)
		for _, relationship := range ready.Relationships {
			if relationship.ID != ready.User.ID {
				f.relationship(relationship, false)
			}
		}
		for _, presence := range ready.Presences {
			f.presence(presence)
		}
	case "RESUMED":
		f.connected = f.friends != nil
		for user, status := range f.friends {
			f.publish(user, status)
		}
	case "READY_SUPPLEMENTAL":
		var ready struct {
			MergedPresences struct {
				Friends []discordFriendPresence `json:"friends"`
			} `json:"merged_presences"`
		}
		if json.Unmarshal(event.RawData, &ready) == nil {
			for _, presence := range ready.MergedPresences.Friends {
				f.presence(presence)
			}
		}
	case "PRESENCE_UPDATE":
		var presence discordFriendPresence
		if json.Unmarshal(event.RawData, &presence) == nil {
			f.presence(presence)
		}
	case "RELATIONSHIP_ADD", "RELATIONSHIP_UPDATE", "RELATIONSHIP_REMOVE":
		var relationship discordFriendRelationship
		if json.Unmarshal(event.RawData, &relationship) == nil {
			f.relationship(relationship, event.Type == "RELATIONSHIP_REMOVE")
		}
	}
}

func (f *discordPresenceFeed) relationship(r discordFriendRelationship, removed bool) {
	if f.friends == nil || r.ID == "" || r.ID == f.self {
		return
	}
	if removed || r.Type != discordgo.RelationshipFriend {
		if _, exists := f.friends[r.ID]; exists {
			delete(f.friends, r.ID)
			if f.connected {
				f.publish(r.ID, discordPresenceValue{})
			}
		}
		return
	}
	if _, exists := f.friends[r.ID]; !exists {
		f.friends[r.ID] = discordPresenceValue{}
	}
	if r.Presence != nil {
		r.Presence.UserID = r.ID
		f.presence(*r.Presence)
	}
}

func (f *discordPresenceFeed) presence(p discordFriendPresence) {
	user := p.User.ID
	if user == "" {
		user = p.UserID
	}
	if p.GuildID != "" {
		return
	}
	value, friend := f.friends[user]
	if !friend {
		return
	}
	switch p.Status {
	case discordgo.StatusOnline:
		value.Presence = "Online"
	case discordgo.StatusIdle:
		value.Presence = "Idle"
	case discordgo.StatusDoNotDisturb:
		value.Presence = "Do not disturb"
	case discordgo.StatusOffline, discordgo.StatusInvisible:
		value.Presence = "Offline"
	}
	if p.Activities != nil {
		value.Custom, value.Activity, value.Expires = "", "", time.Time{}
		for _, activity := range *p.Activities {
			if activity.Type == discordgo.ActivityTypeCustom {
				emoji := activity.Emoji.Name
				if activity.Emoji.ID != "" && emoji != "" {
					emoji = ":" + emoji + ":"
				}
				value.Custom = strings.TrimSpace(emoji + " " + strings.TrimSpace(activity.State))
				var millis int64
				if json.Unmarshal(activity.Expires, &millis) == nil && millis > 0 {
					value.Expires = time.UnixMilli(millis)
				} else {
					_ = json.Unmarshal(activity.Expires, &value.Expires)
				}
				continue
			}
			if value.Activity != "" {
				continue
			}
			name := strings.TrimSpace(activity.Name)
			switch activity.Type {
			case discordgo.ActivityTypeGame:
				if name != "" {
					value.Activity = "Playing " + name
				}
			case discordgo.ActivityTypeListening:
				if details := strings.TrimSpace(activity.Details); details != "" {
					name = details
				}
				if name != "" {
					value.Activity = "Listening to " + name
				}
			case discordgo.ActivityTypeStreaming:
				if name != "" {
					value.Activity = "Streaming " + name
				}
			}
		}
	}
	if p.Status == discordgo.StatusOffline || p.Status == discordgo.StatusInvisible {
		value.Activity = ""
	}
	f.friends[user] = value
	if f.connected {
		f.publish(user, value)
	}
}
