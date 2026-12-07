package gmail

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/responses"

	"most/core/people"
	"most/core/sources"
	"most/core/store"
)

// ActionHide hides a POP3 thread in mux only: POP3 has no server folders (email.md, Report an
// email). ActionNotSpam moves an email mux put in Spam or Junk back to the Inbox.
const (
	ActionHide    = "hide"
	ActionNotSpam = "notspam"
)

// Report routes of a generic IMAP account: a move on the server, or the local hide when the server
// has no folder with the RFC 6154 attribute (email.md, Report an email, Generic IMAP).
const (
	RouteServer = "server"
	RouteLocal  = "local"
)

// ReportMailActions are the Report popup's mailbox actions for the provider thread of one email.
type ReportMailActions struct {
	Archive             bool
	Spam                bool
	SpamIncludesArchive bool
	// Hide is the local-only choice of POP3 accounts.
	Hide bool
	// SpamRoute and ArchiveRoute say how a generic IMAP account applies them.
	SpamRoute, ArchiveRoute string
	// ThreadSize is how many stored messages of the provider thread an action covers.
	ThreadSize int
	// Archived means no message of the thread is in the Inbox (or it is hidden in mux).
	Archived bool
}

var ErrReportMailUnconfirmed = errors.New("the mail server did not confirm the change")

type threadMember struct {
	it *store.Item
	p  *Payload
}

// reportThread is the provider thread of an email: messages of the same conversation on the same
// account and, on Gmail, the same X-GM-THRID. Conversations of other providers are built from the
// reply chain (and, without linking headers, the subject with the same participants), so there the
// conversation is the thread (email.md, Report an email, Scope).
func (a *Account) reportThread(ctx context.Context, item *store.Item, payload *Payload) []threadMember {
	items, err := a.opts.Store.ConversationItems(ctx, item.ConversationID)
	if err != nil {
		return []threadMember{{item, payload}}
	}
	gm := a.opts.Provider.GmailExtensions
	var out []threadMember
	for _, it := range items {
		if it.Kind != "email" || it.AccountID != a.opts.AccountID {
			continue
		}
		p, err := DecodePayload(it.Payload)
		if err != nil {
			continue
		}
		if it.ID == item.ID {
			// The caller's reviewed copy of the selected email.
			p = payload
		} else if gm && payload.GmThrID != "" && p.GmThrID != payload.GmThrID {
			continue
		}
		out = append(out, threadMember{it, p})
	}
	if !slices.ContainsFunc(out, func(m threadMember) bool { return m.it.ID == item.ID }) {
		out = append(out, threadMember{item, payload})
	}
	return out
}

func (a *Account) ReportMailActions(ctx context.Context, item *store.Item, payload *Payload) ReportMailActions {
	if item == nil || item.Kind != "email" || item.AccountID != a.opts.AccountID {
		return ReportMailActions{}
	}
	members := a.reportThread(ctx, item, payload)
	out := ReportMailActions{ThreadSize: len(members)}
	a.mu.Lock()
	boxes, validity, state := a.mailboxes, a.uidValidity, a.lastState
	a.mu.Unlock()
	connected := boxes.all != "" && validity != 0 && state == sources.StateConnected+"\x00"
	if IsGenericMailNetwork(a.opts.Provider.Network) {
		hidden, _ := hiddenEmails(ctx, a.opts.Store, a.opts.AccountID)
		inbox, routable := false, false
		for _, m := range members {
			if hasFlag(m.p.Labels, inboxLabel) && !hidden[m.it.NativeID] {
				inbox = true
				routable = routable || m.p.UID != 0 && m.p.UIDValidity == validity
			}
		}
		out.Archived = !inbox
		if a.opts.Provider.Network == POP3Network {
			out.Hide = inbox
			return out
		}
		if !inbox || !connected {
			return out
		}
		route := func(folder string) string {
			if folder == "" {
				return RouteLocal
			}
			if routable {
				return RouteServer
			}
			return ""
		}
		out.ArchiveRoute, out.SpamRoute = route(boxes.archive), route(boxes.junk)
		if item.FromMe {
			out.SpamRoute = ""
		}
		out.Archive, out.Spam = out.ArchiveRoute != "", out.SpamRoute != ""
		return out
	}
	inbox := false
	for _, m := range members {
		if hasFlag(m.p.Labels, inboxLabel) {
			inbox = true
		}
	}
	out.Archived = !inbox
	if !connected {
		return out
	}
	switch a.opts.Provider.Network {
	case Network:
		if payload.UID == 0 || payload.UIDValidity != validity {
			return out
		}
		spam := !item.FromMe && boxes.junk != "" && boxes.move
		out.Archive, out.Spam, out.SpamIncludesArchive = inbox, spam, spam && inbox
	case OutlookProvider.Network:
		routable := false
		for _, m := range members {
			if hasFlag(m.p.Labels, inboxLabel) && m.p.UID != 0 && m.p.UIDValidity == validity {
				routable = true
			}
		}
		out.Archive = routable && boxes.archive != "" && boxes.move
	}
	return out
}

