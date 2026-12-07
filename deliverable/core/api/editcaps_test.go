package api

import (
	"context"
	"testing"
	"time"

	discord "go.mau.fi/mautrix-discord/pkg/connector"
	"go.mau.fi/mautrix-discord/pkg/discordid"
	gmessages "go.mau.fi/mautrix-gmessages/pkg/connector"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	linkedin "go.mau.fi/mautrix-linkedin/pkg/connector"
	meta "go.mau.fi/mautrix-meta/pkg/connector"
	"go.mau.fi/mautrix-meta/pkg/igconnector"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	slack "go.mau.fi/mautrix-slack/pkg/connector"
	"go.mau.fi/mautrix-slack/pkg/slackid"
	telegram "go.mau.fi/mautrix-telegram/pkg/connector"
	twitter "go.mau.fi/mautrix-twitter/pkg/connector"
	whatsapp "go.mau.fi/mautrix-whatsapp/pkg/connector"
	"go.mau.fi/mautrix-whatsapp/pkg/waid"
	"go.mau.fi/util/jsontime"
	"go.mau.fi/util/ptr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/networks/reddit"
	"most/core/store"
)

// editCase is one chat of a network and the edit policy the UI must get for it.
type editCase struct {
	name     string
	network  string
	client   bridgev2.NetworkAPI
	portal   *bridgev2.Portal
	edit     bool
	maxAge   time.Duration
	maxCount int
}

func testPortal(roomType database.RoomType, id string, meta any) *bridgev2.Portal {
	return &bridgev2.Portal{Portal: &database.Portal{
		PortalKey: networkid.PortalKey{ID: networkid.PortalID(id)}, RoomType: roomType, Metadata: meta,
	}}
}

// checkEditCases runs each case through the pinned connector's own room features and editPolicy.
func checkEditCases(t *testing.T, cases []editCase) {
	t.Helper()
	for _, tc := range cases {
		caps := tc.client.GetCapabilities(context.Background(), tc.portal)
		_, canEdit := tc.client.(bridgev2.EditHandlingNetworkAPI)
		edit, maxAgeMS, maxCount := editPolicy(tc.network, caps, canEdit)
		if edit != tc.edit || time.Duration(maxAgeMS)*time.Millisecond != tc.maxAge || maxCount != tc.maxCount {
			t.Errorf("%s: edit=%v max_age=%v max_count=%d, want edit=%v max_age=%v max_count=%d", tc.name,
				edit, time.Duration(maxAgeMS)*time.Millisecond, maxCount, tc.edit, tc.maxAge, tc.maxCount)
		}
	}
}

// TestEditCapabilitiesPerNetwork: every pinned connector that edits reports it, with the limits of
// chat-networks.md "Message features"; the networks that do not edit report no edit.
func TestEditCapabilitiesPerNetwork(t *testing.T) {
	const group, dm = database.RoomType(""), database.RoomTypeDM
	editWindow := 30
	noEdits := 0
	checkEditCases(t, []editCase{
		{"WhatsApp group", "whatsapp", &whatsapp.WhatsAppClient{}, testPortal(group, "123@g.us", &waid.PortalMetadata{}), true, 15 * time.Minute, 0},
		{"Messenger 1:1", "messenger", &meta.MetaClient{}, testPortal(dm, "1", &metaid.PortalMetadata{}), true, 15 * time.Minute, 5},
		{"Instagram group", "instagram", &igconnector.IGClient{}, testPortal(group, "1", nil), true, 15 * time.Minute, 5},
		{"Slack DM", "slack", &slack.SlackClient{}, testPortal(dm, "T1-D1", &slackid.PortalMetadata{}), true, 0, 0},
		{"Slack channel, 30-minute workspace window", "slack", &slack.SlackClient{}, slackChannel(&editWindow), true, 30 * time.Minute, 0},
		{"Slack channel, workspace forbids edits", "slack", &slack.SlackClient{}, slackChannel(&noEdits), false, 0, 0},
		{"Discord DM", "discord", &discord.DiscordClient{}, testPortal(dm, "1", &discordid.PortalMetadata{}), true, 0, 0},
		{"LinkedIn", "linkedin", &linkedin.LinkedInClient{}, testPortal(dm, "1", &linkedin.PortalMetadata{}), true, 60 * time.Minute, 0},
		{"X Chat group", "x", &twitter.TwitterClient{}, testPortal(group, "g1", nil), true, 15 * time.Minute, 10},
		{"X chat without keys", "x", &twitter.TwitterClient{}, testPortal(group, "g1", &twitter.PortalMetadata{}), false, 0, 0},
		{"Google Messages RCS", "gmessages", &gmessages.GMClient{}, testPortal(dm, "1", &gmessages.PortalMetadata{Type: gmproto.ConversationType_RCS}), false, 0, 0},
		{"Google Messages SMS", "gmessages", &gmessages.GMClient{}, testPortal(dm, "1", &gmessages.PortalMetadata{}), false, 0, 0},
		{"Reddit", "reddit", &reddit.RedditClient{}, testPortal(dm, "!r:reddit.com", nil), false, 0, 0},
	})
}

