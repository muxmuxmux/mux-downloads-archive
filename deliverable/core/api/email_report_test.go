package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"most/core/sources/gmail"
	"most/core/sources/gmail/gmailtest"
	"most/core/store"
)

func TestEmailReportUsesTheExactThreadAndOneSpamMove(t *testing.T) {
	t.Run("report selection", func(t *testing.T) { verifyExactReportSpamMove(t, false) })
	t.Run("client requests both actions", func(t *testing.T) { verifyExactReportSpamMove(t, true) })
}

func verifyExactReportSpamMove(t *testing.T, archiveExplicit bool) {
	t.Helper()
	const address, password = "alice@example.com", "example-app-password"
	id := gmail.AccountID(address)
	var posts atomic.Int32
	var wrong atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/selected" || r.Method != "POST" || r.Header.Get("Cookie") != "" {
			wrong.Store(true)
		}
		posts.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	fake := gmailtest.New(t, address, password)
	makeMail := func(name, path string) []byte {
		return []byte("Authentication-Results: mx.google.com; dmarc=pass header.from=example.com\r\n" +
			"From: Bob <bob@example.com>\r\nTo: " + address + "\r\nSubject: " + name + "\r\n" +
			"Message-ID: <" + name + "@example.com>\r\n" +
			"List-Unsubscribe: <" + server.URL + "/" + path + ">\r\n" +
			"List-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n\r\nHello\r\n")
	}
	uid := fake.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: makeMail("first", "selected")})
	other := fake.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: makeMail("second", "other")})
	unrelated := fake.Add(&gmailtest.Msg{ThrID: 2, Labels: []string{`\Inbox`}, Raw: makeMail("third", "unrelated")})
	c, _ := newBareCore(t)
	ctx := c.ctx
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: id, Kind: "email", Network: gmail.Network, RemoteName: address}); err != nil {
		t.Fatal(err)
	}
	acc := gmail.New(gmail.Options{AccountID: id, Address: address, Auth: gmail.AppPassword{Username: address, Password: password},
		Store: c.Store, Blobs: c.blobs, Sink: (*sink)(c), Log: c.log, IMAPAddr: fake.Addr(),
		SMTPAddr: "127.0.0.1:1", Plain: true})
	accountCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	c.mu.Lock()
	c.gmail[id] = &gmailHandle{acc: acc, cancel: stop, done: done}
	c.mu.Unlock()
	go func() {
		defer close(done)
		acc.Run(accountCtx)
	}()
	t.Cleanup(func() {
		stop()
		<-done
	})
	c.unsub.http = gmail.NewUnsubscribeClient()
	c.unsub.http.Transport = server.Client().Transport

	var target *store.Item
	waitReady := time.After(8 * time.Second)
	for target == nil {
		select {
		case <-waitReady:
			t.Fatal("fake account did not sync")
		case <-time.After(25 * time.Millisecond):
			account, err := c.Store.GetAccount(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if account != nil && account.State == "CONNECTED" {
				var itemID int64
				_ = c.Store.DB.QueryRowContext(ctx, "SELECT id FROM most_item WHERE json_extract(payload, '$.message_id') = 'first@example.com'").Scan(&itemID)
				target, err = c.Store.GetItem(ctx, itemID)
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	p := emailReportRequest{AccountID: id, ConversationID: target.ConversationID, ItemID: target.ID}
	optionsRaw := call(t, c, "email.report.options", p)
	var options emailReportOptions
	if err := json.Unmarshal(optionsRaw, &options); err != nil {
		t.Fatal(err)
	}
	if !options.Archive || !options.Spam || !options.SpamIncludesArchive || !options.Mute ||
		options.Unsubscribe == nil || options.Unsubscribe.Method != gmail.UnsubOneClick {
		t.Fatal("trusted report options were unavailable")
	}
	if strings.Contains(string(optionsRaw), server.URL) {
		t.Fatal("preview returned an unsubscribe URL")
	}
	p.Actions = []string{"unsubscribe", "mute", "spam"}
	if archiveExplicit {
		p.Actions = append(p.Actions, "archive")
	}
	p.UnsubscribeMethod = gmail.UnsubOneClick
	params, _ := json.Marshal(p)
	if _, err := c.handleEmailReport("email.report.apply", params); err == nil || posts.Load() != 0 || len(fake.Moved()) != 0 {
		t.Fatal("unconfirmed report performed an action")
	}
	p.Confirmed = true
	p.AccountID = gmail.AccountID("other@example.com")
	params, _ = json.Marshal(p)
	if _, err := c.handleEmailReport("email.report.apply", params); err == nil || posts.Load() != 0 || len(fake.Moved()) != 0 {
		t.Fatal("a mismatched account performed an action")
	}
	p.AccountID = id

	var applied struct {
		Results   []emailReportResult
		LeftInbox bool `json:"conversation_left_inbox"`
	}
	if err := json.Unmarshal(call(t, c, "email.report.apply", p), &applied); err != nil {
		t.Fatal(err)
	}
	if posts.Load() != 1 || wrong.Load() || len(applied.Results) != len(p.Actions) {
		t.Fatal("the selected unsubscribe or report outcomes did not match")
	}
	for _, result := range applied.Results {
		if result.Status != "done" {
			t.Fatalf("%s was not confirmed: %s", result.Action, result.Detail)
		}
		if result.Action == "archive" && (!archiveExplicit || result.Detail != "included in the move to Spam") {
			t.Fatalf("archive outcome should only reflect the overlapping Spam move: %+v", result)
		}
	}
	// One move covers the Gmail thread (X-GM-THRID) of the selected email, never other threads.
	if moves := fake.Moved(); len(moves) != 2 || !slices.Contains(moves, fmt.Sprintf("%d [Gmail]/Spam", uid)) ||
		!slices.Contains(moves, fmt.Sprintf("%d [Gmail]/Spam", other)) {
		t.Fatalf("expected the thread's two messages moved to Spam, got %v", moves)
	}
	if adjacent := fake.LabelsOf(unrelated); len(adjacent) == 0 || adjacent[0] != `\Inbox` {
		t.Fatal("report changed another thread")
	}
	if !applied.LeftInbox {
		t.Fatal("the reported thread did not leave the Inbox")
	}
	if conv, err := c.Store.GetConversation(ctx, target.ConversationID); err != nil || conv != nil {
		t.Fatal("the thread moved to Spam is still stored")
	}
	sender, err := c.Store.UnsubscribedSender(ctx, "bob@example.com")
	if err != nil || sender == nil || sender.Muted {
		t.Fatal("a thread mute turned into a sender rule")
	}
	params, _ = json.Marshal(p)
	if _, err := c.handleEmailReport("email.report.apply", params); err == nil || posts.Load() != 1 || len(fake.Moved()) != 2 {
		t.Fatal("an apply replay started another external action")
	}
	// Reporting the same email again shows where it went instead of an error.
	options = emailReportOptions{}
	if err := json.Unmarshal(call(t, c, "email.report.options", p), &options); err != nil {
		t.Fatal(err)
	}
	// The options never wait on the server: they return at once even while it hangs.
	fake.StallNewConnections(true)
	started := time.Now()
	if err := json.Unmarshal(call(t, c, "email.report.options", p), &options); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("the options waited %v on the Not spam check", elapsed)
	}
	if !slices.Equal(options.Already, []string{"spam", "unsubscribed"}) || options.Archive || options.Spam || options.Mute ||
		options.Unsubscribe != nil || !options.NotSpamCheck {
		t.Fatalf("an email already in Spam: %+v", options)
	}
	// The separate check gives up quietly on a hung server, and finds the email once it answers.
	var check struct{ Available bool }
	saved := gmail.JunkCheckTimeout
	gmail.JunkCheckTimeout = 300 * time.Millisecond
	started = time.Now()
	if err := json.Unmarshal(call(t, c, "email.report.not_spam", p), &check); err != nil || check.Available || time.Since(started) > 3*time.Second {
		t.Fatalf("a hung Not spam check: %+v %v", check, err)
	}
	gmail.JunkCheckTimeout = saved
	fake.StallNewConnections(false)
	if err := json.Unmarshal(call(t, c, "email.report.not_spam", p), &check); err != nil || !check.Available {
		t.Fatalf("the Not spam check did not find the email in Spam: %v", err)
	}
	// Not spam moves exactly that email back to the Inbox; a replay finds nothing to move.
	p.Actions = []string{"notspam"}
	applied.Results = nil
	if err := json.Unmarshal(call(t, c, "email.report.apply", p), &applied); err != nil {
		t.Fatal(err)
	}
	if len(applied.Results) != 1 || applied.Results[0].Status != "done" || applied.LeftInbox || len(fake.Folder("[Gmail]/Spam")) != 1 {
		t.Fatalf("not spam: %+v", applied)
	}
	options = emailReportOptions{}
	if err := json.Unmarshal(call(t, c, "email.report.options", p), &options); err != nil {
		t.Fatal(err)
	}
	if options.NotSpamCheck || !slices.Equal(options.Already, []string{"removed"}) {
		t.Fatalf("after Not spam: %+v", options)
	}
}

// reportCore runs a Gmail account against the fake server and waits for the email with messageID.
func reportCore(t *testing.T, fake *gmailtest.IMAP, address, password, messageID string) (*Core, *gmail.Account, *store.Item) {
	t.Helper()
	id := gmail.AccountID(address)
	c, _ := newBareCore(t)
	ctx := c.ctx
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: id, Kind: "email", Network: gmail.Network, RemoteName: address}); err != nil {
		t.Fatal(err)
	}
	acc := gmail.New(gmail.Options{AccountID: id, Address: address, Auth: gmail.AppPassword{Username: address, Password: password},
		Store: c.Store, Blobs: c.blobs, Sink: (*sink)(c), Log: c.log, IMAPAddr: fake.Addr(), SMTPAddr: "127.0.0.1:1", Plain: true})
	accountCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	c.mu.Lock()
	c.gmail[id] = &gmailHandle{acc: acc, cancel: stop, done: done}
	c.mu.Unlock()
	go func() {
		defer close(done)
		acc.Run(accountCtx)
	}()
	t.Cleanup(func() {
		stop()
		<-done
	})
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		account, err := c.Store.GetAccount(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if account != nil && account.State == "CONNECTED" {
			var itemID int64
			_ = c.Store.DB.QueryRowContext(ctx, "SELECT id FROM most_item WHERE json_extract(payload, '$.message_id') = ?", messageID).Scan(&itemID)
			if it, err := c.Store.GetItem(ctx, itemID); err == nil && it != nil {
				return c, acc, it
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("fake account did not sync")
	return nil, nil, nil
}

func reportOptions(t *testing.T, c *Core, it *store.Item, accountID string) emailReportOptions {
	t.Helper()
	var options emailReportOptions
	p := emailReportRequest{AccountID: accountID, ConversationID: it.ConversationID, ItemID: it.ID}
	if err := json.Unmarshal(call(t, c, "email.report.options", p), &options); err != nil {
		t.Fatal(err)
	}
	return options
}

func TestEmailReportStatesAndThreadScope(t *testing.T) {
	const address, password = "alice@example.com", "example-app-password"
	id := gmail.AccountID(address)
	fake := gmailtest.New(t, address, password)
	mail := func(subject, msgID, inReplyTo string) []byte {
		raw := "From: Bob <bob@example.com>\r\nTo: " + address + "\r\nSubject: " + subject + "\r\nMessage-ID: <" + msgID + ">\r\n"
		if inReplyTo != "" {
			raw += "In-Reply-To: <" + inReplyTo + ">\r\nReferences: <" + inReplyTo + ">\r\n"
		}
		return []byte(raw + "\r\nHello\r\n")
	}
	fake.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mail("Offer", "offer-1@example.com", "")})
	fake.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mail("Re: Offer", "offer-2@example.com", "offer-1@example.com")})
	fake.Add(&gmailtest.Msg{ThrID: 2, Labels: []string{`\Inbox`}, Raw: mail("Lunch", "lunch-1@example.com", "")})
	fake.Add(&gmailtest.Msg{ThrID: 3, Labels: []string{`\Inbox`}, Raw: mail("Receipt", "receipt-1@example.com", "")})
	c, acc, offer := reportCore(t, fake, address, password, "offer-1@example.com")
	ctx := c.ctx
	itemOf := func(messageID string) *store.Item {
		var itemID int64
		_ = c.Store.DB.QueryRowContext(ctx, "SELECT id FROM most_item WHERE json_extract(payload, '$.message_id') = ?", messageID).Scan(&itemID)
		it, err := c.Store.GetItem(ctx, itemID)
		if err != nil || it == nil {
			t.Fatalf("no email %s", messageID)
		}
		return it
	}
	lunch, receipt := itemOf("lunch-1@example.com"), itemOf("receipt-1@example.com")

	options := reportOptions(t, c, offer, id)
	if options.ThreadSize != 2 || options.ThreadSubject != "Offer" || options.Provider != gmail.Network || len(options.Already) != 0 || !options.Archive {
		t.Fatalf("thread options: %+v", options)
	}
	// Archive one thread of Bob's: the other threads stay in the Inbox.
	var applied struct {
		Results   []emailReportResult
		LeftInbox bool `json:"conversation_left_inbox"`
	}
	p := emailReportRequest{AccountID: id, ConversationID: offer.ConversationID, ItemID: offer.ID, Actions: []string{"archive"}, Confirmed: true}
	if err := json.Unmarshal(call(t, c, "email.report.apply", p), &applied); err != nil {
		t.Fatal(err)
	}
	if len(applied.Results) != 1 || applied.Results[0].Status != "done" || !applied.LeftInbox {
		t.Fatalf("archive: %+v", applied)
	}
	for _, other := range []*store.Item{lunch, receipt} {
		if conv, err := c.Store.GetConversation(ctx, other.ConversationID); err != nil || conv == nil || conv.Archived {
			t.Fatal("archiving one thread archived another")
		}
	}
	if got := reportOptions(t, c, offer, id); !slices.Equal(got.Already, []string{"archived"}) || got.Archive || !got.Spam {
		t.Fatalf("an archived thread: %+v", got)
	}

	// Mute alone on a thread that stays in the Inbox does not report leaving it.
	p = emailReportRequest{AccountID: id, ConversationID: lunch.ConversationID, ItemID: lunch.ID, Actions: []string{"mute"}, Confirmed: true}
	applied.LeftInbox = true
	if err := json.Unmarshal(call(t, c, "email.report.apply", p), &applied); err != nil || applied.LeftInbox {
		t.Fatal("mute reported leaving the Inbox")
	}

	// Delete from the thread menu: Report then says it is in Trash.
	if err := acc.Action(ctx, lunch.ConversationID, 0, gmail.ActionDelete, ""); err != nil {
		t.Fatal(err)
	}
	if got := reportOptions(t, c, lunch, id); !slices.Equal(got.Already, []string{"trash"}) || got.Mute || got.Archive || got.Spam {
		t.Fatalf("an email in Trash: %+v", got)
	}
	// A gone email accepts no mailbox action, even from a stale view.
	p = emailReportRequest{AccountID: id, ConversationID: lunch.ConversationID, ItemID: lunch.ID, Actions: []string{"spam"}, Confirmed: true}
	params, _ := json.Marshal(p)
	if _, err := c.handleEmailReport("email.report.apply", params); err == nil {
		t.Fatal("a stale view acted on an email in Trash")
	}

	// Unsubscribed senders are a state, not a missing option.
	if err := c.Store.SetUnsubscribed(ctx, "bob@example.com", id, gmail.UnsubOneClick, c.now().UnixMilli(), false); err != nil {
		t.Fatal(err)
	}
	if got := reportOptions(t, c, receipt, id); !slices.Equal(got.Already, []string{"unsubscribed"}) || got.Unsubscribe != nil || !got.Archive {
		t.Fatalf("an unsubscribed sender: %+v", got)
	}

	// An email that left for another reason is not an error either.
	if got := reportOptions(t, c, &store.Item{ID: receipt.ID + 1000, ConversationID: receipt.ConversationID}, id); !slices.Equal(got.Already, []string{"removed"}) {
		t.Fatalf("a vanished email: %+v", got)
	}

	// Real failures are errors that say what failed.
	wrong := emailReportRequest{AccountID: gmail.AccountID("other@example.com"), ConversationID: receipt.ConversationID, ItemID: receipt.ID}
	params, _ = json.Marshal(wrong)
	if _, err := c.handleEmailReport("email.report.options", params); err == nil || !strings.Contains(err.Error(), "another account") {
		t.Fatalf("a mismatched account: %v", err)
	}
	if err := c.Store.SetItemPayload(ctx, receipt.ID, []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	params, _ = json.Marshal(emailReportRequest{AccountID: id, ConversationID: receipt.ConversationID, ItemID: receipt.ID})
	if _, err := c.handleEmailReport("email.report.options", params); err == nil || !strings.Contains(err.Error(), "could not be read") {
		t.Fatalf("an unreadable stored email: %v", err)
	}
}