// ApplyReportMailAction confirms one server command for the email's provider thread before updating
// the local messages. The thread leaves the Inbox view at once and returns if the command fails.
// detail says how a generic IMAP account applied it: on the server or hidden in mux.
func (a *Account) ApplyReportMailAction(ctx context.Context, item *store.Item, action string) (applied bool, detail string, err error) {
	payload, err := DecodePayload(item.Payload)
	if err != nil {
		return false, "", errors.New("the stored email is unavailable")
	}
	options := a.ReportMailActions(ctx, item, payload)
	if !(action == ActionArchive && options.Archive) && !(action == ActionSpam && options.Spam) &&
		!(action == ActionHide && options.Hide) {
		return false, "", errors.New("this email action is no longer available")
	}
	members := a.reportThread(ctx, item, payload)
	route := options.ArchiveRoute
	folderName := "Archive"
	if action == ActionSpam {
		route, folderName = options.SpamRoute, "Junk"
	}
	if action == ActionHide || route == RouteLocal {
		applied, err = a.hideThread(ctx, item.ConversationID, members)
		if applied && route == RouteLocal {
			detail = "Hidden in mux: this server has no " + folderName + " folder"
		}
		return applied, detail, err
	}

	// Leave the Inbox view now; recompute from the messages unless the server confirms.
	convID := item.ConversationID
	a.setArchived(ctx, convID, true)
	defer func() {
		if !applied {
			_ = a.finishConversations(context.Background(), map[int64]bool{convID: true})
		}
	}()

	ctx, cancel := context.WithTimeout(ctx, UnsubscribeTimeout)
	defer cancel()
	c, boxes, done, err := a.openReportSession(ctx)
	if err != nil {
		return false, "", err
	}
	defer done()
	mailbox, err := c.Select(boxes.all, false)
	if err != nil {
		return false, "", errors.New("the receiving mailbox changed; refresh before applying")
	}
	validity := mailbox.UidValidity
	uids, err := a.serverThreadUIDs(c, payload, members, validity)
	if err != nil {
		return false, "", err
	}
	set := new(imap.SeqSet)
	set.AddNum(uids...)
	if action == ActionArchive && a.opts.Provider.GmailExtensions {
		update := storeOp("archive", false, "X-GM-LABELS", inboxLabel)
		if err = c.UidStore(set, update.item, update.values, nil); err != nil {
			return false, "", ErrReportMailUnconfirmed
		}
	} else {
		dest := boxes.archive
		if action == ActionSpam {
			dest = boxes.junk
		}
		if dest == "" {
			return false, "", errors.New("the mail server no longer offers this folder")
		}
		if err = moveUIDs(c, set, dest); err != nil {
			return false, "", err
		}
	}
	defer a.Kick()
	if route == RouteServer {
		detail = "Moved to " + folderName + " on the server"
	}
	if err = a.finishReportMailAction(members, uids, validity, action); err != nil {
		return true, detail, errors.New("the server applied the change; the local copy will refresh")
	}
	return true, detail, nil
}

// openReportSession is a separate, short IMAP session for one Report action.
func (a *Account) openReportSession(ctx context.Context) (*client.Client, mailboxes, func(), error) {
	c, err := dialWithin(ctx, a.opts)
	if err != nil {
		return nil, mailboxes{}, nil, errors.New("could not connect to the receiving account")
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Terminate() })
	done := func() {
		stop()
		_ = c.Terminate()
	}
	c.Timeout = UnsubscribeTimeout
	if err = a.opts.Auth.LoginIMAP(c); err != nil {
		done()
		return nil, mailboxes{}, nil, errors.New("could not open the receiving account")
	}
	boxes, err := a.listMailboxes(c)
	if err != nil {
		done()
		return nil, mailboxes{}, nil, errors.New("could not verify the receiving mailbox")
	}
	return c, boxes, done, nil
}

