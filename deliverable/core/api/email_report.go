package api

import (
	"encoding/json"
	"errors"
	"fmt"

	"most/core/logos"
	"most/core/people"
	"most/core/sources/gmail"
	"most/core/store"
)

const (
	reportUnsubscribe = "unsubscribe"
	reportMute        = "mute"
	reportArchive     = gmail.ActionArchive
	reportSpam        = gmail.ActionSpam
	reportHide        = gmail.ActionHide
	reportNotSpam     = gmail.ActionNotSpam
)

type emailReportRequest struct {
	ConversationID    int64    `json:"conversation_id"`
	ItemID            int64    `json:"item_id"`
	AccountID         string   `json:"account_id"`
	Actions           []string `json:"actions"`
	UnsubscribeMethod string   `json:"unsubscribe_method"`
	Confirmed         bool     `json:"confirmed"`
}

type emailReportOptions struct {
	Mute                bool `json:"mute"`
	Archive             bool `json:"archive"`
	Spam                bool `json:"spam"`
	SpamIncludesArchive bool `json:"spam_includes_archive"`
	Hide                bool `json:"hide"`
	// NotSpamCheck means the app may ask email.report.not_spam whether Not spam applies: the email
	// is one mux moved to Spam or Junk on an IMAP account. The options never wait for that check.
	NotSpamCheck bool `json:"not_spam_check"`
	// SpamRoute and ArchiveRoute are "server" or "local" on a generic IMAP account.
	SpamRoute    string       `json:"spam_route,omitempty"`
	ArchiveRoute string       `json:"archive_route,omitempty"`
	Unsubscribe  *unsubSender `json:"unsubscribe,omitempty"`
	// Provider is the receiving account's network ("gmail", "outlook", "imap", "pop3").
	Provider string `json:"provider,omitempty"`
	// ThreadSize is how many emails of the provider thread Archive, Spam and Hide cover.
	ThreadSize    int    `json:"thread_size,omitempty"`
	ThreadSubject string `json:"thread_subject,omitempty"`
	// Already lists what has happened to the email: "spam", "trash", "archived", "unsubscribed",
	// or "removed" for an email no longer stored for another reason (email.md, Already handled).
	Already []string `json:"already,omitempty"`
}

type emailReportResult struct {
	Action  string `json:"action"`
	Status  string `json:"status"`
	Detail  string `json:"detail,omitempty"`
	OpenURL string `json:"open_url,omitempty"`
}

type emailReportTarget struct {
	Options emailReportOptions
	Item    *store.Item
	Account *gmail.Account
	// Gone means the email is no longer stored; only thread actions on its conversation remain.
	Gone bool
	// Mark is the record of the Spam or Trash move of a gone email.
	Mark *gmail.ReportedEmail
}

// emailReportTarget checks the selected email. An email mux already moved, or one that is no longer
// stored, is a state the popup shows, not an error (email.md, Report an email, Already handled).
func (c *Core) emailReportTarget(p emailReportRequest) (*emailReportTarget, error) {
	it, err := c.Store.GetItem(c.ctx, p.ItemID)
	if err != nil {
		return nil, fmt.Errorf("could not read the stored email: %w", err)
	}
	if it != nil && (it.Kind != "email" || it.AccountID != p.AccountID) {
		return nil, errors.New("the selected email belongs to another account")
	}
	if it == nil || it.ConversationID != p.ConversationID {
		return c.goneReportTarget(p, it != nil)
	}
	conv, err := c.Store.GetConversation(c.ctx, it.ConversationID)
	if err != nil {
		return nil, fmt.Errorf("could not read the email thread: %w", err)
	}
	if conv == nil || conv.Kind != "email_thread" || conv.AccountID != it.AccountID || !isEmailNetwork(conv.Network) {
		return nil, errors.New("the email thread's account is unavailable")
	}
	payload, err := gmail.DecodePayload(it.Payload)
	if err != nil {
		return nil, errors.New("the stored email could not be read")
	}
	target := &emailReportTarget{Item: it, Account: c.gmailAccount(conv)}
	target.Options.Mute = !conv.Muted
	target.Options.Provider = conv.Network
	target.Options.ThreadSubject = conv.Title
	target.Options.ThreadSize = 1
	if target.Account != nil {
		actions := target.Account.ReportMailActions(c.ctx, it, payload)
		target.Options.Archive = actions.Archive
		target.Options.Spam = actions.Spam
		target.Options.SpamIncludesArchive = actions.SpamIncludesArchive
		target.Options.Hide = actions.Hide
		target.Options.SpamRoute, target.Options.ArchiveRoute = actions.SpamRoute, actions.ArchiveRoute
		target.Options.ThreadSize = max(actions.ThreadSize, 1)
		if actions.Archived && !it.FromMe {
			target.Options.Already = append(target.Options.Already, "archived")
		}
	}
	address := people.NormalizeEmail(payload.From.Addr)
	if it.FromMe || address == "" {
		return target, nil
	}
	record, err := c.Store.UnsubscribedSender(c.ctx, address)
	if err != nil {
		return nil, fmt.Errorf("could not read the unsubscribe state: %w", err)
	}
	if record != nil {
		target.Options.Already = append(target.Options.Already, "unsubscribed")
		return target, nil
	}
	domain := logos.DomainOf(address)
	sender := &unsubSender{Address: address, Domain: logos.OrgDomain(domain)}
	if sender.Domain == "" {
		sender.Domain = domain
	}
	if err = c.prepareUnsubscribe(c.ctx, sender, it); err != nil {
		return nil, fmt.Errorf("could not check the unsubscribe headers: %w", err)
	}
	if sender.Method != "" && (sender.Method != gmail.UnsubMailto || target.Account != nil && target.Account.CanSend()) {
		target.Options.Unsubscribe = sender
	}
	return target, nil
}

