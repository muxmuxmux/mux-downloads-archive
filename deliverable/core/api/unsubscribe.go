package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"most/core/logos"
	"most/core/people"
	"most/core/sources/gmail"
	"most/core/store"
)

// Unsubscribe (email.md "Unsubscribe"): offered only for mail that passed the authentication gate,
// run only on the user's confirmed tap. The unsubscribe URIs are read from the cached email when
// needed, never stored, logged or put in an error; only the web-page way hands its URI to the app,
// which opens it.

// stillReceivingMS is how long after an unsubscribe new mail counts as "still receiving".
const stillReceivingMS = 7 * 24 * 60 * 60 * 1000

// unsubHooks override how unsubscribing reaches the network, for tests.
type unsubHooks struct {
	// http is the one-click client; nil uses gmail.NewUnsubscribeClient.
	http *http.Client
	// mail sends a mailto: unsubscribe from an account; nil sends it through the account.
	mail func(ctx context.Context, accountID string, m gmail.MailtoMessage) error
}

// unsubSender is one sender as the app sees it.
type unsubSender struct {
	Address string `json:"address"`
	Name    string `json:"name,omitempty"`
	// Domain is the sender's organisational domain, named in the confirmation.
	Domain string `json:"domain"`
	// Method is how unsubscribing would work, "" when it is not offered.
	Method string `json:"method,omitempty"`
	// Reason says why it is not offered: no_header, not_authenticated or not_cached.
	Reason string `json:"reason,omitempty"`
	// AccountID and Account are the account that received the deciding email.
	AccountID string `json:"account_id,omitempty"`
	Account   string `json:"account,omitempty"`
	// ItemID is the thread's latest email from the sender, whose sender line carries the chip.
	ItemID         int64               `json:"item_id,omitempty"`
	Unsubscribed   *store.Unsubscribed `json:"unsubscribed,omitempty"`
	StillReceiving bool                `json:"still_receiving,omitempty"`

	latest *store.Item
	raw    []byte
}

