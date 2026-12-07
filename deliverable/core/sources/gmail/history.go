package gmail

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"

	"most/core/people"
	"most/core/store"
)

// The history pass over email (directory.md "History pass", data-model.md "Email correspondents"):
// each step opens a short IMAP session of its own, examines one folder read-only, and reads only the
// address, date, Message-ID and bulk-mail headers of the next older page of messages, never a body,
// a subject or a flag. Gmail reads All Mail; Outlook and other IMAP servers read every folder except
// Trash, Spam and Drafts.

const (
	// HistoryPage is a Gmail or Outlook page; HistoryIMAPPage a generic IMAP page.
	HistoryPage     = 100
	HistoryIMAPPage = 200
	// historyProbes bounds the UID searches for one page in a folder with sparse UIDs.
	historyProbes = 16
	// historyTimeout bounds one step's IMAP commands.
	historyTimeout = 45 * time.Second
)

// historyFields are the only header fields the pass fetches.
var historySection = &imap.BodySectionName{
	BodyPartName: imap.BodyPartName{Specifier: imap.HeaderSpecifier,
		Fields: []string{"FROM", "TO", "CC", "DATE", "MESSAGE-ID", "LIST-UNSUBSCRIBE", "LIST-ID", "PRECEDENCE"}},
	Peek: true,
}

// HistoryCursor is where the pass stands: the folder, its UIDVALIDITY, the lowest UID read in it
// (0 before its first page), the messages read so far and the oldest Date read (Unix ms).
type HistoryCursor struct {
	Folder   string `json:"f,omitempty"`
	Validity uint32 `json:"v,omitempty"`
	Below    uint32 `json:"u,omitempty"`
	Read     int64  `json:"r,omitempty"`
	Reached  int64  `json:"t,omitempty"`
}

// HistoryResult is what one step read.
type HistoryResult struct {
	// Next is the cursor of the next step; Done says the account's history is all read.
	Next string
	Done bool
	// Read is the messages read so far, Total the account's message count (0 when not counted on
	// this step), Reached the oldest Date read so far (Unix ms).
	Read, Total, Reached int64
	// Counted is how many messages of this page were new to the seen set.
	Counted int
}

// HistoryPageSize is the account's page (directory.md "History pass").
func (a *Account) HistoryPageSize() int {
	if a.opts.Provider.Network == IMAPNetwork {
		return HistoryIMAPPage
	}
	return HistoryPage
}

// HasHistory reports whether the account runs a history pass: every IMAP account, not POP3.
func (a *Account) HasHistory() bool { return a.opts.Provider.Network != POP3Network }

// HistoryStep reads one page of the account's history from cursor ("" to start).
func (a *Account) HistoryStep(ctx context.Context, cursor string) (HistoryResult, error) {
	var cur HistoryCursor
	if cursor != "" {
		if err := json.Unmarshal([]byte(cursor), &cur); err != nil {
			cur = HistoryCursor{}
		}
	}
	if !a.HasHistory() {
		return HistoryResult{Done: true}, nil
	}
	c, err := dialAccountIMAP(ctx, a.opts)
	if err != nil {
		return HistoryResult{}, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Terminate() })
	defer stop()
	defer func() {
		done := make(chan struct{})
		go func() { _ = c.Logout(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = c.Terminate()
		}
	}()
	c.Timeout = historyTimeout
	if err = a.opts.Auth.LoginIMAP(c); err != nil {
		if isNetworkError(err) {
			return HistoryResult{}, err
		}
		return HistoryResult{}, fmt.Errorf("%w: %v", ErrBadCredentials, err)
	}
	folders, err := a.historyFolders(c)
	if err != nil {
		return HistoryResult{}, err
	}
	var total int64
	if a.opts.Provider.GmailExtensions || cursor == "" {
		// Gmail's one folder is counted at every step; other accounts sum their folders once.
		if total, err = historyTotal(c, folders); err != nil {
			return HistoryResult{}, err
		}
	}
	res := HistoryResult{Total: total}
	folder := nextFolder(folders, cur.Folder, true)
	if folder != cur.Folder {
		cur.Validity, cur.Below = 0, 0
	}
	// One page a step; empty folders are passed over on the way to it.
	for folder != "" {
		cur.Folder = folder
		read, counted, more, err := a.historyPage(ctx, c, &cur)
		if err != nil {
			return HistoryResult{}, err
		}
		res.Counted += counted
		if more {
			break
		}
		// The folder is read: the next one starts at its newest message.
		folder = nextFolder(folders, cur.Folder, false)
		cur.Validity, cur.Below = 0, 0
		if read > 0 {
			break
		}
	}
	res.Read, res.Reached = cur.Read, cur.Reached
	if folder == "" {
		res.Done = true
		return res, nil
	}
	cur.Folder = folder
	next, _ := json.Marshal(cur)
	res.Next = string(next)
	return res, nil
}

