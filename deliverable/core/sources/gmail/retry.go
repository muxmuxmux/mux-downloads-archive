package gmail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"

	"most/core/store"
)

// Failure classes of a message that could not be stored (email.md, Messages that fail to store).
// Parse and oversized failures are permanent; the others are retried.
const (
	failParse     = "parse"
	failOversized = "oversized"
	failMissing   = "missing"
	failStore     = "store"
)

const (
	// maxStoreAttempts bounds the retries of one message before it is quarantined.
	maxStoreAttempts = 5
	maxRetryDelay    = time.Hour
	unreadableTitle  = "Unreadable message"
	unreadableConv   = "Unreadable messages"
)

// retryBackoff is the delay after a message's first failure; each later failure waits four times
// longer, up to maxRetryDelay. Tests set it to zero.
var retryBackoff = time.Minute

// unreadableError is a message that can never be read: retrying it cannot succeed.
type unreadableError struct {
	class string
	err   error
}

func (e *unreadableError) Error() string { return e.class + ": " + e.err.Error() }
func (e *unreadableError) Unwrap() error { return e.err }

func unreadable(class string, err error) error { return &unreadableError{class: class, err: err} }

var errMissingBody = errors.New("the server returned no body for the message")

func failureClass(err error) string {
	var u *unreadableError
	if errors.As(err, &u) {
		return u.class
	}
	if errors.Is(err, errMissingBody) {
		return failMissing
	}
	return failStore
}

func permanentFailure(class string) bool { return class == failParse || class == failOversized }

// storeFailure is a message storeNew neither stored nor quarantined in this pass.
type storeFailure struct {
	uid   uint32
	class string
}

// retryEntry is one message on a mailbox's retry list.
type retryEntry struct {
	Attempts int    `json:"attempts"`
	Next     int64  `json:"next"`
	Class    string `json:"class"`
}

// mailRetry is a mailbox's retry list, valid for one UIDVALIDITY. It is kept in source state.
type mailRetry struct {
	Validity uint32                 `json:"validity"`
	UIDs     map[uint32]*retryEntry `json:"uids,omitempty"`
	key      string
	changed  bool
}

func (a *Account) loadRetry(ctx context.Context, key string, validity uint32) (*mailRetry, error) {
	r := &mailRetry{}
	found, err := a.opts.Store.SourceStateJSON(ctx, a.opts.AccountID, key, r)
	if err != nil {
		return nil, err
	}
	r.key = key
	if r.Validity != validity {
		// A renumbered mailbox: its old UIDs mean nothing now.
		r.changed = found && len(r.UIDs) > 0
		r.Validity, r.UIDs = validity, nil
	}
	if r.UIDs == nil {
		r.UIDs = map[uint32]*retryEntry{}
	}
	return r, nil
}

