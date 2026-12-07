package api

import (
	"testing"

	"most/core/people"
	"most/core/store"
)

// A chat identity that a profile's account found only by its own search or lookup can be written to
// on that exact account (views.md "Opening a person"), never on another account, and its phone or
// email never becomes an address.
func TestNewChatScopeKeepsSearchFoundIdentityOnItsAccount(t *testing.T) {
	work, other := "linkedin:work-fixture", "linkedin:other-fixture"
	allowed := map[string]bool{work: true, other: true}
	looked := &people.IdentityInfo{ID: 1, Network: "linkedin", NativeID: "ACoAAErin1",
		Sources: []*store.IdentitySource{{AccountID: work, Origin: store.OriginLookup}, {AccountID: work, Origin: store.OriginSearch}}}
	outside := &people.IdentityInfo{ID: 2, Network: "linkedin", NativeID: "ACoAAErin2",
		Sources: []*store.IdentitySource{{AccountID: "linkedin:elsewhere", Origin: store.OriginSearch}}}
	withPhone := &people.IdentityInfo{ID: 3, Network: "telegram", NativeID: "100", Phones: []string{"+16135550111"},
		Sources: []*store.IdentitySource{{AccountID: work, Origin: store.OriginSearch}}}

	kept, routes := newChatIdentitiesInAccounts([]*people.IdentityInfo{looked, outside, withPhone}, allowed)
	if len(kept) != 1 || kept[0] != looked {
		t.Fatalf("kept = %v", kept)
	}
	if !routes[1][work] || routes[1][other] {
		t.Fatalf("routes = %v", routes)
	}
	if !newChatOptionInScope(&NewChatOption{IdentityID: 1, AccountID: work}, allowed, false, routes) {
		t.Error("the account that found the person cannot start the chat")
	}
	if newChatOptionInScope(&NewChatOption{IdentityID: 1, AccountID: other}, allowed, false, routes) {
		t.Error("another account was offered for a search-found person")
	}
	if newChatOptionInScope(&NewChatOption{IdentityID: 1, AccountID: "linkedin:elsewhere"}, allowed, false, routes) {
		t.Error("an account outside the profile was offered")
	}
}

// A person known to the active profile only through its account's own search or lookup still
// shows its details (people.md "Tiers and directory identities"); a person the profile's accounts
// never observed does not.
func TestContactDetailsKeepSearchFoundIdentityInProfile(t *testing.T) {
	work := "linkedin:work-fixture"
	allowed := map[string]bool{work: true}
	looked := &people.IdentityInfo{ID: 1, Network: "linkedin", NativeID: "ACoAAErin1",
		Sources: []*store.IdentitySource{{AccountID: work, Origin: store.OriginLookup}}}
	outside := &people.IdentityInfo{ID: 2, Network: "linkedin", NativeID: "ACoAAErin2",
		Sources: []*store.IdentitySource{{AccountID: "linkedin:elsewhere", Origin: store.OriginLookup}}}
	if got := contactIdentitiesInAccounts([]*people.IdentityInfo{looked}, allowed, false); len(got) != 1 {
		t.Error("a looked-up person has no details in the profile that looked them up")
	}
	if got := contactIdentitiesInAccounts([]*people.IdentityInfo{outside}, allowed, false); len(got) != 0 {
		t.Error("another profile's lookup leaked into this profile")
	}
	if identityAddressInAccounts(looked, allowed) {
		t.Error("a lookup became a sending address")
	}
}
