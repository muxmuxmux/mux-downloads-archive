package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"most/core/store"
)

func TestContactDetailsUnionAndLocalEdits(t *testing.T) {
	c, _ := newBareCore(t)
	const email = "fixture@example.com"
	const localPhone = "(613) 555-0103"
	const fullPhone = "+16135550103"
	call(t, c, "contacts.device_sync", map[string]any{"network": "androidcontacts", "region": "CA", "contacts": []map[string]any{{
		"key": "fixture-card", "name": "Fixture Contact", "phones": []string{localPhone}, "emails": []string{email},
		"details": []store.ContactDetailValue{{Kind: "phone", Label: "Mobile", Value: localPhone},
			{Kind: "email", Value: email}, {Kind: "postal", Value: "123 Example Street"}},
	}}})
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	var personID int64
	if err := c.Store.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id=pi.identity_id
		WHERE i.network='androidcontacts' AND i.native_id='device/fixture-card'`).Scan(&personID); err != nil {
		t.Fatal(err)
	}
	params := contactDetailParams{PersonID: personID, ProfileID: store.EverythingProfile}
	read := func(method string, p contactDetailParams) contactDetails {
		t.Helper()
		var result contactDetails
		if err := json.Unmarshal(call(t, c, method, p), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	p := params
	p.ContactDetailValue = store.ContactDetailValue{Kind: "phone", Label: "Preferred", Value: fullPhone}
	added := read("person.detail_save", p)
	if len(added.Rows) != 4 || len(added.PhoneCards) != 1 {
		t.Fatalf("typed rows: %+v", added)
	}
	phoneIndex := slices.IndexFunc(added.Rows, func(row contactDetailRow) bool { return row.Kind == "phone" })
	if phoneIndex < 0 {
		t.Fatal("phone is missing")
	}
	phone := added.Rows[phoneIndex]
	if phone.Kind != "phone" || len(phone.Sources) != 2 || phone.Sources[0].Network != "androidcontacts" ||
		phone.Sources[1].Network != "most" || phone.Sources[1].Value != fullPhone {
		t.Fatalf("equal phones or source attribution lost: %+v", phone)
	}
	p.DetailID, p.IdentityID = phone.Sources[1].DetailID, phone.Sources[1].IdentityID
	p.ContactDetailValue = store.ContactDetailValue{Kind: "custom", Label: "Preferred time", Value: "Afternoon"}
	edited := read("person.detail_save", p)
	if !slices.ContainsFunc(edited.Rows, func(row contactDetailRow) bool {
		return row.Kind == "custom" && row.Value == "Afternoon"
	}) {
		t.Fatalf("local edit missing: %+v", edited)
	}
	stale := p
	stale.IdentityID++
	if failure := callErr(c, "person.detail_remove", stale); failure == "" {
		t.Fatal("a different identity was allowed to remove a detail")
	}
	removed := read("person.detail_remove", p)
	if len(removed.Rows) != 4 || len(removed.Rows[phoneIndex].Sources) != 1 {
		t.Fatalf("removing the Most value removed a phone detail: %+v", removed)
	}
	params.Value = email
	var target emailComposeOption
	if err := json.Unmarshal(call(t, c, "person.detail_email", params), &target); err != nil || target.Address != email {
		t.Fatalf("exact visible email did not reach compose: %#v, %v", target, err)
	}
	params.Value = "other@example.com"
	if failure := callErr(c, "person.detail_email", params); failure == "" {
		t.Fatal("a different address was allowed through contact compose")
	}
	params.ProfileID = "unknown"
	if failure := callErr(c, "person.details", params); failure == "" {
		t.Fatal("an unknown profile could read contact details")
	}
}

func TestContactDetailsMacContactNote(t *testing.T) {
	c, _ := newBareCore(t)
	const fixtureNote = "Met at the library."
	const lookupKey = "fixture-mac-card"
	call(t, c, "contacts.device_sync", map[string]any{"network": "maccontacts", "region": "CA", "contacts": []map[string]any{{
		"key": lookupKey, "name": "Alice Fixture", "emails": []string{"alice@example.com"},
		"details": []store.ContactDetailValue{{Kind: "note", Value: fixtureNote}},
	}}})
	id, err := c.cardPerson("maccontacts", lookupKey)
	if err != nil || id <= 0 {
		t.Fatalf("resolve Mac contact: id %d, err %v", id, err)
	}
	var details contactDetails
	if err := json.Unmarshal(call(t, c, "person.details", contactDetailParams{
		PersonID: id, ProfileID: store.EverythingProfile,
	}), &details); err != nil {
		t.Fatal(err)
	}
	if len(details.PhoneCards) != 1 || details.PhoneCards[0].Network != "maccontacts" ||
		details.PhoneCards[0].Key != lookupKey {
		t.Fatalf("native Mac write target missing: %+v", details.PhoneCards)
	}
	if !slices.ContainsFunc(details.Rows, func(row contactDetailRow) bool {
		return row.Kind == "note" && row.Value == fixtureNote && len(row.Sources) == 1 &&
			row.Sources[0].IdentityID == details.PhoneCards[0].IdentityID
	}) {
		t.Fatalf("note did not retain its original native Mac card: %+v", details.Rows)
	}
}

func TestContactDetailsProviderAccountAndCorrection(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const work = "linkedin:work-fixture"
	const other = "linkedin:private-fixture"
	for _, account := range []store.Account{
		{ID: work, Network: "linkedin", Kind: "chat", RemoteName: "Work account"},
		{ID: other, Network: "linkedin", Kind: "chat", RemoteName: "Private account"},
	} {
		if err := c.Store.UpsertAccount(ctx, &account); err != nil {
			t.Fatal(err)
		}
	}
	for i, owner := range []string{work, other} {
		title := []string{"Designer", "Private title"}[i]
		receipt := store.LinkedInArchiveReceipt{ContentHash: strings.Repeat([]string{"a", "b"}[i], 64)}
		_, _, err := c.Store.ReplaceLinkedInArchive(ctx, owner, []store.DirectoryEntry{{
			Network: "linkedin", NativeID: "owner/" + owner + "/fixture", Name: "Alice Example", Relation: "connection",
			Extra: map[string]string{"export_position": title, "export_company": "Example Studio"},
		}}, nil, nil, receipt)
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetAccountMember(ctx, p.ID, work, true); err != nil {
		t.Fatal(err)
	}
	if _, err = c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	var contactIDs []int64
	for _, owner := range []string{work, other} {
		var id int64
		if err = c.Store.DB.QueryRowContext(ctx, "SELECT id FROM most_identity WHERE native_id=?", "owner/"+owner+"/fixture").Scan(&id); err != nil {
			t.Fatal(err)
		}
		contactIDs = append(contactIDs, id)
	}
	personID, _, err := c.people.Merge(ctx, nil, contactIDs)
	if err != nil {
		t.Fatal(err)
	}
	params := contactDetailParams{PersonID: personID, ProfileID: p.ID}
	read := func(params contactDetailParams, method string, value string) *contactDetailRow {
		t.Helper()
		var data contactDetails
		if err := json.Unmarshal(call(t, c, method, params), &data); err != nil {
			t.Fatal(err)
		}
		for i := range data.Rows {
			if data.Rows[i].Value == value {
				return &data.Rows[i]
			}
		}
		return nil
	}
	if got := read(params, "person.details", "Private title"); got != nil {
		t.Fatalf("private title appeared in Work: %+v", got)
	}
	title := read(params, "person.details", "Designer")
	if title == nil || len(title.Sources) != 1 || title.Sources[0].Account != "Work account" || title.Sources[0].Collection != store.LinkedInConnectionCollection {
		t.Fatalf("typed provider source missing: %+v", title)
	}
	edit := params
	edit.IdentityID, edit.SourceID = title.Sources[0].IdentityID, title.Sources[0].SourceID
	edit.ContactDetailValue = store.ContactDetailValue{Kind: "title", Value: "Design lead"}
	edited := read(edit, "person.detail_save", "Design lead")
	if edited == nil || len(edited.Sources) != 1 || edited.Sources[0].Original != "Designer" {
		t.Fatalf("correction lost its original source: %+v", edited)
	}
	if got := read(params, "person.details", "Designer"); got != nil {
		t.Fatal("correction duplicated the source")
	}
	if got := read(contactDetailParams{PersonID: personID, ProfileID: store.GlobalProfile}, "person.details", "Design lead"); got != nil {
		t.Fatalf("correction escaped its source account: %+v", got)
	}
	edit.DetailID = edited.Sources[0].DetailID
	if got := read(edit, "person.detail_remove", "Designer"); got == nil {
		t.Fatal("removing a local correction lost the original")
	}
}
