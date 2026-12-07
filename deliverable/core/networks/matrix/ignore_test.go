//go:build goolm

package matrix

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Ignoring keeps the rest of the account's ignore list, and unignoring removes only that user
// (people.md "On the network").
func TestIgnoreKeepsTheRestOfTheList(t *testing.T) {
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
	if err = cli.SetAccountData(ctx, event.AccountDataIgnoredUserList.Type,
		&event.IgnoredUserListEventContent{IgnoredUsers: map[id.UserID]event.IgnoredUser{bob: {}}}); err != nil {
		t.Fatal(err)
	}
	alice := id.UserID("@alice:" + fakeServer)
	read := func() map[id.UserID]event.IgnoredUser {
		t.Helper()
		var list event.IgnoredUserListEventContent
		if err := cli.GetAccountData(ctx, event.AccountDataIgnoredUserList.Type, &list); err != nil {
			t.Fatal(err)
		}
		return list.IgnoredUsers
	}
	c := &MatrixClient{cli: cli}
	block := func(on, report bool) error {
		return c.HandleMatrixBlockUser(ctx, &bridgev2.MatrixBlockUser{
			Content: &event.BeeperBlockUserEventContent{Block: on, ReportSpam: report},
			Portal:  &bridgev2.Portal{Portal: &database.Portal{RoomType: database.RoomTypeDM, OtherUserID: GhostID(alice)}},
		})
	}
	if err = block(true, false); err != nil {
		t.Fatal(err)
	}
	if got := read(); len(got) != 2 {
		b, _ := json.Marshal(got)
		t.Fatalf("after ignore: %s", b)
	}
	if err = block(true, true); err == nil {
		t.Fatal("a report was accepted on Matrix")
	}
	if err = block(false, false); err != nil {
		t.Fatal(err)
	}
	if got := read(); len(got) != 1 {
		t.Fatalf("after unignore: %v", got)
	}
	if _, ok := read()[bob]; !ok {
		t.Fatal("unignoring Alice dropped Bob")
	}
	group := c.HandleMatrixBlockUser(ctx, &bridgev2.MatrixBlockUser{
		Content: &event.BeeperBlockUserEventContent{Block: true},
		Portal:  &bridgev2.Portal{Portal: &database.Portal{RoomType: database.RoomTypeDefault, OtherUserID: GhostID(alice)}},
	})
	if group == nil {
		t.Fatal("ignored someone from a group chat")
	}
}
