//go:build !no_discord

package networks

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/bwmarrin/discordgo"
	discord "go.mau.fi/mautrix-discord/pkg/connector"
	"go.mau.fi/mautrix-discord/pkg/discordid"
	"gopkg.in/yaml.v3"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
)

// DiscordUserAgent is the desktop Chrome user agent of Discord's Browser step. The connector's own
// requests and gateway connection present the same browser (its "droid" client properties), so the
// sign-in and the session look like one client (chat-networks.md "Discord", safety.md).
const DiscordUserAgent = discordgo.DroidBrowserUserAgent

// DiscordTokenExtractJS reads the user token the Discord web client keeps in local storage once the
// user is signed in. Discord hides window.localStorage from its own pages, so it is read through a
// blank iframe of the same origin, as the connector's own script does. Every DOM access is null-safe
// and an error only waits for the next tick, so it never fails on a page that is still loading.
const DiscordTokenExtractJS = `
new Promise(resolve => {
	let frame = null
	function storage() {
		if (!frame || !frame.isConnected) {
			const parent = document?.body || document?.head
			if (!parent?.appendChild) {
				return null
			}
			frame = document.createElement("iframe")
			frame.style.display = "none"
			parent.appendChild(frame)
		}
		return frame?.contentWindow?.localStorage || null
	}
	const timer = window.setInterval(() => {
		try {
			if (!/(^|\.)discord\.com$/.test(location.host)) {
				return
			}
			const raw = storage()?.getItem?.("token")
			if (typeof raw !== "string" || raw.length < 3) {
				return
			}
			let token = raw
			try {
				token = JSON.parse(raw)
			} catch (e) {
			}
			if (typeof token === "string" && token) {
				window.clearInterval(timer)
				resolve({ token: token })
			}
		} catch (e) {
			// A page still loading; try again on the next tick.
		}
	}, 500)
})
`

func init() {
	register(&Network{
		ID:          "discord",
		DisplayName: "Discord",
		New:         newDiscord,
		// The email-and-password ("machine") flow imitates Discord's own client from outside a
		// browser and is the likeliest to be challenged (safety.md), so it is hidden.
		LoginFlows: []string{discord.LoginFlowIDRemoteAuth, discord.LoginFlowIDBrowser, discord.LoginFlowIDToken},
		FlowLabels: map[string]bridgev2.LoginFlow{
			discord.LoginFlowIDRemoteAuth: {Name: "QR code",
				Description: "Approve the sign-in in the Discord app on your phone: scan the code, or open it on this device."},
			discord.LoginFlowIDBrowser: {Name: "Browser",
				Description: "Sign in on discord.com in a web view."},
			discord.LoginFlowIDToken: {Name: "Token (advanced)",
				Description: "Paste your Discord user token. Only if the other methods fail; anyone with the token can use your account."},
		},
		Recommended:     discord.LoginFlowIDRemoteAuth,
		RecommendReason: "No password typed here; you approve it in the Discord app",
		AdjustLoginStep: adjustDiscordStep,
		AdjustBridge:    adjustDiscordBridge,
		StartMuted:      discordStartsMuted,
		// The connector's Start sets up its provisioning API only on a Matrix connector that serves
		// one; localmx serves none, so the connector logs an error at every start and goes on.
		BenignErrors: [][]string{{`"error":"matrix connector doesn't support provisioning; not setting up"`,
			`"message":"Failed to set up provisioning API, proceeding"`}},
		Spaces:   DiscordGuilds,
		SetSpace: DiscordSetGuild,
		// Friend requests (requests.md).
		Requests:      DiscordRequests,
		AnswerRequest: DiscordAnswerRequest,
	})
}

// discordOverrides are most's changes to the connector's default config (chat-networks.md
// "Discord"):
//   - a guild channel is named "Guild · #channel", a category "Guild · Category", and an unnamed
//     group DM by its members;
//   - DMs to people who are not friends stay refused (the connector's default), the action Discord
//     treats as the most suspicious;
//   - messages of guilds that are not bridged are dropped without a log line each.
const discordOverrides = `
channel_name_template: '{{if .IsGuildChannel}}{{if .GuildName}}{{.GuildName}} · {{end}}{{if not .IsCategory}}#{{end}}{{.Name}}{{else if .Name}}{{.Name}}{{else}}{{.Recipients 4}}{{end}}'
forbid_dming_strangers: true
allow_dming_strangers_when_unimpeded: false
log_when_dropping_messages: false
report_scrubbed_account_standing: false
guild_avatars_in_rooms: true
`

