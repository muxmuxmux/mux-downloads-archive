package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"most/core/sources/bitchat"
	"most/core/store"
)

// connectIdentity adds an identity with keys and an optional directory handle, and recomputes persons.
func connectIdentity(t *testing.T, c *Core, network, native, name, handle string, keys ...[2]string) int64 {
	t.Helper()
	ctx := context.Background()
	id, _, err := c.Store.EnsureIdentity(ctx, network, native, "@"+network+"_"+native+":most.local")
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Store.SetIdentityName(ctx, id, name)
	for _, k := range keys {
		if err = c.Store.AddIdentityKey(ctx, id, k[0], k[1]); err != nil {
			t.Fatal(err)
		}
	}
	if handle != "" {
		raw, _ := json.Marshal(map[string]string{"handle": handle})
		_, _ = c.Store.DB.Exec(`UPDATE most_identity SET extra = ? WHERE id = ?`, string(raw), id)
	}
	if _, err = c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	return id
}

func personOf(t *testing.T, c *Core, identityID int64) int64 {
	t.Helper()
	var p int64
	if err := c.Store.DB.QueryRow(`SELECT person_id FROM most_person_identity WHERE identity_id = ?`, identityID).Scan(&p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConnectSelfIdentifiers(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	accounts := []*store.Account{
		{ID: "whatsapp:15145550100", Kind: "chat", Network: "whatsapp", LoginID: "15145550100", State: "CONNECTED"},
		{ID: "telegram:42", Kind: "chat", Network: "telegram", LoginID: "42", RemoteName: "Matus", State: "CONNECTED"},
		{ID: "signal:abc", Kind: "chat", Network: "signal", LoginID: "abc-uuid", State: "CONNECTED"},
		{ID: "gmail:me@example.com", Kind: "email", Network: "gmail", LoginID: "me@example.com"},
		{ID: "github:matus", Kind: "code", Network: "github", LoginID: "matus"},
		{ID: "reddit:t2_x", Kind: "chat", Network: "reddit", LoginID: "t2_x", RemoteName: "u/matusf"},
		{ID: "androidcontacts:device", Kind: "contacts", Network: "androidcontacts", LoginID: "x"},
		{ID: "discord:9", Kind: "chat", Network: "discord", LoginID: "9", State: "LOGGED_OUT"},
		{ID: "matrix:@alice:example.org", Kind: "chat", Network: "matrix", LoginID: "@alice:example.org", State: "CONNECTED"},
		// The device's own sources are not accounts the user is reached at.
		{ID: "androidcalllog:device", Kind: "calls", Network: "androidcalllog", LoginID: "device"},
		{ID: "quickshare:device", Kind: "files", Network: "quickshare", LoginID: "device"},
	}
	profiles := map[string]remoteProfile{
		"telegram:42": {username: "@matusf", phone: "+421 900 123 456", name: "Matus Faro"},
		"signal:abc":  {phone: "+15145550100", username: "alice.01", link: "https://signal.me/#eu/example"},
	}
	res, err := c.selfCodesOf(ctx, accounts, profiles)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]*SelfAccount{}
	for _, a := range res.Accounts {
		by[a.Network] = a
	}
	if len(res.Accounts) != 7 || by["androidcontacts"] != nil || by["discord"] != nil || by["androidcalllog"] != nil || by["quickshare"] != nil {
		t.Fatalf("accounts: %+v", res.Accounts)
	}
	if by["matrix"] == nil || by["matrix"].NativeID != "@alice:example.org" {
		t.Errorf("matrix: %+v", by["matrix"])
	}
	if by["whatsapp"].Phone != "+15145550100" || by["whatsapp"].NativeID != "15145550100" {
		t.Errorf("whatsapp: %+v", by["whatsapp"])
	}
	if by["signal"].Link != "https://signal.me/#eu/example" || by["signal"].Username != "alice.01" {
		t.Errorf("signal: %+v", by["signal"])
	}
	if by["telegram"].Username != "matusf" || by["telegram"].Phone != "+421900123456" {
		t.Errorf("telegram: %+v", by["telegram"])
	}
	if by["gmail"].Email != "me@example.com" || by["github"].Username != "matus" || by["reddit"].Username != "matusf" {
		t.Errorf("gmail, github, reddit: %+v %+v %+v", by["gmail"], by["github"], by["reddit"])
	}
	if res.Name != "Matus Faro" || strings.Join(res.Phones, ",") != "+15145550100,+421900123456" || strings.Join(res.Emails, ",") != "me@example.com" {
		t.Errorf("all: %q %v %v", res.Name, res.Phones, res.Emails)
	}
	if res.PersonID != 0 || res.Avatar != "" {
		t.Errorf("a self person before any account identity exists: %+v", res)
	}
	// The self person (an identity of a logged-in account) names the code and gives its photo.
	selfIdent := connectIdentity(t, c, "telegram", "42", "Matus F", "")
	photoHash, err := c.blobs.Put([]byte("self photo fixture"))
	if err != nil {
		t.Fatal(err)
	}
	photo := string(c.blobs.URI(photoHash))
	if err = c.Store.SetIdentityAvatar(ctx, selfIdent, photo); err != nil {
		t.Fatal(err)
	}
	_ = c.Store.UpsertAccount(ctx, &store.Account{ID: "telegram:42", Kind: "chat", Network: "telegram", LoginID: "42"})
	if _, err = c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	if res, err = c.selfCodesOf(ctx, accounts, profiles); err != nil {
		t.Fatal(err)
	}
	if res.PersonID != personOf(t, c, selfIdent) || res.Avatar != photo || res.Name != "Matus F" {
		t.Errorf("self person: %+v", res)
	}
	if res.BitchatVerify != "" {
		t.Errorf("a Bitchat code without a Bitchat identity: %s", res.BitchatVerify)
	}

	// With Bitchat on, the signed verification code is included and verifies.
	call(t, c, "bitchat.configure", map[string]any{"enabled": true, "nickname": "Matus"})
	var self SelfCodes
	_ = json.Unmarshal(call(t, c, "connect.self", nil), &self)
	v, err := bitchat.ParseVerifyURL(self.BitchatVerify)
	if err != nil || !v.Valid(time.Now(), bitchat.VerifyMaxAge) || v.Nickname != "Matus" {
		t.Fatalf("bitchat code %q: %v", self.BitchatVerify, err)
	}
	if st := bitchatStatusOf(t, c); v.Fingerprint() != st.Fingerprint {
		t.Fatalf("fingerprint %s, status %s", v.Fingerprint(), st.Fingerprint)
	}
}

func TestConnectMatchOnTheDevice(t *testing.T) {
	c, _ := newBareCore(t)
	wa := connectIdentity(t, c, "whatsapp", "15145550199", "Nadja", "", [2]string{"phone", "+15145550199"})
	tg := connectIdentity(t, c, "telegram", "777", "Bold", "BoldB")
	dc := connectIdentity(t, c, "discord", "80351110224678912", "Nelly", "")
	peer, _ := bitchat.NewIdentity(nil)
	bc := connectIdentity(t, c, "bitchat", peer.PeerID().String(), "anon", "", [2]string{"bitchat", peer.Fingerprint()})

	match := func(params map[string]any) ConnectMatch {
		var m ConnectMatch
		_ = json.Unmarshal(call(t, c, "connect.match", params), &m)
		return m
	}
	if m := match(map[string]any{"phones": []string{"+1 (514) 555-0199"}}); len(m.Persons) != 1 || m.Persons[0].ID != personOf(t, c, wa) {
		t.Errorf("phone: %+v", m.Persons)
	}
	if m := match(map[string]any{"refs": []map[string]string{{"network": "telegram", "username": "@boldb"}}}); len(m.Persons) != 1 || m.Persons[0].ID != personOf(t, c, tg) {
		t.Errorf("username: %+v", m.Persons)
	}
	if m := match(map[string]any{"refs": []map[string]string{{"network": "discord", "native_id": "80351110224678912"}}}); len(m.Persons) != 1 || m.Persons[0].ID != personOf(t, c, dc) {
		t.Errorf("native ID: %+v", m.Persons)
	}
	// The identity carries the directory handle as its username.
	if m := match(map[string]any{"refs": []map[string]string{{"network": "telegram", "username": "boldb"}}}); m.Persons[0].Identities[0].Username != "BoldB" {
		t.Errorf("username on the identity: %+v", m.Persons[0].Identities[0])
	}
	code, _ := peer.VerifyURL("anon", time.Now(), nil)
	m := match(map[string]any{"bitchat": code})
	if m.Bitchat == nil || !m.Bitchat.Valid || m.Bitchat.Fingerprint != peer.Fingerprint() || len(m.Persons) != 1 || m.Persons[0].ID != personOf(t, c, bc) {
		t.Errorf("bitchat: %+v %+v", m.Bitchat, m.Persons)
	}
	if m := match(map[string]any{"emails": []string{"nobody@example.com"}}); len(m.Persons) != 0 {
		t.Errorf("no match: %+v", m.Persons)
	}
}

func TestConnectSaveCard(t *testing.T) {
	c, _ := newBareCore(t)
	wa := connectIdentity(t, c, "whatsapp", "15145550199", "Nadja", "", [2]string{"phone", "+15145550199"})

	// A new contact from a vCard: a card of its own, glued by phone to the WhatsApp identity.
	var saved map[string]int64
	_ = json.Unmarshal(call(t, c, "connect.save", map[string]any{"name": "Nadja Bell", "phones": []string{"+1 514 555 0199"},
		"emails": []string{"Nadja@Example.com"}, "urls": []string{"https://www.linkedin.com/in/nadja"}}), &saved)
	if saved["identity_id"] == 0 || saved["person_id"] != personOf(t, c, wa) {
		t.Fatalf("saved %v, WhatsApp person %d", saved, personOf(t, c, wa))
	}
	ident, _ := c.Store.GetIdentity(context.Background(), saved["identity_id"])
	if ident.Network != QRContactsNetwork || ident.DisplayName != "Nadja Bell" {
		t.Fatalf("card: %+v", ident)
	}
	keys, _ := c.Store.IdentityKeys(context.Background(), saved["identity_id"])
	if len(keys) != 2 {
		t.Fatalf("keys: %v", keys)
	}
	// Saving the same code again is the same card.
	var again map[string]int64
	_ = json.Unmarshal(call(t, c, "connect.save", map[string]any{"name": "Nadja Bell", "phones": []string{"+15145550199"},
		"emails": []string{"nadja@example.com"}, "urls": []string{"https://www.linkedin.com/in/nadja"}}), &again)
	if again["identity_id"] != saved["identity_id"] {
		t.Fatalf("saved twice: %v %v", saved, again)
	}

	// A Telegram username linked to a person the user picked: a manual merge.
	other := connectIdentity(t, c, "signal", "uuid-1", "Bold", "")
	target := personOf(t, c, other)
	var linked map[string]int64
	_ = json.Unmarshal(call(t, c, "connect.save", map[string]any{"network": "telegram", "username": "@boldb",
		"urls": []string{"https://t.me/boldb"}, "person_id": target}), &linked)
	if personOf(t, c, linked["identity_id"]) != personOf(t, c, other) {
		t.Fatalf("not linked: %v", linked)
	}
	var source string
	_ = c.Store.DB.QueryRow(`SELECT source FROM most_person_identity WHERE identity_id = ?`, linked["identity_id"]).Scan(&source)
	if source != "manual" {
		t.Errorf("link source %q", source)
	}

	if msg := callErr(c, "connect.save", map[string]any{"name": "Nobody"}); msg == "" {
		t.Error("an empty code was saved")
	}
}

func TestConnectMessageNeedsALoggedInNetwork(t *testing.T) {
	c, _ := newBareCore(t)
	if msg := callErr(c, "connect.message", map[string]any{"network": "telegram", "identifier": "@boldb"}); msg == "" {
		t.Fatal("a chat was started with no Telegram account")
	}
	if msg := callErr(c, "connect.message", map[string]any{"network": "instagramx", "identifier": "@x"}); !strings.Contains(msg, "can't start chats") {
		t.Fatalf("unknown network: %q", msg)
	}
}

// An email starts a chat only on a network whose connector opens a DM from one (start_by_email):
// Telegram refuses it without a lookup, and Google Chat needs a logged-in account.
func TestConnectMessageByEmail(t *testing.T) {
	c, _ := newBareCore(t)
	if msg := callErr(c, "connect.message", map[string]any{"network": "telegram", "account_id": "telegram:1", "identifier": "bob@example.com"}); !strings.Contains(msg, "can't start a chat from an email") {
		t.Fatalf("Telegram took an email: %q", msg)
	}
	msg := callErr(c, "connect.message", map[string]any{"network": "googlechat", "identifier": "bob@example.com"})
	if msg == "" || strings.Contains(msg, "from an email") {
		t.Fatalf("Google Chat without an account: %q", msg)
	}
}

// A scanned profile link opens the person whose identity verifies that key, or whose contact card
// carries the same link (views.md "Connect", people.md "Connect codes").
func TestConnectMatchByCanonicalKey(t *testing.T) {
	c, _ := newBareCore(t)
	li := connectIdentity(t, c, "linkedin", "ACoAAB1", "Alice Example", "alice-example")
	card := connectIdentity(t, c, "androidcontacts", "c1", "Bob Example", "")
	details, _ := json.Marshal(map[string]any{"contact_details": []map[string]string{
		{"kind": "website", "value": "https://github.com/bob-example"},
		{"kind": "im", "value": "xmpp:bob@example.org"},
	}})
	if _, err := c.Store.DB.Exec(`UPDATE most_identity SET extra = ? WHERE id = ?`, string(details), card); err != nil {
		t.Fatal(err)
	}
	fb := connectIdentity(t, c, "messenger", "100004", "Carol Example", "carol.example")

	match := func(params map[string]any) []int64 {
		var m ConnectMatch
		_ = json.Unmarshal(call(t, c, "connect.match", params), &m)
		var ids []int64
		for _, p := range m.Persons {
			ids = append(ids, p.ID)
		}
		return ids
	}
	one := func(name string, got []int64, want int64) {
		t.Helper()
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s: got %v, want [%d]", name, got, want)
		}
	}
	one("linkedin link", match(map[string]any{"urls": []string{"https://www.linkedin.com/in/Alice-Example?fromQR=1"},
		"refs": []map[string]string{{"network": "linkedin", "username": "Alice-Example"}}}), personOf(t, c, li))
	one("card website", match(map[string]any{"urls": []string{"https://github.com/Bob-Example"}}), personOf(t, c, card))
	one("card IM", match(map[string]any{"urls": []string{"xmpp:bob@example.org"}}), personOf(t, c, card))
	one("facebook vanity", match(map[string]any{"urls": []string{"https://www.facebook.com/carol.example"},
		"refs": []map[string]string{{"network": "messenger", "username": "carol.example"}}}), personOf(t, c, fb))
	if got := match(map[string]any{"urls": []string{"https://www.linkedin.com/in/someone-else"}}); len(got) != 0 {
		t.Errorf("unrelated link matched %v", got)
	}
}

// Open profile records the identity a code names only on a logged-in network, and never by a
// search's first result.
func TestConnectOpenNeedsALoggedInNetwork(t *testing.T) {
	c, _ := newBareCore(t)
	if msg := callErr(c, "connect.open", map[string]any{"network": "discord", "native_id": "80351110224678912"}); msg == "" {
		t.Fatal("a Discord identity was recorded with no Discord account")
	}
	var n int
	_ = c.Store.DB.QueryRow(`SELECT COUNT(*) FROM most_identity WHERE network = 'discord'`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d Discord identities recorded", n)
	}
	if msg := callErr(c, "connect.open", map[string]any{"network": "telegram", "identifier": "@boldb"}); msg == "" {
		t.Fatal("a Telegram lookup ran with no Telegram account")
	}
	if msg := callErr(c, "connect.open", map[string]any{"network": "googlechat", "identifier": "bob@example.com"}); !strings.Contains(msg, "no profile") {
		t.Fatalf("an email was looked up: %q", msg)
	}
}
