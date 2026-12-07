package api

import (
	"encoding/json"
	"testing"

	"most/core/sources/gmail"
	"most/core/store"
)

func TestEmailDisplayUsesCachedPicturesAndOnlyOwnBCC(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	account := gmail.AccountID("alice@example.com")
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "email", Network: gmail.Network}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "email-display", account, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	sender, _, err := c.Store.EnsureIdentity(ctx, gmail.Network, "bob@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	image, err := c.blobs.Put([]byte("cached-image-fixture"))
	if err != nil {
		t.Fatal(err)
	}
	avatar := string(c.blobs.URI(image))
	if err := c.Store.SetIdentityAvatar(ctx, sender, avatar); err != nil {
		t.Fatal(err)
	}
	message, err := c.blobs.Put([]byte("From: Alice <alice@example.com>\r\nBcc: Carol <carol@example.com>\r\nSubject: Example\r\n\r\nHello\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	insert := func(native, blob string, own bool) int64 {
		t.Helper()
		p, _ := json.Marshal(gmail.Payload{Subject: "Example"})
		item := &store.Item{
			AccountID: account, ConversationID: conv, NativeID: native, Kind: "email", TS: 50,
			FromMe: own, SenderIdentityID: &sender, BlobRef: blob, Payload: p,
		}
		if _, err := c.Store.InsertItem(ctx, item, false); err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	in := insert("received", message, false)
	from, err := c.emailDisplayFor(in, "")
	if err != nil || from.Avatar != avatar || len(from.BCC) != 0 {
		t.Fatalf("incoming display did not use the cached avatar or exposed BCC: %v", err)
	}
	outgoing := insert("sent", message, true)
	out, err := c.emailDisplayFor(outgoing, "")
	if err != nil || len(out.BCC) != 1 || out.BCC[0].Addr != "carol@example.com" || out.Avatar != "" {
		t.Fatalf("outgoing display did not use its own stored BCC: %v", err)
	}
	if err := c.Store.SetIdentityAvatar(ctx, sender, "https://example.com/picture.png"); err != nil {
		t.Fatal(err)
	}
	safe, err := c.emailDisplayFor(in, "")
	if err != nil || safe.Avatar != "" || len(safe.BCC) != 0 {
		t.Fatal("display accepted an uncached avatar")
	}
}

func TestEmailDisplayMatchesExactVisibleHeaderContacts(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const account = "gmail:fixture"
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "email", Network: gmail.Network}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "header-contact-fixture", account, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	profile, err := c.Store.CreateProfile(ctx, "Work fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetAccountMember(ctx, profile.ID, account, true); err != nil {
		t.Fatal(err)
	}

	add := func(network, key, name string) (personID, identityID int64) {
		t.Helper()
		identityID, _, err = c.Store.EnsureIdentity(ctx, network, name, "")
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Store.SetIdentityName(ctx, identityID, name); err != nil {
			t.Fatal(err)
		}
		if err = c.Store.AddIdentityKey(ctx, identityID, "email", key); err != nil {
			t.Fatal(err)
		}
		if err = c.Store.DB.QueryRowContext(ctx, "INSERT INTO most_person (display_name) VALUES (?) RETURNING id", "Canonical "+name).Scan(&personID); err != nil {
			t.Fatal(err)
		}
		if _, err = c.Store.DB.ExecContext(ctx, "INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'manual')", personID, identityID); err != nil {
			t.Fatal(err)
		}
		return
	}
	bob, sender := add("gmail", "bob@example.com", "Bob")
	carol, _ := add("maccontacts", "carol@example.com", "Carol")
	_, _ = add("maccontacts", "ambiguous@example.com", "First")
	_, _ = add("qrcontacts", "ambiguous@example.com", "Second")
	_, _ = add("signal", "outside@example.com", "Outside")
	_, _ = add("maccontacts", "alice@example.com", "Alice")
	bccPerson, _ := add("maccontacts", "blind@example.com", "Blind")
	hidden, _ := add("maccontacts", "hidden@example.com", "Hidden")
	if err = c.graph.HidePerson(ctx, hidden); err != nil {
		t.Fatal(err)
	}

	raw, err := c.blobs.Put([]byte("From: Bob <bob@example.com>\r\nBcc: blind@example.com\r\n\r\nFixture"))
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(gmail.Payload{
		From: gmail.Address{Addr: "BOB@example.com", Name: "Header sender"},
		To:   []gmail.Address{{Addr: "carol@example.com"}, {Addr: "ambiguous@example.com"}, {Addr: "outside@example.com"}},
		Cc:   []gmail.Address{{Addr: "alice+other@example.com", Name: "Alice"}, {Addr: "hidden@example.com"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	insert := func(native string, own bool) int64 {
		t.Helper()
		item := &store.Item{AccountID: account, ConversationID: conv, NativeID: native, Kind: "email", TS: 10,
			SenderIdentityID: &sender, FromMe: own, BlobRef: raw, Payload: payload}
		if _, err := c.Store.InsertItem(ctx, item, false); err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	incoming := insert("header-incoming", false)
	got, err := c.emailDisplayFor(incoming, profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Contacts) != 2 || got.Contacts["bob@example.com"] != (emailHeaderContact{PersonID: bob, Name: "Bob"}) ||
		got.Contacts["carol@example.com"].PersonID != carol || len(got.BCC) != 0 {
		t.Fatalf("unexpected scoped header contacts: %+v", got)
	}
	outgoing := insert("header-outgoing", true)
	got, err = c.emailDisplayFor(outgoing, profile.ID)
	if err != nil || len(got.BCC) != 1 || got.Contacts["blind@example.com"].PersonID != bccPerson {
		t.Fatalf("missing stored outgoing Bcc match: %+v, %v", got, err)
	}
	got, err = c.emailDisplayFor(outgoing, store.GlobalProfile)
	if err != nil || len(got.BCC) != 0 || len(got.Contacts) != 0 {
		t.Fatalf("header details escaped profile: %+v, %v", got, err)
	}
}

func TestScopedEmailPicturesCarryOnlyExactSelectedSenderLogo(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const address = "notices@brand.example"
	const domain = "brand.example"
	account := gmail.AccountID("alice@example.com")
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "email", Network: gmail.Network}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "scoped-logo-mail", account, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	sender, _, err := c.Store.EnsureIdentity(ctx, gmail.Network, address, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.AddIdentityKey(ctx, sender, "email", address); err != nil {
		t.Fatal(err)
	}
	picture := func(body string) string {
		t.Helper()
		hash, err := c.blobs.Put([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		return string(c.blobs.URI(hash))
	}
	logo := picture("cached public logo fixture")
	private := picture("private combined person picture fixture")
	res, err := c.Store.DB.Exec(`INSERT INTO most_person (display_name, avatar) VALUES ('Example Notices', ?)`, logo)
	if err != nil {
		t.Fatal(err)
	}
	person, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, sender); err != nil {
		t.Fatal(err)
	}
	if err = c.Store.RecordSenderAuth(ctx, address, domain, domain, "pass", 1); err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetSenderLogo(ctx, &store.SenderLogo{OrgDomain: domain, Kind: store.LogoFavicon, Status: store.LogoOK, Blob: logo}); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(gmail.Payload{From: gmail.Address{Name: "Example Notices", Addr: address}, Subject: "An example notice"})
	if err != nil {
		t.Fatal(err)
	}
	item := &store.Item{AccountID: account, ConversationID: conv, Kind: "email", NativeID: "example-notice",
		SenderIdentityID: &sender, Payload: payload, TS: 1}
	if _, err = c.Store.InsertItem(ctx, item, false); err != nil {
		t.Fatal(err)
	}
	check := func(label, want string) {
		t.Helper()
		display, err := c.emailDisplayFor(item.ID, store.GlobalProfile)
		if err != nil || display.Contacts[address].PersonID != person || display.Contacts[address].Avatar != want {
			t.Fatalf("%s: unexpected scoped From picture, error %v", label, err)
		}
		members, err := c.reads.ThreadAvatarMembers(ctx, []int64{conv}, store.GlobalProfile)
		if err != nil || len(members[conv]) != 1 || members[conv][0].Avatar != want {
			t.Fatalf("%s: unexpected scoped thread picture, error %v", label, err)
		}
	}
	set := func(enabled bool) {
		t.Helper()
		if err := c.Store.SetLogoSettings(ctx, store.LogoSettings{BIMI: true, Favicon: enabled}); err != nil {
			t.Fatal(err)
		}
	}
	set(true)
	check("enabled exact authenticated logo", logo)
	set(false)
	check("disabled automatic logo", "")
	if err = c.Store.SetPersonPhoto(ctx, person, &store.PhotoChoice{Logo: store.LogoFavicon}); err != nil {
		t.Fatal(err)
	}
	check("explicitly chosen website icon", logo)
	if _, err = c.Store.DB.Exec(`UPDATE most_person SET avatar = ? WHERE id = ?`, private, person); err != nil {
		t.Fatal(err)
	}
	check("private canonical picture is out of scope", "")
	if _, err = c.Store.DB.Exec(`UPDATE most_person SET avatar = ? WHERE id = ?`, logo, person); err != nil {
		t.Fatal(err)
	}
	if err = c.Store.RecordSenderAuth(ctx, "other@brand.example", domain, domain, "fail", 2); err != nil {
		t.Fatal(err)
	}
	check("domain no longer safe", "")
}