// goneReportTarget is an email no longer stored in the selected thread: one mux moved to Spam or
// Trash, or one that left for another reason (deleted or moved elsewhere, or re-threaded).
func (c *Core) goneReportTarget(p emailReportRequest, rethreaded bool) (*emailReportTarget, error) {
	target := &emailReportTarget{Gone: true}
	state := "removed"
	mark, err := gmail.ReportedState(c.ctx, c.Store, p.AccountID, p.ItemID, p.ConversationID)
	if err != nil {
		return nil, fmt.Errorf("could not read the email's report state: %w", err)
	}
	if mark != nil && !rethreaded {
		state = mark.State
		target.Mark = mark
		if acc := c.gmailByID(p.AccountID); acc != nil && acc.CanCheckJunk() && mark.State == "spam" && mark.MessageID != "" {
			target.Account = acc
			target.Options.NotSpamCheck = true
		}
	}
	target.Options.Already = []string{state}
	if mark != nil && mark.Sender != "" {
		record, err := c.Store.UnsubscribedSender(c.ctx, mark.Sender)
		if err != nil {
			return nil, fmt.Errorf("could not read the unsubscribe state: %w", err)
		}
		if record != nil {
			target.Options.Already = append(target.Options.Already, "unsubscribed")
		}
	}
	conv, err := c.Store.GetConversation(c.ctx, p.ConversationID)
	if err != nil {
		return nil, fmt.Errorf("could not read the email thread: %w", err)
	}
	if conv != nil && conv.Kind == "email_thread" && conv.AccountID == p.AccountID {
		target.Options.Mute = !conv.Muted
		target.Options.Provider = conv.Network
		target.Options.ThreadSubject = conv.Title
	}
	return target, nil
}

