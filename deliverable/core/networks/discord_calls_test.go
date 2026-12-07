//go:build !no_discord

package networks

import (
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"go.mau.fi/mautrix-discord/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// A Discord call stops ringing when the user joins it ("answered") or is no longer rung ("ended"),
// once per call; calls that never rang the user emit nothing.
func TestDiscordCallStops(t *testing.T) {
	session := &discordgo.Session{State: discordgo.NewState()}
	session.State.User = &discordgo.User{ID: "100"}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: networkid.UserLoginID("100")}}
	feed := &discordCallFeed{dc: &connector.DiscordClient{Session: session}, login: login}

	var mu sync.Mutex
	var got []CallEvent
	SetCallHandler(func(e CallEvent) { mu.Lock(); got = append(got, e); mu.Unlock() })
	defer SetCallHandler(func(CallEvent) {})

	now := time.Now()
	ringA := discordCall{ChannelID: "A", Ringing: []string{"100"}}
	ringA.VoiceStates = append(ringA.VoiceStates, struct {
		UserID string `json:"user_id"`
	}{"200"})
	// The channel is unknown to the state, so no ringing item is queued; the feed still tracks it.
	feed.observe(ringA, now)
	answered := discordCall{ChannelID: "A", VoiceStates: append(ringA.VoiceStates, struct {
		UserID string `json:"user_id"`
	}{"100"})}
	feed.observe(answered, now)
	feed.observe(answered, now)
	feed.observe(discordCall{ChannelID: "B", Ringing: []string{"100"}}, now)
	feed.stop("B", "ended")
	feed.stop("C", "ended")

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0].Kind != "answered" || got[0].CallID != "dc:A" || got[1].Kind != "ended" || got[1].CallID != "dc:B" {
		t.Fatalf("%+v", got)
	}
}
