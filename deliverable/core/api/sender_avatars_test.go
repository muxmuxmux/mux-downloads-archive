package api

import (
	"encoding/json"
	"testing"

	"most/core/store"
)

func TestGroupMessageSenderAvatarsPreferCurrentContactPictures(t *testing.T) {
	c, _ := newBareCore(t)
	for _, stmt := range []string{
		`INSERT INTO most_identity (id, network, native_id, avatar) VALUES
			(1, 'whatsapp', 'alice', 'mxc://fixture/whatsapp'),
			(2, 'telegram', 'alice', 'mxc://fixture/telegram'),
			(3, 'telegram', 'bob', 'mxc://fixture/identity-only'),
			(4, 'signal', 'carol', 'mxc://fixture/no-contact-picture'),
			(5, 'signal', 'drew', '')`,
		`INSERT INTO most_person (id, display_name, avatar) VALUES (11, 'Alice', 'mxc://fixture/selected'), (12, 'Carol', '')`,
		`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (11, 1, 'manual'), (11, 2, 'manual'), (12, 4, 'auto')`,
	} {
		if _, err := c.Store.DB.ExecContext(c.ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	read := func() map[int64]store.SenderAvatar {
		t.Helper()
		var rows []store.SenderAvatar
		if err := json.Unmarshal(call(t, c, "person.sender_avatars", map[string]any{"identity_ids": []int64{1, 2, 2, 3, 4, 5, 99}}), &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) != 5 {
			t.Fatalf("expected one avatar record per known sender: %d", len(rows))
		}
		got := make(map[int64]store.SenderAvatar, len(rows))
		for _, row := range rows {
			got[row.IdentityID] = row
		}
		return got
	}
	got := read()
	if got[1].PersonID != 11 || got[2].PersonID != 11 || got[1].Avatar != "mxc://fixture/selected" || got[2].Avatar != got[1].Avatar {
		t.Fatal("merged sender identities should use the same chosen contact avatar")
	}
	if got[3].PersonID != 0 || got[3].Avatar != "mxc://fixture/identity-only" ||
		got[4].PersonID != 12 || got[4].Avatar != "mxc://fixture/no-contact-picture" || got[5].Avatar != "" {
		t.Fatal("sender avatar fallbacks were not preserved")
	}
	if _, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_person SET avatar = 'mxc://fixture/updated' WHERE id = 11`); err != nil {
		t.Fatal(err)
	}
	if got = read(); got[1].Avatar != "mxc://fixture/updated" || got[2].Avatar != got[1].Avatar {
		t.Fatal("sender pictures were stale after the contact avatar changed")
	}
}