// due lists the UIDs whose backoff has passed.
func (r *mailRetry) due(now time.Time) []uint32 {
	var out []uint32
	for uid, e := range r.UIDs {
		if e.Next <= now.UnixMilli() {
			out = append(out, uid)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// attempts reports the failed attempts so far, by UID.
func (r *mailRetry) attempts() map[uint32]int {
	out := make(map[uint32]int, len(r.UIDs))
	for uid, e := range r.UIDs {
		out[uid] = e.Attempts
	}
	return out
}

// next is when the earliest message is due again, or zero.
func (r *mailRetry) next() time.Time {
	var at int64
	for _, e := range r.UIDs {
		if at == 0 || e.Next < at {
			at = e.Next
		}
	}
	if at == 0 {
		return time.Time{}
	}
	return time.UnixMilli(at)
}

// record updates the list after a pass that tried the given UIDs: a tried UID that did not fail
// was stored, quarantined or is gone from the server.
func (r *mailRetry) record(tried []uint32, failures []storeFailure, now time.Time) {
	failed := make(map[uint32]string, len(failures))
	for _, f := range failures {
		failed[f.uid] = f.class
	}
	for _, uid := range tried {
		class, ok := failed[uid]
		if !ok {
			if _, had := r.UIDs[uid]; had {
				delete(r.UIDs, uid)
				r.changed = true
			}
			continue
		}
		e := r.UIDs[uid]
		if e == nil {
			e = &retryEntry{}
			r.UIDs[uid] = e
		}
		e.Attempts++
		e.Class = class
		e.Next = now.Add(retryDelay(e.Attempts)).UnixMilli()
		r.changed = true
	}
}

func retryDelay(attempts int) time.Duration {
	d := retryBackoff
	for i := 1; i < attempts && d < maxRetryDelay; i++ {
		d *= 4
	}
	return min(d, maxRetryDelay)
}

func (a *Account) saveRetry(ctx context.Context, r *mailRetry) error {
	if !r.changed {
		return nil
	}
	if err := a.opts.Store.SetSourceStateJSON(ctx, a.opts.AccountID, r.key, r); err != nil {
		return err
	}
	r.changed = false
	return nil
}

// warnFailures logs the messages a pass left for later, by class, without any message content.
func (a *Account) warnFailures(failures []storeFailure) {
	counts := map[string]int{}
	for _, f := range failures {
		counts[f.class]++
	}
	classes := make([]string, 0, len(counts))
	for class := range counts {
		classes = append(classes, class)
	}
	sort.Strings(classes)
	for _, class := range classes {
		a.log.Warn().Int("count", counts[class]).Str("class", class).
			Msg("Emails not stored yet; retrying later")
	}
}

// retryMetas fetches the first-pass data of the retry list's due messages that this pass has not
// fetched already. A due message the server no longer has is resolved by record.
func (a *Account) retryMetas(c *client.Client, r *mailRetry, now time.Time, label string, fetched map[uint32]bool) ([]uint32, []*meta, error) {
	var due []uint32
	set := new(imap.SeqSet)
	for _, uid := range r.due(now) {
		if !fetched[uid] {
			due = append(due, uid)
			set.AddNum(uid)
		}
	}
	if len(due) == 0 {
		return nil, nil, nil
	}
	ms, err := fetchMeta(c, a.metaFetch(label), true, set)
	if err != nil {
		return nil, nil, err
	}
	wanted := map[uint32]bool{}
	for _, uid := range due {
		wanted[uid] = true
	}
	var out []*meta
	for _, m := range ms {
		if wanted[m.uid] && !hasFlag(m.flags, imap.DraftFlag) && !hasFlag(m.labels, `\Draft`) {
			out = append(out, m)
		}
	}
	return due, out, nil
}

// quarantine stores a placeholder for a message that cannot be read, so sync moves past it
// (email.md, Messages that fail to store).
func (a *Account) quarantine(ctx context.Context, m *meta, validity uint32, touched map[int64]bool) error {
	st := a.opts.Store
	mailbox := m.mailbox
	if mailbox == "" {
		mailbox = "INBOX"
	}
	convID, created, err := st.EnsureConversation(ctx, a.convNativeID("unreadable/"+mailbox), a.opts.AccountID, "email_thread")
	if err != nil {
		return err
	}
	if created {
		if err = st.SetConversationTitle(ctx, convID, unreadableConv); err != nil {
			return err
		}
	}
	gm := a.opts.Provider.GmailExtensions
	fromMe := m.sentCopy || hasFlag(m.labels, `\Sent`)
	p := &Payload{
		MessageID: m.messageID, UID: m.uid, UIDValidity: validity,
		Subject: unreadableTitle, Text: fmt.Sprintf("Unreadable message (%s). mux could not read this email.", formatSize(int64(m.size))),
		Seen: hasFlag(m.flags, imap.SeenFlag) || fromMe, Starred: hasFlag(m.flags, imap.FlaggedFlag), Labels: m.labels,
		Unreadable: true, RawSize: int64(m.size),
	}
	if gm {
		p.GmMsgID, p.GmThrID = m.msgid, m.thrid
	}
	if m.sentCopy {
		p.UID, p.UIDValidity = 0, 0
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	ts := m.date
	if ts.IsZero() {
		ts = time.Now()
	}
	it := &store.Item{
		AccountID: a.opts.AccountID, ConversationID: convID, Kind: "email",
		NativeID: a.incomingNativeID(m, m.messageID, validity), FromMe: fromMe, TS: ts.UnixMilli(),
		Summary: unreadableTitle, Payload: payload,
	}
	inserted, err := st.InsertItem(ctx, it, false)
	if err != nil {
		return err
	}
	touched[convID] = true
	a.log.Warn().Uint32("uid", m.uid).Uint32("size", m.size).
		Msg("Quarantined an unreadable email")
	if !inserted {
		return nil
	}
	st.MarkThreadsDirty()
	if a.opts.Sink != nil {
		a.opts.Sink.ItemAdded(ctx, it, false)
	}
	return nil
}

func formatSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}