func slackChannel(editMaxAge *int) *bridgev2.Portal {
	space := testPortal(database.RoomTypeSpace, "T1", &slackid.PortalMetadata{EditMaxAge: editMaxAge})
	p := testPortal(database.RoomType(""), "T1-C1", &slackid.PortalMetadata{})
	p.Parent = space
	return p
}

// TestEditPolicyTelegram: Telegram's connector edits and reports no age limit; most applies
// Telegram's own 48 hours (chat-networks.md "Message features"). Its room features need a live
// client, so the case uses the room features the connector reports for edits.
func TestEditPolicyTelegram(t *testing.T) {
	_, canEdit := any(&telegram.TelegramClient{}).(bridgev2.EditHandlingNetworkAPI)
	if !canEdit {
		t.Fatal("the Telegram connector does not handle edits")
	}
	edit, maxAgeMS, maxCount := editPolicy("telegram", &event.RoomFeatures{Edit: event.CapLevelFullySupported}, canEdit)
	if !edit || maxAgeMS != (48*time.Hour).Milliseconds() || maxCount != 0 {
		t.Errorf("telegram: edit=%v max_age_ms=%d max_count=%d", edit, maxAgeMS, maxCount)
	}
	// A limit the connector reports wins, and another network keeps "no limit".
	if _, ms, _ := editPolicy("telegram", &event.RoomFeatures{Edit: event.CapLevelFullySupported, EditMaxAge: ptr.Ptr(jsontime.S(time.Hour))}, true); ms != time.Hour.Milliseconds() {
		t.Errorf("telegram reported limit ignored: %d", ms)
	}
	if _, ms, _ := editPolicy("discord", &event.RoomFeatures{Edit: event.CapLevelFullySupported}, true); ms != 0 {
		t.Errorf("discord got a limit: %d", ms)
	}
	// No edit handler, rejected edits or no room features: no edit.
	for name, c := range map[string]struct {
		caps    *event.RoomFeatures
		canEdit bool
	}{
		"no handler": {&event.RoomFeatures{Edit: event.CapLevelFullySupported}, false},
		"rejected":   {&event.RoomFeatures{Edit: event.CapLevelRejected}, true},
		"nil caps":   {nil, true},
	} {
		if edit, _, _ := editPolicy("whatsapp", c.caps, c.canEdit); edit {
			t.Errorf("%s: edit offered", name)
		}
	}
}

// TestOwnEditCount: the user's edits that were not rejected are counted on the message, for
// networks that limit edits; a network's echo of an edit and failed edits are not.
func TestOwnEditCount(t *testing.T) {
	ctx := context.Background()
	c, _ := newBareCore(t)
	st := c.Store
	_ = st.UpsertAccount(ctx, &store.Account{ID: "messenger:1", Kind: "chat", Network: "messenger"})
	conv, _, err := st.EnsureConversation(ctx, "!dm:most.local", "messenger:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	add := func(it *store.Item) {
		t.Helper()
		it.AccountID, it.ConversationID, it.Kind = "messenger:1", conv, "message"
		if _, err := st.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	add(&store.Item{NativeID: "$mine", FromMe: true, TS: 1000, Summary: "helo", Payload: []byte(`{"msgtype":"m.text","body":"helo"}`)})
	add(&store.Item{NativeID: "$e1", FromMe: true, TS: 1100, Summary: "hello", RelatesTo: "$mine", RelationType: "edit", SendStatus: "sent"})
	add(&store.Item{NativeID: "$e2", FromMe: true, TS: 1200, Summary: "hello!", RelatesTo: "$mine", RelationType: "edit", SendStatus: "pending"})
	// The network's echo of the user's edit, and a rejected edit.
	add(&store.Item{NativeID: "$e2echo", FromMe: true, TS: 1250, Summary: "hello!", RelatesTo: "$mine", RelationType: "edit"})
	add(&store.Item{NativeID: "$e3", FromMe: true, TS: 1300, Summary: "x", RelatesTo: "$mine", RelationType: "edit", SendStatus: "failed"})
	items, err := st.ListItems(ctx, conv, 0, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("items = %d, %v", len(items), err)
	}
	if it := items[0]; it.EditCount != 2 || !it.Edited || it.Summary != "hello!" {
		t.Errorf("listed: edit_count=%d edited=%v summary=%q", it.EditCount, it.Edited, it.Summary)
	}
}
