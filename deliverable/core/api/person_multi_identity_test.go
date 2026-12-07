package api

import (
	"testing"

	"most/core/people"
	"most/core/store"
)

// A network where the person has no chat yet is offered when an account in the profile that can
// start chats knows the identity directly; never through a search result, another profile's
// account or a network that already has a chat route (outbound.md "Sending, status and retry").
func TestIdentityRouteChoices(t *testing.T) {
	wa, ms, msOther, tg := "whatsapp:1", "messenger:1", "messenger:work", "telegram:1"
	person := &people.PersonDetail{PersonSummary: &people.PersonSummary{Identities: []*people.IdentityInfo{
		{ID: 1, Network: "whatsapp", NativeID: "16135550111", Sources: []*store.IdentitySource{{AccountID: wa, Origin: store.OriginChat}}},
		{ID: 2, Network: "messenger", NativeID: "100001", Sources: []*store.IdentitySource{
			{AccountID: msOther, Origin: store.OriginDirectory}, {AccountID: ms, Origin: store.OriginDirectory}}},
		{ID: 3, Network: "telegram", NativeID: "5001", Sources: []*store.IdentitySource{{AccountID: tg, Origin: store.OriginSearch}}},
		{ID: 4, Network: "androidcontacts", NativeID: "device/erin"},
	}}}
	existing := []store.PersonMultiSendRoute{{Network: "whatsapp", AccountID: wa}}
	start := func(network string) []string {
		return map[string][]string{"messenger": {msOther, ms}, "telegram": {tg}, "whatsapp": {wa}}[network]
	}
	allowed := map[string]bool{wa: true, ms: true, tg: true}
	got := identityRouteChoices(person, existing, allowed, false, start)
	if len(got) != 1 || got[0].Network != "messenger" || got[0].AccountID != ms || got[0].Address != "100001" || got[0].Kind != directIdentity {
		t.Fatalf("routes = %+v", got)
	}
	// The route ID is an exact encoding the send path parses back.
	route, ok := parsePersonMultiAddress(blastAddressID(got[0]))
	if !ok || route.Network != "messenger" || route.AccountID != ms || route.Address != "100001" {
		t.Fatalf("parsed = %+v, %v", route, ok)
	}
	// Everything profile: the first account that knows the identity.
	if got := identityRouteChoices(person, existing, nil, true, start); len(got) != 1 || got[0].AccountID != msOther {
		t.Errorf("everything routes = %+v", got)
	}
}

// Before sending, an identity route is checked again: the identity must still be the person's and
// known to the exact account directly, not only from a search.
func TestIdentityRouteRecheck(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	for _, a := range []store.Account{{ID: "messenger:1", Network: "messenger", Kind: "chat"}, {ID: "telegram:1", Network: "telegram", Kind: "chat"}} {
		if err := c.Store.UpsertAccount(ctx, &a); err != nil {
			t.Fatal(err)
		}
	}
	card, _, _ := c.Store.EnsureIdentity(ctx, "androidcontacts", "device/erin", "")
	_ = c.Store.SetIdentityName(ctx, card, "Erin Example")
	_ = c.Store.AddIdentityKey(ctx, card, "phone", "+16135550111")
	ms, _, _ := c.Store.EnsureIdentity(ctx, "messenger", "100001", "")
	_ = c.Store.AddIdentitySource(ctx, ms, "messenger:1", store.OriginDirectory, "contact", 0)
	tg, _, _ := c.Store.EnsureIdentity(ctx, "telegram", "5001", "")
	_ = c.Store.AddIdentitySource(ctx, tg, "telegram:1", store.OriginSearch, "", 0)
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	person, _ := people.Resolve(ctx, c.Store, card)
	if _, _, err := c.people.Merge(ctx, []int64{person}, []int64{ms, tg}); err != nil {
		t.Fatal(err)
	}
	person, _ = people.Resolve(ctx, c.Store, card)
	check := func(network, account, native string) error {
		route := DirectAddressRoute{Network: network, AccountID: account, Kind: directIdentity, Address: native}
		lane := &store.BroadcastRecipient{PersonID: &person, ProfileID: store.EverythingProfile, Network: network, FrozenAccountID: account}
		_, err := c.validateExactBlastAddress(ctx, lane, store.PersonThreadID(person), route, true)
		return err
	}
	if err := check("messenger", "messenger:1", "100001"); err != nil {
		t.Errorf("a directly known identity was rejected: %v", err)
	}
	if err := check("telegram", "telegram:1", "5001"); err == nil {
		t.Error("an identity known only from a search was accepted")
	}
	if err := check("messenger", "messenger:1", "999999"); err == nil {
		t.Error("another identity was accepted")
	}
}
