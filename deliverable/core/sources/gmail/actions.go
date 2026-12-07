package gmail

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"

	"most/core/store"
)

// Email actions (email.md, Actions). Each runs only on the user's tap: it changes the store at once
// and queues the IMAP command, which the session sends before it next idles.
const (
	ActionDelete      = "delete"
	ActionArchive     = "archive"
	ActionInbox       = "inbox"
	ActionRead        = "read"
	ActionUnread      = "unread"
	ActionStar        = "star"
	ActionUnstar      = "unstar"
	ActionLabel       = "label"
	ActionUnlabel     = "unlabel"
	ActionMoveToLabel = "move"
	ActionSpam        = "spam"
)

// Actions lists every action, in menu order.
var Actions = []string{ActionArchive, ActionInbox, ActionDelete, ActionRead, ActionUnread, ActionStar, ActionUnstar,
	ActionLabel, ActionUnlabel, ActionMoveToLabel, ActionSpam}

// op is one queued IMAP change.
type op struct {
	uids     []uint32
	validity uint32
	// A STORE (item and values), or a MOVE to the trash or junk mailbox.
	item   imap.StoreItem
	values []interface{}
	moveTo string // "trash" or "junk"
	what   string // for the log
}

func storeOp(what string, add bool, field string, values ...interface{}) op {
	sign := "+"
	if !add {
		sign = "-"
	}
	if field == "X-GM-LABELS" {
		// go-imap writes plain strings as atoms, which breaks labels with spaces and system labels:
		// quote them here.
		for i, v := range values {
			if s, ok := v.(string); ok {
				values[i] = imap.RawString(quoteIMAP(s))
			}
		}
	}
	return op{what: what, item: imap.StoreItem(sign + field), values: values}
}

