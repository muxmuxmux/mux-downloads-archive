package gmail

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"

	"most/core/dedup"
	"most/core/people"
	"most/core/store"
)

// Payload is the JSON payload of an email item (data-model.md, Item).
type Payload struct {
	MessageID   string       `json:"message_id"`
	GmMsgID     string       `json:"gm_msgid,omitempty"`
	GmThrID     string       `json:"gm_thrid,omitempty"`
	UID         uint32       `json:"uid,omitempty"`
	UIDValidity uint32       `json:"uid_validity,omitempty"`
	Subject     string       `json:"subject"`
	From        Address      `json:"from"`
	To          []Address    `json:"to,omitempty"`
	Cc          []Address    `json:"cc,omitempty"`
	ReplyTo     []Address    `json:"reply_to,omitempty"`
	InReplyTo   string       `json:"in_reply_to,omitempty"`
	References  []string     `json:"references,omitempty"`
	Text        string       `json:"text"`
	Quoted      string       `json:"quoted,omitempty"`
	HasHTML     bool         `json:"has_html,omitempty"`
	RemoteImgs  bool         `json:"remote_images,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
	Calendar    bool         `json:"calendar,omitempty"`
	Seen        bool         `json:"seen"`
	Starred     bool         `json:"starred,omitempty"`
	Labels      []string     `json:"labels,omitempty"`
	Truncated   bool         `json:"truncated,omitempty"`
	// CompactMIME means the cached MIME is a bounded rendering preview. Its internal part
	// numbering never identifies downloadable attachments.
	CompactMIME      bool              `json:"compact_mime,omitempty"`
	AttachmentSource *AttachmentSource `json:"attachment_source,omitempty"`

	// Auth is the topmost Authentication-Results header's verdict (email.md "Authentication").
	Auth *AuthResult `json:"auth,omitempty"`
	// AutoReply marks a received automatic reply, which never notifies (email.md "Auto-replies
	// and out of office").
	AutoReply bool `json:"auto_reply,omitempty"`
	// Bulk is the per-message header classification used by Graph and correspondence counts.
	Bulk bool `json:"bulk,omitempty"`
	// Unreadable marks the placeholder of a quarantined message, and RawSize is that message's
	// size on the server (email.md, Messages that fail to store).
	Unreadable bool  `json:"unreadable,omitempty"`
	RawSize    int64 `json:"raw_size,omitempty"`
	// ViewHeights are the rendered heights the app measured, by part ("main" or "quoted") and
	// remote-image choice, so a reopened thread lays out at once (email.md, Rendering).
	ViewHeights map[string]ViewHeight `json:"view_heights,omitempty"`
}

// ViewHeight is one measured rendering, in dp at a given width, with the zoom in percent that
// fitted the email to that width (0 or 100 when it fitted as is).
type ViewHeight struct {
	Width  int `json:"w"`
	Height int `json:"h"`
	Zoom   int `json:"z,omitempty"`
}

// DecodePayload reads an email item's payload.
func DecodePayload(raw json.RawMessage) (*Payload, error) {
	var p Payload
	if len(raw) == 0 {
		return &p, nil
	}
	err := json.Unmarshal(raw, &p)
	return &p, err
}

// meta is what the first fetch pass learns about a message.
type meta struct {
	uid       uint32
	seq       uint32
	flags     []string
	labels    []string
	thrid     string
	msgid     string
	size      uint32
	date      time.Time
	messageID string
	// sentCopy marks a message read from Outlook's Sent Items: stored without a UID, as only the
	// Inbox's UIDs are acted on (email.md, Outlook).
	sentCopy bool
	mailbox  string
}

var msgIDSection = &imap.BodySectionName{
	BodyPartName: imap.BodyPartName{Specifier: imap.HeaderSpecifier, Fields: []string{"MESSAGE-ID"}},
	Peek:         true,
}

var metaItems = []imap.FetchItem{
	imap.FetchUid, imap.FetchFlags, imap.FetchInternalDate, imap.FetchRFC822Size,
	"X-GM-THRID", "X-GM-MSGID", "X-GM-LABELS", msgIDSection.FetchItem(),
}

// plainMetaItems are the first pass without Gmail's extensions: threads come from the parsed
// message's own headers when it is stored (email.md, Outlook, Threads).
var plainMetaItems = []imap.FetchItem{
	imap.FetchUid, imap.FetchFlags, imap.FetchInternalDate, imap.FetchRFC822Size, msgIDSection.FetchItem(),
}

// metaFetch is the first fetch pass of an account's service, and what its messages are labelled
// with when the service has no labels (the mailbox they were read from).
type metaFetch struct {
	gmail bool
	label string
}

func (a *Account) metaFetch(label string) metaFetch {
	return metaFetch{gmail: a.opts.Provider.GmailExtensions, label: label}
}

func (a *Account) convNativeID(thrid string) string { return a.opts.AccountID + "/thread/" + thrid }

func (a *Account) itemNativeID(messageID, gmMsgID string) string {
	if messageID == "" {
		messageID = "gm-" + gmMsgID
	}
	return a.opts.AccountID + "/msg/" + messageID
}

func (a *Account) incomingNativeID(m *meta, messageID string, validity uint32) string {
	switch a.opts.Provider.Network {
	case POP3Network:
		return a.opts.AccountID + "/msg/" + m.msgid
	case IMAPNetwork:
		if messageID == "" {
			folder := "inbox"
			if m.sentCopy {
				folder = "sent"
			}
			return fmt.Sprintf("%s/msg/imap-%s-%d-%d", a.opts.AccountID, folder, validity, m.uid)
		}
	}
	return a.itemNativeID(messageID, m.msgid)
}

func rawString(v interface{}) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case imap.RawString:
		return string(v)
	case uint32:
		return strconv.FormatUint(uint64(v), 10)
	default:
		return fmt.Sprint(v)
	}
}

func rawList(v interface{}) []string {
	list, _ := v.([]interface{})
	out := make([]string, 0, len(list))
	for _, x := range list {
		if s := rawString(x); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func toMeta(m *imap.Message, mf metaFetch) *meta {
	out := &meta{uid: m.Uid, seq: m.SeqNum, flags: m.Flags, size: m.Size, date: m.InternalDate}
	if mf.gmail {
		out.thrid = rawString(m.Items["X-GM-THRID"])
		out.msgid = rawString(m.Items["X-GM-MSGID"])
		out.labels = rawList(m.Items["X-GM-LABELS"])
	} else {
		// No thread IDs or labels: label by the mailbox it was read from.
		out.msgid = "uid" + strconv.FormatUint(uint64(m.Uid), 10)
		if mf.label != "" {
			out.labels = []string{mf.label}
		}
	}
	if body := m.GetBody(msgIDSection); body != nil {
		if h, err := textproto.ReadHeader(bufio.NewReader(body)); err == nil {
			mh := mail.Header{Header: message.Header{Header: h}}
			out.messageID, _ = mh.MessageID()
		}
	}
	return out
}

func fetchMeta(c *client.Client, mf metaFetch, byUID bool, set *imap.SeqSet) ([]*meta, error) {
	items := metaItems
	if !mf.gmail {
		items = plainMetaItems
	}
	ch := make(chan *imap.Message, 32)
	errc := make(chan error, 1)
	go func() {
		if byUID {
			errc <- c.UidFetch(set, items, ch)
		} else {
			errc <- c.Fetch(set, items, ch)
		}
	}()
	var out []*meta
	for m := range ch {
		out = append(out, toMeta(m, mf))
	}
	if err := <-errc; err != nil {
		return nil, fmt.Errorf("fetch: %w", err)
	}
	return out, nil
}

func hasFlag(list []string, flag string) bool {
	for _, f := range list {
		if f == flag {
			return true
		}
	}
	return false
}

// sync fetches new messages and, on a full pass, refreshes the flags and labels of recent ones.
func (a *Account) sync(ctx context.Context, c *client.Client, full bool) error {
	st := a.opts.Store
	mb := c.Mailbox()
	if mb == nil {
		return fmt.Errorf("no mailbox selected")
	}
	a.mu.Lock()
	a.uidValidity = mb.UidValidity
	a.newMail = false
	expunged := a.expunged
	a.expunged = false
	seqs := a.flagSeqs
	a.flagSeqs = nil
	a.mu.Unlock()

	validity, err := st.SourceState(ctx, a.opts.AccountID, "uidvalidity")
	if err != nil {
		return err
	}
	lastRaw, err := st.SourceState(ctx, a.opts.AccountID, "last_uid")
	if err != nil {
		return err
	}
	last, _ := strconv.ParseUint(lastRaw, 10, 32)
	if validity != strconv.FormatUint(uint64(mb.UidValidity), 10) {
		if a.opts.Provider.Network == IMAPNetwork && mb.UidValidity == 0 {
			return errors.New("the IMAP server did not provide UIDVALIDITY")
		}
		// The server renumbered the mailbox: start over; messages already stored are matched by
		// Message-ID and only get their new UIDs.
		last = 0
		if err = st.SetSourceState(ctx, a.opts.AccountID, "last_uid", ""); err != nil {
			return err
		}
		if err = st.SetSourceState(ctx, a.opts.AccountID, "uidvalidity", strconv.FormatUint(uint64(mb.UidValidity), 10)); err != nil {
			return err
		}
		lastRaw = ""
	}
	initial := last == 0
	if a.opts.Provider.Network == IMAPNetwork {
		initial = lastRaw == ""
	}
	var metas []*meta
	if initial {
		if mb.Messages > 0 {
			from := uint32(1)
			if mb.Messages > initialMessages {
				from = mb.Messages - initialMessages + 1
			}
			set := new(imap.SeqSet)
			set.AddRange(from, mb.Messages)
			if metas, err = fetchMeta(c, a.metaFetch(inboxLabel), false, set); err != nil {
				return err
			}
		}
	} else if mb.Messages > 0 || a.opts.Provider.Network != IMAPNetwork {
		set := new(imap.SeqSet)
		set.AddRange(uint32(last)+1, 0)
		if metas, err = fetchMeta(c, a.metaFetch(inboxLabel), true, set); err != nil {
			return err
		}
	}
	retry, err := a.loadRetry(ctx, "mail_retry", mb.UidValidity)
	if err != nil {
		return err
	}
	var fresh []*meta
	var tried []uint32
	fetched := map[uint32]bool{}
	maxUID := uint32(last)
	for _, m := range metas {
		if m.uid == 0 || (!initial && m.uid <= uint32(last)) {
			continue
		}
		maxUID = max(maxUID, m.uid)
		fetched[m.uid] = true
		tried = append(tried, m.uid)
		if hasFlag(m.flags, imap.DraftFlag) || hasFlag(m.labels, `\Draft`) {
			continue // drafts sync through the Drafts mailbox (email.md, Drafts), never as emails
		}
		fresh = append(fresh, m)
	}
	// Messages an earlier pass could not store are fetched again once their backoff has passed
	// (email.md, Messages that fail to store).
	now := time.Now()
	due, retried, err := a.retryMetas(c, retry, now, inboxLabel, fetched)
	if err != nil {
		return err
	}
	tried = append(tried, due...)
	fresh = append(fresh, retried...)
	touched := map[int64]bool{}
	if len(fresh) > 0 {
		if initial {
			a.setState(ctx, "BACKFILLING", "")
		}
		failures, err := a.storeNew(ctx, c, fresh, initial, mb.UidValidity, touched, retry.attempts())
		if err != nil {
			return err
		}
		a.warnFailures(failures)
		retry.record(tried, failures, now)
	} else {
		retry.record(tried, nil, now)
	}
	// The retry list is saved before the checkpoint moves past the messages on it.
	if err = a.saveRetry(ctx, retry); err != nil {
		return err
	}
	a.retryAt = retry.next()
	if maxUID > uint32(last) || (initial && a.opts.Provider.Network == IMAPNetwork) {
		if err = st.SetSourceState(ctx, a.opts.AccountID, "last_uid", strconv.FormatUint(uint64(maxUID), 10)); err != nil {
			return err
		}
	}
	if !initial {
		// Flags of the messages just stored are current; refresh the older ones.
		if full {
			if err = a.refreshRecentFlags(ctx, c, mb.UidValidity, touched); err != nil {
				return err
			}
			if time.Since(a.lastAllFlags) > allFlagsRefresh {
				if err = a.refreshAllFlags(ctx, c, mb.UidValidity, touched); err != nil {
					return err
				}
				a.lastAllFlags = time.Now()
			}
		} else if len(seqs) > 0 {
			set := new(imap.SeqSet)
			for _, s := range seqs {
				if s <= mb.Messages {
					set.AddNum(s)
				}
			}
			if !set.Empty() {
				ms, err := fetchMeta(c, a.metaFetch(inboxLabel), false, set)
				if err != nil {
					return err
				}
				if err = a.applyFlags(ctx, ms, mb.UidValidity, touched); err != nil {
					return err
				}
			}
		}
	}
	if !initial && (full || expunged) {
		if err = a.removeExpunged(ctx, c, mb.UidValidity, touched); err != nil {
			return err
		}
	}
	return a.finishConversations(ctx, touched)
}

type readFlags struct {
	marked  map[string]string
	pending map[[2]uint32]bool
}

// localReadFlags is sampled while itemMu is held. A fetched snapshot can predate the actions
// this session has yet to submit. A saved unread anchor also survives reconnections.
func (a *Account) localReadFlags(ctx context.Context) (readFlags, error) {
	marked, err := a.opts.Store.Prefs(ctx, store.UnreadFromScope)
	pending := map[[2]uint32]bool{}
	a.mu.Lock()
	for _, ops := range [][]op{a.inFlight, a.pending} {
		for _, o := range ops {
			if o.what == "read" || o.what == "unread" {
				for _, uid := range o.uids {
					pending[[2]uint32{o.validity, uid}] = o.what == "read"
				}
			}
		}
	}
	a.mu.Unlock()
	return readFlags{marked, pending}, err
}

func (f readFlags) seen(it *store.Item, validity, uid uint32, remote bool) bool {
	if f.marked[strconv.FormatInt(it.ConversationID, 10)] == it.NativeID {
		return false
	}
	if seen, ok := f.pending[[2]uint32{validity, uid}]; ok {
		return seen
	}
	return remote
}

// refreshAllFlags refreshes the flags and labels of every stored message by UID, so messages older
// than the 30-day window never keep a stale read state (email.md, First sync).
func (a *Account) refreshAllFlags(ctx context.Context, c *client.Client, validity uint32, touched map[int64]bool) error {
	st := a.opts.Store
	rows, err := st.DB.QueryContext(ctx, `SELECT id, CAST(json_extract(payload, '$.uid') AS INTEGER) FROM most_item
		WHERE account_id = ? AND kind = 'email' AND json_extract(payload, '$.uid_validity') = ? AND json_extract(payload, '$.uid') > 0`,
		a.opts.AccountID, validity)
	if err != nil {
		return err
	}
	byUID := map[uint32]int64{}
	set := new(imap.SeqSet)
	for rows.Next() {
		var id int64
		var uid uint32
		if err = rows.Scan(&id, &uid); err != nil {
			rows.Close()
			return err
		}
		byUID[uid] = id
		set.AddNum(uid)
	}
	rows.Close()
	if len(byUID) == 0 {
		return nil
	}
	ch := make(chan *imap.Message, 64)
	errc := make(chan error, 1)
	gm := a.opts.Provider.GmailExtensions
	go func() {
		items := []imap.FetchItem{imap.FetchUid, imap.FetchFlags}
		if gm {
			items = append(items, "X-GM-LABELS")
		}
		errc <- c.UidFetch(set, items, ch)
	}()
	type got struct {
		uid    uint32
		flags  []string
		labels []string
	}
	var all []got
	for m := range ch {
		labels := []string{inboxLabel} // a message the Inbox still has (email.md, Outlook)
		if gm {
			labels = rawList(m.Items["X-GM-LABELS"])
		}
		all = append(all, got{m.Uid, m.Flags, labels})
	}
	if err = <-errc; err != nil {
		return fmt.Errorf("fetch flags: %w", err)
	}
	a.itemMu.Lock()
	defer a.itemMu.Unlock()
	local, err := a.localReadFlags(ctx)
	if err != nil {
		return err
	}
	for _, g := range all {
		id, ok := byUID[g.uid]
		if !ok {
			continue
		}
		it, err := st.GetItem(ctx, id)
		if err != nil || it == nil {
			continue
		}
		p, err := DecodePayload(it.Payload)
		if err != nil {
			continue
		}
		seen := local.seen(it, validity, g.uid, hasFlag(g.flags, imap.SeenFlag) || it.FromMe)
		starred := hasFlag(g.flags, imap.FlaggedFlag)
		if p.Seen == seen && p.Starred == starred && equalStrings(p.Labels, g.labels) {
			continue
		}
		p.Seen, p.Starred, p.Labels = seen, starred, g.labels
		if err = a.savePayload(ctx, it, p); err != nil {
			return err
		}
		touched[it.ConversationID] = true
	}
	return nil
}

func (a *Account) refreshRecentFlags(ctx context.Context, c *client.Client, validity uint32, touched map[int64]bool) error {
	crit := imap.NewSearchCriteria()
	crit.Since = time.Now().Add(-flagWindow)
	uids, err := c.UidSearch(crit)
	if err != nil {
		return fmt.Errorf("search: %w", err)
	}
	if len(uids) == 0 {
		return nil
	}
	set := new(imap.SeqSet)
	set.AddNum(uids...)
	ms, err := fetchMeta(c, a.metaFetch(inboxLabel), true, set)
	if err != nil {
		return err
	}
	return a.applyFlags(ctx, ms, validity, touched)
}

// applyFlags updates stored items whose \Seen flag, labels or UID changed on the server.
func (a *Account) applyFlags(ctx context.Context, ms []*meta, validity uint32, touched map[int64]bool) error {
	if len(ms) == 0 {
		return nil
	}
	a.itemMu.Lock()
	defer a.itemMu.Unlock()
	local, err := a.localReadFlags(ctx)
	if err != nil {
		return err
	}
	st := a.opts.Store
	for _, m := range ms {
		it, err := st.ItemByNativeID(ctx, a.incomingNativeID(m, m.messageID, validity))
		if err != nil {
			return err
		} else if it == nil || it.AccountID != a.opts.AccountID {
			continue
		}
		p, err := DecodePayload(it.Payload)
		if err != nil {
			continue
		}
		confirmed, err := a.confirmSentCopy(ctx, it, p, m)
		if err != nil {
			return err
		}
		if confirmed {
			touched[it.ConversationID] = true
		}
		seen := local.seen(it, validity, m.uid, hasFlag(m.flags, imap.SeenFlag))
		starred := hasFlag(m.flags, imap.FlaggedFlag)
		if p.Seen == seen && p.Starred == starred && equalStrings(p.Labels, m.labels) && p.UID == m.uid && p.UIDValidity == validity {
			continue
		}
		p.Seen, p.Starred, p.Labels, p.UID, p.UIDValidity = seen, starred, m.labels, m.uid, validity
		if err = a.savePayload(ctx, it, p); err != nil {
			return err
		}
		touched[it.ConversationID] = true
	}
	return nil
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (a *Account) savePayload(ctx context.Context, it *store.Item, p *Payload) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err = a.opts.Store.SetItemPayload(ctx, it.ID, raw); err != nil {
		return err
	}
	it.Payload = raw
	if a.opts.Sink != nil {
		a.opts.Sink.ItemChanged(ctx, it.ConversationID, it.NativeID)
	}
	return nil
}

// storeNew downloads and stores messages not stored yet; ones already stored (a reply sent from
// most, or a renumbered mailbox) only get their server fields. A message that cannot be stored never
// stops the others: an unreadable one, or one on its last attempt (attempts counts the earlier
// failures by UID), is quarantined, and the rest are returned to be retried (email.md, Messages
// that fail to store). The error is a connection or context failure.
func (a *Account) storeNew(ctx context.Context, c *client.Client, ms []*meta, initial bool, validity uint32, touched map[int64]bool, attempts map[uint32]int) ([]storeFailure, error) {
	st := a.opts.Store
	var small, selective, known []*meta
	for _, m := range ms {
		m.mailbox = c.Mailbox().Name
		it, err := st.ItemByNativeID(ctx, a.incomingNativeID(m, m.messageID, validity))
		if err != nil {
			return nil, err
		}
		switch {
		case it != nil:
			known = append(known, m)
		case m.size == 0 || m.size > maxOriginalWire:
			selective = append(selective, m)
		default:
			small = append(small, m)
		}
	}
	if err := a.applyKnown(ctx, known, validity, touched); err != nil {
		return nil, err
	}
	// Within each fetch mode, preserve the order of native arrivals.
	sort.Slice(small, func(i, j int) bool { return small[i].uid < small[j].uid })
	var failures []storeFailure
	fail := func(m *meta, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		class := failureClass(err)
		if permanentFailure(class) || attempts[m.uid]+1 >= maxStoreAttempts {
			qerr := a.quarantine(ctx, m, validity, touched)
			if qerr == nil {
				return nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			class = failStore
		}
		failures = append(failures, storeFailure{uid: m.uid, class: class})
		return nil
	}
	save := func(m *meta, raw []byte, compact *compactMessage) error {
		var convID int64
		var err error
		if compact == nil {
			convID, err = a.storeMessage(ctx, m, raw, false, initial, validity)
		} else {
			convID, err = a.storeCompactMessage(ctx, m, compact, initial, validity)
		}
		if err != nil {
			return fail(m, err)
		}
		if convID != 0 {
			touched[convID] = true
		}
		return nil
	}
	for start := 0; start < len(small); start += bodyBatch {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch := small[start:min(start+bodyBatch, len(small))]
		byUID := map[uint32][]byte{}
		requested := map[uint32]bool{}
		set := new(imap.SeqSet)
		for _, m := range batch {
			requested[m.uid] = true
			set.AddNum(m.uid)
		}
		whole := bodyPrefix(imap.BodyPartName{}, maxOriginalWire+1)
		ch := make(chan *imap.Message, bodyBatch)
		errc := make(chan error, 1)
		go func() { errc <- c.UidFetch(set, []imap.FetchItem{imap.FetchUid, whole.FetchItem()}, ch) }()
		var readErr error
		for msg := range ch {
			literal := msg.GetBody(whole)
			if requested[msg.Uid] && literal != nil {
				raw, err := io.ReadAll(io.LimitReader(literal, maxOriginalWire+1))
				if err != nil {
					readErr = err
				} else {
					byUID[msg.Uid] = raw
				}
			}
		}
		if err := errors.Join(<-errc, readErr); err != nil {
			return nil, fmt.Errorf("fetch bodies: %w", err)
		}
		for _, m := range batch {
			raw, ok := byUID[m.uid]
			// A body the server left out is fetched again on its own, like a large message.
			if !ok || len(raw) > maxOriginalWire || len(raw) < int(m.size) {
				selective = append(selective, m)
				continue
			}
			if err := save(m, raw, nil); err != nil {
				return nil, err
			}
		}
	}
	sort.Slice(selective, func(i, j int) bool { return selective[i].uid < selective[j].uid })
	for _, m := range selective {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		preview, err := fetchCompactMessage(c, m.uid)
		var unreadableErr *unreadableError
		switch {
		case errors.As(err, &unreadableErr):
			err = fail(m, err)
		case err != nil:
			return nil, fmt.Errorf("fetch email preview: %w", err)
		case preview == nil:
			err = fail(m, errMissingBody)
		default:
			err = save(m, nil, preview)
		}
		if err != nil {
			return nil, err
		}
	}
	return failures, nil
}

func (a *Account) applyKnown(ctx context.Context, ms []*meta, validity uint32, touched map[int64]bool) error {
	if len(ms) == 0 {
		return nil
	}
	a.itemMu.Lock()
	defer a.itemMu.Unlock()
	local, err := a.localReadFlags(ctx)
	if err != nil {
		return err
	}
	st := a.opts.Store
	for _, m := range ms {
		it, err := st.ItemByNativeID(ctx, a.incomingNativeID(m, m.messageID, validity))
		if err != nil || it == nil {
			continue
		}
		p, err := DecodePayload(it.Payload)
		if err != nil {
			continue
		}
		a.reconcileCalendarReply(ctx, m, p.From.Addr, p.MessageID)
		gm := a.opts.Provider.GmailExtensions
		if gm && m.thrid != "" && p.GmThrID != m.thrid {
			// A new email sent from most: it leaves its provisional conversation for the Gmail
			// thread (email.md, New email).
			if err = a.moveToThread(ctx, it, m.thrid, touched); err != nil {
				return err
			}
		}
		switch {
		case m.sentCopy:
			// Outlook's copy in Sent Items of a message already stored: nothing of it is acted on.
		case gm:
			p.UID, p.UIDValidity, p.GmMsgID, p.GmThrID = m.uid, validity, m.msgid, m.thrid
		default:
			p.UID, p.UIDValidity = m.uid, validity
		}
		if !m.sentCopy {
			p.Seen = local.seen(it, validity, m.uid, hasFlag(m.flags, imap.SeenFlag) || it.FromMe)
			p.Starred = hasFlag(m.flags, imap.FlaggedFlag)
			p.Labels = m.labels
			if err = a.savePayload(ctx, it, p); err != nil {
				return err
			}
		}
		if _, err := a.confirmSentCopy(ctx, it, p, m); err != nil {
			return err
		}
		touched[it.ConversationID] = true
	}
	return nil
}

// confirmSentCopy uses only provider Sent evidence for the exact local outgoing item.
func (a *Account) confirmSentCopy(ctx context.Context, it *store.Item, p *Payload, m *meta) (bool, error) {
	if !it.FromMe || it.Kind != "email" || it.AccountID != a.opts.AccountID || p.MessageID == "" ||
		m.messageID != p.MessageID || hasFlag(m.flags, imap.DraftFlag) || hasFlag(m.labels, `\Draft`) ||
		!(m.sentCopy || a.opts.Provider.GmailExtensions && hasFlag(m.labels, `\Sent`)) {
		return false, nil
	}
	switch it.SendStatus {
	case "pending", "failed", "uncertain":
	default:
		return false, nil
	}
	convID, err := a.opts.Store.SetItemSendStatus(ctx, it.NativeID, "sent", "")
	if err != nil {
		return false, err
	}
	if convID != 0 && a.opts.Sink != nil {
		a.opts.Sink.ItemChanged(ctx, convID, it.NativeID)
	}
	return convID != 0, nil
}

func (a *Account) moveToThread(ctx context.Context, it *store.Item, thrid string, touched map[int64]bool) error {
	st := a.opts.Store
	convID, created, err := st.EnsureConversation(ctx, a.convNativeID(thrid), a.opts.AccountID, "email_thread")
	if err != nil {
		return err
	}
	if convID == it.ConversationID {
		return nil
	}
	if created {
		if old, err := st.GetConversation(ctx, it.ConversationID); err == nil && old != nil {
			_ = st.SetConversationTitle(ctx, convID, old.Title)
		}
	}
	if err = st.MoveItem(ctx, it.ID, convID); err != nil {
		return err
	}
	touched[it.ConversationID] = true
	touched[convID] = true
	it.ConversationID = convID
	st.MarkThreadsDirty()
	return nil
}

type identityCache map[string]int64

// identity returns the gmail identity of an address (email.md, Participants), creating it with its
// email key.
func (a *Account) identity(ctx context.Context, cache identityCache, addr Address) (int64, error) {
	norm := people.NormalizeEmail(addr.Addr)
	if norm == "" || people.IsGitHubSystemAddress(norm) {
		// A GitHub repository, reason or notification address is the thread, not a person
		// (github.md "GitHub addresses are not people").
		return 0, nil
	}
	if id, ok := cache[norm]; ok {
		return id, nil
	}
	st := a.opts.Store
	id, _, err := st.EnsureIdentity(ctx, a.opts.Provider.Network, norm, "")
	if err != nil {
		return 0, err
	}
	if name := addr.Name; name != "" && people.NormalizeEmail(name) == "" {
		if ident, err := st.GetIdentity(ctx, id); err == nil && ident != nil && ident.DisplayName == "" {
			if err = st.SetIdentityName(ctx, id, name); err != nil {
				return 0, err
			}
		}
	}
	if err = st.AddIdentityKey(ctx, id, "email", norm); err != nil {
		return 0, err
	}
	cache[norm] = id
	return id, nil
}

func (a *Account) isMe(addr string) bool {
	return addr != "" && people.MatchEmail(addr) == people.MatchEmail(a.opts.Address)
}

// storeMessage parses and stores one message as an email item in its thread's conversation.
func (a *Account) storeMessage(ctx context.Context, m *meta, raw []byte, truncated, initial bool, validity uint32) (int64, error) {
	parsed, err := Parse(raw)
	if err != nil {
		return 0, unreadable(failParse, err)
	}
	return a.storeParsedMessage(ctx, m, parsed, raw, truncated, initial, false, validity)
}

func (a *Account) storeCompactMessage(ctx context.Context, m *meta, preview *compactMessage, initial bool, validity uint32) (int64, error) {
	parsed, err := parseMIME(preview.raw)
	if err != nil {
		return 0, unreadable(failParse, err)
	}
	parsed.Attachments = preview.attachments
	return a.storeParsedMessage(ctx, m, parsed, preview.raw, preview.truncated, initial, true, validity)
}

func (a *Account) storeParsedMessage(ctx context.Context, m *meta, parsed *Parsed, raw []byte, truncated, initial, compact bool, validity uint32) (int64, error) {
	st := a.opts.Store
	var err error
	if parsed.MessageID == "" {
		parsed.MessageID = m.messageID
	}
	gm := a.opts.Provider.GmailExtensions
	thrid := m.thrid
	if !gm {
		thrid = threadKey(parsed.References, parsed.InReplyTo, parsed.MessageID)
	}
	if IsGenericMailNetwork(a.opts.Provider.Network) && len(parsed.References) == 0 && parsed.InReplyTo == "" {
		if fallback := subjectThreadKey(parsed); fallback != "" {
			thrid = fallback
		}
	}
	if thrid == "" {
		thrid = "msg-" + m.msgid
		if a.opts.Provider.Network == IMAPNetwork {
			thrid = fmt.Sprintf("imap-%t-%d-%d", m.sentCopy, validity, m.uid)
		}
	}
	var convID int64
	created := false
	if !gm {
		// A message joins the conversation of any stored message it refers to (email.md, Outlook,
		// Threads), which also keeps replies with a new email sent from most.
		convID = a.referredConversation(ctx, append(append([]string(nil), parsed.References...), parsed.InReplyTo))
	}
	if convID == 0 {
		if convID, created, err = st.EnsureConversation(ctx, a.convNativeID(thrid), a.opts.AccountID, "email_thread"); err != nil {
			return 0, err
		}
	}
	uid := m.uid
	nativeID := a.incomingNativeID(m, parsed.MessageID, validity)
	var source *AttachmentSource
	if m.mailbox != "" && m.uid != 0 && validity != 0 {
		source = &AttachmentSource{Mailbox: m.mailbox, UID: m.uid, UIDValidity: validity}
	}
	if m.sentCopy {
		uid, validity = 0, 0
	}
	gmMsgID, gmThrID := m.msgid, m.thrid
	if !gm {
		gmMsgID, gmThrID = "", ""
	}
	title := BaseSubject(parsed.Subject)
	if title == "" {
		title = "(no subject)"
	}
	if created {
		if err = st.SetConversationTitle(ctx, convID, title); err != nil {
			return 0, err
		}
	} else if conv, err := st.GetConversation(ctx, convID); err == nil && conv != nil && conv.Title == "" {
		_ = st.SetConversationTitle(ctx, convID, title)
	}

	text, quoted := Strip(parsed.PlainText, parsed.HTML)
	from := Address{}
	if len(parsed.From) > 0 {
		from = parsed.From[0]
	}
	fromMe := a.isMe(from.Addr) || hasFlag(m.labels, `\Sent`)
	// An address the user marked as their own counts as sent by the user from the start, so it
	// never notifies (email.md "Direction"); most_self_mail lets unmarking restore it.
	markedSelf := false
	if !fromMe {
		if addr := people.NormalizeEmail(from.Addr); addr != "" {
			if markedSelf, err = st.SelfMarked(ctx, a.opts.Provider.Network, addr); err != nil {
				return 0, err
			}
			fromMe = markedSelf
		}
	}
	p := &Payload{
		MessageID: parsed.MessageID, GmMsgID: gmMsgID, GmThrID: gmThrID, UID: uid, UIDValidity: validity,
		Subject: parsed.Subject, From: from, To: parsed.To, Cc: parsed.Cc, ReplyTo: parsed.ReplyTo,
		InReplyTo: parsed.InReplyTo, References: parsed.References, Text: text, Quoted: quoted,
		HasHTML: parsed.HTML != "", RemoteImgs: parsed.RemoteImages, Attachments: parsed.Attachments,
		Calendar: len(parsed.Calendars) > 0, Seen: hasFlag(m.flags, imap.SeenFlag) || fromMe, Starred: hasFlag(m.flags, imap.FlaggedFlag), Labels: m.labels,
		Truncated: truncated, CompactMIME: compact, AttachmentSource: source,
		AutoReply: parsed.AutoReply && !fromMe, Bulk: parsed.Bulk,
	}
	if parsed.Auth.DMARC != "" || parsed.Auth.Domain != "" || parsed.Auth.Server != "" || len(parsed.Auth.DKIM) > 0 {
		a := parsed.Auth
		p.Auth = &a
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return 0, err
	}
	blobRef := ""
	if (!truncated || compact) && a.opts.Blobs != nil {
		// The HTML view reads the original MIME or a compact rendering preview.
		if blobRef, err = a.opts.Blobs.Put(raw); err != nil {
			a.log.Warn().Err(err).Msg("Failed to keep raw email")
			blobRef = ""
		}
	}
	ids := identityCache{}
	senderID, err := a.identity(ctx, ids, from)
	if err != nil {
		return 0, err
	}
	ts := parsed.Date
	if ts.IsZero() || (!m.date.IsZero() && ts.After(m.date.Add(24*time.Hour))) {
		ts = m.date
	}
	if ts.IsZero() {
		ts = time.Now()
	}
	summary := EmailSummary(parsed.Subject, text)
	if summary == "" {
		summary = title
	}
	it := &store.Item{
		AccountID: a.opts.AccountID, ConversationID: convID, Kind: "email",
		NativeID: nativeID, FromMe: fromMe, TS: ts.UnixMilli(),
		Summary: summary, Payload: payload, BlobRef: blobRef,
	}
	if senderID != 0 {
		it.SenderIdentityID = &senderID
	}
	inserted, err := st.InsertItem(ctx, it, false)
	if err != nil {
		return 0, err
	}
	if !inserted {
		return convID, a.applyKnown(ctx, []*meta{m}, validity, map[int64]bool{})
	}
	if markedSelf {
		if err = st.AddSelfMail(ctx, it.NativeID); err != nil {
			return 0, err
		}
	}
	var senderDomain string
	if gm && !fromMe {
		// Gmail's DMARC verdict on the sender (sender-logos.md "Authenticated senders").
		if senderDomain, err = RecordSenderAuth(ctx, st, raw, from.Addr, it.TS); err != nil {
			a.log.Warn().Err(err).Msg("Failed to keep the sender's authentication result")
		}
	}
	for role, list := range map[string][]Address{"to": parsed.To, "cc": parsed.Cc} {
		for _, addr := range list {
			id, err := a.identity(ctx, ids, addr)
			if err != nil {
				return 0, err
			}
			if id != 0 {
				if err = st.AddItemIdentity(ctx, it.ID, id, role); err != nil {
					return 0, err
				}
			}
		}
	}
	st.MarkThreadsDirty()
	if !truncated && !it.FromMe && len(parsed.Calendars) > 0 {
		invites := CalendarInvites(parsed, a.opts.Address, a.opts.Provider.Network)
		if err = st.PutCalendarInvites(ctx, it, invites); err != nil {
			a.log.Warn().Err(err).Msg("Failed to index an email invitation")
		} else if len(invites) > 0 {
			a.notifyCalendarInvitesChanged()
		}
	}
	a.reconcileCalendarReply(ctx, m, from.Addr, parsed.MessageID)
	for _, ics := range parsed.Calendars {
		keys := dedup.KeysFromICS(ics)
		if len(keys) == 0 {
			continue
		}
		var start int64
		if evs := dedup.ParseICS(ics); len(evs) > 0 && !evs[0].Start.IsZero() {
			start = evs[0].Start.UnixMilli()
		}
		if _, err = dedup.Attach(ctx, st, it.ID, title, start, keys); err != nil {
			a.log.Warn().Err(err).Msg("Failed to attach an invitation to its activity")
		}
	}
	if p.AutoReply {
		a.recordOutOfOffice(ctx, from.Addr, parsed.Subject, text, ts)
	}
	if a.opts.Sink != nil {
		a.opts.Sink.ItemAdded(ctx, it, !initial && !p.Seen && !fromMe && !p.AutoReply)
		if receiver, ok := a.opts.Sink.(interface{ AuthenticatedMailArrived(string) }); ok && !initial && senderDomain != "" {
			receiver.AuthenticatedMailArrived(senderDomain)
		}
	}
	return convID, nil
}

// finishConversations recomputes the unread count and archive state of threads that changed
// (email.md: unread is the number of unseen messages; archived when no message is in the Inbox and
// the latest is not the user's own).
func (a *Account) finishConversations(ctx context.Context, touched map[int64]bool) error {
	a.itemMu.Lock()
	defer a.itemMu.Unlock()
	return a.finishConversationsLocked(ctx, touched)
}

func (a *Account) finishConversationsLocked(ctx context.Context, touched map[int64]bool) error {
	st := a.opts.Store
	var hidden map[string]bool
	if IsGenericMailNetwork(a.opts.Provider.Network) && len(touched) > 0 {
		// Messages hidden in mux from Report leave the Inbox here only (email.md, Report an email).
		hidden, _ = hiddenEmails(ctx, st, a.opts.AccountID)
	}
	for convID := range touched {
		items, err := st.ConversationItems(ctx, convID)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			// Every message of the thread was deleted.
			if err = st.DeleteConversation(ctx, convID); err != nil {
				return err
			}
			if a.opts.Sink != nil {
				a.opts.Sink.ConversationRemoved(ctx, convID)
			}
			continue
		}
		if err = st.RefreshConversationActivity(ctx, convID); err != nil {
			return err
		}
		unread, inbox, incoming := 0, false, false
		for _, it := range items {
			if it.Kind != "email" {
				continue
			}
			p, err := DecodePayload(it.Payload)
			if err != nil {
				continue
			}
			if !it.FromMe {
				incoming = true
				if !p.Seen {
					unread++
				}
			}
			if hasFlag(p.Labels, `\Inbox`) && !hidden[it.NativeID] {
				inbox = true
			}
		}
		// A thread of only the user's own messages stays visible (email.md, Archive).
		archived := !inbox && incoming
		if archived {
			// Only Inbox threads count as unread, as in Gmail (email.md, Unread count).
			unread = 0
		}
		if err = st.SetConversationUnreadCount(ctx, convID, unread); err != nil {
			return err
		}
		if err = st.SetConversationArchived(ctx, convID, archived); err != nil {
			return err
		}
		if a.opts.Sink != nil {
			a.opts.Sink.ConversationChanged(ctx, convID)
		}
	}
	return nil
}

// MarkThreadSeen marks a thread's unseen messages read, locally now and on Gmail at the next chance
// (email.md, Read state).
func (a *Account) MarkThreadSeen(ctx context.Context, convID int64) error {
	a.itemMu.Lock()
	defer a.itemMu.Unlock()
	st := a.opts.Store
	items, err := st.ConversationItems(ctx, convID)
	if err != nil {
		return err
	}
	byValidity := map[uint32][]uint32{}
	for _, it := range items {
		if it.Kind != "email" || it.AccountID != a.opts.AccountID {
			continue
		}
		p, err := DecodePayload(it.Payload)
		if err != nil || p.Seen {
			continue
		}
		p.Seen = true
		if err = a.savePayload(ctx, it, p); err != nil {
			return err
		}
		if p.UID != 0 {
			byValidity[p.UIDValidity] = append(byValidity[p.UIDValidity], p.UID)
		}
	}
	if err = st.ReadConversation(ctx, convID); err != nil {
		return err
	}
	for validity, uids := range byValidity {
		a.queue(storeOp("read", true, "FLAGS.SILENT", imap.SeenFlag), uids, validity)
	}
	if len(byValidity) > 0 {
		a.Kick()
	}
	return nil
}
