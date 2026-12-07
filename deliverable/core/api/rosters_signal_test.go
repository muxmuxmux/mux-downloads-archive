//go:build !no_signal

package api

import (
	"testing"

	"github.com/google/uuid"
	"go.mau.fi/mautrix-signal/pkg/signalmeow"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// A Signal group's members become a complete roster without the user; pending and requesting
// people are not members, and a group the user left or a terminated one is not recorded.
func TestSignalRosterGroup(t *testing.T) {
	me, alice, bob, carol := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	names := map[uuid.UUID]string{alice: "Alice Example"}
	got := map[networkid.UserID]string{}
	ensure := func(u networkid.UserID, name string) (int64, error) {
		got[u] = name
		return int64(len(got)), nil
	}
	group := &signalmeow.Group{GroupIdentifier: types.GroupIdentifier("g1"), Title: "Book club",
		Members:        []*signalmeow.GroupMember{{ACI: me}, {ACI: alice}, {ACI: bob}},
		PendingMembers: []*signalmeow.PendingMember{{AddedByUserID: alice, ServiceID: (&signalmeow.GroupMember{ACI: carol}).UserServiceID()}},
	}
	g, ok, err := signalRosterGroup(group, me, names, ensure)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if g.Title != "Book club" || g.Size != 3 || !g.Complete || len(g.Members) != 2 {
		t.Fatalf("group %+v", g)
	}
	if got[networkid.UserID(alice.String())] != "Alice Example" || len(got) != 2 {
		t.Fatalf("members %v", got)
	}
	if _, ok, _ = signalRosterGroup(&signalmeow.Group{Members: []*signalmeow.GroupMember{{ACI: alice}}}, me, nil, ensure); ok {
		t.Fatal("a group without the user was recorded")
	}
	if _, ok, _ = signalRosterGroup(&signalmeow.Group{Terminated: true, Members: []*signalmeow.GroupMember{{ACI: me}}}, me, nil, ensure); ok {
		t.Fatal("a terminated group was recorded")
	}
	if relationOf["signal"] != "contact" || relationOf["discord"] != "friend" {
		t.Fatalf("relations %v", relationOf)
	}
}