func newDiscord(s *Settings) (bridgev2.NetworkConnector, error) {
	connector := &discord.DiscordConnector{}
	cfg, err := loadDefaults[discord.Config](connector)
	if err != nil {
		return nil, err
	}
	if err = yaml.Unmarshal([]byte(discordOverrides), cfg); err != nil {
		return nil, err
	}
	// Guilds are bridged only when the user picks them, per account (DiscordSetGuild).
	cfg.Guilds.BridgingGuildIDs = nil
	return &discordPresenceConnector{DiscordConnector: connector, publish: s.ProfileAbout}, nil
}

// Discord's conservative history (safety.md): fewer messages per new conversation than the other
// networks, because bridging a guild creates many channels at once and each one fetches its own.
const (
	discordInitialMessages = 20
	discordCatchupMessages = 100
)

// adjustDiscordBridge keeps the user's mutes in most: guild channels start muted here, and the
// connector would otherwise unmute them on every resync to match Discord's own settings.
func adjustDiscordBridge(cfg *bridgeconfig.BridgeConfig) {
	cfg.MuteOnlyOnCreate = true
	cfg.Backfill.MaxInitialMessages = discordInitialMessages
	cfg.Backfill.MaxCatchupMessages = discordCatchupMessages
}

// discordStartsMuted reports whether a new conversation is a guild channel: a room under a guild,
// neither a DM nor a group DM. Guild channels start muted, like Slack's channels.
func discordStartsMuted(info *event.BridgeEventContent) bool {
	if info == nil || info.Network == nil || !strings.HasPrefix(info.Network.ID, discordid.GuildPortalKeySigil) {
		return false
	}
	switch database.RoomType(info.BeeperRoomTypeV2) {
	case database.RoomTypeDM, database.RoomTypeGroupDM, database.RoomTypeSpace:
		return false
	}
	return true
}

func adjustDiscordStep(step *bridgev2.LoginStep) {
	if step.Type != bridgev2.LoginStepTypeCookies || step.CookiesParams == nil {
		return
	}
	p := step.CookiesParams
	if p.UserAgent == "" {
		p.UserAgent = DiscordUserAgent
	}
	if step.StepID == "fi.mau.discord.cookies" {
		p.ExtractJS = DiscordTokenExtractJS
		// Submitted once the web client has loaded, not on the sign-in page.
		if p.WaitForURLPattern == "" {
			p.WaitForURLPattern = `^https://(canary\.|ptb\.)?discord\.com/(channels|app)`
		}
	}
}

// ErrDiscordNotConnected means the account's client has no session yet.
var ErrDiscordNotConnected = errors.New("Discord is not connected; reconnect the account and try again")

func discordClient(login *bridgev2.UserLogin) (*discord.DiscordClient, error) {
	if login == nil {
		return nil, ErrDiscordNotConnected
	}
	dc, ok := login.Client.(*discord.DiscordClient)
	if !ok || dc.Session == nil || dc.Session.State == nil {
		return nil, ErrDiscordNotConnected
	}
	return dc, nil
}

// DiscordGuilds lists the account's guilds from the connector's gateway state, which Discord sent
// when it connected; it makes no request.
func DiscordGuilds(login *bridgev2.UserLogin) ([]Space, error) {
	dc, err := discordClient(login)
	if err != nil {
		return nil, err
	}
	meta, _ := login.Metadata.(*discordid.UserLoginMetadata)
	st := dc.Session.State
	st.RLock()
	out := make([]Space, 0, len(st.Guilds))
	for _, g := range st.Guilds {
		if g == nil || g.ID == "" {
			continue
		}
		out = append(out, Space{ID: g.ID, Name: g.Name, Bridged: meta != nil && meta.BridgedGuildIDs[g.ID]})
	}
	st.RUnlock()
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// DiscordSetGuild picks whether most bridges one guild of the account, in the login's metadata,
// the connector's own record of bridged guilds. It takes effect when the account next connects.
// Unbridging stops new messages from the guild; its conversations stay until the user deletes them.
func DiscordSetGuild(ctx context.Context, login *bridgev2.UserLogin, guildID string, bridged bool) error {
	if login == nil {
		return ErrDiscordNotConnected
	}
	guildID = strings.TrimSpace(guildID)
	if guildID == "" || strings.ContainsFunc(guildID, func(r rune) bool { return r < '0' || r > '9' }) {
		return errors.New("not a Discord guild ID")
	}
	meta, ok := login.Metadata.(*discordid.UserLoginMetadata)
	if !ok || meta == nil {
		return ErrDiscordNotConnected
	}
	if bridged {
		if meta.BridgedGuildIDs == nil {
			meta.BridgedGuildIDs = map[string]bool{}
		}
		meta.BridgedGuildIDs[guildID] = true
	} else {
		delete(meta.BridgedGuildIDs, guildID)
	}
	return login.Save(ctx)
}
