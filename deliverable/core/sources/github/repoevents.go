package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"most/core/store"
)

// Repository events (github.md "Repository events"): check suites, security alerts and releases
// share one conversation per account and repository. Each notification update is one item.

// RepoNotification is one notification of a repository events conversation.
type RepoNotification struct {
	Unread    bool   `json:"unread,omitempty"`
	Done      bool   `json:"done,omitempty"`
	Reason    string `json:"reason,omitempty"`
	UpdatedAt string `json:"updated_at"`
	// Synced is the updated_at an item was decided for; Shown is whether that update made one.
	Synced string `json:"synced,omitempty"`
	Shown  bool   `json:"shown,omitempty"`
	// The subject's detail read: its ETag and what it said, reused on a 304.
	ETag       string `json:"etag,omitempty"`
	Conclusion string `json:"conclusion,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Name       string `json:"name,omitempty"`
	URL        string `json:"html_url,omitempty"`
}

const (
	repoCIFailed      = "ci_failed"
	repoSecurityAlert = "security_alert"
	repoRelease       = "release"
)

// repoEventKind maps a notification subject to a repository event item type, or "".
func repoEventKind(subject string) string {
	switch subject {
	case "CheckSuite":
		return repoCIFailed
	case "RepositoryVulnerabilityAlert", "RepositoryDependabotAlertsThread", "RepositoryAdvisory":
		return repoSecurityAlert
	case "Release":
		return repoRelease
	}
	return ""
}

// repoNotificationSeen is the inbox's seen key of a repository event notification.
func repoNotificationSeen(id string) string { return "notification:" + id }

var repoDetailPath = regexp.MustCompile(`/repos/[^/]+/[^/]+/(check-suites|releases)/\d+$`)

type ghCheckSuite struct {
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HeadBranch string `json:"head_branch"`
}

type ghRelease struct {
	Name    string `json:"name"`
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
}

// ciFailedConclusion is a check suite conclusion that counts as a failure.
func ciFailedConclusion(c string) bool {
	switch c {
	case "failure", "timed_out", "startup_failure", "action_required":
		return true
	}
	return false
}

// ciFailedTitle reads a check suite notification's title when no conclusion is known.
func ciFailedTitle(title string) bool {
	t := strings.ToLower(title)
	return strings.Contains(t, "failed") || strings.Contains(t, "failure") || strings.Contains(t, "timed out")
}

// repoDetail reads a check suite or release once per new updated_at. A failed read leaves the
// notification's title to speak for it.
func (a *Account) repoDetail(ctx context.Context, n *ghNotification, kind string, rec *RepoNotification) error {
	subject := n.Subject.URL
	if subject == "" || !repoDetailPath.MatchString(subject) || a.client.Low() {
		return nil
	}
	var resp *Response
	var err error
	switch kind {
	case repoCIFailed:
		var suite ghCheckSuite
		if resp, err = a.client.GetJSON(ctx, subject, rec.ETag, &suite); err == nil && !resp.NotModified {
			rec.Conclusion, rec.Branch = suite.Conclusion, suite.HeadBranch
			if suite.Status != "" && suite.Status != "completed" {
				rec.Conclusion = ""
			}
		}
	case repoRelease:
		var rel ghRelease
		if resp, err = a.client.GetJSON(ctx, subject, rec.ETag, &rel); err == nil && !resp.NotModified {
			rec.Name = strings.TrimSpace(rel.Name)
			if rec.Name == "" {
				rec.Name = strings.TrimSpace(rel.TagName)
			}
			rec.URL = ""
			if strings.HasPrefix(rel.HTMLURL, "https://") {
				rec.URL = rel.HTMLURL
			}
		}
	default:
		return nil
	}
	if err != nil {
		if isStop(err) {
			return err
		}
		a.log.Debug().Err(err).Str("subject", n.Subject.Type).Msg("GitHub repository event detail not read; using its title")
		rec.ETag, rec.Conclusion, rec.Branch, rec.Name, rec.URL = "", "", "", "", ""
		return nil
	}
	if !resp.NotModified {
		rec.ETag = resp.ETag
	}
	return nil
}

// repoEventItem is an event's body and link, and whether it is an item at all.
func repoEventItem(n *ghNotification, kind string, rec *RepoNotification, repoURL string) (body, link string, show bool) {
	title := strings.TrimSpace(n.Subject.Title)
	switch kind {
	case repoCIFailed:
		failed := ciFailedConclusion(rec.Conclusion)
		if rec.Conclusion == "" {
			failed = ciFailedTitle(title)
		}
		if !failed {
			return "", "", false
		}
		body = "CI failed: " + title
		if rec.Branch != "" && !strings.Contains(title, rec.Branch) {
			body += " (" + rec.Branch + ")"
		}
		return body, repoURL + "/actions", true
	case repoSecurityAlert:
		link = repoURL + "/security"
		switch n.Subject.Type {
		case "RepositoryDependabotAlertsThread":
			link += "/dependabot"
		case "RepositoryAdvisory":
			link += "/advisories"
		}
		return "Security alert: " + title, link, true
	case repoRelease:
		name := rec.Name
		if name == "" {
			name = title
		}
		link = rec.URL
		if link == "" {
			link = repoURL + "/releases"
		}
		return "Released " + name, link, true
	}
	return "", "", false
}

// applyRepoEvent records one repository event notification and adds its item when it changed.
func (a *Account) applyRepoEvent(ctx context.Context, n *ghNotification, kind string, initialized bool) error {
	owner, name, found := strings.Cut(n.Repository.FullName, "/")
	if !found || owner == "" || name == "" || strings.Contains(name, "/") || n.ID == "" {
		return nil
	}
	st := a.opts.Store
	ref := store.GitHubThreadRef{AccountID: a.opts.AccountID, Owner: lower(owner), Repo: lower(name), Type: store.GitHubRepoEvents}
	ts, err := a.loadThread(ctx, ref)
	if err != nil {
		return err
	}
	if ts.Notifications == nil {
		ts.Notifications = map[string]*RepoNotification{}
	}
	rec := ts.Notifications[n.ID]
	if rec == nil {
		rec = &RepoNotification{}
		ts.Notifications[n.ID] = rec
	}
	rec.Unread, rec.Reason, rec.UpdatedAt, rec.Done = n.Unread, n.Reason, n.UpdatedAt, false
	if n.UpdatedAt >= ts.UpdatedAt {
		ts.UpdatedAt, ts.Reason = n.UpdatedAt, n.Reason
	}
	ts.Title = n.Repository.FullName
	repoURL := "https://github.com/" + n.Repository.FullName
	ts.URL = repoURL
	convID, _, err := st.ConversationIDByNativeID(ctx, ref.NativeID())
	if err != nil {
		return err
	}
	if rec.Synced != n.UpdatedAt {
		if err = a.repoDetail(ctx, n, kind, rec); err != nil {
			return err
		}
		body, link, show := repoEventItem(n, kind, rec, repoURL)
		rec.Shown = show
		if show {
			if convID == 0 {
				var created bool
				if convID, created, err = st.EnsureConversation(ctx, ref.NativeID(), a.opts.AccountID, "thread"); err != nil {
					return err
				}
				if created {
					if err = st.SetConversationThread(ctx, convID, "standalone", nil); err != nil {
						return err
					}
				}
			}
			alert := initialized && n.Unread && kind == repoCIFailed
			if err = a.storeRepoItem(ctx, convID, ref, n, kind, body, link, alert); err != nil {
				return err
			}
		}
		rec.Synced = n.UpdatedAt
	}
	repoEventsTally(ts)
	if err = a.saveThread(ctx, ref, ts); err != nil {
		return err
	}
	if convID == 0 {
		return nil
	}
	return a.finishConversation(ctx, convID, ref, ts)
}

// storeRepoItem inserts one repository event item; an item already stored is left as it is.
func (a *Account) storeRepoItem(ctx context.Context, convID int64, ref store.GitHubThreadRef, n *ghNotification, kind, body, link string, alert bool) error {
	st := a.opts.Store
	at := a.opts.Now()
	if t, err := time.Parse(time.RFC3339, n.UpdatedAt); err == nil {
		at = t
	}
	nativeID := a.opts.AccountID + "/" + strings.ToLower(ref.Owner+"/"+ref.Repo) + "/" + store.GitHubRepoEvents + "/" + kind + "/" +
		n.ID + "/" + strconv.FormatInt(at.Unix(), 10)
	if old, err := st.ItemByNativeID(ctx, nativeID); err != nil || old != nil {
		return err
	}
	p := &Payload{Type: kind, ThreadType: store.GitHubRepoEvents, Repo: n.Repository.FullName, Body: body, URL: link, UpdatedAt: n.UpdatedAt}
	raw, _ := json.Marshal(p)
	it := &store.Item{AccountID: a.opts.AccountID, ConversationID: convID, Kind: "github", NativeID: nativeID,
		TS: at.UnixMilli(), Summary: Summary(p), Payload: raw}
	inserted, err := st.InsertItem(ctx, it, false)
	if err != nil || !inserted {
		return err
	}
	if a.opts.Sink != nil {
		// Only recent activity notifies, never history.
		a.opts.Sink.ItemAdded(ctx, it, alert && a.opts.Now().Sub(at) < time.Hour)
	}
	return nil
}

// repoEventsTally sets a repository events conversation's unread and done state from its
// notifications that have an item, and returns its unread count.
func repoEventsTally(ts *ThreadState) int {
	unread, open := 0, false
	for _, rec := range ts.Notifications {
		if !rec.Shown || rec.Done {
			continue
		}
		open = true
		if rec.Unread {
			unread++
		}
	}
	ts.Unread, ts.Done = unread > 0, !open
	return unread
}

// archiveRepoEvents marks done the notifications GitHub no longer lists and forgets old ones.
func (a *Account) archiveRepoEvents(ctx context.Context, convID int64, ref store.GitHubThreadRef, ts *ThreadState, seen map[string]bool, now time.Time) error {
	changed := false
	for id, rec := range ts.Notifications {
		updated, err := time.Parse(time.RFC3339, rec.UpdatedAt)
		old := err != nil || now.Sub(updated) > firstWindow
		if old && (!rec.Unread || rec.Done) {
			delete(ts.Notifications, id)
			changed = true
			continue
		}
		if seen[repoNotificationSeen(id)] || rec.Done || old {
			continue
		}
		rec.Done, rec.Unread = true, false
		changed = true
	}
	if !changed {
		return nil
	}
	repoEventsTally(ts)
	if err := a.saveThread(ctx, ref, ts); err != nil {
		return err
	}
	return a.finishConversation(ctx, convID, ref, ts)
}

var errRepoEventsAction = errors.New("this action is not available for a repository's events")

// markRepoEventsRead marks each unread notification with an item read on GitHub.
func (a *Account) markRepoEventsRead(ctx context.Context, ref store.GitHubThreadRef, ts *ThreadState) error {
	for id, rec := range ts.Notifications {
		if !rec.Shown || rec.Done || !rec.Unread {
			continue
		}
		if _, err := a.client.Do(ctx, Request{Method: http.MethodPatch, Path: "/notifications/threads/" + id}); err != nil {
			return err
		}
		rec.Unread = false
		if err := a.saveThread(ctx, ref, ts); err != nil {
			return err
		}
	}
	repoEventsTally(ts)
	return a.saveThread(ctx, ref, ts)
}

// doneRepoEvents marks each open notification with an item done on GitHub.
func (a *Account) doneRepoEvents(ctx context.Context, ref store.GitHubThreadRef, ts *ThreadState) error {
	for id, rec := range ts.Notifications {
		if !rec.Shown || rec.Done {
			continue
		}
		if _, err := a.client.Do(ctx, Request{Method: http.MethodDelete, Path: "/notifications/threads/" + id}); err != nil {
			return err
		}
		rec.Done, rec.Unread = true, false
		if err := a.saveThread(ctx, ref, ts); err != nil {
			return err
		}
	}
	repoEventsTally(ts)
	return nil
}
