package api

import (
	"encoding/json"
	"testing"

	"most/core/people"
	"most/core/store"
)

// A contact saved from mux resolves to the person its keys join: the existing WhatsApp chat with
// that number, without a merge suggestion. A card not read yet says so.
func TestSavedPhoneContactJoinsExistingChat(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "whatsapp:1", Network: "whatsapp", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	wa, _, _ := c.Store.EnsureIdentity(ctx, "whatsapp", "16135550111", "")
	_ = c.Store.AddIdentityKey(ctx, wa, "phone", "+16135550111")
	_ = c.Store.AddIdentitySource(ctx, wa, "whatsapp:1", store.OriginChat, "", 0)
	card, _, _ := c.Store.EnsureIdentity(ctx, "androidcontacts", "device/alice-key", "")
	_ = c.Store.SetIdentityName(ctx, card, "Alice Example")
	_ = c.Store.AddIdentityKey(ctx, card, "phone", "+16135550111")

	var got map[string]int64
	if err := json.Unmarshal(call(t, c, "contacts.card_person", map[string]string{"lookup_key": "alice-key"}), &got); err != nil {
		t.Fatal(err)
	}
	if got["person_id"] == 0 || got["person_id"] != batchPersonOf(t, c, wa) {
		t.Fatalf("person = %v, WhatsApp person = %d", got, batchPersonOf(t, c, wa))
	}
	for _, s := range c.people.Suggestions() {
		if s.PersonIDs[0] == got["person_id"] || s.PersonIDs[1] == got["person_id"] {
			t.Errorf("the saved contact made a merge suggestion: %q", s.Reason)
		}
	}
	if failure := callErr(c, "contacts.card_person", map[string]string{"lookup_key": "not-synced"}); failure == "" {
		t.Error("an unsynced card resolved")
	}
}

// A contact saved to the Mac's Contacts resolves through its maccontacts card the same way.
func TestSavedMacContactResolves(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	card, _, _ := c.Store.EnsureIdentity(ctx, "maccontacts", "device/ABC-123:ABPerson", "")
	_ = c.Store.SetIdentityName(ctx, card, "Bob Example")
	_ = c.Store.AddIdentityKey(ctx, card, "email", "bob@example.com")
	var got map[string]int64
	if err := json.Unmarshal(call(t, c, "contacts.card_person", map[string]string{"network": "maccontacts", "lookup_key": "ABC-123:ABPerson"}), &got); err != nil {
		t.Fatal(err)
	}
	if got["person_id"] == 0 || got["person_id"] != batchPersonOf(t, c, card) {
		t.Fatalf("person = %v", got)
	}
}

// The dial pad matches a typed number to the person holding it, in any spelling; an unknown or
// incomplete number matches nobody.
func TestDialPadNumberMatchesPerson(t *testing.T) {
	c, _ := newBareCore(t)
	people.SetDefaultRegion("CA")
	t.Cleanup(func() { people.SetDefaultRegion("") })
	ctx := c.ctx
	wa, _, _ := c.Store.EnsureIdentity(ctx, "whatsapp", "16135550111", "")
	_ = c.Store.SetIdentityName(ctx, wa, "Alice Example")
	_ = c.Store.AddIdentityKey(ctx, wa, "phone", "+16135550111")
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	for _, typed := range []string{"+1 613 555 0111", "(613) 555-0111", "16135550111"} {
		var got struct {
			PersonID int64  `json:"person_id"`
			Name     string `json:"name"`
		}
		if err := json.Unmarshal(call(t, c, "contacts.person_by_phone", map[string]string{"number": typed}), &got); err != nil {
			t.Fatal(err)
		}
		if got.PersonID != batchPersonOf(t, c, wa) {
			t.Errorf("%q matched %+v", typed, got)
		}
	}
	for _, typed := range []string{"613555", "+1 613 555 0199", "*#06#"} {
		var got struct {
			PersonID int64 `json:"person_id"`
		}
		_ = json.Unmarshal(call(t, c, "contacts.person_by_phone", map[string]string{"number": typed}), &got)
		if got.PersonID != 0 {
			t.Errorf("%q matched person %d", typed, got.PersonID)
		}
	}
}
