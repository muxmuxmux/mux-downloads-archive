package api

import (
	"encoding/json"
	"sync/atomic"
	"testing"

	"maunium.net/go/mautrix/bridgev2"

	"most/core/store"
)

func TestGoogleChatProviderFactFields(t *testing.T) {
	info := &bridgev2.UserInfo{Name: name(" Alex Example "),
		Identifiers: []string{"mailto:Alex@example.com", "tel:+16135550101", "mailto:", "not-a-profile-url"}}
	facts := googleChatProfileFacts(info)
	if len(facts) != 2 || facts[0].Predicate != "contact.name" || facts[0].ValueType != "text" || facts[0].Value != "Alex Example" ||
		facts[1].Predicate != "contact.email" || facts[1].ValueType != "email" || facts[1].Value != "alex@example.com" {
		t.Fatalf("unexpected provider observations: %+v", facts)
	}
}

func TestGoogleChatProviderProfileNotifiesOpenContact(t *testing.T) {
	c, _ := newBareCore(t)
	const owner, native = "googlechat:work-fixture", "fixture-user"
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: owner, Network: "googlechat", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	ids, err := c.Store.ImportIdentities(c.ctx, owner, store.OriginChat, 0, []store.DirectoryEntry{{Network: "googlechat", NativeID: native}})
	if err != nil || len(ids) != 1 {
		t.Fatalf("insert profile identity: %v %v", ids, err)
	}
	if _, err = c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	personID := personOf(t, c, ids[0])
	var notified atomic.Int64
	c.SetEventHandler(func(raw []byte) {
		var event struct {
			Type     string `json:"type"`
			PersonID int64  `json:"person_id"`
		}
		if json.Unmarshal(raw, &event) == nil && event.Type == "contact.details_changed" {
			notified.Store(event.PersonID)
		}
	})
	defer c.SetEventHandler(nil)
	refresh := profileRefresh{target: &bridgeTarget{accountID: owner}, userID: native}
	c.recordGoogleChatProfile(c.ctx, personID, refresh, &bridgev2.UserInfo{Name: name("Alex Example")})
	if got := notified.Load(); got != personID {
		t.Fatalf("notified person %d, want %d", got, personID)
	}
}
