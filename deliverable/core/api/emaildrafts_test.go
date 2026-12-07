package api

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"most/core/sources/gmail/gmailtest"
)

// TestGmailDraftSync runs draft sync against a fake Gmail with a Drafts mailbox (email.md, Drafts).
func TestGmailDraftSync(t *testing.T) {
	const addr, pass = "me.test@gmail.com", "abcdefghijklmnop"
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	f := gmailtest.New(t, addr, pass)
	f.Add(&gmailtest.Msg{ThrID: 42, Labels: []string{`\Inbox`}, Raw: []byte("From: Nadja <nadja@example.com>\r\nTo: " + addr +
		"\r\nSubject: Coffee?\r\nMessage-ID: <c1@example.com>\r\n\r\nTomorrow at 10?\r\n")})
	// A draft message in All Mail is never shown as an email.
	f.Add(&gmailtest.Msg{ThrID: 99, Labels: []string{`\Draft`}, Flags: []string{`\Draft`}, Raw: []byte("From: " + addr +
		"\r\nTo: x@example.com\r\nSubject: Half written\r\nMessage-ID: <d0@gmail.com>\r\n\r\nNot sent\r\n")})
	testGmailServers = gmailServers{imap: f.Addr(), smtp: "127.0.0.1:1", plain: true}
	draftTestDelay = 150 * time.Millisecond
	t.Cleanup(func() { testGmailServers = gmailServers{}; draftTestDelay = 0 })
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	call := func(req string) Response {
		t.Helper()
		var resp Response
		if err := json.Unmarshal(core.Call([]byte(req)), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.OK {
			t.Fatalf("%s: %s", req, resp.Error)
		}
		return resp
	}
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("timed out: %s", what)
	}
	var login LoginStepResponse
	raw, _ := json.Marshal(call(`{"method":"login.start","params":{"network":"gmail","flow_id":"app_password"}}`).Result)
	_ = json.Unmarshal(raw, &login)
	call(`{"method":"login.submit","params":{"login_id":"` + login.LoginID + `","input":{"email":"` + addr + `","app_password":"` + pass + `"}}}`)
	var convID int64
	waitFor("the thread", func() bool {
		_ = core.Store.DB.QueryRow(`SELECT id FROM most_conversation WHERE kind = 'email_thread' AND title = 'Coffee?'`).Scan(&convID)
		return convID != 0
	})
	var drafts int
	_ = core.Store.DB.QueryRow(`SELECT COUNT(*) FROM most_item WHERE summary LIKE '%Half written%'`).Scan(&drafts)
	if drafts != 0 {
		t.Fatal("a Gmail draft was stored as an email")
	}
	accountID := "gmail:" + addr
	key := fmt.Sprintf("conv:%s/thread/42", accountID)
	gmailDraft := func() *gmailtest.Msg {
		d := f.Drafts()
		if len(d) != 1 {
			return nil
		}
		return &d[0]
	}

	// Export: a reply draft typed in most is saved to Gmail after the debounce, replacing its old version.
	call(fmt.Sprintf(`{"method":"draft.set","params":{"conversation_id":%d,"text":"Yes, 10 works"}}`, convID))
	waitFor("draft exported", func() bool {
		d := gmailDraft()
		return d != nil && strings.Contains(string(d.Raw), "Yes, 10 works") && strings.Contains(string(d.Raw), "In-Reply-To: <c1@example.com>")
	})
	first := gmailDraft().UID
	call(fmt.Sprintf(`{"method":"draft.set","params":{"conversation_id":%d,"text":"Yes, 10 works. See you"}}`, convID))
	waitFor("draft replaced", func() bool {
		d := gmailDraft()
		return d != nil && strings.Contains(string(d.Raw), "See you") && slices.Contains(f.Moved(), fmt.Sprintf("%d [Gmail]/Trash", first))
	})

	// Import: an edit made in Gmail replaces the most draft.
	old := gmailDraft()
	f.RemoveDraft(old.UID)
	f.AddDraft(&gmailtest.Msg{ThrID: 42, Raw: []byte("From: " + addr + "\r\nTo: nadja@example.com\r\nSubject: Re: Coffee?\r\nIn-Reply-To: <c1@example.com>\r\n" +
		"Message-ID: <d2@gmail.com>\r\n\r\nEdited in Gmail\r\n")})
	if err = core.importDrafts(accountID); err != nil {
		t.Fatal(err)
	}
	if got, _ := core.Store.Draft(core.ctx, key); got != "Edited in Gmail" {
		t.Fatalf("imported draft %q", got)
	}

	// Conflict: both changed. Gmail's version stays, most's becomes a separate draft.
	_ = core.Store.SetDraft(core.ctx, key, "Local edit")
	cur := gmailDraft()
	f.RemoveDraft(cur.UID)
	f.AddDraft(&gmailtest.Msg{ThrID: 42, Raw: []byte("From: " + addr + "\r\nTo: nadja@example.com\r\nSubject: Re: Coffee?\r\nIn-Reply-To: <c1@example.com>\r\n" +
		"Message-ID: <d3@gmail.com>\r\n\r\nGmail edit again\r\n")})
	if err = core.importDrafts(accountID); err != nil {
		t.Fatal(err)
	}
	if got, _ := core.Store.Draft(core.ctx, key); got != "Gmail edit again" {
		t.Fatalf("conflict kept %q", got)
	}
	list := call(`{"method":"email.drafts"}`)
	if raw, _ := json.Marshal(list.Result); !strings.Contains(string(raw), `"body":"Local edit"`) {
		t.Fatalf("the most version was lost: %s", raw)
	}

	// Deleting in most deletes in Gmail.
	call(fmt.Sprintf(`{"method":"draft.set","params":{"conversation_id":%d,"text":""}}`, convID))
	waitFor("draft deleted in Gmail", func() bool {
		for _, d := range f.Drafts() {
			if strings.Contains(string(d.Raw), "Gmail edit again") {
				return false
			}
		}
		return true
	})

	// A new-email draft: saved to Gmail without threading headers; deleted in Gmail, deleted here.
	set := call(`{"method":"email.draft.set","params":{"to":["ana@example.com"],"subject":"Lunch","body":"Friday?"}}`)
	var nd StandaloneDraft
	raw, _ = json.Marshal(set.Result)
	_ = json.Unmarshal(raw, &nd)
	waitFor("new draft exported", func() bool {
		for _, d := range f.Drafts() {
			if strings.Contains(string(d.Raw), "Subject: Lunch") && !strings.Contains(string(d.Raw), "In-Reply-To") {
				return true
			}
		}
		return false
	})
	// Wait until the app recorded the Gmail draft, not only until Gmail has it.
	recorded := func(subject string) uint32 {
		raw, _ := json.Marshal(call(`{"method":"email.drafts"}`).Result)
		var list []StandaloneDraft
		_ = json.Unmarshal(raw, &list)
		for _, d := range list {
			if d.Subject == subject {
				return d.UID
			}
		}
		return 0
	}
	var lunchUID uint32
	waitFor("the draft's Gmail id recorded", func() bool { lunchUID = recorded("Lunch"); return lunchUID != 0 })
	f.RemoveDraft(lunchUID)
	if err = core.importDrafts(accountID); err != nil {
		t.Fatal(err)
	}
	list = call(`{"method":"email.drafts"}`)
	if raw, _ := json.Marshal(list.Result); strings.Contains(string(raw), `"subject":"Lunch"`) {
		t.Fatalf("a draft deleted in Gmail stayed: %s", raw)
	}

	// A draft deleted in Gmail right after it was saved, before its id could be read: found
	// missing by its Message-ID, it is removed here too, not left as an orphan or saved again.
	f.DropNextAppend()
	call(`{"method":"email.draft.set","params":{"to":["ana@example.com"],"subject":"Gone at once","body":"x"}}`)
	waitFor("export attempted", func() bool {
		raw, _ := json.Marshal(call(`{"method":"email.drafts"}`).Result)
		var list []StandaloneDraft
		_ = json.Unmarshal(raw, &list)
		for _, d := range list {
			if d.Subject == "Gone at once" {
				return d.MessageID != "" && d.UID == 0
			}
		}
		return false
	})
	if err = core.importDrafts(accountID); err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(call(`{"method":"email.drafts"}`).Result); strings.Contains(string(raw), "Gone at once") {
		t.Fatalf("an instantly deleted draft stayed: %s", raw)
	}
	// A saved draft Gmail did not show at once is adopted by its Message-ID, not duplicated.
	f.BlindSearches(1)
	call(`{"method":"email.draft.set","params":{"to":["ana@example.com"],"subject":"Late id","body":"y"}}`)
	waitFor("late draft in Gmail", func() bool {
		for _, d := range f.Drafts() {
			if strings.Contains(string(d.Raw), "Subject: Late id") {
				return true
			}
		}
		return false
	})
	time.Sleep(200 * time.Millisecond)
	if err = core.importDrafts(accountID); err != nil {
		t.Fatal(err)
	}
	if recorded("Late id") == 0 {
		t.Fatal("the late draft's id was not learned")
	}
	n := 0
	for _, d := range f.Drafts() {
		if strings.Contains(string(d.Raw), "Subject: Late id") {
			n++
		}
	}
	raw, _ = json.Marshal(call(`{"method":"email.drafts"}`).Result)
	if n != 1 || strings.Count(string(raw), "Late id") != 1 {
		t.Fatalf("the late draft was duplicated: %d in Gmail, %s", n, raw)
	}

	// A new-email draft written in Gmail shows in the Drafts list.
	f.AddDraft(&gmailtest.Msg{Raw: []byte("From: " + addr + "\r\nTo: bo@example.com\r\nSubject: Trip plan\r\nMessage-ID: <d9@gmail.com>\r\n\r\nDay one: hike\r\n")})
	if err = core.importDrafts(accountID); err != nil {
		t.Fatal(err)
	}
	list = call(`{"method":"email.drafts"}`)
	if raw, _ := json.Marshal(list.Result); !strings.Contains(string(raw), `"subject":"Trip plan"`) || !strings.Contains(string(raw), `"to":["bo@example.com"]`) {
		t.Fatalf("Gmail draft not imported: %s", raw)
	}
}
