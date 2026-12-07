package api

import (
	"context"
	"strings"
	"testing"

	"most/core/store"
)

// Network-side person actions are paced on Meta, LinkedIn and X accounts and logged in the
// person's history (safety.md "Person actions on a network").
func TestPersonNetworkActionsArePacedAndLogged(t *testing.T) {
	ctx := context.Background()
	c, _ := newBareCore(t)
	st := c.Store
	alice, _, err := st.EnsureIdentity(ctx, "instagram", "1001", "")
	if err != nil {
		t.Fatal(err)
	}
	res, _ := st.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Alice')`)
	person, _ := res.LastInsertId()
	_, _ = st.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, alice)
	_ = st.UpsertAccount(ctx, &store.Account{ID: "instagram:1", Kind: "chat", Network: "instagram"})
	conv, _, _ := st.EnsureConversation(ctx, "!ig:most.local", "instagram:1", "dm")
	_, _ = st.DB.Exec(`UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ? WHERE id = ?`, person, conv)
	full, _ := st.GetConversation(ctx, conv)

	for i := 0; i < pacedPerHour; i++ {
		if err := c.personActionPace("instagram", "instagram:1"); err != nil {
			t.Fatalf("action %d refused: %v", i, err)
		}
		c.logPersonNetworkAction(full, ActionNetworkBlock, nil)
	}
	if err := c.personActionPace("instagram", "instagram:1"); err == nil || !strings.Contains(err.Error(), "an hour") {
		t.Fatalf("sixth Instagram action in an hour = %v", err)
	}
	// Other accounts and unpaced networks are not held back.
	if err := c.personActionPace("instagram", "instagram:2"); err != nil {
		t.Fatal(err)
	}
	if err := c.personActionPace("telegram", "instagram:1"); err != nil {
		t.Fatal(err)
	}
	actions, err := st.PersonActions(ctx, person)
	if err != nil || len(actions) != pacedPerHour || actions[0].Network != "instagram" || actions[0].AccountID != "instagram:1" ||
		actions[0].Kind != ActionNetworkBlock || actions[0].Detail != "ok" {
		t.Fatalf("history = %+v, %v", actions, err)
	}
}

func TestRemoveConnectionLabels(t *testing.T) {
	for network, want := range map[string]string{"telegram": "Remove from Telegram contacts", "discord": "Remove friend", "xmpp": "Remove from contacts"} {
		if got := removeConnectionLabel(network); got != want {
			t.Errorf("%s: %q, want %q", network, got, want)
		}
	}
}