func (c *Core) handleEmailReport(method string, params json.RawMessage) (any, error) {
	p, err := parse[emailReportRequest](params)
	if err != nil {
		return nil, err
	}
	switch method {
	case "email.report.options":
		target, err := c.emailReportTarget(p)
		if err != nil {
			return nil, err
		}
		return target.Options, nil
	case "email.report.not_spam":
		// Separate from the options so the popup never waits on the server (email.md, Not spam).
		target, err := c.emailReportTarget(p)
		if err != nil {
			return nil, err
		}
		available := target.Options.NotSpamCheck && target.Account.JunkHolds(c.ctx, target.Mark.MessageID)
		return map[string]bool{"available": available}, nil
	}
	if !p.Confirmed || len(p.Actions) == 0 {
		return nil, errors.New("select and confirm the email actions before applying")
	}
	selected := map[string]bool{}
	for _, action := range p.Actions {
		switch action {
		case reportUnsubscribe, reportMute, reportArchive, reportSpam, reportHide, reportNotSpam:
			selected[action] = true
		default:
			return nil, errors.New("unsupported email report action")
		}
	}

	// Serialize confirmation on this core. A double application sees the completed provider/local
	// state instead of starting another request from the old message state.
	c.emailReportMu.Lock()
	defer c.emailReportMu.Unlock()
	target, err := c.emailReportTarget(p)
	if err != nil {
		return nil, err
	}
	if target.Gone {
		// Replays and stale views never act on an email that already left the thread; only Mute of
		// its thread and Not spam remain.
		for action := range selected {
			if !(action == reportMute && target.Options.Mute) && !(action == reportNotSpam && target.Options.NotSpamCheck) {
				return nil, errors.New("this email was already moved; reopen Report")
			}
		}
	}
	if !target.Gone && selected[reportNotSpam] {
		return nil, errors.New("this email is not in Spam")
	}
	results := []emailReportResult{}
	if selected[reportUnsubscribe] {
		results = append(results, c.applyReportUnsubscribe(target.Options.Unsubscribe, p.UnsubscribeMethod))
	}
	if selected[reportMute] {
		result := emailReportResult{Action: reportMute, Status: "done"}
		if err := c.Store.SetConversationMuted(c.ctx, p.ConversationID, true); err != nil {
			result.Status, result.Detail = "failed", "could not mute this thread in mux"
		} else {
			(*sink)(c).ConversationChanged(c.ctx, p.ConversationID)
		}
		results = append(results, result)
	}
	archiveIncluded := selected[reportSpam] && target.Options.SpamIncludesArchive
	if selected[reportSpam] {
		result := c.applyReportMailbox(target, reportSpam)
		results = append(results, result)
		if archiveIncluded && selected[reportArchive] {
			result.Action = reportArchive
			if result.Status == "done" {
				result.Detail = "included in the move to Spam"
			}
			results = append(results, result)
		}
	}
	if selected[reportArchive] && !archiveIncluded {
		results = append(results, c.applyReportMailbox(target, reportArchive))
	}
	if selected[reportHide] {
		results = append(results, c.applyReportMailbox(target, reportHide))
	}
	if selected[reportNotSpam] {
		result := emailReportResult{Action: reportNotSpam, Status: "done", Detail: "Moved back to the Inbox"}
		applied, err := target.Account.RestoreFromJunk(c.ctx, p.ItemID, target.Mark.MessageID)
		switch {
		case !applied && errors.Is(err, gmail.ErrReportMailUnconfirmed):
			result.Status, result.Detail = "uncertain", err.Error()
		case !applied:
			result.Status, result.Detail = "failed", err.Error()
		case err != nil:
			result.Detail = err.Error()
		}
		results = append(results, result)
	}
	// Whether the thread left the Inbox, so a channel view showing only it can close (email.md,
	// Report an email, After Apply).
	left := false
	if selected[reportSpam] || selected[reportArchive] || selected[reportHide] {
		conv, err := c.Store.GetConversation(c.ctx, p.ConversationID)
		left = err == nil && (conv == nil || conv.Archived)
	}
	return map[string]any{"results": results, "conversation_left_inbox": left}, nil
}

func (c *Core) applyReportUnsubscribe(sender *unsubSender, reviewedMethod string) emailReportResult {
	result := emailReportResult{Action: reportUnsubscribe}
	if sender == nil || sender.Method != reviewedMethod {
		result.Status, result.Detail = "failed", "the unsubscribe option changed; reopen Report"
		return result
	}
	url, err := c.requestUnsubscribe(c.ctx, sender)
	if err != nil {
		// A POST or mail transmission can reach its destination even if its response gets lost.
		result.Status, result.Detail = "uncertain", "the unsubscribe was not confirmed"
		return result
	}
	if err := c.Store.SetUnsubscribed(c.ctx, sender.Address, sender.AccountID, sender.Method, c.now().UnixMilli(), false); err != nil {
		result.Status, result.Detail = "uncertain", "the unsubscribe could not be recorded"
		return result
	}
	result.Status, result.OpenURL = "done", url
	if url != "" {
		result.Status = "browser"
	}
	return result
}

func (c *Core) applyReportMailbox(target *emailReportTarget, action string) emailReportResult {
	result := emailReportResult{Action: action}
	if target.Account == nil || target.Item == nil ||
		(action == reportSpam && !target.Options.Spam) || (action == reportArchive && !target.Options.Archive) ||
		(action == reportHide && !target.Options.Hide) {
		result.Status, result.Detail = "failed", "this email action is no longer available"
		return result
	}
	applied, detail, err := target.Account.ApplyReportMailAction(c.ctx, target.Item, action)
	switch {
	case applied:
		result.Status, result.Detail = "done", detail
	case errors.Is(err, gmail.ErrReportMailUnconfirmed):
		result.Status = "uncertain"
	default:
		result.Status = "failed"
	}
	if err != nil {
		result.Detail = err.Error()
	}
	return result
}