// historyFolders are the folders the pass reads, in name order: Gmail's All Mail, or every
// selectable folder except Trash, Spam, Drafts and a server's own All Mail.
func (a *Account) historyFolders(c *client.Client) ([]string, error) {
	boxes, err := listMailboxes(c, !a.opts.Provider.GmailExtensions)
	if err != nil {
		return nil, err
	}
	if a.opts.Provider.GmailExtensions {
		return []string{boxes.all}, nil
	}
	set := map[string]bool{"INBOX": true}
	for _, name := range append([]string{boxes.sent, boxes.archive}, boxes.labels...) {
		if name != "" {
			set[name] = true
		}
	}
	for _, skip := range []string{boxes.trash, boxes.junk, boxes.drafts} {
		delete(set, skip)
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

// nextFolder is the folder at or after current (or strictly after it), "" when none is left.
func nextFolder(folders []string, current string, orAt bool) string {
	for _, f := range folders {
		if (orAt && f >= current) || f > current {
			return f
		}
	}
	return ""
}

// historyTotal is the message count of the folders.
func historyTotal(c *client.Client, folders []string) (int64, error) {
	var total int64
	for _, f := range folders {
		st, err := c.Status(f, []imap.StatusItem{imap.StatusMessages})
		if err != nil {
			return 0, fmt.Errorf("status %s: %w", f, err)
		}
		total += int64(st.Messages)
	}
	return total, nil
}

// historyPage reads the next older page of cur's folder and records it: how many messages it read
// and how many were new to the seen set. more is false when the folder has nothing older left.
func (a *Account) historyPage(ctx context.Context, c *client.Client, cur *HistoryCursor) (read, counted int, more bool, err error) {
	mb, err := c.Select(cur.Folder, true)
	if err != nil {
		return 0, 0, false, fmt.Errorf("examine %s: %w", cur.Folder, err)
	}
	if mb.UidValidity != cur.Validity {
		// A renumbered folder is read again from its newest message; the seen set keeps it from
		// counting twice.
		cur.Validity, cur.Below = mb.UidValidity, 0
	}
	if mb.Messages == 0 {
		return 0, 0, false, nil
	}
	below := cur.Below
	if below == 0 {
		below = mb.UidNext
		if below == 0 {
			if below, err = lastUID(c); err != nil {
				return 0, 0, false, err
			}
			below++
		}
	}
	if below <= 1 {
		return 0, 0, false, nil
	}
	size := a.HistoryPageSize()
	uids, exhausted, err := olderUIDs(c, below, size)
	if err != nil {
		return 0, 0, false, err
	}
	if len(uids) == 0 {
		return 0, 0, false, nil
	}
	headers, oldest, err := a.fetchHistory(ctx, c, uids)
	if err != nil {
		return 0, 0, false, err
	}
	counted, err = a.opts.Store.RecordMailHistory(ctx, a.opts.AccountID, headers)
	if err != nil {
		return 0, 0, false, err
	}
	cur.Below = uids[len(uids)-1]
	cur.Read += int64(len(uids))
	if oldest > 0 && (cur.Reached == 0 || oldest < cur.Reached) {
		cur.Reached = oldest
	}
	return len(uids), counted, !exhausted, nil
}

// lastUID is the UID of the folder's newest message, for a server that gives no UIDNEXT.
func lastUID(c *client.Client) (uint32, error) {
	set := new(imap.SeqSet)
	set.AddNum(0) // "*"
	ch := make(chan *imap.Message, 1)
	errc := make(chan error, 1)
	go func() { errc <- c.Fetch(set, []imap.FetchItem{imap.FetchUid}, ch) }()
	var uid uint32
	for m := range ch {
		uid = max(uid, m.Uid)
	}
	return uid, <-errc
}

// olderUIDs finds up to size UIDs below below, newest first, widening the UID range it asks for
// until it has a page or reaches UID 1. exhausted says nothing older is left after them.
func olderUIDs(c *client.Client, below uint32, size int) ([]uint32, bool, error) {
	var found []uint32
	hi := below - 1
	span := uint32(size * 2)
	for range historyProbes {
		lo := uint32(1)
		if hi > span {
			lo = hi - span + 1
		}
		set := new(imap.SeqSet)
		set.AddRange(lo, hi)
		ch := make(chan *imap.Message, 64)
		errc := make(chan error, 1)
		go func() { errc <- c.UidFetch(set, []imap.FetchItem{imap.FetchUid}, ch) }()
		for m := range ch {
			// A server answers a range above its last UID with its newest message: keep only the range.
			if m.Uid >= lo && m.Uid <= hi {
				found = append(found, m.Uid)
			}
		}
		if err := <-errc; err != nil {
			return nil, false, fmt.Errorf("fetch uids: %w", err)
		}
		if len(found) >= size || lo == 1 {
			slices.Sort(found)
			found = slices.Compact(found)
			slices.Reverse(found)
			if len(found) > size {
				return found[:size], false, nil
			}
			return found, lo == 1, nil
		}
		hi = lo - 1
		span = min(span*4, 1<<30)
	}
	slices.Sort(found)
	found = slices.Compact(found)
	slices.Reverse(found)
	if len(found) > size {
		found = found[:size]
	}
	return found, false, nil
}

// fetchHistory fetches the history headers of uids and turns them into counted messages. oldest is
// the oldest Date among them (Unix ms).
func (a *Account) fetchHistory(ctx context.Context, c *client.Client, uids []uint32) ([]store.MailHeader, int64, error) {
	set := new(imap.SeqSet)
	set.AddNum(uids...)
	ch := make(chan *imap.Message, 64)
	errc := make(chan error, 1)
	go func() {
		errc <- c.UidFetch(set, []imap.FetchItem{imap.FetchUid, imap.FetchInternalDate, historySection.FetchItem()}, ch)
	}()
	type fetched struct {
		header mail.Header
		date   time.Time
		ok     bool
	}
	var msgs []fetched
	for m := range ch {
		f := fetched{date: m.InternalDate}
		if body := m.GetBody(historySection); body != nil {
			if h, err := textproto.ReadHeader(bufio.NewReader(body)); err == nil {
				f.header, f.ok = mail.Header{Header: message.Header{Header: h}}, true
			}
		}
		msgs = append(msgs, f)
	}
	if err := <-errc; err != nil {
		return nil, 0, fmt.Errorf("fetch headers: %w", err)
	}
	cache := identityCache{}
	out := make([]store.MailHeader, 0, len(msgs))
	var oldest int64
	for _, f := range msgs {
		if !f.ok {
			continue
		}
		h, err := a.historyHeader(ctx, cache, f.header, f.date)
		if err != nil {
			return nil, 0, err
		}
		if h.TS > 0 && (oldest == 0 || h.TS < oldest) {
			oldest = h.TS
		}
		out = append(out, h)
	}
	return out, oldest, nil
}

// IsBulkHeader reports whether headers mark bulk mail for the history pass (data-model.md "Email
// correspondents"): List-Unsubscribe or List-Id, or Precedence bulk, list or junk.
func IsBulkHeader(h mail.Header) bool {
	if h.Get("List-Unsubscribe") != "" || h.Get("List-Id") != "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(h.Get("Precedence"))) {
	case "bulk", "list", "junk":
		return true
	}
	return false
}

// historyHeader is one message's counted headers, with identities for its addresses.
func (a *Account) historyHeader(ctx context.Context, cache identityCache, h mail.Header, internal time.Time) (store.MailHeader, error) {
	from, to, cc := addressList(h, "From"), addressList(h, "To"), addressList(h, "Cc")
	out := store.MailHeader{}
	if d, err := h.Date(); err == nil && !d.IsZero() {
		out.TS = d.UnixMilli()
	} else if !internal.IsZero() {
		out.TS = internal.UnixMilli()
	}
	out.Key, _ = h.MessageID()
	if out.Key == "" {
		// No Message-ID: the addresses and date stand in for it.
		var parts []string
		for _, list := range [][]Address{from, to, cc} {
			for _, ad := range list {
				parts = append(parts, people.NormalizeEmail(ad.Addr))
			}
			parts = append(parts, "|")
		}
		out.Key = "no-id:" + strings.Join(parts, ",") + fmt.Sprint(out.TS)
	}
	addresses := map[string]bool{}
	for _, list := range [][]Address{from, to, cc} {
		for _, ad := range list {
			if n := people.NormalizeEmail(ad.Addr); n != "" {
				addresses[n] = true
			}
		}
	}
	if IsBulkHeader(h) || len(addresses) > store.MailMaxAddresses || len(addresses) == 0 {
		out.Skip = true
		return out, nil
	}
	out.FromMe = len(from) > 0 && a.isMe(from[0].Addr)
	add := func(ad Address) (int64, error) {
		if a.isMe(ad.Addr) {
			return 0, nil
		}
		id, err := a.identity(ctx, cache, ad)
		if err == nil && id != 0 {
			out.Others = append(out.Others, id)
		}
		return id, err
	}
	for i, ad := range from {
		id, err := add(ad)
		if err != nil {
			return out, err
		}
		if i == 0 && !out.FromMe {
			out.Sender = id
		}
	}
	for _, list := range [][]Address{to, cc} {
		for _, ad := range list {
			id, err := add(ad)
			if err != nil {
				return out, err
			}
			if out.FromMe && id != 0 {
				out.Recipients = append(out.Recipients, id)
			}
		}
	}
	return out, nil
}
