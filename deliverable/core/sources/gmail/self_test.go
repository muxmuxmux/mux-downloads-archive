package gmail

import (
	"context"
	"testing"

	"most/core/sources/gmail/gmailtest"
)

// Mail from an address the user marked as their own (people.md "Marking yourself") that lands in
// the inbox counts as sent by the user as it is stored: it never notifies, and most_self_mail
// records it so unmarking can restore it (email.md "Direction").
func TestMarkedAliasMailIsFromMe(t *testing.T) {
	h := newHarness(t, "")
	if _, err := h.st.DB.Exec(`INSERT INTO most_self_identity (network, native_id, state, ts) VALUES (?, 'alice.alias@example.com', 'mine', 1)`, Network); err != nil {
		t.Fatal(err)
	}
	f := h.f
	// An earlier message, so the later ones arrive after the first sync (which never notifies).
	f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Flags: []string{`\Seen`}, Raw: mkMail("carol@example.com", me, "", "Hi", "s0@example.com", "", "Hi")})
	h.run()
	h.waitSync()

	<-f.Idling
	f.Add(&gmailtest.Msg{ThrID: 7, Labels: []string{`\Inbox`}, Raw: mkMail(`"Alice" <Alice.Alias@example.com>`, "bob@example.com", "", "Lunch", "s1@example.com", "", "Noon?")})
	f.Add(&gmailtest.Msg{ThrID: 8, Labels: []string{`\Inbox`}, Raw: mkMail(`"Bob" <bob@example.com>`, me, "", "Hello", "s2@example.com", "", "Hi!")})
	waitFor(t, "both messages", func() bool {
		var n int
		_ = h.st.DB.QueryRow(`SELECT COUNT(*) FROM most_item WHERE kind = 'email'`).Scan(&n)
		return n == 3
	})
	alias := h.items(h.conv(7).ID)
	bob := h.items(h.conv(8).ID)
	if len(alias) != 1 || !alias[0].FromMe || len(bob) != 1 || bob[0].FromMe {
		t.Fatalf("direction: alias %+v, bob %+v", alias, bob)
	}
	h.sink.mu.Lock()
	notifiedAlias, notifiedBob := h.sink.notified[alias[0].NativeID], h.sink.notified[bob[0].NativeID]
	h.sink.mu.Unlock()
	if notifiedAlias || !notifiedBob {
		t.Fatalf("notify: alias %v, bob %v", notifiedAlias, notifiedBob)
	}
	var recorded int
	if err := h.st.DB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM most_self_mail WHERE item_native_id = ?`, alias[0].NativeID).Scan(&recorded); err != nil || recorded != 1 {
		t.Fatalf("most_self_mail: %d, %v", recorded, err)
	}
	if c := h.conv(7); c.UnreadCount != 0 {
		t.Fatalf("the user's own mail is not unread: %d", c.UnreadCount)
	}
}