func (c *Core) handleUnsubscribe(method string, params json.RawMessage) (any, bool, error) {
	switch method {
	case "email.unsubscribe.info":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		s, err := c.unsubSenderOf(c.ctx, p.ConversationID)
		if err != nil || s == nil {
			return nil, true, err
		}
		return s, true, nil

	case "email.unsubscribe.senders":
		// The distinct senders of several threads that offer Unsubscribe (email.md "Several senders
		// at once").
		p, err := parse[struct {
			ConversationIDs []int64 `json:"conversation_ids"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		list, err := c.unsubSenders(c.ctx, p.ConversationIDs)
		if list == nil {
			list = []*unsubSender{}
		}
		return map[string]any{"senders": list}, true, err

	case "email.unsubscribe":
		// Sent only after the user confirmed (safety.md): without confirmed nothing happens.
		p, err := parse[struct {
			ConversationID  int64   `json:"conversation_id"`
			ConversationIDs []int64 `json:"conversation_ids"`
			Archive         bool    `json:"archive"`
			Mute            bool    `json:"mute"`
			Bulk            bool    `json:"bulk"`
			Confirmed       bool    `json:"confirmed"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if !p.Confirmed {
			return nil, true, errors.New("unsubscribing needs the user's confirmation")
		}
		ids := p.ConversationIDs
		if p.ConversationID != 0 {
			ids = append(ids, p.ConversationID)
		}
		out, err := c.unsubscribe(c.ctx, ids, p.Archive, p.Mute, p.Bulk || len(ids) > 1)
		return out, true, err

	case "email.unsubscribe.mute":
		p, err := parse[struct {
			Address string `json:"address"`
			Muted   bool   `json:"muted"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		ok, err := c.Store.SetUnsubscribedMuted(c.ctx, p.Address, p.Muted)
		if err == nil && !ok {
			err = errors.New("you have not unsubscribed from this sender")
		}
		return map[string]any{"muted": p.Muted}, true, err
	}
	return nil, false, nil
}

// unsubSenderOf is the sender of an email thread's latest email from someone else, with what the
// sender's latest email offers; nil for a thread without one.
func (c *Core) unsubSenderOf(ctx context.Context, convID int64) (*unsubSender, error) {
	anchor, err := c.Store.LatestEmailFromOthers(ctx, convID)
	if err != nil || anchor == nil {
		return nil, err
	}
	ap, err := gmail.DecodePayload(anchor.Payload)
	if err != nil {
		return nil, err
	}
	addr := people.NormalizeEmail(ap.From.Addr)
	if addr == "" {
		return nil, nil
	}
	domain := logos.DomainOf(addr)
	s := &unsubSender{Address: addr, Name: ap.From.Name, Domain: logos.OrgDomain(domain), ItemID: anchor.ID}
	if s.Domain == "" {
		s.Domain = domain
	}
	latest, err := c.Store.LatestEmailFrom(ctx, addr)
	if err != nil {
		return nil, err
	}
	if latest == nil {
		latest = anchor
	}
	s.latest = latest
	if s.Unsubscribed, err = c.Store.UnsubscribedSender(ctx, addr); err != nil {
		return nil, err
	}
	if u := s.Unsubscribed; u != nil && latest.TS > u.TS+stillReceivingMS {
		s.StillReceiving = true
	}
	return s, c.prepareUnsubscribe(ctx, s, latest)
}

// prepareUnsubscribe checks one cached email's trusted headers. The caller chooses that message.
func (c *Core) prepareUnsubscribe(ctx context.Context, s *unsubSender, item *store.Item) error {
	s.AccountID = item.AccountID
	s.Account = c.accountAddress(ctx, item.AccountID)
	acc, err := c.Store.GetAccount(ctx, item.AccountID)
	if err != nil {
		return err
	}
	raw := c.cachedRaw(item)
	switch {
	case raw == nil:
		s.Reason = "not_cached"
	case acc == nil || !gmail.TopAuthResult(raw).Authenticated(acc.Network, s.Address):
		s.Reason = "not_authenticated"
	default:
		if s.Method = gmail.UnsubscribeOf(raw).Method(); s.Method == "" {
			s.Reason = "no_header"
		} else {
			s.raw = raw
		}
	}
	return nil
}

// accountAddress is an email account's own address.
func (c *Core) accountAddress(ctx context.Context, accountID string) string {
	if acc := c.gmailByID(accountID); acc != nil {
		return acc.Address()
	}
	if a, err := c.Store.GetAccount(ctx, accountID); err == nil && a != nil && a.RemoteName != "" {
		return a.RemoteName
	}
	_, addr, _ := strings.Cut(accountID, ":")
	return addr
}

// unsubSenders are the distinct senders of the threads that offer Unsubscribe, in thread order.
func (c *Core) unsubSenders(ctx context.Context, convIDs []int64) ([]*unsubSender, error) {
	var out []*unsubSender
	seen := map[string]bool{}
	for _, id := range convIDs {
		conv, err := c.Store.GetConversation(ctx, id)
		if err != nil {
			return nil, err
		}
		if conv == nil || conv.Kind != "email_thread" {
			continue
		}
		s, err := c.unsubSenderOf(ctx, id)
		if err != nil {
			return nil, err
		}
		if s == nil || s.Method == "" || seen[s.Address] {
			continue
		}
		seen[s.Address] = true
		out = append(out, s)
	}
	return out, nil
}

// unsubResult is what happened for one sender.
type unsubResult struct {
	Address string `json:"address"`
	Name    string `json:"name,omitempty"`
	Method  string `json:"method"`
	// Status is done, opened (the web page goes to the app), skipped (a web page in a bulk run) or
	// failed.
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	// OpenURL is the web page the app opens in the in-app browser.
	OpenURL  string `json:"open_url,omitempty"`
	Archived int    `json:"archived,omitempty"`
}

// unsubscribe handles every distinct sender of the threads, each by its preferred way. A web page
// is handed to the app only for a single thread; in a bulk run it is skipped.
func (c *Core) unsubscribe(ctx context.Context, convIDs []int64, archive, mute, bulk bool) (map[string]any, error) {
	senders, err := c.unsubSenders(ctx, convIDs)
	if err != nil {
		return nil, err
	}
	if len(senders) == 0 {
		return nil, errors.New("these emails offer no way to unsubscribe")
	}
	results := make([]unsubResult, 0, len(senders))
	done, failed := 0, 0
	for _, s := range senders {
		r := unsubResult{Address: s.Address, Name: s.Name, Method: s.Method}
		if bulk && s.Method == gmail.UnsubBrowser {
			r.Status = "skipped"
			results = append(results, r)
			continue
		}
		openURL, rerr := c.requestUnsubscribe(ctx, s)
		r.OpenURL = openURL
		if rerr != nil {
			r.Status, r.Error = "failed", rerr.Error()
			failed++
			results = append(results, r)
			continue
		}
		if err = c.Store.SetUnsubscribed(ctx, s.Address, s.AccountID, s.Method, c.now().UnixMilli(), mute); err != nil {
			return nil, err
		}
		r.Status = "done"
		if s.Method == gmail.UnsubBrowser {
			r.Status = "opened"
		}
		done++
		if archive {
			r.Archived = c.archiveSenderThreads(ctx, s.AccountID, s.Address)
		}
		results = append(results, r)
	}
	c.log.Info().Int("senders", len(senders)).Int("done", done).Int("failed", failed).Msg("Unsubscribed")
	return map[string]any{"results": results, "done": done, "failed": failed}, nil
}

// requestUnsubscribe performs the already-confirmed method picked from the trusted raw email.
func (c *Core) requestUnsubscribe(ctx context.Context, s *unsubSender) (string, error) {
	u := gmail.UnsubscribeOf(s.raw)
	switch s.Method {
	case gmail.UnsubOneClick:
		client := c.unsub.http
		if client == nil {
			client = gmail.NewUnsubscribeClient()
		}
		return "", gmail.OneClickUnsubscribe(ctx, client, u.HTTPS)
	case gmail.UnsubMailto:
		m, ok := gmail.ParseMailto(u.Mailto)
		if !ok {
			return "", errors.New("the unsubscribe email is unavailable")
		}
		return "", c.sendUnsubscribeMail(ctx, s.AccountID, m)
	case gmail.UnsubBrowser:
		return u.HTTPS, nil
	default:
		return "", errors.New("this email has no trusted unsubscribe method")
	}
}

// sendUnsubscribeMail sends a mailto: unsubscribe from the receiving account, through the normal
// sending path.
func (c *Core) sendUnsubscribeMail(ctx context.Context, accountID string, m gmail.MailtoMessage) error {
	if c.unsub.mail != nil {
		return c.unsub.mail(ctx, accountID, m)
	}
	acc := c.gmailByID(accountID)
	if acc == nil {
		return errors.New("the account that received this email is not connected")
	}
	if _, err := acc.SendNew(ctx, []gmail.Address{{Addr: m.To}}, nil, m.Subject, m.Body); err != nil {
		// The error may name the address, which can carry a token.
		return errors.New("the unsubscribe email could not be sent")
	}
	return nil
}

// archiveSenderThreads archives the account's email threads whose emails from others all come from
// the sender, as the thread's Archive would; it returns how many.
func (c *Core) archiveSenderThreads(ctx context.Context, accountID, address string) int {
	acc := c.gmailByID(accountID)
	if acc == nil {
		return 0
	}
	ids, err := c.Store.ConversationsOnlyFrom(ctx, accountID, address)
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to list the threads to archive after unsubscribing")
		return 0
	}
	n := 0
	for _, id := range ids {
		if err = acc.Action(ctx, id, 0, "archive", ""); err != nil {
			c.log.Warn().Err(err).Msg("Failed to archive a thread after unsubscribing")
			continue
		}
		n++
	}
	return n
}

// emailSenderMuted reports whether an email is from an unsubscribed sender the user muted.
func (c *Core) emailSenderMuted(ctx context.Context, it *store.Item) bool {
	if it == nil || it.Kind != "email" {
		return false
	}
	muted, err := c.Store.EmailSenderMuted(ctx, it)
	return err == nil && muted
}
