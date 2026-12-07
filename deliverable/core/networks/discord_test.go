//go:build !no_discord

package networks

import (
	"context"
	"errors"
	"testing"

	"github.com/bwmarrin/discordgo"
	discord "go.mau.fi/mautrix-discord/pkg/connector"
	"go.mau.fi/mautrix-discord/pkg/discordid"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
)

// TestDiscordRegistered checks the connector, its config and the flows most offers
// (chat-networks.md "Discord"). Nothing here talks to Discord.
func TestDiscordRegistered(t *testing.T) {
	n, err := Get("discord")
	if err != nil {
		t.Fatal(err)
	}
	if n.DisplayName != "Discord" || n.NeedsConfig(&Settings{}) != "" {
		t.Errorf("unexpected network: %+v", n)
	}
	connector, err := n.New(&Settings{})
	if err != nil {
		t.Fatal(err)
	}
	dc, ok := connector.(*discordPresenceConnector)
	if !ok {
		t.Fatalf("connector is %T", connector)
	}
	if got := dc.GetCapabilities().TypingRepeatInterval; got != discordTypingRepeat {
		t.Errorf("Discord typing repeats every %v, want Discord's own %v", got, discordTypingRepeat)
	}
	cfg := dc.Config
	if !cfg.ForbidDMingStrangersEnabled() || cfg.AllowDMingStrangersWhenUnimpeded || len(cfg.Guilds.BridgingGuildIDs) != 0 ||
		cfg.LogWhenDroppingMessages || cfg.ReportScrubbedAccountStanding {
		t.Errorf("config = %+v", cfg)
	}

	// Flows: QR code (recommended), Browser, Token (advanced); the email-and-password flow is hidden.
	flows := n.Flows(connector)
	want := []struct{ id, name string }{
		{discord.LoginFlowIDRemoteAuth, "QR code"},
		{discord.LoginFlowIDBrowser, "Browser"},
		{discord.LoginFlowIDToken, "Token (advanced)"},
	}
	if len(flows) != len(want) {
		t.Fatalf("flows = %+v", flows)
	}
	for i, w := range want {
		if flows[i].ID != w.id || flows[i].Name != w.name || flows[i].Description == "" {
			t.Errorf("flow %d = %+v, want %s %q", i, flows[i], w.id, w.name)
		}
	}
	if n.Recommended != discord.LoginFlowIDRemoteAuth || n.RecommendReason == "" {
		t.Errorf("recommended = %q %q", n.Recommended, n.RecommendReason)
	}
	if n.OffersFlow(discord.LoginFlowIDMachine) {
		t.Error("the email-and-password flow is offered")
	}
}

func TestDiscordChannelNames(t *testing.T) {
	n, _ := Get("discord")
	connector, err := n.New(&Settings{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &connector.(*discordPresenceConnector).Config
	for _, tc := range []struct {
		p    discord.ChannelNameParams
		want string
	}{
		{discord.ChannelNameParams{Name: "general", GuildName: "Rust", IsGuildChannel: true}, "Rust · #general"},
		{discord.ChannelNameParams{Name: "Text Channels", GuildName: "Rust", IsGuildChannel: true, IsCategory: true}, "Rust · Text Channels"},
		{discord.ChannelNameParams{Name: "general", IsGuildChannel: true}, "#general"},
		{discord.ChannelNameParams{Name: "Trip", IsGroupDM: true}, "Trip"},
	} {
		if got := cfg.FormatChannelName(&tc.p); got != tc.want {
			t.Errorf("channel name = %q, want %q", got, tc.want)
		}
	}
}

func TestDiscordBrowserStep(t *testing.T) {
	step, err := (&discord.DiscordBrowserLogin{}).Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	adjustDiscordStep(step)
	p := step.CookiesParams
	if p.UserAgent != DiscordUserAgent || p.ExtractJS != DiscordTokenExtractJS || p.WaitForURLPattern == "" {
		t.Errorf("browser step = %+v", p)
	}
	if DiscordUserAgent != discordgo.DroidBrowserUserAgent {
		t.Error("the browser step and the connector use different user agents")
	}
	// Other steps keep their script and get the user agent only.
	other := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeCookies, StepID: "fi.mau.discord.captcha",
		CookiesParams: &bridgev2.LoginCookiesParams{ExtractJS: "x"}}
	adjustDiscordStep(other)
	if other.CookiesParams.ExtractJS != "x" || other.CookiesParams.UserAgent != DiscordUserAgent {
		t.Errorf("captcha step = %+v", other.CookiesParams)
	}
}

func TestDiscordStartsMuted(t *testing.T) {
	guild := &event.BridgeInfoSection{ID: discordid.GuildPortalKeySigil + "42", DisplayName: "Rust"}
	for _, tc := range []struct {
		info *event.BridgeEventContent
		want bool
	}{
		{nil, false},
		{&event.BridgeEventContent{Network: guild}, true},
		{&event.BridgeEventContent{Network: guild, BeeperRoomTypeV2: string(database.RoomTypeSpace)}, false},
		{&event.BridgeEventContent{BeeperRoomTypeV2: string(database.RoomTypeDM)}, false},
		{&event.BridgeEventContent{BeeperRoomTypeV2: string(database.RoomTypeGroupDM)}, false},
		{&event.BridgeEventContent{Network: &event.BridgeInfoSection{ID: "T1"}}, false},
	} {
		if got := discordStartsMuted(tc.info); got != tc.want {
			t.Errorf("starts muted(%+v) = %v", tc.info, got)
		}
	}
	cfg := BridgeConfig("!discord")
	adjustDiscordBridge(cfg)
	if !cfg.MuteOnlyOnCreate || cfg.Backfill.MaxInitialMessages != discordInitialMessages || cfg.Backfill.MaxCatchupMessages != discordCatchupMessages {
		t.Errorf("bridge config = %+v", cfg)
	}
	if shared := BridgeConfig("!slack"); shared.MuteOnlyOnCreate {
		t.Error("other networks changed")
	}
}

func TestDiscordGuilds(t *testing.T) {
	if _, err := DiscordGuilds(nil); !errors.Is(err, ErrDiscordNotConnected) {
		t.Errorf("no login: %v", err)
	}
	session, err := discordgo.New("fake")
	if err != nil {
		t.Fatal(err)
	}
	session.State.Guilds = []*discordgo.Guild{{ID: "2", Name: "beta"}, {ID: "1", Name: "Alpha"}, nil}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{
		Metadata: &discordid.UserLoginMetadata{BridgedGuildIDs: map[string]bool{"2": true}}}}
	login.Client = &discord.DiscordClient{UserLogin: login, Session: session}
	got, err := DiscordGuilds(login)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (Space{ID: "1", Name: "Alpha"}) || got[1] != (Space{ID: "2", Name: "beta", Bridged: true}) {
		t.Errorf("guilds = %+v", got)
	}
	for _, bad := range []string{"", "abc", "1/2"} {
		if err := DiscordSetGuild(context.Background(), login, bad, true); err == nil {
			t.Errorf("guild ID %q accepted", bad)
		}
	}
}
