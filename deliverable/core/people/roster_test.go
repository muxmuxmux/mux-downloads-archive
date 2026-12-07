package people

import (
	"testing"

	"most/core/store"
)

// A member of a small group on the account's roster is someone the user chats with, though the group
// has no chat in mux; a member seen only in a big roster group stays a directory identity.
func TestRosterSmallGroupMembersAreKnown(t *testing.T) {
	f := newFixture(t)
	cousin := f.ident("whatsapp", "421905000102", "Carol Example", "phone:+421905000102")
	stranger := f.ident("whatsapp", "421905000103", "Dave Example", "phone:+421905000103")
	for _, id := range []int64{cousin, stranger} {
		if err := f.s.AddIdentitySource(f.ctx, id, "whatsapp:1", store.OriginRoster, "member", 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.ApplyRoster(f.ctx, store.RosterRead{AccountID: "whatsapp:1", Now: 1, Groups: []store.RosterGroup{
		{NativeID: "family", Size: 8, Members: []int64{cousin}},
		{NativeID: "town", Size: 400, Members: []int64{stranger}},
	}}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.tier(cousin); got != TierEngaged {
		t.Errorf("small roster group member tier %q", got)
	}
	if got := f.tier(stranger); got != TierDirectory {
		t.Errorf("big roster group member tier %q", got)
	}
}
