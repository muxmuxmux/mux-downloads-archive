package gmail

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/responses"
)

// The targeted lookback (email.md "Lookback for Tracking", tracking.md "Lookback"): on its own,
// short-lived connection, it searches the account for likely bookings and orders of the last months
// and stores only the matches, through the same path as any new message, silently. Read-only: it
// never changes a flag or a label.

// LookbackPhrases are what the lookback searches for, in the subject or the body.
var LookbackPhrases = []string{
	"itinerary", "booking reference", "booking confirmation", "confirmation code", "e-ticket", "boarding pass",
	"your flight", "flight confirmation", "check-in", "reservation", "order shipped", "has shipped", "out for delivery",
	"tracking number", "your order", "your trip with", "thanks for riding", "your ride",
	"order confirmation", "order #", "your refund", "return", "receipt for your payment", "price drop",
}

// GmailLookbackQuery is the X-GM-RAW query of a lookback over days.
func GmailLookbackQuery(days int) string {
	q := fmt.Sprintf("newer_than:%dd (", days)
	for i, p := range LookbackPhrases {
		if i > 0 {
			q += " OR "
		}
		q += `"` + p + `"`
	}
	return q + ")"
}

// LookbackResult says what one lookback found and stored.
type LookbackResult struct {
	Matched int `json:"matched"`
	Stored  int `json:"stored"`
	Known   int `json:"known"`
}

// Lookback searches the account's mail of the last days and stores at most limit of the newest
// matches it does not have yet. It is resumable: messages already stored are skipped before their
// bodies are fetched, so a lookback cut short simply runs again.
func (a *Account) Lookback(ctx context.Context, days, limit int) (*LookbackResult, error) {
	if a.opts.Provider.Network == POP3Network {
		return nil, ErrUnsupported
	}
	c, err := dialAccountIMAP(ctx, a.opts)
	if err != nil {
		return nil, err
	}
	c.Timeout = 2 * time.Minute
	defer func() {
		done := make(chan struct{})
		go func() { _ = c.Logout(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = c.Terminate()
		}
	}()
	if err = a.opts.Auth.LoginIMAP(c); err != nil {
		if isNetworkError(err) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrBadCredentials, err)
	}
	boxes, err := a.listMailboxes(c)
	if err != nil {
		return nil, err
	}
	mb, err := c.Select(boxes.all, true) // read-only: EXAMINE
	if err != nil {
		return nil, fmt.Errorf("examine: %w", err)
	}
	var uids []uint32
	if a.opts.Provider.GmailExtensions {
		uids, err = gmailRawSearch(c, GmailLookbackQuery(days))
	} else {
		uids, err = c.UidSearch(plainLookbackCriteria(time.Now().AddDate(0, 0, -days)))
	}
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	res := &LookbackResult{Matched: len(uids)}
	if len(uids) == 0 {
		return res, nil
	}
	// The newest matches, up to the cap.
	sort.Slice(uids, func(i, j int) bool { return uids[i] > uids[j] })
	if len(uids) > limit {
		uids = uids[:limit]
	}
	set := new(imap.SeqSet)
	set.AddNum(uids...)
	metas, err := fetchMeta(c, a.metaFetch(inboxLabel), true, set)
	if err != nil {
		return nil, err
	}
	st := a.opts.Store
	var fresh []*meta
	for _, m := range metas {
		if hasFlag(m.flags, imap.DraftFlag) || hasFlag(m.labels, `\Draft`) {
			continue
		}
		if it, err := st.ItemByNativeID(ctx, a.incomingNativeID(m, m.messageID, mb.UidValidity)); err == nil && it != nil {
			res.Known++
			continue
		}
		fresh = append(fresh, m)
	}
	if len(fresh) == 0 {
		return res, nil
	}
	touched := map[int64]bool{}
	// initial: stored silently, like a first sync.
	// A message that fails here is found again by the next lookback or sync pass.
	failures, err := a.storeNew(ctx, c, fresh, true, mb.UidValidity, touched, nil)
	if err != nil {
		return res, err
	}
	a.warnFailures(failures)
	res.Stored = len(fresh) - len(failures)
	return res, a.finishConversations(ctx, touched)
}

// gmailRawSearch runs UID SEARCH X-GM-RAW, Gmail's own search syntax over IMAP.
func gmailRawSearch(c *client.Client, query string) ([]uint32, error) {
	cmd := &imap.Command{Name: "UID SEARCH", Arguments: []interface{}{imap.RawString("X-GM-RAW"), query}}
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

// plainLookbackCriteria is the lookback for IMAP without Gmail's search: SINCE, and any phrase in the
// subject or the body.
func plainLookbackCriteria(since time.Time) *imap.SearchCriteria {
	var any *imap.SearchCriteria
	for _, p := range LookbackPhrases {
		for _, c := range []*imap.SearchCriteria{
			{Header: map[string][]string{"Subject": {p}}},
			{Body: []string{p}},
		} {
			if any == nil {
				any = c
			} else {
				any = &imap.SearchCriteria{Or: [][2]*imap.SearchCriteria{{any, c}}}
			}
		}
	}
	return &imap.SearchCriteria{Since: since, Or: any.Or, Header: any.Header, Body: any.Body}
}
