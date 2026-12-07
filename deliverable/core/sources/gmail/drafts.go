package gmail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

// Gmail drafts (email.md, Drafts): read and written on a connection of their own, so the IDLE
// connection is not disturbed. Drafts are text only.

// Draft is one message in Gmail's Drafts mailbox.
type Draft struct {
	UID        uint32
	ThrID      string
	MessageID  string
	InReplyTo  string
	References []string
	To, Cc     []Address
	Subject    string
	Text       string
	Date       time.Time
}

// DraftOut is a draft to save: a reply in a thread (InReplyTo set) or a new email.
type DraftOut struct {
	To, Cc     []Address
	Subject    string
	InReplyTo  string
	References []string
	Text       string
}

// draftSession opens a connection with the Drafts mailbox selected.
func (a *Account) draftSession(ctx context.Context) (*client.Client, mailboxes, *imap.MailboxStatus, func(), error) {
	if !a.opts.Provider.SyncsDrafts {
		return nil, mailboxes{}, nil, nil, ErrNoDraftSync
	}
	c, err := dialIMAP(a.opts.IMAPAddr, a.opts.Plain)
	if err != nil {
		return nil, mailboxes{}, nil, nil, fmt.Errorf("could not reach %s: %w", a.opts.Provider.Name, err)
	}
	c.Timeout = 2 * time.Minute
	stop := context.AfterFunc(ctx, func() { _ = c.Terminate() })
	closeFn := func() { stop(); _ = c.Logout() }
	if err = a.opts.Auth.LoginIMAP(c); err != nil {
		closeFn()
		return nil, mailboxes{}, nil, nil, fmt.Errorf("gmail login: %w", err)
	}
	boxes, err := a.listMailboxes(c)
	if err != nil {
		closeFn()
		return nil, boxes, nil, nil, err
	}
	if boxes.drafts == "" {
		closeFn()
		return nil, boxes, nil, nil, errors.New("this Gmail account has no Drafts mailbox")
	}
	mb, err := c.Select(boxes.drafts, false)
	if err != nil {
		closeFn()
		return nil, boxes, nil, nil, fmt.Errorf("select %s: %w", boxes.drafts, err)
	}
	return c, boxes, mb, closeFn, nil
}

