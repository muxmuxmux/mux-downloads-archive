package gmail

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

// Plain IMAP, as Outlook serves it (email.md, Outlook): no thread IDs, no labels, no All Mail. The
// session follows the Inbox and reads Sent Items on full passes.

// referredConversation is the conversation of the latest stored message of this account that ids
// names, or 0.
func (a *Account) referredConversation(ctx context.Context, ids []string) int64 {
	for i := len(ids) - 1; i >= 0; i-- {
		if ids[i] == "" {
			continue
		}
		if a.opts.Provider.Network == POP3Network {
			var convID int64
			err := a.opts.Store.DB.QueryRowContext(ctx, `SELECT conversation_id FROM most_item
        WHERE account_id = ? AND kind = 'email' AND json_extract(payload, '$.message_id') = ?
        ORDER BY id DESC LIMIT 1`, a.ID(), ids[i]).Scan(&convID)
			if err == nil {
				return convID
			}
			continue
		}
		it, err := a.opts.Store.ItemByNativeID(ctx, a.itemNativeID(ids[i], ""))
		if err == nil && it != nil && it.AccountID == a.opts.AccountID && it.Kind == "email" {
			return it.ConversationID
		}
	}
	return 0
}

// syncSent stores the messages of Sent Items not stored yet, then selects the Inbox again. Their
// copies of messages sent from most only confirm the send.
func (a *Account) syncSent(ctx context.Context, c *client.Client, boxes mailboxes) (err error) {
	if boxes.sent == "" {
		return nil
	}
	st := a.opts.Store
	mb, err := c.Select(boxes.sent, true)
	if err != nil {
		a.log.Warn().Err(err).Msg("Could not open Sent Items")
		_, err = c.Select(boxes.all, false)
		return err
	}
	defer func() {
		// The Inbox stays the selected mailbox for IDLE and actions.
		if _, serr := c.Select(boxes.all, false); serr != nil && err == nil {
			err = fmt.Errorf("select %s: %w", boxes.all, serr)
		}
	}()
	validity := strconv.FormatUint(uint64(mb.UidValidity), 10)
	if v, _ := st.SourceState(ctx, a.opts.AccountID, "sent_uidvalidity"); v != validity {
		if err = st.SetSourceState(ctx, a.opts.AccountID, "sent_last_uid", ""); err != nil {
			return err
		}
		if err = st.SetSourceState(ctx, a.opts.AccountID, "sent_uidvalidity", validity); err != nil {
			return err
		}
	}
	lastRaw, err := st.SourceState(ctx, a.opts.AccountID, "sent_last_uid")
	if err != nil {
		return err
	}
	last, _ := strconv.ParseUint(lastRaw, 10, 32)
	set := new(imap.SeqSet)
	byUID := last != 0
	switch {
	case byUID:
		set.AddRange(uint32(last)+1, 0)
	case mb.Messages == 0:
		return nil
	default:
		from := uint32(1)
		if mb.Messages > initialSent {
			from = mb.Messages - initialSent + 1
		}
		set.AddRange(from, mb.Messages)
	}
	metas, err := fetchMeta(c, a.metaFetch(sentLabel), byUID, set)
	if err != nil {
		return err
	}
	retry, err := a.loadRetry(ctx, "sent_mail_retry", mb.UidValidity)
	if err != nil {
		return err
	}
	maxUID := uint32(last)
	var tried []uint32
	fetched := map[uint32]bool{}
	for _, m := range metas {
		if m.uid != 0 && (!byUID || m.uid > uint32(last)) {
			fetched[m.uid] = true
			tried = append(tried, m.uid)
		}
	}
	// Messages an earlier pass could not store (email.md, Messages that fail to store).
	now := time.Now()
	due, retried, err := a.retryMetas(c, retry, now, sentLabel, fetched)
	if err != nil {
		return err
	}
	tried = append(tried, due...)
	var fresh []*meta
	touched := map[int64]bool{}
	for _, m := range append(metas, retried...) {
		if m.uid == 0 || (byUID && m.uid <= uint32(last) && !slices.Contains(due, m.uid)) {
			continue
		}
		maxUID = max(maxUID, m.uid)
		if hasFlag(m.flags, imap.DraftFlag) {
			continue
		}
		m.sentCopy = true
		m.msgid = "sent-uid" + strconv.FormatUint(uint64(m.uid), 10)
		it, err := st.ItemByNativeID(ctx, a.incomingNativeID(m, m.messageID, mb.UidValidity))
		if err != nil {
			return err
		}
		if it != nil {
			// Already stored: a reply sent from most, or a message to oneself.
			if err = a.applyKnown(ctx, []*meta{m}, mb.UidValidity, touched); err != nil {
				return err
			}
			continue
		}
		fresh = append(fresh, m)
	}
	var failures []storeFailure
	if len(fresh) > 0 {
		if failures, err = a.storeNew(ctx, c, fresh, !byUID, mb.UidValidity, touched, retry.attempts()); err != nil {
			return err
		}
		a.warnFailures(failures)
	}
	retry.record(tried, failures, now)
	// The retry list is saved before the checkpoint moves past the messages on it.
	if err = a.saveRetry(ctx, retry); err != nil {
		return err
	}
	if maxUID > uint32(last) {
		if err = st.SetSourceState(ctx, a.opts.AccountID, "sent_last_uid", strconv.FormatUint(uint64(maxUID), 10)); err != nil {
			return err
		}
	}
	return a.finishConversations(ctx, touched)
}

// leftInbox keeps messages that left the Inbox elsewhere as archived (email.md, Outlook, Archive):
// the Inbox connection cannot tell where they went.
func (a *Account) leftInbox(ctx context.Context, ids []int64, touched map[int64]bool) error {
	st := a.opts.Store
	for _, id := range ids {
		it, err := st.GetItem(ctx, id)
		if err != nil || it == nil {
			continue
		}
		p, err := DecodePayload(it.Payload)
		if err != nil {
			continue
		}
		p.Labels = without(p.Labels, inboxLabel)
		p.UID, p.UIDValidity = 0, 0
		if err = a.savePayload(ctx, it, p); err != nil {
			return err
		}
		touched[it.ConversationID] = true
	}
	if len(ids) > 0 {
		a.log.Info().Int("messages", len(ids)).Msg("Emails left the Inbox elsewhere; kept as archived")
	}
	return nil
}
