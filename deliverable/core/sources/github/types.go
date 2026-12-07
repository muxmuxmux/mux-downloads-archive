package github

import (
	"encoding/json"
	"strings"
)

// The REST shapes the source reads.

type ghUser struct {
	Login     string `json:"login"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	Type      string `json:"type"`
	AvatarURL string `json:"avatar_url"`
	Company   string `json:"company"`
	Location  string `json:"location"`
	Blog      string `json:"blog"`
	Bio       string `json:"bio"`
	Twitter   string `json:"twitter_username"`
	CreatedAt string `json:"created_at"`
}

type ghRepo struct {
	FullName string `json:"full_name"`
	Name     string `json:"name"`
	Owner    ghUser `json:"owner"`
	HTMLURL  string `json:"html_url"`
}

type ghNotification struct {
	ID         string `json:"id"`
	Unread     bool   `json:"unread"`
	Reason     string `json:"reason"`
	UpdatedAt  string `json:"updated_at"`
	LastReadAt string `json:"last_read_at"`
	Subject    struct {
		Title            string `json:"title"`
		URL              string `json:"url"`
		LatestCommentURL string `json:"latest_comment_url"`
		Type             string `json:"type"`
	} `json:"subject"`
	Repository ghRepo `json:"repository"`
}

// reactions are GitHub's reaction rollup: "+1": 2, "heart": 1, … plus url and total_count.
type reactions map[string]json.RawMessage

// counts keeps the eight reaction kinds with a count above zero.
func (r reactions) counts() map[string]int {
	out := map[string]int{}
	for _, k := range ReactionKinds {
		if raw, ok := r[k]; ok {
			var n int
			if json.Unmarshal(raw, &n) == nil && n > 0 {
				out[k] = n
			}
		}
	}
	return out
}

type ghIssue struct {
	ID          int64     `json:"id"`
	NodeID      string    `json:"node_id"`
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	State       string    `json:"state"`
	StateReason string    `json:"state_reason"`
	Body        string    `json:"body"`
	User        ghUser    `json:"user"`
	Assignee    *ghUser   `json:"assignee"`
	Assignees   []ghUser  `json:"assignees"`
	HTMLURL     string    `json:"html_url"`
	CreatedAt   string    `json:"created_at"`
	UpdatedAt   string    `json:"updated_at"`
	Reactions   reactions `json:"reactions"`
	PullRequest *struct {
		MergedAt string `json:"merged_at"`
	} `json:"pull_request"`
}

type ghPull struct {
	RequestedReviewers []ghUser  `json:"requested_reviewers"`
	RequestedTeams     []apiTeam `json:"requested_teams"`
	State              string    `json:"state"`
	Draft              bool      `json:"draft"`
	Merged             bool      `json:"merged"`
	Head               struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

type ghComment struct {
	ID        int64     `json:"id"`
	NodeID    string    `json:"node_id"`
	Body      string    `json:"body"`
	User      ghUser    `json:"user"`
	HTMLURL   string    `json:"html_url"`
	CreatedAt string    `json:"created_at"`
	UpdatedAt string    `json:"updated_at"`
	Reactions reactions `json:"reactions"`
	// Review comments.
	Path     string `json:"path"`
	Line     int    `json:"line"`
	DiffHunk string `json:"diff_hunk"`
}

type ghReview struct {
	ID          int64  `json:"id"`
	NodeID      string `json:"node_id"`
	Body        string `json:"body"`
	State       string `json:"state"`
	User        ghUser `json:"user"`
	HTMLURL     string `json:"html_url"`
	SubmittedAt string `json:"submitted_at"`
}

type ghCheckRuns struct {
	TotalCount int `json:"total_count"`
	CheckRuns  []struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	} `json:"check_runs"`
}

// ReactionKinds are GitHub's eight reactions, in the order GitHub shows them.
var ReactionKinds = []string{"+1", "-1", "laugh", "hooray", "confused", "heart", "rocket", "eyes"}

// graphQLReaction maps REST reaction names to GraphQL's ReactionContent.
var graphQLReaction = map[string]string{
	"+1": "THUMBS_UP", "-1": "THUMBS_DOWN", "laugh": "LAUGH", "hooray": "HOORAY",
	"confused": "CONFUSED", "heart": "HEART", "rocket": "ROCKET", "eyes": "EYES",
}

func restReaction(graphQL string) string {
	for k, v := range graphQLReaction {
		if v == graphQL {
			return k
		}
	}
	return ""
}

// Payload is the JSON payload of a github item (data-model.md "Item").
type Payload struct {
	// Type is opening, comment, review or review_comment.
	Type       string `json:"type"`
	ThreadType string `json:"thread_type"` // issue, pull or discussion
	Repo       string `json:"repo"`        // owner/name
	Number     int    `json:"number"`
	ID         int64  `json:"id,omitempty"`
	NodeID     string `json:"node_id,omitempty"`
	Body       string `json:"body"`
	Author     string `json:"author"`
	URL        string `json:"html_url"`
	UpdatedAt  string `json:"updated_at,omitempty"`
	// ReviewState is APPROVED, CHANGES_REQUESTED or COMMENTED.
	ReviewState string         `json:"review_state,omitempty"`
	Path        string         `json:"path,omitempty"`
	Line        int            `json:"line,omitempty"`
	DiffHunk    string         `json:"diff_hunk,omitempty"`
	Reactions   map[string]int `json:"reactions,omitempty"`
	// MyReactions are the user's own reactions: content → GitHub reaction ID ("" when added
	// through GraphQL or seen on GitHub).
	MyReactions map[string]string `json:"my_reactions,omitempty"`
}

// DecodePayload reads a github item's payload.
func DecodePayload(raw json.RawMessage) (*Payload, error) {
	var p Payload
	if len(raw) == 0 {
		return &p, nil
	}
	err := json.Unmarshal(raw, &p)
	return &p, err
}

// ThreadState is what the source keeps per thread in most_source_state (data-model.md).
type ThreadState struct {
	NotificationID string `json:"notification_id"`
	Reason         string `json:"reason"`
	Unread         bool   `json:"unread"`
	UpdatedAt      string `json:"updated_at"`
	// Synced is the notification's updated_at the thread was last fetched for.
	Synced            string            `json:"synced"`
	Title             string            `json:"title"`
	URL               string            `json:"html_url"`
	NodeID            string            `json:"node_id,omitempty"`
	State             string            `json:"state"` // open, closed, merged, draft
	CI                string            `json:"ci,omitempty"`
	HeadSHA           string            `json:"head_sha,omitempty"`
	CIChecked         int64             `json:"ci_checked,omitempty"`
	CINone            bool              `json:"ci_none,omitempty"`
	ETags             map[string]string `json:"etags,omitempty"`
	Since             string            `json:"since,omitempty"`        // issue comments cursor
	ReviewSince       string            `json:"review_since,omitempty"` // review comments cursor
	Done              bool              `json:"done,omitempty"`
	DirectInvolvement bool              `json:"direct_involvement,omitempty"`
	TeamEvidenceRead  bool              `json:"team_evidence_read,omitempty"`
	MentionedTeams    []string          `json:"mentioned_teams,omitempty"`
	ReviewUsersKnown  bool              `json:"review_users_known,omitempty"`
	RequestedTeams    []string          `json:"requested_teams,omitempty"`
	// Notifications are a repository events conversation's notifications by ID (github.md
	// "Repository events").
	Notifications map[string]*RepoNotification `json:"notifications,omitempty"`
}

// ReasonLabel is GitHub's notification reason as a small label (github.md "Sync").
func ReasonLabel(reason string) string {
	switch reason {
	case "review_requested":
		return "Review"
	case "mention", "team_mention":
		return "Mention"
	case "assign":
		return "Assigned"
	case "author":
		return "Author"
	case "comment":
		return "Commented"
	case "state_change":
		return "State"
	case "ci_activity":
		return "CI"
	case "subscribed", "manual":
		return "Watching"
	case "security_alert":
		return "Security"
	case "invitation":
		return "Invite"
	case "":
		return ""
	}
	return "Activity"
}

// threadType maps a notification subject type to the conversation's type.
func threadType(subject string) string {
	switch subject {
	case "Issue":
		return "issue"
	case "PullRequest":
		return "pull"
	case "Discussion":
		return "discussion"
	}
	return ""
}

// lower lowercases a login.
func lower(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