// ListDrafts reads every draft, with the Drafts mailbox's UIDVALIDITY.
func (a *Account) ListDrafts(ctx context.Context) ([]Draft, uint32, error) {
	c, _, mb, closeFn, err := a.draftSession(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer closeFn()
	if mb.Messages == 0 {
		return nil, mb.UidValidity, nil
	}
	set := new(imap.SeqSet)
	set.AddRange(1, mb.Messages)
	whole := &imap.BodySectionName{Peek: true}
	ch := make(chan *imap.Message, 32)
	errc := make(chan error, 1)
	go func() {
		errc <- c.Fetch(set, []imap.FetchItem{imap.FetchUid, imap.FetchInternalDate, "X-GM-THRID", whole.FetchItem()}, ch)
	}()
	var out []Draft
	for m := range ch {
		lit := m.GetBody(whole)
		if lit == nil {
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(lit, maxPartBytes))
		p, err := Parse(raw)
		if err != nil {
			continue
		}
		text, _ := Strip(p.PlainText, p.HTML)
		if p.PlainText != "" && !looksLikeHTML(p.PlainText) {
			// A draft is the user's own text: keep it whole, without reply-parser stripping.
			text = tidy(p.PlainText)
		}
		out = append(out, Draft{
			UID: m.Uid, ThrID: rawString(m.Items["X-GM-THRID"]), MessageID: p.MessageID, InReplyTo: p.InReplyTo,
			References: p.References, To: p.To, Cc: p.Cc, Subject: p.Subject, Text: text, Date: m.InternalDate,
		})
	}
	if err = <-errc; err != nil {
		return nil, 0, fmt.Errorf("fetch drafts: %w", err)
	}
	return out, mb.UidValidity, nil
}

// SavedDraft identifies a draft saved in Gmail. UID is 0 when Gmail did not show the appended draft
// at once (it may have been deleted right away); the Message-ID still finds it later.
type SavedDraft struct {
	UID       uint32
	ThrID     string
	Validity  uint32
	MessageID string
}

// SaveDraft appends a draft with \Draft and moves the version it replaces to Trash, found by UID
// when its UIDVALIDITY still holds, else by Message-ID.
func (a *Account) SaveDraft(ctx context.Context, d DraftOut, prev SavedDraft) (SavedDraft, error) {
	out, err := a.buildMessage(d.To, d.Cc, d.Subject, d.InReplyTo, d.References, d.Text, time.Now())
	if err != nil {
		return SavedDraft{}, err
	}
	c, boxes, mb, closeFn, err := a.draftSession(ctx)
	if err != nil {
		return SavedDraft{}, err
	}
	defer closeFn()
	if err = c.Append(boxes.drafts, []string{imap.DraftFlag, imap.SeenFlag}, time.Now(), bytes.NewBuffer(out.Raw)); err != nil {
		return SavedDraft{}, fmt.Errorf("save draft: %w", err)
	}
	saved := SavedDraft{Validity: mb.UidValidity, MessageID: out.MessageID}
	if uids, err := searchMessageID(c, out.MessageID); err == nil && len(uids) > 0 {
		saved.UID = uids[len(uids)-1]
		set := new(imap.SeqSet)
		set.AddNum(saved.UID)
		ch := make(chan *imap.Message, 1)
		if err = c.UidFetch(set, []imap.FetchItem{imap.FetchUid, "X-GM-THRID"}, ch); err == nil {
			for m := range ch {
				saved.ThrID = rawString(m.Items["X-GM-THRID"])
			}
		}
	}
	if err = a.discardVersion(c, boxes, mb.UidValidity, prev, saved.UID); err != nil {
		a.log.Warn().Err(err).Msg("Failed to remove the previous draft version")
	}
	return saved, nil
}

func searchMessageID(c *client.Client, messageID string) ([]uint32, error) {
	crit := imap.NewSearchCriteria()
	crit.Header.Add("Message-Id", "<"+messageID+">")
	return c.UidSearch(crit)
}

// discardVersion moves an earlier version of a draft to Trash, never the one just saved.
func (a *Account) discardVersion(c *client.Client, boxes mailboxes, validity uint32, prev SavedDraft, keep uint32) error {
	var uids []uint32
	if prev.UID != 0 && prev.Validity == validity {
		uids = []uint32{prev.UID}
	} else if prev.MessageID != "" {
		found, err := searchMessageID(c, prev.MessageID)
		if err != nil {
			return err
		}
		uids = found
	}
	for _, uid := range uids {
		if uid == keep {
			continue
		}
		if err := a.discardDraft(c, boxes, uid); err != nil {
			return err
		}
	}
	return nil
}

// DeleteDraft removes a draft from Gmail (to Trash).
func (a *Account) DeleteDraft(ctx context.Context, prev SavedDraft) error {
	c, boxes, mb, closeFn, err := a.draftSession(ctx)
	if err != nil {
		return err
	}
	defer closeFn()
	return a.discardVersion(c, boxes, mb.UidValidity, prev, 0)
}

func (a *Account) discardDraft(c *client.Client, boxes mailboxes, uid uint32) error {
	set := new(imap.SeqSet)
	set.AddNum(uid)
	if boxes.trash != "" {
		return c.UidMove(set, boxes.trash)
	}
	if err := c.UidStore(set, imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.DeletedFlag}, nil); err != nil {
		return err
	}
	return c.Expunge(nil)
}

// DraftThread is the native ID the conversation of a draft's Gmail thread has (or would have).
func (a *Account) DraftThread(d Draft) string {
	if d.ThrID == "" {
		return ""
	}
	return a.convNativeID(d.ThrID)
}

// ReplyDraft builds the draft of a reply-all to the latest email of a conversation.
func (a *Account) ReplyDraft(ctx context.Context, convID int64, text string) (DraftOut, error) {
	items, err := a.opts.Store.ConversationItems(ctx, convID)
	if err != nil {
		return DraftOut{}, err
	}
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Kind != "email" {
			continue
		}
		p, err := DecodePayload(it.Payload)
		if err != nil {
			return DraftOut{}, err
		}
		out, err := a.buildReplyTo(p, it.FromMe, true, text, time.Now())
		if err != nil {
			return DraftOut{}, err
		}
		return DraftOut{To: out.To, Cc: out.Cc, Subject: out.Subject, InReplyTo: out.InReplyTo, References: out.References, Text: text}, nil
	}
	return DraftOut{}, errors.New("this thread has no email to reply to")
}

// UIDString formats a UID for sync state.
func UIDString(uid uint32) string { return strconv.FormatUint(uint64(uid), 10) }
