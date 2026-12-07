// Package githubtest is a fake GitHub API for tests: the notifications inbox, issues, pull requests,
// comments, reviews, check runs, reactions, a little GraphQL for discussions, and the device flow.
// It never talks to the real GitHub.
package githubtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Comment is one issue, review or discussion comment.
type Comment struct {
	ID        int64
	NodeID    string
	User      string
	Body      string
	CreatedAt time.Time
	Path      string
	Line      int
	Reactions map[string]int
}

// Review is one pull request review.
type Review struct {
	ID    int64
	User  string
	Body  string
	State string
	At    time.Time
}

// Thread is one issue, pull request or discussion.
type Thread struct {
	Repo           string // owner/name
	Number         int
	Type           string // Issue, PullRequest or Discussion
	Title          string
	User           string
	Body           string
	State          string
	Merged         bool
	Draft          bool
	HeadSHA        string
	Checks         []string // conclusions; "" for a run in progress
	Created        time.Time
	Comments       []*Comment
	Reviews        []*Review
	ReviewComments []*Comment
	Assignees      []string
	Reviewers      []string // nil omits the individual request evidence
	RequestedTeams []string

	// Repository events: a CheckSuite's conclusion and branch, a Release's name and tag. Their
	// subject URL is the check suite or release Number (none when 0); DetailBroken answers it 500.
	Conclusion   string
	Branch       string
	Tag          string
	DetailBroken bool

	// Notification.
	NotificationID string
	Reason         string
	Unread         bool
	Updated        time.Time
	Done           bool
	Ignored        bool
}

// Server is the fake API.
type Server struct {
	*httptest.Server
	Token string

	mu           sync.Mutex
	Threads      []*Thread
	Users        map[string]string // login -> public email
	nextID       int64
	lastModified time.Time
	// RateLimited answers the next request with a secondary rate limit of RetryAfter seconds.
	RateLimited int
	// Requests counts requests by "METHOD path".
	Requests []string
	// Notified counts 304 answers.
	NotModified int
	// DeviceClient is the OAuth App client ID the device flow accepts; DevicePending is how many
	// polls answer authorization_pending first.
	DeviceClient  string
	DevicePending int
	// Following is who the token's user follows (/user/following/{login}).
	Following map[string]bool
	// Login is the token's user ("Matus" when empty).
	Login string
	// Scopes is the X-OAuth-Scopes header of every answer ("-" for none, as for a fine-grained token).
	Scopes string
	// SSO answers the inbox with 403 and an X-GitHub-SSO header, as for an organisation token not
	// authorised for SAML single sign-on.
	SSO bool
	// InboxForbidden answers the inbox with 403, as GitHub does for fine-grained tokens.
	InboxForbidden bool
	// RepoInvites and OrgInvites are the pending invitations (requests.md); accepting or declining
	// one removes it, and Answered records each as "accept <id>" or "decline <id>".
	RepoInvites []*RepoInvite
	OrgInvites  []string
	Answered    []string
	// Teams are the user's teams as "org/slug"; TeamsForbidden answers /user/teams with 403, as
	// for a token without the scope to list them.
	Teams          []string
	TeamsForbidden bool
	// People is the people pass's data (people.go).
	People *PeopleData
	// Remaining and Reset are the rate limit every answer reports (limit − 10 and an hour from
	// the first request when unset).
	Remaining int
	Reset     time.Time
}

// RepoInvite is one pending repository invitation.
type RepoInvite struct {
	ID      int64
	Repo    string
	Inviter string
}