// dialWithin dials and waits for the server greeting no longer than ctx allows; a server that never
// greets is abandoned and its connection closed once the dial returns.
func dialWithin(ctx context.Context, opts Options) (*client.Client, error) {
	type dialed struct {
		c   *client.Client
		err error
	}
	ch := make(chan dialed, 1)
	go func() {
		c, err := dialAccountIMAP(ctx, opts)
		ch <- dialed{c, err}
	}()
	select {
	case d := <-ch:
		return d.c, d.err
	case <-ctx.Done():
		go func() {
			if d := <-ch; d.c != nil {
				_ = d.c.Terminate()
			}
		}()
		return nil, ctx.Err()
	}
}

// errOtherDeleted stops a move without MOVE or UIDPLUS before anything is copied: a plain EXPUNGE
// would also remove messages someone else marked deleted.
var errOtherDeleted = errors.New("the mailbox has other messages marked deleted; mux will not expunge them")

// moveUIDs moves messages of the selected mailbox to dest: UID MOVE where the server offers MOVE,
// else COPY, \Deleted and UID EXPUNGE (UIDPLUS) or, only when no other message is marked deleted,
// EXPUNGE (email.md, Report an email, Generic IMAP).
func moveUIDs(c *client.Client, set *imap.SeqSet, dest string) error {
	if move, err := c.Support("MOVE"); err == nil && move {
		if err = c.UidMove(set, dest); err != nil {
			return ErrReportMailUnconfirmed
		}
		return nil
	}
	uidplus, _ := c.Support("UIDPLUS")
	if !uidplus {
		marked, err := c.UidSearch(&imap.SearchCriteria{WithFlags: []string{imap.DeletedFlag}})
		if err != nil {
			return errors.New("could not check the mailbox before moving")
		}
		for _, uid := range marked {
			if !set.Contains(uid) {
				return errOtherDeleted
			}
		}
	}
	if err := c.UidCopy(set, dest); err != nil {
		return ErrReportMailUnconfirmed
	}
	flags := []interface{}{imap.DeletedFlag}
	if err := c.UidStore(set, imap.FormatFlagsOp(imap.AddFlags, true), flags, nil); err != nil {
		return ErrReportMailUnconfirmed
	}
	if uidplus {
		cmd := &imap.Command{Name: "UID EXPUNGE", Arguments: []interface{}{imap.RawString(set.String())}}
		status, err := c.Execute(cmd, nil)
		if err == nil {
			err = status.Err()
		}
		if err != nil {
			return ErrReportMailUnconfirmed
		}
		return nil
	}
	if err := c.Expunge(nil); err != nil {
		return ErrReportMailUnconfirmed
	}
	return nil
}

// CanCheckJunk reports whether the account has server folders a Not spam check can look in.
func (a *Account) CanCheckJunk() bool { return a.opts.Provider.Network != POP3Network }

// JunkHolds reports whether the account's \Junk mailbox (Gmail's [Gmail]/Spam) still shows the
// email with messageID, so Not spam can be offered (email.md, Report an email, Not spam).
func (a *Account) JunkHolds(ctx context.Context, messageID string) bool {
	if a.opts.Provider.Network == POP3Network || messageID == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, JunkCheckTimeout)
	defer cancel()
	c, boxes, done, err := a.openReportSession(ctx)
	if err != nil {
		return false
	}
	defer done()
	found, err := junkUIDs(c, boxes, messageID)
	return err == nil && len(found) > 0
}

// JunkCheckTimeout bounds the Not spam check; past it the choice is simply not offered.
var JunkCheckTimeout = 10 * time.Second

func junkUIDs(c *client.Client, boxes mailboxes, messageID string) ([]uint32, error) {
	if boxes.junk == "" {
		return nil, errors.New("the account has no Junk mailbox")
	}
	if _, err := c.Select(boxes.junk, false); err != nil {
		return nil, errors.New("could not open the Junk mailbox")
	}
	return c.UidSearch(&imap.SearchCriteria{Header: map[string][]string{"Message-Id": {messageID}}})
}

// RestoreFromJunk moves the email with messageID from the \Junk mailbox back to the Inbox. The next
// sync stores it again.
func (a *Account) RestoreFromJunk(ctx context.Context, itemID int64, messageID string) (bool, error) {
	if a.opts.Provider.Network == POP3Network || messageID == "" {
		return false, errors.New("this email action is no longer available")
	}
	ctx, cancel := context.WithTimeout(ctx, UnsubscribeTimeout)
	defer cancel()
	c, boxes, done, err := a.openReportSession(ctx)
	if err != nil {
		return false, err
	}
	defer done()
	found, err := junkUIDs(c, boxes, messageID)
	if err != nil {
		return false, err
	}
	if len(found) == 0 {
		return false, errors.New("this email is no longer in the Junk mailbox")
	}
	set := new(imap.SeqSet)
	set.AddNum(found...)
	if err = moveUIDs(c, set, "INBOX"); err != nil {
		return false, err
	}
	defer a.Kick()
	if err = forgetRemoved(context.Background(), a.opts.Store, a.opts.AccountID, itemID); err != nil {
		return true, errors.New("the email moved back; Report may still show it in Spam")
	}
	return true, nil
}