func quoteIMAP(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// Action applies one action to a thread (itemID 0) or one of its messages.
func (a *Account) Action(ctx context.Context, convID, itemID int64, action, label string) error {
	a.itemMu.Lock()
	defer a.itemMu.Unlock()
	st := a.opts.Store
	items, err := st.ConversationItems(ctx, convID)
	if err != nil {
		return err
	}
	type target struct {
		it *store.Item
		p  *Payload
	}
	var all []target
	for _, it := range items {
		if it.Kind != "email" || it.AccountID != a.opts.AccountID || (itemID != 0 && it.ID != itemID) {
			continue
		}
		p, err := DecodePayload(it.Payload)
		if err != nil {
			continue
		}
		all = append(all, target{it, p})
	}
	if len(all) == 0 {
		return errors.New("no such email")
	}
	thread := itemID == 0
	pick := all
	gm := a.opts.Provider.GmailExtensions
	if !slices.Contains(a.Actions(), action) {
		// Outlook has folders, not labels, and only the Inbox is followed (email.md, Outlook).
		return fmt.Errorf("%s: %w", action, ErrUnsupported)
	}
	switch action {
	case ActionUnread, ActionStar:
		if thread {
			// The latest message from someone else (or the latest at all) carries it, as in Gmail.
			last := all[len(all)-1]
			for i := len(all) - 1; i >= 0; i-- {
				if !all[i].it.FromMe {
					last = all[i]
					break
				}
			}
			pick = []target{last}
		}
	case ActionLabel, ActionMoveToLabel:
		if !slices.Contains(a.Labels(), label) {
			return fmt.Errorf("there is no Gmail label %q", label)
		}
	case ActionUnlabel:
		if label == "" {
			return errors.New("which label?")
		}
	case ActionDelete, ActionArchive, ActionInbox, ActionRead, ActionUnstar, ActionSpam:
	default:
		return fmt.Errorf("unknown email action %q", action)
	}

	var o op
	switch action {
	case ActionDelete:
		o = op{what: "delete", moveTo: "trash"}
	case ActionSpam:
		o = op{what: "spam", moveTo: "junk"}
	case ActionArchive:
		if gm {
			o = storeOp("archive", false, "X-GM-LABELS", `\Inbox`)
		} else {
			o = op{what: "archive", moveTo: "archive"}
		}
	case ActionInbox:
		o = storeOp("move to inbox", true, "X-GM-LABELS", `\Inbox`)
	case ActionRead:
		o = storeOp("read", true, "FLAGS.SILENT", imap.SeenFlag)
	case ActionUnread:
		o = storeOp("unread", false, "FLAGS.SILENT", imap.SeenFlag)
	case ActionStar:
		o = storeOp("star", true, "FLAGS.SILENT", imap.FlaggedFlag)
	case ActionUnstar:
		o = storeOp("unstar", false, "FLAGS.SILENT", imap.FlaggedFlag)
	case ActionLabel:
		o = storeOp("label", true, "X-GM-LABELS", label)
	case ActionUnlabel:
		o = storeOp("unlabel", false, "X-GM-LABELS", label)
	}
	byValidity := map[uint32][]uint32{}
	removed := false
	marks := map[int64]ReportedEmail{}
	for _, t := range pick {
		p := t.p
		if p.UID != 0 {
			byValidity[p.UIDValidity] = append(byValidity[p.UIDValidity], p.UID)
		}
		switch action {
		case ActionDelete, ActionSpam:
			if err = st.DeleteItem(ctx, t.it.ID); err != nil {
				return err
			}
			marks[t.it.ID] = removedMark(t.it, p, action)
			removed = true
			continue
		case ActionArchive:
			p.Labels = without(p.Labels, `\Inbox`)
			if !gm {
				// Moved out of the Inbox, so its Inbox UID is gone.
				p.UID, p.UIDValidity = 0, 0
			}
		case ActionInbox:
			p.Labels = with(p.Labels, `\Inbox`)
		case ActionRead:
			p.Seen = true
		case ActionUnread:
			p.Seen = false
		case ActionStar:
			p.Starred = true
		case ActionUnstar:
			p.Starred = false
		case ActionLabel:
			p.Labels = with(p.Labels, label)
		case ActionUnlabel:
			p.Labels = without(p.Labels, label)
		case ActionMoveToLabel:
			p.Labels = without(with(p.Labels, label), `\Inbox`)
		}
		if err = a.savePayload(ctx, t.it, p); err != nil {
			return err
		}
	}
	for validity, uids := range byValidity {
		if action == ActionMoveToLabel {
			a.queue(storeOp("label", true, "X-GM-LABELS", label), uids, validity)
			a.queue(storeOp("archive", false, "X-GM-LABELS", `\Inbox`), uids, validity)
			continue
		}
		a.queue(o, uids, validity)
	}
	if removed {
		st.MarkThreadsDirty()
		// A later Report on one of these shows where it went (email.md, Report an email).
		if err = recordRemoved(ctx, st, a.opts.AccountID, marks); err != nil {
			return err
		}
	}
	switch action {
	case ActionUnread:
		conv, err := st.GetConversation(ctx, convID)
		if err != nil {
			return err
		}
		if conv == nil {
			return errors.New("no such conversation")
		}
		if err = st.RecordUnreadStart(ctx, convID, pick[0].it.NativeID, conv.UnreadCount); err != nil {
			return err
		}
	case ActionRead:
		anchor, err := st.UnreadStart(ctx, convID)
		if err != nil {
			return err
		}
		if thread || pick[0].it.NativeID == anchor {
			if err = st.ClearUnreadStart(ctx, convID); err != nil {
				return err
			}
		}
	}
	a.log.Info().Str("action", action).Bool("thread", thread).Int("messages", len(pick)).Msg("Email action")
	if err = a.finishConversationsLocked(ctx, map[int64]bool{convID: true}); err != nil {
		return err
	}
	a.Kick()
	return nil
}

func with(list []string, v string) []string {
	if slices.Contains(list, v) {
		return list
	}
	return append(append([]string{}, list...), v)
}

func without(list []string, v string) []string {
	out := []string{}
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

func (a *Account) queue(o op, uids []uint32, validity uint32) {
	o.uids, o.validity = uids, validity
	a.mu.Lock()
	a.pending = append(a.pending, o)
	a.mu.Unlock()
}

// flushOps sends queued changes. A change the server refuses is dropped and logged, so it cannot
// keep the account reconnecting; a dropped connection keeps the rest queued.
func (a *Account) flushOps(ctx context.Context, c *client.Client) error {
	a.mu.Lock()
	ops := a.pending
	a.pending = nil
	a.inFlight = ops
	validity, boxes := a.uidValidity, a.mailboxes
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.inFlight = nil
		a.mu.Unlock()
	}()
	for i, o := range ops {
		if o.validity != validity {
			a.log.Warn().Str("action", o.what).Msg("Dropped an email action: the mailbox was renumbered")
			continue
		}
		set := new(imap.SeqSet)
		set.AddNum(o.uids...)
		var err error
		switch o.moveTo {
		case "trash", "junk", "archive":
			dest := boxes.trash
			switch o.moveTo {
			case "junk":
				dest = boxes.junk
			case "archive":
				dest = boxes.archive
			}
			if dest == "" {
				a.log.Warn().Str("action", o.what).Msg("Dropped an email action: the account has no such mailbox")
				continue
			}
			err = c.UidMove(set, dest)
		default:
			err = c.UidStore(set, o.item, o.values, nil)
		}
		if err == nil {
			a.log.Debug().Str("action", o.what).Int("messages", len(o.uids)).Msg("Applied an email action on the server")
			continue
		}
		if isNetworkError(err) {
			a.mu.Lock()
			a.pending = append(append([]op{}, ops[i:]...), a.pending...)
			a.mu.Unlock()
			return fmt.Errorf("%s: %w", o.what, err)
		}
		a.log.Warn().Err(err).Str("action", o.what).Msg("The server refused an email action")
	}
	return ctx.Err()
}

// removeExpunged drops stored messages the server no longer has in All Mail (email.md, Deletions).
func (a *Account) removeExpunged(ctx context.Context, c *client.Client, validity uint32, touched map[int64]bool) error {
	st := a.opts.Store
	rows, err := st.DB.QueryContext(ctx, `SELECT id, conversation_id, CAST(json_extract(payload, '$.uid') AS INTEGER) FROM most_item
		WHERE account_id = ? AND kind = 'email' AND json_extract(payload, '$.uid_validity') = ? AND json_extract(payload, '$.uid') > 0`,
		a.opts.AccountID, validity)
	if err != nil {
		return err
	}
	type local struct{ id, conv int64 }
	byUID := map[uint32]local{}
	set := new(imap.SeqSet)
	for rows.Next() {
		var l local
		var uid uint32
		if err = rows.Scan(&l.id, &l.conv, &uid); err != nil {
			rows.Close()
			return err
		}
		byUID[uid] = l
		set.AddNum(uid)
	}
	rows.Close()
	if len(byUID) == 0 {
		return nil
	}
	crit := imap.NewSearchCriteria()
	crit.Uid = set
	present, err := c.UidSearch(crit)
	if err != nil {
		return fmt.Errorf("search: %w", err)
	}
	for _, uid := range present {
		delete(byUID, uid)
	}
	if !a.opts.Provider.GmailExtensions {
		ids := make([]int64, 0, len(byUID))
		for _, l := range byUID {
			ids = append(ids, l.id)
		}
		return a.leftInbox(ctx, ids, touched)
	}
	for _, l := range byUID {
		if err = st.DeleteItem(ctx, l.id); err != nil {
			return err
		}
		touched[l.conv] = true
	}
	if len(byUID) > 0 {
		st.MarkThreadsDirty()
		a.log.Info().Int("messages", len(byUID)).Msg("Removed emails deleted on Gmail")
	}
	return nil
}
