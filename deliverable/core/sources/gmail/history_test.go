package gmail

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"most/core/sources/gmail/gmailtest"
	"most/core/store"
)

// The history pass reads only header fields, newest first, one page a step, and counts each message
// once (directory.md "History pass"); all against a local fake server.

func historyMsg(id, from, to, cc, extra string, date time.Time) *gmailtest.Msg {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\n", from, to)
	if cc != "" {
		fmt.Fprintf(&b, "Cc: %s\r\n", cc)
	}
	if id != "" {
		fmt.Fprintf(&b, "Message-ID: <%s>\r\n", id)
	}
	b.WriteString(extra)
	fmt.Fprintf(&b, "Date: %s\r\nSubject: Private plans\r\nContent-Type: text/plain\r\n\r\nA private body.\r\n", date.Format(time.RFC1123Z))
	return &gmailtest.Msg{Raw: []byte(b.String()), Date: date, ThrID: 1, Labels: []string{`\Inbox`}}
}

func identityOf(t *testing.T, st *store.Store, network, addr string) int64 {
	t.Helper()
	id, _, err := st.EnsureIdentity(context.Background(), network, addr, "")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func correspondents(t *testing.T, st *store.Store, accountID string) map[int64]store.MailCorrespondent {
	t.Helper()
	cs, err := st.MailCorrespondents(context.Background(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]store.MailCorrespondent{}
	for _, c := range cs {
		out[c.IdentityID] = c
	}
	return out
}

func TestGmailHistoryPass(t *testing.T) {
	h := newHarness(t, "")
	ctx := context.Background()
	base := time.Date(2019, 3, 1, 10, 0, 0, 0, time.UTC)
	// 230 messages from Alice to the user with Bob on copy, oldest first.
	for i := range 230 {
		h.f.Add(historyMsg(fmt.Sprintf("a%d@example.com", i), "Alice <alice@example.com>", me, "bob@example.com", "", base.Add(time.Duration(i)*time.Hour)))
	}
	// The user wrote to Carol twice; one copy shows up twice (the same Message-ID).
	h.f.Add(historyMsg("s1@example.com", me, "Carol <carol@example.com>", "", "", base.Add(300*time.Hour)))
	h.f.Add(historyMsg("s1@example.com", me, "Carol <carol@example.com>", "", "", base.Add(300*time.Hour)))
	h.f.Add(historyMsg("s2@example.com", me, "carol@example.com", "", "", base.Add(301*time.Hour)))
	// Bulk mail and a message to too many people count for no one.
	h.f.Add(historyMsg("n1@example.com", "News <news@example.com>", me, "", "List-Unsubscribe: <mailto:off@example.com>\r\n", base.Add(302*time.Hour)))
	var many []string
	for i := range 21 {
		many = append(many, fmt.Sprintf("guest%d@example.com", i))
	}
	h.f.Add(historyMsg("p1@example.com", "dave@example.com", me, strings.Join(many, ", "), "", base.Add(303*time.Hour)))

	var steps []HistoryResult
	cursor := ""
	for range 10 {
		res, err := h.acc.HistoryStep(ctx, cursor)
		if err != nil {
			t.Fatal(err)
		}
		steps = append(steps, res)
		if res.Done {
			break
		}
		cursor = res.Next
	}
	if len(steps) != 3 || !steps[2].Done {
		t.Fatalf("steps %+v", steps)
	}
	if steps[0].Read != 100 || steps[1].Read != 200 || steps[2].Read != 235 {
		t.Fatalf("read %d %d %d", steps[0].Read, steps[1].Read, steps[2].Read)
	}
	for _, s := range steps {
		if s.Total != 235 {
			t.Fatalf("total %d", s.Total)
		}
	}
	if got := time.UnixMilli(steps[2].Reached).UTC(); !got.Equal(base) {
		t.Fatalf("reached %v", got)
	}
	// Newest first: the first page reached back no further than the newest 100.
	if time.UnixMilli(steps[0].Reached).Before(base.Add(130 * time.Hour)) {
		t.Fatalf("first page reached %v", time.UnixMilli(steps[0].Reached).UTC())
	}

	st := h.st
	alice, bob, carol := identityOf(t, st, Network, "alice@example.com"), identityOf(t, st, Network, "bob@example.com"), identityOf(t, st, Network, "carol@example.com")
	news, dave := identityOf(t, st, Network, "news@example.com"), identityOf(t, st, Network, "dave@example.com")
	cs := correspondents(t, st, AccountID(me))
	if c := cs[alice]; c.Received != 230 || c.Sent != 0 || c.FirstTS != base.UnixMilli() {
		t.Fatalf("alice %+v", c)
	}
	if c := cs[carol]; c.Sent != 2 || c.Received != 0 {
		t.Fatalf("carol %+v", c)
	}
	if _, ok := cs[bob]; ok {
		t.Fatalf("a co-recipient became a correspondent")
	}
	if _, ok := cs[news]; ok {
		t.Fatalf("bulk sender counted")
	}
	if _, ok := cs[dave]; ok {
		t.Fatalf("sender to 22 people counted")
	}
	if n, _ := st.MailPairCount(ctx, AccountID(me), alice, bob); n != 230 {
		t.Fatalf("alice and bob together %d", n)
	}
	// Only header fields were fetched: no body, no subject.
	for _, item := range h.f.FetchItems() {
		up := strings.ToUpper(item)
		if strings.Contains(up, "SUBJECT") || (strings.Contains(up, "[") && !strings.Contains(up, "HEADER.FIELDS")) {
			t.Fatalf("fetched %q", item)
		}
	}
	// A finished pass started again counts nothing new.
	res, err := h.acc.HistoryStep(ctx, "")
	if err != nil || res.Counted != 0 {
		t.Fatalf("repeat counted %d, %v", res.Counted, err)
	}
}

func TestOutlookHistoryPassFolders(t *testing.T) {
	h := newOutlookHarness(t, "", nil)
	ctx := context.Background()
	base := time.Date(2021, 6, 1, 9, 0, 0, 0, time.UTC)
	for i := range 5 {
		h.f.Add(historyMsg(fmt.Sprintf("o%d@example.com", i), "alice@example.com", outlookMe, "", "", base.Add(time.Duration(i)*time.Hour)))
	}
	h.f.AddSent(historyMsg("sent1@example.com", outlookMe, "bob@example.com", "carol@example.com", "", base.Add(10*time.Hour)))
	h.f.AddSent(historyMsg("sent2@example.com", outlookMe, "bob@example.com", "", "", base.Add(11*time.Hour)))

	cursor := ""
	var last HistoryResult
	steps := 0
	for ; steps < 10; steps++ {
		res, err := h.acc.HistoryStep(ctx, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if steps == 0 && res.Total != 3*5+2 {
			// Archive, INBOX and Projects show the fake's one Inbox list; Sent Items its own.
			t.Fatalf("total %d", res.Total)
		}
		if steps > 0 && res.Total != 0 {
			t.Fatalf("total counted again on step %d", steps)
		}
		last = res
		if res.Done {
			break
		}
		cursor = res.Next
	}
	// Archive, INBOX, Projects, Sent Items; Deleted Items, Junk Email and Drafts are skipped.
	if steps != 3 || !last.Done || last.Read != 17 {
		t.Fatalf("steps %d, last %+v", steps+1, last)
	}
	alice, bob, carol := identityOf(t, h.st, "outlook", "alice@example.com"), identityOf(t, h.st, "outlook", "bob@example.com"), identityOf(t, h.st, "outlook", "carol@example.com")
	cs := correspondents(t, h.st, "outlook:"+outlookMe)
	// The same Inbox messages in three folders count once.
	if cs[alice].Received != 5 || cs[bob].Sent != 2 || cs[carol].Sent != 1 {
		t.Fatalf("correspondents %+v", cs)
	}
	if n, _ := h.st.MailPairCount(ctx, "outlook:"+outlookMe, bob, carol); n != 1 {
		t.Fatalf("bob and carol together %d", n)
	}
}

func TestHistoryCursorAfterRenumbering(t *testing.T) {
	h := newHarness(t, "")
	ctx := context.Background()
	base := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 150 {
		h.f.Add(historyMsg(fmt.Sprintf("r%d@example.com", i), "alice@example.com", me, "", "", base.Add(time.Duration(i)*time.Minute)))
	}
	res, err := h.acc.HistoryStep(ctx, "")
	if err != nil || res.Done || res.Read != 100 {
		t.Fatalf("first step %+v, %v", res, err)
	}
	// The server renumbers All Mail: the folder is read again from the top, and counts nothing twice.
	h.f.RenumberInbox(99, 5000)
	for !res.Done {
		if res, err = h.acc.HistoryStep(ctx, res.Next); err != nil {
			t.Fatal(err)
		}
	}
	if c := correspondents(t, h.st, AccountID(me))[identityOf(t, h.st, Network, "alice@example.com")]; c.Received != 150 {
		t.Fatalf("alice %+v", c)
	}
}
