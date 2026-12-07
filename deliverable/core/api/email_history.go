package api

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"most/core/directory"
	"most/core/sources/gmail"
)

// The email history pass (directory.md "History pass"): each running Gmail, Outlook or IMAP account
// is a history target of the directory scheduler with one job that walks back through its mail,
// one page a step. It lists, searches and resolves nothing.

const (
	// historyMailDay is the most messages a day an email account's history pass reads.
	historyMailDay = 5000
	// historyMailPause is the least time between two pages.
	historyMailPause = time.Minute
)

// historyMail is the part of an email account the history pass uses.
type historyMail interface {
	HistoryPageSize() int
	HistoryStep(ctx context.Context, cursor string) (gmail.HistoryResult, error)
}

// emailHistoryTarget is one email account as a directory target with only its history job.
type emailHistoryTarget struct {
	network   string
	accountID string
	acc       historyMail
}

func (t *emailHistoryTarget) Network() string        { return t.network }
func (t *emailHistoryTarget) AccountID() string      { return t.accountID }
func (t *emailHistoryTarget) CanList() bool          { return false }
func (t *emailHistoryTarget) CanSearch() bool        { return false }
func (t *emailHistoryTarget) CanResolve(string) bool { return false }

func (t *emailHistoryTarget) ListPage(context.Context, string, int) (directory.Page, error) {
	return directory.Page{Completion: directory.PagePartial}, nil
}
func (t *emailHistoryTarget) Search(context.Context, string) ([]directory.Entry, error) {
	return nil, nil
}
func (t *emailHistoryTarget) Resolve(context.Context, string) (*directory.Entry, error) {
	return nil, nil
}

// historyJob is the account's one history job: a single pass (Every 0), a page a minute at most,
// and the day's pages that make 5,000 messages.
func (t *emailHistoryTarget) historyJob() directory.RosterJob {
	page := max(t.acc.HistoryPageSize(), 1)
	return directory.RosterJob{Name: t.network + ".history", Pause: historyMailPause, DayBudget: historyMailDay / page, History: true}
}

func (t *emailHistoryTarget) RosterJobs() []directory.RosterJob {
	return []directory.RosterJob{t.historyJob()}
}

func (t *emailHistoryTarget) RosterStep(ctx context.Context, job, cursor string) (directory.RosterStep, error) {
	if job != t.historyJob().Name {
		return directory.RosterStep{Done: true}, nil
	}
	res, err := t.acc.HistoryStep(ctx, cursor)
	if err != nil {
		return directory.RosterStep{}, classifyMailError(err)
	}
	return directory.RosterStep{Next: res.Next, Done: res.Done, Changed: res.Counted > 0,
		Read: res.Read, Total: res.Total, Reached: res.Reached}, nil
}

// mailThrottled are the IMAP answers of a server that is limiting the account (Gmail's [THROTTLED]
// and bandwidth limits, Outlook's throttling, too many connections).
var mailThrottled = []string{"throttl", "bandwidth limit", "too many simultaneous", "exceeded command", "too many connections"}

// classifyMailError turns an IMAP error into the directory's classes, so a limit or a rejected login
// stops the account's requests with backoff (directory.md "Rate limits").
func classifyMailError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gmail.ErrBadCredentials) {
		return fmt.Errorf("%w: %v", directory.ErrAuth, err)
	}
	msg := strings.ToLower(err.Error())
	for _, s := range mailThrottled {
		if strings.Contains(msg, s) {
			return &directory.RateLimitError{Err: err}
		}
	}
	return directory.Classify(err)
}

// emailHistoryTargets lists the running email accounts that have a history pass, by account.
func (c *Core) emailHistoryTargets() []directory.Target {
	c.mu.Lock()
	var out []directory.Target
	for id, h := range c.gmail {
		if h == nil || h.acc == nil || !h.acc.HasHistory() {
			continue
		}
		out = append(out, &emailHistoryTarget{network: h.acc.Provider().Network, accountID: id, acc: h.acc})
	}
	c.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].AccountID() < out[j].AccountID() })
	return out
}

// schedulerTargets are the directory scheduler's accounts: every chat account and every email
// account's history pass.
func (c *Core) schedulerTargets() []directory.Target {
	return append(c.directoryTargets(), c.emailHistoryTargets()...)
}
