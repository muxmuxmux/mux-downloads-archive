//go:build goolm

package matrix

import (
	"context"
	"testing"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Start chat creates one encrypted direct room that invites the person and joins m.direct, and a
// second Start chat reuses it (people.md "Connect and add").
func TestStartChatCreatesOneDirectRoom(t *testing.T) {
	ctx := context.Background()
	f := newFakeHS(t)
	me := "@me:" + fakeServer
	token := f.addToken(me, "MUX", password)
	cli, err := mautrix.NewClient(f.srv.URL, id.UserID(me), token)
	if err != nil {
		t.Fatal(err)
	}
	cli.Log = zerolog.Nop()
	bob := id.UserID("@bob:" + fakeServer)
	if err = cli.SetAccountData(ctx, event.AccountDataDirectChats.Type,
		&event.DirectChatsEventContent{bob: {"!old:" + fakeServer}}); err != nil {
		t.Fatal(err)
	}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "me", Metadata: &UserLoginMetadata{UserID: id.UserID(me)}}}
	c := &MatrixClient{cli: cli, login: login, log: zerolog.Nop()}
	alice := id.UserID("@alice:" + fakeServer)

	resolved, err := c.ResolveIdentifier(ctx, string(alice), false)
	if err != nil || resolved.Chat != nil || resolved.UserID != GhostID(alice) {
		t.Fatalf("resolve without a chat = %+v, %v", resolved, err)
	}
	if len(f.created) != 0 {
		t.Fatal("resolving alone created a room")
	}
	first, err := c.ResolveIdentifier(ctx, string(alice), true)
	if err != nil || first.Chat == nil {
		t.Fatalf("start chat = %+v, %v", first, err)
	}
	if len(f.created) != 1 {
		t.Fatalf("rooms created = %d", len(f.created))
	}
	body := f.created[0]
	invite, _ := body["invite"].([]any)
	if body["is_direct"] != true || len(invite) != 1 || invite[0] != string(alice) || body["preset"] != "trusted_private_chat" {
		t.Fatalf("createRoom body = %v", body)
	}
	var direct event.DirectChatsEventContent
	if err = cli.GetAccountData(ctx, event.AccountDataDirectChats.Type, &direct); err != nil {
		t.Fatal(err)
	}
	if len(direct[alice]) != 1 || len(direct[bob]) != 1 {
		t.Fatalf("m.direct = %v", direct)
	}
	again, err := c.ResolveIdentifier(ctx, string(alice), true)
	if err != nil || again.Chat == nil || again.Chat.PortalKey != first.Chat.PortalKey || len(f.created) != 1 {
		t.Fatalf("second start chat = %+v, %v (created %d)", again, err, len(f.created))
	}
	if _, err = c.ResolveIdentifier(ctx, me, true); err == nil {
		t.Fatal("started a chat with myself")
	}
	if _, err = c.ResolveIdentifier(ctx, "not-a-user", true); err == nil {
		t.Fatal("accepted a non-Matrix ID")
	}
}
