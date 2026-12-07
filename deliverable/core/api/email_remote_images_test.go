package api

import (
	"encoding/json"
	"testing"

	"most/core/sources/gmail"
	"most/core/store"
)

func TestEmailRemoteImageConsent(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const account = "gmail:reader@example.com"
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Network: "gmail", Kind: "email"}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "gmail:fixture-thread", account, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	blob, err := c.blobs.Put([]byte("To: Reader <reader@example.com>\r\nCc: Observer <observer@example.com>\r\n" +
		"Auto-Submitted: auto-generated\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		"<img src=\"https://images.example.invalid/fixture.png\" width=\"80\" height=\"80\">"))
	if err != nil {
		t.Fatal(err)
	}
	identity := func(address string) int64 {
		t.Helper()
		id, _, err := c.Store.EnsureIdentity(ctx, "gmail", address, "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	insert := func(native, from string, sender *int64) int64 {
		t.Helper()
		payload, err := json.Marshal(gmail.Payload{
			From: gmail.Address{Addr: from}, To: []gmail.Address{{Addr: "reader@example.com"}},
			Cc: []gmail.Address{{Addr: "observer@example.com"}}, AutoReply: true, HasHTML: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		it := &store.Item{AccountID: account, ConversationID: conv, Kind: "email", NativeID: native,
			SenderIdentityID: sender, Payload: payload, BlobRef: blob}
		if _, err := c.Store.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	sender := identity("robot@example.com")
	other := identity("another@example.com")
	unmapped := insert("fixture:unmapped", "", nil)
	later := insert("fixture:later", "", nil)
	matching := insert("fixture:matching", "robot@example.com", &sender)
	mismatch := insert("fixture:mismatch", "another@example.com", &sender)
	different := insert("fixture:different", "another@example.com", &other)
	type renderResult struct {
		Rendered       gmail.Rendered `json:"rendered"`
		Allowed        bool           `json:"remote_allowed"`
		Always         bool           `json:"always_remote"`
		ApprovalSender int64          `json:"remote_image_sender_id"`
	}
	render := func(id int64, allow bool) renderResult {
		t.Helper()
		var result renderResult
		resp := call(t, c, "email.html", map[string]any{"item_id": id, "allow_remote": allow})
		if err := json.Unmarshal(resp, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if got := render(unmapped, false); got.Allowed || got.ApprovalSender != 0 || !got.Rendered.RemoteImages {
		t.Fatal("unmapped automated email must offer one-time loading only")
	}
	if got := render(matching, false); got.Allowed || got.ApprovalSender != sender {
		t.Fatal("a mapped and exact sender should be eligible without pre-approval")
	}
	if got := render(mismatch, false); got.ApprovalSender != 0 {
		t.Fatal("an identity that differs from From must not be eligible")
	}
	for _, ids := range [][]int64{{unmapped}, {matching, mismatch}, {matching, different}} {
		params, err := json.Marshal(map[string]any{"item_ids": ids, "always": true})
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = c.handleEmail("email.remote_images", params)
		if err == nil || render(matching, false).Always {
			t.Fatal("an invalid or mixed selection must fail before saving any permanent approval")
		}
	}
	call(t, c, "email.remote_images_once", map[string]any{"item_ids": []int64{unmapped}})
	if !c.picturesAllowed(ctx, "fixture:unmapped") || c.picturesAllowed(ctx, "fixture:later") ||
		!render(unmapped, true).Allowed || render(later, false).Allowed || render(unmapped, false).Always {
		t.Fatal("one-time consent must stay with the selected email and never become permanent")
	}
	// Linking the addresses into one person does not transfer approval.
	person, err := c.Store.DB.ExecContext(ctx, `INSERT INTO most_person (display_name) VALUES ('Fixture')`)
	if err != nil {
		t.Fatal(err)
	}
	personID, err := person.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source)
		VALUES (?, ?, 'test'), (?, ?, 'test')`, personID, sender, personID, other); err != nil {
		t.Fatal(err)
	}
	call(t, c, "email.remote_images", map[string]any{"item_ids": []int64{matching}, "sender_identity_id": sender, "always": true})
	if !render(matching, false).Always || render(mismatch, false).Allowed || render(different, false).Allowed {
		t.Fatal("permanent approval must load only the exact sender's images")
	}
}
