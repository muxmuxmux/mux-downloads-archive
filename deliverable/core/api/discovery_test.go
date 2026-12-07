package api

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"most/core/graph"
	"most/core/people"
	"most/core/sources/calllog"
	"most/core/store"
)

func TestCallDiscoveryAcrossSurfaces(t *testing.T) {
	now := time.Now().UTC()
	c, _ := newBareCoreWith(t, func() time.Time { return now }, time.UTC)
	ctx := context.Background()

	const number, tgAccount = "+16135550110", "telegram:1"
	o := calllog.Options{Store: c.Store, Region: "CA", Now: func() time.Time { return now }}
	log := []calllog.Call{{ID: 1, Type: calllog.TypeMissed, Presentation: 1, Number: number, Date: now.Add(-time.Hour).UnixMilli(),
		Name: "Alice Example"}}
	if _, err := calllog.Sync(ctx, o, log, true); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: tgAccount, Kind: "chat", Network: "telegram", State: "CONNECTED"}); err != nil {
		t.Fatal(err)
	}
	ident, _, err := c.Store.EnsureIdentity(ctx, "telegram", "77", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetIdentityName(ctx, ident, "Alice Example"); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.AddIdentityKey(ctx, ident, "phone", number); err != nil {
		t.Fatal(err)
	}
	dm, _, err := c.Store.EnsureConversation(ctx, "!alice:most.local", tgAccount, "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.AddConversationIdentity(ctx, dm, ident); err != nil {
		t.Fatal(err)
	}
	const liveID = "$live-alice"
	item := &store.Item{AccountID: tgAccount, ConversationID: dm, Kind: "message", NativeID: liveID, SenderIdentityID: &ident,
		Payload: json.RawMessage(`{"msgtype":"m.location","geo_uri":"geo:45.4,-75.7","io.most.live":{}}`), TS: now.Add(-time.Minute).UnixMilli()}
	if _, err = c.Store.InsertItem(ctx, item, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.SetLiveLocation(ctx, liveID, store.LiveLocation{Lat: 45.4, Lng: -75.7,
		UpdatedTS: now.UnixMilli(), UntilTS: now.Add(time.Hour).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	broadcastPerson(t, c, "Alice Example Junior", "example-junior", false)
	other, err := c.Store.IdentityByMXID(ctx, "@whatsapp_example-junior:most.local")
	if err != nil || other == nil {
		t.Fatalf("second identity: %v", err)
	}
	if err := c.Store.SetIdentityName(ctx, other.ID, "Alice Example Junior"); err != nil {
		t.Fatal(err)
	}
	group := groupConversation(t, c, "!test-group:most.local", "Example group")
	for _, id := range []int64{ident, other.ID} {
		if err := c.Store.AddConversationIdentity(ctx, group, id); err != nil {
			t.Fatal(err)
		}
	}
	recompute := func() {
		t.Helper()
		change, err := c.people.Recompute(ctx)
		if err != nil {
			t.Fatal(err)
		}
		c.publishPeopleChange(change)
	}
	recompute()
	personID, _, _, err := c.Store.PersonOfIdentity(ctx, ident)
	if err != nil || personID == 0 {
		t.Fatalf("merged person: %v", err)
	}
	var phonePerson int64
	if err := c.Store.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi
		JOIN most_identity i ON i.id = pi.identity_id WHERE i.network = ? AND i.native_id = ?`,
		calllog.Network, number).Scan(&phonePerson); err != nil || phonePerson != personID {
		t.Fatalf("call/chat identity was not grouped: %v", err)
	}
	if _, err := c.graph.IngestTelegramBirthdays(ctx, tgAccount,
		[]graph.TelegramBirthdayIn{{UserID: 77, Day: now.Day(), Month: int(now.Month())}}); err != nil {
		t.Fatal(err)
	}
	c.graph.MainChanged()
	check := func(hidden bool) {
		t.Helper()
		if c.discoveryHidden(ctx)[personID] != hidden {
			t.Fatalf("classifier should report hidden=%v", hidden)
		}
		net, err := c.graph.NetworkWith(ctx, 0, true)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, n := range net.Nodes {
			found = found || n.Person.ID == personID
		}
		if found == hidden {
			t.Fatalf("Graph should report hidden=%v", hidden)
		}
		links, err := c.graph.Connections(ctx, personID, 0)
		if err != nil || (len(links) == 0) != hidden {
			t.Fatalf("Connections should report hidden=%v: %v", hidden, err)
		}
		m, err := c.graph.Map(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, shown := m.People[fmt.Sprint(personID)]; shown == hidden {
			t.Fatalf("Map should report hidden=%v", hidden)
		}
		for _, clusters := range m.Bands {
			for _, cluster := range clusters {
				for _, p := range cluster.People {
					if p == personID && hidden {
						t.Fatal("excluded person counted by a Map cluster")
					}
				}
			}
		}
		pins, err := c.liveOnMap("", now)
		if err != nil || (len(pins) == 0) != hidden {
			t.Fatalf("overview live points should report hidden=%v: %v", hidden, err)
		}
		local, err := c.Store.GetItem(ctx, item.ID)
		if err != nil || local == nil || local.Live == nil {
			t.Fatalf("direct live item unavailable: %v", err)
		}
	}
	check(false)

	var before []people.SuggestionView
	if err := json.Unmarshal(call(t, c, "people.suggestions", nil), &before); err != nil || len(before) == 0 {
		t.Fatalf("visible person missing suggestion: %v", err)
	}
	reconnect, err := c.graph.Reconnect(ctx)
	if err != nil || len(reconnect.Waiting) == 0 {
		t.Fatalf("visible person missing from Waiting on you: %v", err)
	}
	today, err := c.graph.Today(ctx)
	if err != nil || !feedHasPerson(today, personID) {
		t.Fatalf("visible person missing from Today: %v", err)
	}

	o.EvidenceThrough = now.UnixMilli()
	if _, err := calllog.Sync(ctx, o, log, true); err != nil {
		t.Fatal(err)
	}
	recompute()
	check(true)
	var after []people.ClusterView
	if err := json.Unmarshal(call(t, c, "people.clusters", nil), &after); err != nil || len(after) != 0 {
		t.Fatalf("discovery filter must remove the suggestion card: %v", err)
	}
	reconnect, err = c.graph.Reconnect(ctx)
	if err != nil || len(reconnect.Waiting) != 0 {
		t.Fatalf("excluded person still in Waiting on you: %v", err)
	}
	today, err = c.graph.Today(ctx)
	if err != nil || feedHasPerson(today, personID) {
		t.Fatalf("excluded person still in Today: %v", err)
	}
	var results []people.PersonSummary
	if err := json.Unmarshal(call(t, c, "people.search", map[string]any{"query": "Alice Example", "for_merge": true}), &results); err != nil {
		t.Fatal(err)
	}
	foundInSearch := false
	for _, p := range results {
		foundInSearch = foundInSearch || p.ID == personID
	}
	if !foundInSearch {
		t.Fatal("deliberate local merge search must still find the person")
	}

	if _, err := c.Store.SetAccountState(ctx, tgAccount, "BACKFILLING", "", "", ""); err != nil {
		t.Fatal(err)
	}
	check(false)
	if _, err := c.Store.SetAccountState(ctx, tgAccount, "CONNECTED", "", "", ""); err != nil {
		t.Fatal(err)
	}
	check(true)

	call(t, c, "people.discovery_set", map[string]any{"person_id": personID, "always_show": true})
	check(false)
	call(t, c, "people.discovery_set", map[string]any{"person_id": personID, "always_show": false})
	check(true)
	if err := c.graph.SetStar(ctx, personID, true); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := c.graph.SetStar(ctx, personID, false); err != nil {
		t.Fatal(err)
	}
	check(true)

	// Outbound email protects the whole person even when the recipient is another linked identity.
	mailIdent, _, err := c.Store.EnsureIdentity(ctx, "email", "alice@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.AddIdentityKey(ctx, mailIdent, "phone", number); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "imap:example", Kind: "email", Network: "imap", State: "CONNECTED"}); err != nil {
		t.Fatal(err)
	}
	mailConv, _, err := c.Store.EnsureConversation(ctx, "mail-example", "imap:example", "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	sentMail := &store.Item{AccountID: "imap:example", ConversationID: mailConv, Kind: "email",
		NativeID: "$email-reply", FromMe: true, TS: now.UnixMilli(), Summary: "An outbound email"}
	if _, err := c.Store.InsertItem(ctx, sentMail, false); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.AddItemIdentity(ctx, sentMail.ID, mailIdent, "to"); err != nil {
		t.Fatal(err)
	}
	recompute()
	check(false)
	if _, err := c.Store.DB.Exec(`DELETE FROM most_item WHERE id = ?`, sentMail.ID); err != nil {
		t.Fatal(err)
	}
	check(true)

	if _, err := c.Store.InsertItem(ctx, &store.Item{AccountID: tgAccount, ConversationID: dm, Kind: "message",
		NativeID: "$alice-reply", FromMe: true, TS: now.UnixMilli(), Summary: "Reply"}, false); err != nil {
		t.Fatal(err)
	}
	// No new Graph build or person regroup is needed before fresh queries restore the person.
	check(false)
}

func feedHasPerson(feed *graph.Feed, personID int64) bool {
	for _, section := range feed.Sections {
		for _, card := range section.Cards {
			if card.Person != nil && card.Person.ID == personID {
				return true
			}
		}
	}
	return false
}
