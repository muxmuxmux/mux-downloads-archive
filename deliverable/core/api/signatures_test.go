package api

import (
	"context"
	"encoding/json"
	"testing"

	"most/core/signatures"
	"most/core/sources/gmail"
	"most/core/store"
)

// TestSignaturesAPI: the global switch, a pass over stored email, and the person's suggestions
// with their evidence (fictional data).
func TestSignaturesAPI(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	st := c.Store
	if err := st.UpsertAccount(ctx, &store.Account{ID: "gmail:alice@example.com", Kind: "email", Network: "gmail", LoginID: "alice@example.com"}); err != nil {
		t.Fatal(err)
	}
	conv, _, _ := st.EnsureConversation(ctx, "thread1", "gmail:alice@example.com", "email_thread")
	bob, _, _ := st.EnsureIdentity(ctx, "gmail", "bob@example.com", "")
	_ = st.AddIdentityKey(ctx, bob, "email", "bob@example.com")
	for i, body := range []string{"Monday works.", "Crane booked."} {
		p := gmail.Payload{MessageID: "<m" + string(rune('a'+i)) + "@example.com>", Subject: "Plans",
			From: gmail.Address{Name: "Bob Builder", Addr: "bob@example.com"},
			Text: body + "\n\nBest regards,\nBob Builder\nSite Manager | Example Builders Inc.\nM: +1 613 555 0142\n"}
		payload, _ := json.Marshal(p)
		it := &store.Item{AccountID: "gmail:alice@example.com", ConversationID: conv, Kind: "email", NativeID: p.MessageID,
			TS: int64(100 + i), Summary: "Plans", Payload: payload, SenderIdentityID: &bob}
		if _, err := st.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	var status signatures.Status
	_ = json.Unmarshal(call(t, c, "signatures.status", nil), &status)
	if !status.On {
		t.Fatal("email signatures are not on by default")
	}
	// The first pass starts at the newest email; history is read as backfill (always on the Mac).
	for i := 0; i < 3 && c.signaturePass(ctx); i++ {
	}
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	pid, _, _, err := st.PersonOfIdentity(ctx, bob)
	if err != nil || pid == 0 {
		t.Fatalf("person %d %v", pid, err)
	}
	var list []signatures.Suggestion
	_ = json.Unmarshal(call(t, c, "signatures.person", map[string]int64{"person_id": pid}), &list)
	found := false
	for _, s := range list {
		if s.Type == "phone" && s.Value == "+16135550142" {
			found = true
			if s.Evidence != "From their email signature, seen in 2 emails" || s.Linked {
				t.Errorf("suggestion %+v", s)
			}
		}
	}
	if !found {
		t.Fatalf("no phone suggestion in %+v", list)
	}
	call(t, c, "signatures.decide", map[string]string{"address": "bob@example.com", "type": "phone", "value": "+16135550142", "decision": "rejected"})
	list = nil
	_ = json.Unmarshal(call(t, c, "signatures.person", map[string]int64{"person_id": pid}), &list)
	for _, s := range list {
		if s.Type == "phone" {
			t.Errorf("rejected phone still listed: %+v", s)
		}
	}
	_ = json.Unmarshal(call(t, c, "signatures.set", map[string]bool{"on": false}), &status)
	if status.On || status.Senders != 0 {
		t.Errorf("after off: %+v", status)
	}
}