// serverThreadUIDs are the thread's UIDs the selected mailbox still holds. Gmail finds the whole
// thread with UID SEARCH X-GM-THRID; other servers check the thread's stored Inbox UIDs.
func (a *Account) serverThreadUIDs(c *client.Client, selected *Payload, members []threadMember, validity uint32) ([]uint32, error) {
	gone := errors.New("this email is no longer in the receiving mailbox")
	if a.opts.Provider.GmailExtensions {
		if selected.UIDValidity != validity {
			return nil, errors.New("the receiving mailbox changed; refresh before applying")
		}
		var found []uint32
		var err error
		if isDigits(selected.GmThrID) {
			found, err = gmailThreadSearch(c, selected.GmThrID)
		} else {
			found, err = searchUIDs(c, members, validity, false)
		}
		if err != nil || !slices.Contains(found, selected.UID) {
			return nil, gone
		}
		return found, nil
	}
	found, err := searchUIDs(c, members, validity, true)
	if err != nil || len(found) == 0 {
		return nil, gone
	}
	return found, nil
}

func searchUIDs(c *client.Client, members []threadMember, validity uint32, inboxOnly bool) ([]uint32, error) {
	set := new(imap.SeqSet)
	listed := false
	for _, m := range members {
		if m.p.UID != 0 && m.p.UIDValidity == validity && (!inboxOnly || hasFlag(m.p.Labels, inboxLabel)) {
			set.AddNum(m.p.UID)
			listed = true
		}
	}
	if !listed {
		return nil, nil
	}
	return c.UidSearch(&imap.SearchCriteria{Uid: set})
}

// gmailThreadSearch runs UID SEARCH X-GM-THRID, Gmail's thread search over IMAP.
func gmailThreadSearch(c *client.Client, thrid string) ([]uint32, error) {
	cmd := &imap.Command{Name: "UID SEARCH", Arguments: []interface{}{imap.RawString("X-GM-THRID"), imap.RawString(thrid)}}
	res := new(responses.Search)
	status, err := c.Execute(cmd, res)
	if err != nil {
		return nil, err
	}
	if err = status.Err(); err != nil {
		return nil, err
	}
	return res.Ids, nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (a *Account) setArchived(ctx context.Context, convID int64, archived bool) {
	if err := a.opts.Store.SetConversationArchived(ctx, convID, archived); err == nil && a.opts.Sink != nil {
		a.opts.Sink.ConversationChanged(ctx, convID)
	}
}

func (a *Account) finishReportMailAction(members []threadMember, uids []uint32, validity uint32, action string) error {
	// The server confirmed the command. Refresh locally even if the requesting view closed.
	ctx, cancel := context.WithTimeout(context.Background(), UnsubscribeTimeout)
	defer cancel()
	a.itemMu.Lock()
	defer a.itemMu.Unlock()
	st := a.opts.Store
	touched := map[int64]bool{}
	removed := map[int64]ReportedEmail{}
	for _, m := range members {
		current, err := st.GetItem(ctx, m.it.ID)
		if err != nil {
			return err
		}
		if current == nil || current.AccountID != m.it.AccountID {
			continue
		}
		payload, err := DecodePayload(current.Payload)
		if err != nil || payload.UID == 0 || payload.UIDValidity != validity || !slices.Contains(uids, payload.UID) {
			continue
		}
		touched[current.ConversationID] = true
		if action == ActionSpam {
			if err = st.DeleteItem(ctx, current.ID); err != nil {
				return err
			}
			removed[current.ID] = removedMark(current, payload, ActionSpam)
			if a.opts.Sink != nil {
				a.opts.Sink.ItemChanged(ctx, current.ConversationID, current.NativeID)
			}
			continue
		}
		payload.Labels = without(payload.Labels, inboxLabel)
		if !a.opts.Provider.GmailExtensions {
			// The local email remains accessible even though its old Inbox UID is gone.
			payload.UID, payload.UIDValidity = 0, 0
		}
		if err = a.savePayload(ctx, current, payload); err != nil {
			return err
		}
	}
	if len(removed) > 0 {
		st.MarkThreadsDirty()
		if err := recordRemoved(ctx, st, a.opts.AccountID, removed); err != nil {
			return err
		}
	}
	return a.finishConversationsLocked(ctx, touched)
}

// hideThread hides an IMAP or POP3 thread in mux only; the server is never changed.
func (a *Account) hideThread(ctx context.Context, convID int64, members []threadMember) (bool, error) {
	ids := make([]string, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.it.NativeID)
	}
	if err := hideEmails(ctx, a.opts.Store, a.opts.AccountID, ids); err != nil {
		return false, errors.New("could not hide this thread in mux")
	}
	if err := a.finishConversations(ctx, map[int64]bool{convID: true}); err != nil {
		return true, errors.New("the thread was hidden; the list will refresh")
	}
	return true, nil
}

