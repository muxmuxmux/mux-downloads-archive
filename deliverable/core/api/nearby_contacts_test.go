package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"most/core/people"
	"most/core/sources/kdeconnect"
	"most/core/sources/localsend"
	"most/core/store"
)

func TestNearbyContactsRequireExactTrustInProfile(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	makeIdentity := func() *kdeconnect.Identity {
		t.Helper()
		id, err := kdeconnect.NewIdentity(nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	local := makeIdentity()
	c.kdeconnect.mu.Lock()
	c.kdeconnect.id = local
	c.kdeconnect.mu.Unlock()
	account := kdeconnect.AccountID(local.DeviceID)
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: kdeconnect.Network, LoginID: local.DeviceID}); err != nil {
		t.Fatal(err)
	}
	inbox := &kdeconnect.Inbox{AccountID: account, Store: c.Store}
	type candidate struct {
		id     int64
		conv   int64
		device kdeconnect.TrustedDevice
	}
	addPeer := func() candidate {
		t.Helper()
		remote := makeIdentity()
		cert, err := remote.Certificate()
		if err != nil {
			t.Fatal(err)
		}
		device := kdeconnect.Device{ID: remote.DeviceID, Name: "Alice Example", Fingerprint: kdeconnect.CertFingerprint(cert.Certificate[0])}
		conv, err := inbox.Conversation(ctx, device)
		if err != nil {
			t.Fatal(err)
		}
		id, err := inbox.Identity(ctx, device)
		if err != nil {
			t.Fatal(err)
		}
		return candidate{id, conv, kdeconnect.TrustedDevice{ID: device.ID, Name: device.Name, Cert: cert.Certificate[0]}}
	}
	paired, discoveryOnly := addPeer(), addPeer()
	card, _, err := c.Store.EnsureIdentity(ctx, "qrcontacts", "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetIdentityName(ctx, card, "Alice Example"); err != nil {
		t.Fatal(err)
	}
	localSend, _, err := c.Store.EnsureIdentity(ctx, "localsend", "discovered-fingerprint", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetIdentityName(ctx, localSend, "Alice Example"); err != nil {
		t.Fatal(err)
	}
	saveTrust := func(peers ...kdeconnect.TrustedDevice) {
		t.Helper()
		raw, err := json.Marshal(kdeconnectConfig{Trusted: peers})
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Store.SetMeta(ctx, kdeconnectConfigKey, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(profile string) map[int64]int64 {
		t.Helper()
		var rows []*people.PersonSummary
		reply := call(t, c, "people.search", map[string]any{"query": "Alice Example", "contacts": true, "profile_id": profile})
		if err := json.Unmarshal(reply, &rows); err != nil {
			t.Fatal(err)
		}
		out := map[int64]int64{}
		for _, row := range rows {
			for _, ident := range row.Identities {
				out[ident.ID] = row.ID
			}
		}
		return out
	}
	clusters := func(profile string) []*people.ClusterView {
		t.Helper()
		var out []*people.ClusterView
		reply := call(t, c, "people.clusters", map[string]any{"profile_id": profile})
		if err := json.Unmarshal(reply, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	if got := ids(""); len(got) != 1 || got[card] == 0 || len(clusters("")) != 0 {
		t.Fatalf("untrusted same-name identities are visible: %v", got)
	}
	saveTrust(paired.device)
	got := ids("")
	if got[paired.id] == 0 || got[paired.id] == got[card] || got[discoveryOnly.id] != 0 || got[localSend] != 0 {
		t.Fatalf("expected separate exact paired identity and card: %v", got)
	}
	review := clusters("")
	if len(review) != 1 || len(review[0].Persons) != 2 {
		t.Fatalf("expected the normal manual suggestion for the paired peer: %+v", review)
	}
	saveTrust(paired.device, discoveryOnly.device)
	if got := ids(""); got[paired.id] == 0 || got[discoveryOnly.id] == 0 || got[paired.id] == got[discoveryOnly.id] || len(clusters("")) != 0 {
		t.Fatalf("ambiguous same-name devices should remain distinct without a guessed cluster: %v", got)
	}
	saveTrust(paired.device)
	directoryPage := func(profile string, offset int) []DirectoryRow {
		t.Helper()
		var rows []DirectoryRow
		reply := call(t, c, "people.directory", map[string]any{
			"query": "Alice Example", "everyone": true, "limit": 1, "offset": offset, "profile_id": profile,
		})
		if err := json.Unmarshal(reply, &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	first, second := directoryPage("", 0), directoryPage("", 1)
	if len(first) != 1 || len(second) != 1 || first[0].ID == second[0].ID || len(directoryPage("", 2)) != 0 {
		t.Fatalf("directory pages must skip untrusted peers: %+v %+v", first, second)
	}
	outside, err := c.Store.CreateProfile(ctx, "Outside", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if ids(outside.ID)[paired.id] != 0 || len(clusters(outside.ID)) != 0 || len(directoryPage(outside.ID, 1)) != 0 {
		t.Fatal("paired peer leaked into a profile without its account")
	}
	if err := c.Store.SetAccountMember(ctx, outside.ID, account, true); err != nil {
		t.Fatal(err)
	}
	if ids(outside.ID)[paired.id] == 0 || len(clusters(outside.ID)) != 1 {
		t.Fatal("paired peer unavailable in a profile that includes its account")
	}
	wrong := paired.device
	wrong.Cert = discoveryOnly.device.Cert
	saveTrust(wrong)
	if ids("")[paired.id] != 0 || len(clusters("")) != 0 {
		t.Fatal("another certificate conferred contact eligibility")
	}
	saveTrust()
	if msg := callErr(c, "people.cluster_merge", map[string]any{"person_ids": []int64{got[paired.id], got[card]}}); msg == "" {
		t.Fatal("stale cluster accepted after unpairing")
	}
	other, _, err := c.Store.EnsureIdentity(ctx, "telegram", "distinct-person", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetIdentityName(ctx, other, "Bob Example"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	manual, _, err := c.people.Merge(ctx, nil, []int64{paired.id, other})
	if err != nil {
		t.Fatal(err)
	}
	saveTrust(paired.device)
	if len(clusters("")) != 1 {
		t.Fatal("expected a new reviewed-alias suggestion on the manually grouped person")
	}
	saveTrust()
	if msg := callErr(c, "people.cluster_merge", map[string]any{"person_ids": []int64{manual, got[card]}}); msg == "" {
		t.Fatal("a mixed person's stale suggestion still used its revoked nearby alias")
	}
	summaries, err := c.people.Summaries(ctx, []int64{manual})
	if err != nil || summaries[manual] == nil || len(summaries[manual].Identities) != 2 {
		t.Fatalf("revocation removed a manual identity relationship: %v", err)
	}
	if conv, err := c.Store.GetConversation(ctx, paired.conv); err != nil || conv == nil {
		t.Fatalf("chat history was lost: %v", err)
	}
}

func TestNearbyContactsUseReviewedLocalSendAlias(t *testing.T) {
	c, _ := newBareCore(t)
	canonical := canonicalNearbyTestSelf(t, c)
	ctx := c.ctx
	trust, ok := any(c.Store).(interface {
		SetLocalSendActiveIdentity(context.Context, string) error
		SetLocalSendTrust(context.Context, string, string, string) error
	})
	if !ok {
		t.Skip("durable LocalSend verification is a separate connector change")
	}
	local, remote := strings.Repeat("A", 64), strings.Repeat("B", 64)
	accountID := localsend.AccountID(local)
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: accountID, Kind: "chat", Network: localsend.Network, LoginID: local}); err != nil {
		t.Fatal(err)
	}
	if err := trust.SetLocalSendActiveIdentity(ctx, local); err != nil {
		t.Fatal(err)
	}
	inbox := &localsend.Inbox{AccountID: accountID, Store: c.Store}
	conversation, identity, err := inbox.Conversation(ctx, localsend.Device{Fingerprint: remote, Alias: "Discovery Nickname", Type: "desktop"})
	if err != nil {
		t.Fatal(err)
	}
	card, _, err := c.Store.EnsureIdentity(ctx, "qrcontacts", "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetIdentityName(ctx, card, "Alice Example"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	find := func(query, profileID string) *people.IdentityInfo {
		t.Helper()
		var rows []*people.PersonSummary
		reply := call(t, c, "people.search", map[string]any{"query": query, "contacts": true, "profile_id": profileID})
		if err := json.Unmarshal(reply, &rows); err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			for _, id := range row.Identities {
				if id.ID == identity {
					return id
				}
			}
		}
		return nil
	}
	if find("Discovery Nickname", "") != nil {
		t.Fatal("unreviewed LocalSend identity is a contact")
	}
	var unverified nearbyContactProfile
	if err := json.Unmarshal(call(t, c, "nearby.contact_profile", map[string]any{
		"conversation_id": conversation, "include_untrusted": true,
	}), &unverified); err != nil || unverified.Trusted || unverified.PersonID == 0 ||
		unverified.DeviceType != "desktop" || unverified.IdentityID != identity {
		t.Fatalf("missing person profile for unverified LocalSend device: %+v, %v", unverified, err)
	}
	if err := trust.SetLocalSendTrust(ctx, local, remote, "Alice Example"); err != nil {
		t.Fatal(err)
	}
	for _, profileID := range []string{"", store.EverythingProfile} {
		if id := find("Alice Example", profileID); id == nil || id.DisplayName != "Alice Example" {
			t.Fatalf("reviewed alias unavailable in %q: %+v", profileID, id)
		}
	}
	if find("Discovery Nickname", "") != nil {
		t.Fatal("discovery nickname still supplies contact search evidence")
	}
	var clusters []*people.ClusterView
	if err := json.Unmarshal(call(t, c, "people.clusters", map[string]any{"profile_id": store.EverythingProfile}), &clusters); err != nil {
		t.Fatal(err)
	}
	if len(clusters) != 1 || len(clusters[0].Persons) != 2 {
		t.Fatalf("expected a manual suggestion for the reviewed alias: %+v", clusters)
	}
	outside, err := c.Store.CreateProfile(ctx, "Outside", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if find("Alice Example", outside.ID) != nil {
		t.Fatal("LocalSend peer leaked into a profile outside the exact chat")
	}
	args := map[string]any{"conversation_id": conversation, "profile_id": store.EverythingProfile, "identity_id": identity}
	for _, mine := range []bool{true, false} {
		args["mine"] = mine
		var got nearbyContactProfile
		if err := json.Unmarshal(call(t, c, "nearby.contact_self", args), &got); err != nil ||
			got.IdentityID != identity || got.Fingerprint != remote || got.MarkedSelf != mine || (got.PersonID == canonical) != mine {
			t.Fatalf("unexpected LocalSend self=%v profile: %+v, %v", mine, got, err)
		}
	}
	args["mine"] = true
	call(t, c, "nearby.contact_self", args)
	list := func(scope string) []*nearbyContactProfile {
		t.Helper()
		var rows []*nearbyContactProfile
		if err := json.Unmarshal(call(t, c, "nearby.contact_profiles", map[string]any{
			"person_id": canonical, "profile_id": scope,
		}), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if got := list(store.EverythingProfile); len(got) != 1 || got[0].IdentityID != identity || got[0].Name != "Alice Example" || !got[0].MarkedSelf || !got[0].Trusted {
		t.Fatalf("device missing from canonical profile: %+v", got)
	}
	if got := list(outside.ID); len(got) != 0 {
		t.Fatalf("device leaked into a different profile: %+v", got)
	}

	if err := trust.SetLocalSendTrust(ctx, local, remote, ""); err != nil {
		t.Fatal(err)
	}
	if find("Alice Example", "") != nil {
		t.Fatal("revoked LocalSend identity remains a contact")
	}
	args["mine"] = false
	var detached nearbyContactProfile
	if err := json.Unmarshal(call(t, c, "nearby.contact_self", args), &detached); err != nil ||
		detached.Trusted || detached.MarkedSelf || detached.PersonID == canonical || detached.IdentityID != identity {
		t.Fatalf("could not clear ownership of a revoked device: %+v, %v", detached, err)
	}

	args["mine"] = true
	if msg := callErr(c, "nearby.contact_self", args); msg == "" {
		t.Fatal("revoked LocalSend device was markable")
	}
	chosen := []int64{clusters[0].Persons[0].ID, clusters[0].Persons[1].ID}
	if msg := callErr(c, "people.cluster_merge", map[string]any{"person_ids": chosen}); msg == "" {
		t.Fatal("stale LocalSend suggestion accepted after revocation")
	}
}

func TestKDEContactProfileRestoresOfflinePairAndScopesSelfMark(t *testing.T) {
	c, _ := newBareCore(t)
	canonical := canonicalNearbyTestSelf(t, c)
	ctx := c.ctx
	local, err := kdeconnect.NewIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := kdeconnect.NewIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	account := kdeconnect.AccountID(local.DeviceID)
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: kdeconnect.Network, LoginID: local.DeviceID}); err != nil {
		t.Fatal(err)
	}
	c.kdeconnect.mu.Lock()
	c.kdeconnect.id = local
	c.kdeconnect.mu.Unlock()
	savePair := func(peer kdeconnect.TrustedDevice) {
		t.Helper()
		c.kdeconnect.mu.Lock()
		c.kdeconnect.cfg.Trusted = []kdeconnect.TrustedDevice{peer}
		err := c.kdeconnectSaveLocked()
		c.kdeconnect.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	}
	peer := kdeconnect.TrustedDevice{ID: remote.DeviceID, Name: "Example laptop", Type: "laptop", Cert: remote.CertDER()}
	inbox := &kdeconnect.Inbox{AccountID: account, Store: c.Store}
	conversation, _, err := c.Store.EnsureConversation(ctx, inbox.ConversationID(peer.ID), account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"conversation_id": conversation, "profile_id": store.EverythingProfile}
	if got := call(t, c, "nearby.contact_profile", args); string(got) != "null" {
		t.Fatalf("unpaired chat exposed a trusted profile: %s", got)
	}
	savePair(peer)
	c.startKDEConnect()
	read := func() *nearbyContactProfile {
		t.Helper()
		var got *nearbyContactProfile
		if err := json.Unmarshal(call(t, c, "nearby.contact_profile", args), &got); err != nil || got == nil {
			t.Fatalf("missing device profile: %+v, %v", got, err)
		}
		return got
	}
	before := read()
	if before.Name != peer.Name || before.DeviceType != peer.Type || before.Fingerprint != kdeconnect.CertFingerprint(peer.Cert) ||
		before.PersonID == 0 || before.MarkedSelf {
		t.Fatalf("unexpected restored profile: %+v", before)
	}
	outside, err := c.Store.CreateProfile(ctx, "Outside", "", "")
	if err != nil {
		t.Fatal(err)
	}
	args["identity_id"], args["mine"], args["profile_id"] = before.IdentityID, true, outside.ID
	if msg := callErr(c, "nearby.contact_self", args); msg == "" {
		t.Fatal("device was markable outside its profile")
	}
	args["profile_id"] = store.EverythingProfile
	setMine := func(mine bool) {
		t.Helper()
		args["mine"] = mine
		call(t, c, "nearby.contact_self", args)
		got := read()
		var summary *people.PersonSummary
		if err := json.Unmarshal(call(t, c, "person.get", map[string]any{"person_id": got.PersonID}), &summary); err != nil {
			t.Fatal(err)
		}
		if got.MarkedSelf != mine || summary == nil || summary.IsSelf != mine || got.Fingerprint != before.Fingerprint || (got.PersonID == canonical) != mine {
			t.Fatalf("self=%v, got profile %+v and person %+v", mine, got, summary)
		}
	}
	other, _, err := c.Store.EnsureIdentity(ctx, "qrcontacts", "example-contact", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.people.Merge(ctx, nil, []int64{before.IdentityID, other}); err != nil {
		t.Fatal(err)
	}
	otherPerson := func() int64 {
		t.Helper()
		id, _, _, err := c.Store.PersonOfIdentity(ctx, other)
		if err != nil || id == 0 {
			t.Fatalf("missing other contact: %d, %v", id, err)
		}
		return id
	}
	if read().PersonID != otherPerson() {
		t.Fatal("expected the device to start with a saved manual link")
	}
	setMine(true)
	if read().PersonID == otherPerson() {
		t.Fatal("device's manual contact was marked along with the device")
	}
	setMine(false)
	if read().PersonID != otherPerson() {
		t.Fatal("removing the self mark did not restore the saved contact link")
	}
	setMine(true)

	// Legacy versions could add a second certificate to the same device ID.
	if err := c.Store.AddIdentityKey(ctx, before.IdentityID, kdeconnect.Network, kdeconnect.CertFingerprint(local.CertDER())); err != nil {
		t.Fatal(err)
	}
	peer.Cert = local.CertDER()
	peer.Name = "Replacement laptop"
	savePair(peer)
	c.startKDEConnect()
	after := read()
	if after.IdentityID == before.IdentityID || after.PersonID == before.PersonID || after.MarkedSelf || after.Name != peer.Name {
		t.Fatalf("replacement certificate inherited the old identity: %+v", after)
	}
	if msg := callErr(c, "nearby.contact_self", args); msg == "" {
		t.Fatal("action from the stale profile accepted")
	}
	call(t, c, "people.self_unmark", map[string]any{"identity_ids": []int64{before.IdentityID}})
	if read().PersonID == otherPerson() {
		t.Fatal("recomputation merged the replacement device into a legacy multi-pin identity")
	}

}

func canonicalNearbyTestSelf(t *testing.T, c *Core) int64 {
	t.Helper()
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: "telegram:1001", Network: "telegram", LoginID: "1001", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Store.EnsureIdentity(c.ctx, "telegram", "1001", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	var me struct {
		PersonID int64 `json:"person_id"`
	}
	if err := json.Unmarshal(call(t, c, "people.me", nil), &me); err != nil || me.PersonID == 0 {
		t.Fatalf("missing canonical self person: %+v, %v", me, err)
	}
	return me.PersonID
}
