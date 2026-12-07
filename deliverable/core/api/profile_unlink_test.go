package api

import (
	"slices"
	"testing"

	"most/core/store"
)

func TestProfileUnlinkProtectsSignedInIdentity(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "whatsapp:16135550101", Kind: "chat",
		Network: "whatsapp", LoginID: "16135550101"}); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, native := range []string{"16135550101", "lid-77", "16135550102"} {
		id, _, err := c.Store.EnsureIdentity(ctx, "whatsapp", native, "")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if _, err := c.Store.DB.ExecContext(ctx, `CREATE TABLE whatsmeow_lid_map (lid TEXT PRIMARY KEY, pn TEXT NOT NULL);
		INSERT INTO whatsmeow_lid_map VALUES ('77', '16135550101')`); err != nil {
		t.Fatal(err)
	}
	personID, _, err := c.people.Merge(ctx, nil, ids)
	if err != nil {
		t.Fatal(err)
	}
	person, err := c.people.Person(ctx, personID)
	if err != nil || person == nil || !person.IsSelf {
		t.Fatalf("fixture self contact: %+v, %v", person, err)
	}
	got, err := c.profileUnlinkable(ctx, person, store.EverythingProfile, nil)
	if err != nil || !slices.Equal(got, ids[2:]) {
		t.Fatalf("ownership protection: %v, %v", got, err)
	}
	params := map[string]any{"person_id": personID, "profile_id": store.EverythingProfile}
	for _, protected := range ids[:2] {
		params["identity_ids"] = []int64{protected}
		if err := callErr(c, "person.unlink_identities", params); err == "" {
			t.Fatal("unlinked a signed-in identity or its verified alias")
		}
	}
	params["identity_ids"] = ids[2:]
	call(t, c, "person.unlink_identities", params)
	person, err = c.people.Person(ctx, personID)
	if err != nil || person == nil || !person.IsSelf || len(person.Identities) != 2 {
		t.Fatalf("unlink did not preserve account identities: %+v, %v", person, err)
	}
}