// ReportedEmail records an email mux moved to Spam or Trash, so a later Report on it shows that
// state instead of an error (email.md, Report an email, Already handled).
type ReportedEmail struct {
	ConversationID int64  `json:"c"`
	State          string `json:"s"` // "spam" or "trash"
	Sender         string `json:"f,omitempty"`
	MessageID      string `json:"m,omitempty"`
	At             int64  `json:"t"`
}

const (
	removedKey = "report.removed"
	hiddenKey  = "report.hidden"
	// maxReportMarks bounds each per-account record; the oldest entries go first.
	maxReportMarks = 2000
)

var reportMarksMu sync.Mutex

// removedMark is the record of an email an action moved to Trash or Spam.
func removedMark(it *store.Item, p *Payload, action string) ReportedEmail {
	state := "trash"
	if action == ActionSpam {
		state = "spam"
	}
	return ReportedEmail{ConversationID: it.ConversationID, State: state,
		Sender: people.NormalizeEmail(p.From.Addr), MessageID: p.MessageID, At: time.Now().UnixMilli()}
}

func forgetRemoved(ctx context.Context, st *store.Store, accountID string, itemID int64) error {
	reportMarksMu.Lock()
	defer reportMarksMu.Unlock()
	all := map[int64]ReportedEmail{}
	if _, err := st.SourceStateJSON(ctx, accountID, removedKey, &all); err != nil {
		return err
	}
	delete(all, itemID)
	return st.SetSourceStateJSON(ctx, accountID, removedKey, all)
}

func recordRemoved(ctx context.Context, st *store.Store, accountID string, add map[int64]ReportedEmail) error {
	reportMarksMu.Lock()
	defer reportMarksMu.Unlock()
	all := map[int64]ReportedEmail{}
	if _, err := st.SourceStateJSON(ctx, accountID, removedKey, &all); err != nil {
		all = map[int64]ReportedEmail{}
	}
	for id, r := range add {
		all[id] = r
	}
	pruneOldest(all, func(r ReportedEmail) int64 { return r.At })
	return st.SetSourceStateJSON(ctx, accountID, removedKey, all)
}

// ReportedState is the recorded Spam or Trash move of an email no longer stored in conversation
// convID, or nil.
func ReportedState(ctx context.Context, st *store.Store, accountID string, itemID, convID int64) (*ReportedEmail, error) {
	reportMarksMu.Lock()
	defer reportMarksMu.Unlock()
	all := map[int64]ReportedEmail{}
	if _, err := st.SourceStateJSON(ctx, accountID, removedKey, &all); err != nil {
		return nil, err
	}
	if r, ok := all[itemID]; ok && r.ConversationID == convID {
		return &r, nil
	}
	return nil, nil
}

func hiddenEmails(ctx context.Context, st *store.Store, accountID string) (map[string]bool, error) {
	reportMarksMu.Lock()
	defer reportMarksMu.Unlock()
	stamps := map[string]int64{}
	if _, err := st.SourceStateJSON(ctx, accountID, hiddenKey, &stamps); err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(stamps))
	for id := range stamps {
		out[id] = true
	}
	return out, nil
}

func hideEmails(ctx context.Context, st *store.Store, accountID string, nativeIDs []string) error {
	reportMarksMu.Lock()
	defer reportMarksMu.Unlock()
	stamps := map[string]int64{}
	if _, err := st.SourceStateJSON(ctx, accountID, hiddenKey, &stamps); err != nil {
		stamps = map[string]int64{}
	}
	now := time.Now().UnixMilli()
	for _, id := range nativeIDs {
		stamps[id] = now
	}
	pruneOldest(stamps, func(t int64) int64 { return t })
	return st.SetSourceStateJSON(ctx, accountID, hiddenKey, stamps)
}

func pruneOldest[K comparable, V any](m map[K]V, at func(V) int64) {
	if len(m) <= maxReportMarks {
		return
	}
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return at(m[keys[i]]) < at(m[keys[j]]) })
	for _, k := range keys[:len(m)-maxReportMarks] {
		delete(m, k)
	}
}