// New starts a fake GitHub that accepts token.
func New(token string) *Server {
	s := &Server{Token: token, Users: map[string]string{}, nextID: 1000, Scopes: "notifications, repo, read:org, read:user", lastModified: time.Now().Add(-time.Hour).Truncate(time.Second)}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Touch marks the inbox changed, as GitHub does when a notification changes.
func (s *Server) Touch() {
	s.mu.Lock()
	s.lastModified = s.lastModified.Add(time.Minute)
	s.mu.Unlock()
}

// Add adds a thread and returns it.
func (s *Server) Add(t *Thread) *Thread {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.NotificationID == "" {
		s.nextID++
		t.NotificationID = strconv.FormatInt(s.nextID, 10)
	}
	if t.State == "" {
		t.State = "open"
	}
	s.Threads = append(s.Threads, t)
	s.lastModified = s.lastModified.Add(time.Minute)
	return t
}

// AddComment adds a comment to a thread, as someone else posting it.
func (s *Server) AddComment(t *Thread, user, body string, at time.Time) *Comment {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	c := &Comment{ID: s.nextID, NodeID: fmt.Sprintf("C_%d", s.nextID), User: user, Body: body, CreatedAt: at}
	t.Comments = append(t.Comments, c)
	t.Updated, t.Unread, t.Done = at, true, false
	s.lastModified = s.lastModified.Add(time.Minute)
	return c
}

// Lock runs f with the server locked, to change threads.
func (s *Server) Lock(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
	s.lastModified = s.lastModified.Add(time.Minute)
}

// Count returns how many requests matched "METHOD path-prefix".
func (s *Server) Count(prefix string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.Requests {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func user(login string) map[string]any {
	typ := "User"
	if strings.HasSuffix(login, "[bot]") {
		typ = "Bot"
	}
	return map[string]any{"login": login, "type": typ}
}

func reactions(m map[string]int) map[string]any {
	out := map[string]any{"total_count": 0}
	for _, k := range []string{"+1", "-1", "laugh", "hooray", "confused", "heart", "rocket", "eyes"} {
		out[k] = m[k]
	}
	return out
}

func (s *Server) find(repo string, number int) *Thread {
	for _, t := range s.Threads {
		if strings.EqualFold(t.Repo, repo) && t.Number == number {
			return t
		}
	}
	return nil
}

func (s *Server) findComment(id int64) (*Thread, *Comment) {
	for _, t := range s.Threads {
		for _, c := range append(append([]*Comment{}, t.Comments...), t.ReviewComments...) {
			if c.ID == id {
				return t, c
			}
		}
	}
	return nil, nil
}

var (
	repoRe     = regexp.MustCompile(`^/repos/([^/]+)/([^/]+)/(.*)$`)
	threadPath = regexp.MustCompile(`^/notifications/threads/(\d+)(/subscription)?$`)
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// etag answers 304 when the client's ETag matches the body's.
func etag(w http.ResponseWriter, r *http.Request, v any) {
	raw, _ := json.Marshal(v)
	tag := fmt.Sprintf(`"%x"`, len(raw)*31+int(sum(raw)))
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("ETag", tag)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func sum(b []byte) uint32 {
	var h uint32 = 2166136261
	for _, c := range b {
		h = (h ^ uint32(c)) * 16777619
	}
	return h
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/login/") {
		s.serveDevice(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/avatars/") {
		s.serveAvatar(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Requests = append(s.Requests, r.Method+" "+r.URL.Path)
	if r.Header.Get("Authorization") != "Bearer "+s.Token {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
		return
	}
	if s.Scopes != "-" {
		w.Header().Set("X-OAuth-Scopes", s.Scopes)
	}
	limit := s.people().Limit
	if limit == 0 {
		limit = 5000
	}
	resource := "core"
	if r.URL.Path == "/graphql" {
		resource = "graphql"
	}
	w.Header().Set("X-RateLimit-Resource", resource)
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	remaining := limit - 10
	if s.Remaining > 0 {
		remaining = s.Remaining
	}
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	if s.Reset.IsZero() {
		s.Reset = time.Now().Add(time.Hour).Truncate(time.Second)
	}
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(s.Reset.Unix(), 10))
	if s.RateLimited > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(s.RateLimited))
		s.RateLimited = 0
		writeJSON(w, http.StatusForbidden, map[string]string{"message": "You have exceeded a secondary rate limit."})
		return
	}
	body, _ := io.ReadAll(r.Body)
	p := r.URL.Path
	if p == "/graphql" && strings.Contains(string(body), "#people") {
		s.servePeopleGraphQL(w, body)
		return
	}
	if s.servePeople(w, r, p) {
		return
	}
	switch {
	case p == "/user":
		if s.Login != "" {
			writeJSON(w, 200, map[string]any{"login": s.Login, "name": ""})
			return
		}
		writeJSON(w, 200, map[string]any{"login": "Matus", "name": "Matus Faro"})
	case strings.HasPrefix(p, "/users/"):
		login := strings.TrimPrefix(p, "/users/")
		writeJSON(w, 200, map[string]any{"login": login, "name": strings.ToUpper(login[:1]) + login[1:], "email": s.Users[login]})
	case p == "/user/repository_invitations" && r.Method == http.MethodGet:
		out := []any{}
		for _, inv := range s.RepoInvites {
			out = append(out, map[string]any{"id": inv.ID, "permissions": "write", "created_at": "2026-01-02T03:04:05Z",
				"html_url":   "https://github.com/" + inv.Repo + "/invitations",
				"repository": map[string]any{"full_name": inv.Repo, "html_url": "https://github.com/" + inv.Repo},
				"inviter":    user(inv.Inviter)})
		}
		etag(w, r, out)
	case strings.HasPrefix(p, "/user/repository_invitations/"):
		idStr := strings.TrimPrefix(p, "/user/repository_invitations/")
		for i, inv := range s.RepoInvites {
			if strconv.FormatInt(inv.ID, 10) == idStr {
				s.RepoInvites = append(s.RepoInvites[:i], s.RepoInvites[i+1:]...)
				verb := "accept"
				if r.Method == http.MethodDelete {
					verb = "decline"
				}
				s.Answered = append(s.Answered, verb+" "+idStr)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
	case strings.HasPrefix(p, "/user/following/"):
		login := strings.TrimPrefix(p, "/user/following/")
		if s.Following == nil {
			s.Following = map[string]bool{}
		}
		if r.Method == http.MethodPut {
			s.Following[login] = true
		} else if !s.Following[login] {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case p == "/user/teams" && r.Method == http.MethodGet:
		if s.TeamsForbidden {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "Resource not accessible by personal access token"})
			return
		}
		out := []any{}
		for _, t := range s.Teams {
			org, slug, _ := strings.Cut(t, "/")
			out = append(out, map[string]any{"slug": slug, "name": strings.ToUpper(slug[:1]) + slug[1:], "organization": map[string]any{"login": org}})
		}
		etag(w, r, out)
	case p == "/user/memberships/orgs" && r.Method == http.MethodGet:
		out := []any{}
		for _, org := range s.OrgInvites {
			out = append(out, map[string]any{"state": "pending", "role": "member", "organization": map[string]any{"login": org}})
		}
		etag(w, r, out)
	case strings.HasPrefix(p, "/user/memberships/orgs/") && r.Method == http.MethodPatch:
		org := strings.TrimPrefix(p, "/user/memberships/orgs/")
		for i, o := range s.OrgInvites {
			if o == org && strings.Contains(string(body), `"active"`) {
				s.OrgInvites = append(s.OrgInvites[:i], s.OrgInvites[i+1:]...)
				s.Answered = append(s.Answered, "accept "+org)
				writeJSON(w, 200, map[string]any{"state": "active"})
				return
			}
		}
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
	case p == "/notifications" && r.Method == http.MethodGet:
		if s.InboxForbidden {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "Resource not accessible by personal access token"})
			return
		}
		if s.SSO {
			w.Header().Set("X-GitHub-SSO", "required; url=https://github.com/orgs/initech/sso?authorization_request=abc")
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "Resource protected by organization SAML enforcement."})
			return
		}
		w.Header().Set("X-Poll-Interval", "60")
		lm := s.lastModified.UTC().Format(http.TimeFormat)
		if r.Header.Get("If-Modified-Since") == lm {
			s.NotModified++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Last-Modified", lm)
		var out []map[string]any
		for _, t := range s.Threads {
			if t.Done {
				continue
			}
			kind := "issues"
			switch t.Type {
			case "PullRequest":
				kind = "pulls"
			case "CheckSuite":
				kind = "check-suites"
			case "Release":
				kind = "releases"
			}
			subjectURL := any(fmt.Sprintf("%s/repos/%s/%s/%d", s.URL, t.Repo, kind, t.Number))
			switch t.Type {
			case "Discussion", "RepositoryVulnerabilityAlert", "RepositoryDependabotAlertsThread", "RepositoryAdvisory":
				subjectURL = nil
			case "CheckSuite", "Release":
				if t.Number == 0 {
					subjectURL = nil
				}
			}
			owner, name, _ := strings.Cut(t.Repo, "/")
			out = append(out, map[string]any{
				"id": t.NotificationID, "unread": t.Unread, "reason": t.Reason, "updated_at": ts(t.Updated),
				"subject":    map[string]any{"title": t.Title, "url": subjectURL, "type": t.Type},
				"repository": map[string]any{"full_name": t.Repo, "name": name, "owner": user(owner)},
			})
		}
		writeJSON(w, 200, out)
	case threadPath.MatchString(p):
		m := threadPath.FindStringSubmatch(p)
		var t *Thread
		for _, x := range s.Threads {
			if x.NotificationID == m[1] {
				t = x
			}
		}
		if t == nil {
			writeJSON(w, 404, map[string]string{"message": "Not Found"})
			return
		}
		switch {
		case m[2] != "" && r.Method == http.MethodPut:
			t.Ignored = true
			writeJSON(w, 200, map[string]any{"ignored": true})
		case r.Method == http.MethodPatch:
			t.Unread = false
			w.WriteHeader(http.StatusResetContent)
		case r.Method == http.MethodDelete:
			t.Done = true
			w.WriteHeader(http.StatusNoContent)
		}
		s.lastModified = s.lastModified.Add(time.Minute)
	case p == "/graphql":
		s.serveGraphQL(w, body)
	case repoRe.MatchString(p):
		m := repoRe.FindStringSubmatch(p)
		s.serveRepo(w, r, m[1]+"/"+m[2], m[3], body)
	default:
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
	}
}

func (s *Server) serveRepo(w http.ResponseWriter, r *http.Request, repo, rest string, body []byte) {
	parts := strings.Split(rest, "/")
	since, _ := time.Parse(time.RFC3339, r.URL.Query().Get("since"))
	commentJSON := func(c *Comment) map[string]any {
		return map[string]any{"id": c.ID, "node_id": c.NodeID, "body": c.Body, "user": user(c.User), "html_url": fmt.Sprintf("https://github.com/%s#c%d", repo, c.ID),
			"created_at": ts(c.CreatedAt), "updated_at": ts(c.CreatedAt), "reactions": reactions(c.Reactions), "path": c.Path, "line": c.Line,
			"diff_hunk": "@@ -1 +1 @@\n-old\n+new"}
	}
	// Reactions.
	if n := len(parts); n >= 2 && parts[n-1] == "reactions" || n >= 3 && parts[n-2] == "reactions" {
		var in struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(body, &in)
		s.nextID++
		if r.Method == http.MethodPost {
			writeJSON(w, 201, map[string]any{"id": s.nextID, "content": in.Content})
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	switch {
	case len(parts) == 2 && (parts[0] == "check-suites" || parts[0] == "releases"):
		n, _ := strconv.Atoi(parts[1])
		var t *Thread
		for _, x := range s.Threads {
			if strings.EqualFold(x.Repo, repo) && x.Number == n && (x.Type == "CheckSuite") == (parts[0] == "check-suites") && x.Type != "Issue" {
				t = x
			}
		}
		if t == nil {
			writeJSON(w, 404, map[string]string{"message": "Not Found"})
			return
		}
		if t.DetailBroken {
			writeJSON(w, 500, map[string]string{"message": "Server Error"})
			return
		}
		if parts[0] == "check-suites" {
			etag(w, r, map[string]any{"status": "completed", "conclusion": t.Conclusion, "head_branch": t.Branch})
			return
		}
		etag(w, r, map[string]any{"name": t.Title, "tag_name": t.Tag, "html_url": fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, t.Tag)})
	case len(parts) == 2 && parts[0] == "issues" || len(parts) == 2 && parts[0] == "pulls":
		n, _ := strconv.Atoi(parts[1])
		t := s.find(repo, n)
		if t == nil {
			writeJSON(w, 404, map[string]string{"message": "Not Found"})
			return
		}
		if parts[0] == "pulls" {
			pull := map[string]any{"state": t.State, "draft": t.Draft, "merged": t.Merged, "head": map[string]any{"sha": t.HeadSHA}}
			if t.Reviewers != nil {
				reviewers := []map[string]any{}
				for _, login := range t.Reviewers {
					reviewers = append(reviewers, user(login))
				}
				pull["requested_reviewers"] = reviewers
			}
			if t.RequestedTeams != nil {
				teams := []map[string]any{}
				for _, slug := range t.RequestedTeams {
					teams = append(teams, map[string]any{"slug": slug})
				}
				pull["requested_teams"] = teams
			}
			etag(w, r, pull)
			return
		}
		issue := map[string]any{"id": int64(n) * 7, "node_id": fmt.Sprintf("I_%d", n), "number": n, "title": t.Title, "state": t.State, "body": t.Body,
			"user": user(t.User), "html_url": fmt.Sprintf("https://github.com/%s/issues/%d", repo, n), "created_at": ts(t.Created),
			"updated_at": ts(t.Created), "reactions": reactions(nil)}
		if t.Assignees != nil {
			assignees := []map[string]any{}
			for _, login := range t.Assignees {
				assignees = append(assignees, user(login))
			}
			issue["assignees"] = assignees
		}
		if t.Type == "PullRequest" {
			merged := ""
			if t.Merged {
				merged = ts(t.Created)
			}
			issue["pull_request"] = map[string]any{"merged_at": merged}
		}
		etag(w, r, issue)
	case len(parts) == 3 && parts[0] == "issues" && parts[2] == "comments":
		n, _ := strconv.Atoi(parts[1])
		t := s.find(repo, n)
		if t == nil {
			writeJSON(w, 404, map[string]string{"message": "Not Found"})
			return
		}
		if r.Method == http.MethodPost {
			var in struct {
				Body string `json:"body"`
			}
			_ = json.Unmarshal(body, &in)
			s.nextID++
			c := &Comment{ID: s.nextID, NodeID: fmt.Sprintf("C_%d", s.nextID), User: "Matus", Body: in.Body, CreatedAt: time.Now()}
			t.Comments = append(t.Comments, c)
			writeJSON(w, 201, commentJSON(c))
			return
		}
		out := []map[string]any{}
		for _, c := range t.Comments {
			if !c.CreatedAt.Before(since) {
				out = append(out, commentJSON(c))
			}
		}
		writeJSON(w, 200, out)
	case len(parts) == 3 && parts[0] == "pulls" && parts[2] == "reviews":
		n, _ := strconv.Atoi(parts[1])
		t := s.find(repo, n)
		out := []map[string]any{}
		for _, rv := range t.Reviews {
			out = append(out, map[string]any{"id": rv.ID, "node_id": fmt.Sprintf("R_%d", rv.ID), "body": rv.Body, "state": rv.State,
				"user": user(rv.User), "html_url": "https://github.com/" + repo, "submitted_at": ts(rv.At)})
		}
		etag(w, r, out)
	case len(parts) == 3 && parts[0] == "pulls" && parts[2] == "comments":
		n, _ := strconv.Atoi(parts[1])
		t := s.find(repo, n)
		out := []map[string]any{}
		for _, c := range t.ReviewComments {
			if !c.CreatedAt.Before(since) {
				out = append(out, commentJSON(c))
			}
		}
		writeJSON(w, 200, out)
	case len(parts) == 3 && parts[0] == "commits" && parts[2] == "check-runs":
		for _, t := range s.Threads {
			if t.HeadSHA == parts[1] {
				runs := []map[string]any{}
				for _, c := range t.Checks {
					status := "completed"
					if c == "" {
						status = "in_progress"
					}
					runs = append(runs, map[string]any{"status": status, "conclusion": c})
				}
				etag(w, r, map[string]any{"total_count": len(runs), "check_runs": runs})
				return
			}
		}
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
	default:
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
	}
}

func (s *Server) serveGraphQL(w http.ResponseWriter, body []byte) {
	var in struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	_ = json.Unmarshal(body, &in)
	gqlComment := func(c *Comment) map[string]any {
		return map[string]any{"id": c.NodeID, "databaseId": c.ID, "url": "https://github.com/d#" + c.NodeID, "body": c.Body,
			"createdAt": ts(c.CreatedAt), "updatedAt": ts(c.CreatedAt), "author": map[string]any{"login": c.User},
			"reactionGroups": []any{map[string]any{"content": "THUMBS_UP", "reactors": map[string]any{"totalCount": c.Reactions["+1"]}, "viewerHasReacted": false}},
			"replies":        map[string]any{"nodes": []any{}}}
	}
	switch {
	case strings.Contains(in.Query, "search("):
		q, _ := in.Variables["q"].(string)
		nodes := []any{}
		for _, t := range s.Threads {
			if t.Type == "Discussion" && strings.Contains(q, "repo:"+t.Repo) {
				nodes = append(nodes, map[string]any{"number": t.Number, "title": t.Title})
			}
		}
		writeJSON(w, 200, map[string]any{"data": map[string]any{"search": map[string]any{"nodes": nodes}}})
	case strings.Contains(in.Query, "addDiscussionComment"):
		for _, t := range s.Threads {
			if fmt.Sprintf("D_%d", t.Number) == in.Variables["id"] {
				s.nextID++
				c := &Comment{ID: s.nextID, NodeID: fmt.Sprintf("DC_%d", s.nextID), User: "Matus", Body: fmt.Sprint(in.Variables["body"]), CreatedAt: time.Now()}
				t.Comments = append(t.Comments, c)
				writeJSON(w, 200, map[string]any{"data": map[string]any{"addDiscussionComment": map[string]any{"comment": gqlComment(c)}}})
				return
			}
		}
		writeJSON(w, 200, map[string]any{"errors": []any{map[string]any{"message": "not found"}}})
	case strings.Contains(in.Query, "addReaction") || strings.Contains(in.Query, "removeReaction"):
		writeJSON(w, 200, map[string]any{"data": map[string]any{}})
	case strings.Contains(in.Query, "discussion(number"):
		owner, _ := in.Variables["owner"].(string)
		name, _ := in.Variables["name"].(string)
		num, _ := in.Variables["number"].(float64)
		t := s.find(owner+"/"+name, int(num))
		if t == nil {
			writeJSON(w, 200, map[string]any{"data": map[string]any{"repository": map[string]any{"discussion": nil}}})
			return
		}
		comments := []any{}
		for _, c := range t.Comments {
			comments = append(comments, gqlComment(c))
		}
		d := map[string]any{"id": fmt.Sprintf("D_%d", t.Number), "databaseId": t.Number, "url": "https://github.com/" + t.Repo + "/discussions/" + strconv.Itoa(t.Number),
			"title": t.Title, "closed": t.State == "closed", "body": t.Body, "createdAt": ts(t.Created), "updatedAt": ts(t.Created),
			"author": map[string]any{"login": t.User}, "reactionGroups": []any{}, "comments": map[string]any{"nodes": comments}}
		writeJSON(w, 200, map[string]any{"data": map[string]any{"repository": map[string]any{"discussion": d}}})
	default:
		writeJSON(w, 200, map[string]any{"errors": []any{map[string]any{"message": "unsupported query"}}})
	}
}

// serveDevice is the OAuth device flow at github.com.
func (s *Server) serveDevice(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Form.Get("client_id") != s.DeviceClient {
		writeJSON(w, 200, map[string]string{"error": "incorrect_client_credentials"})
		return
	}
	switch r.URL.Path {
	case "/login/device/code":
		writeJSON(w, 200, map[string]any{"device_code": "dev-123", "user_code": "ABCD-1234", "verification_uri": "https://github.com/login/device",
			"expires_in": 900, "interval": 1})
	case "/login/oauth/access_token":
		if s.DevicePending > 0 {
			s.DevicePending--
			writeJSON(w, 200, map[string]string{"error": "authorization_pending"})
			return
		}
		writeJSON(w, 200, map[string]string{"access_token": s.Token, "token_type": "bearer", "scope": "notifications,repo"})
	}
}
