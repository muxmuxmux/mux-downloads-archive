package github

import (
	"context"
	"strings"

	"most/core/store"
)

// Discussions are read and answered through GraphQL (github.md "Sync").

type gqlReactionGroup struct {
	Content  string `json:"content"`
	Reactors struct {
		TotalCount int `json:"totalCount"`
	} `json:"reactors"`
	ViewerHasReacted bool `json:"viewerHasReacted"`
}

type gqlComment struct {
	ID             string             `json:"id"`
	DatabaseID     int64              `json:"databaseId"`
	URL            string             `json:"url"`
	Body           string             `json:"body"`
	CreatedAt      string             `json:"createdAt"`
	UpdatedAt      string             `json:"updatedAt"`
	Author         *ghUser            `json:"author"`
	ReactionGroups []gqlReactionGroup `json:"reactionGroups"`
	Replies        *struct {
		Nodes []gqlComment `json:"nodes"`
	} `json:"replies,omitempty"`
}

const gqlFields = `id databaseId url body createdAt updatedAt author { login } reactionGroups { content reactors { totalCount } viewerHasReacted }`

const discussionQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    discussion(number: $number) {
      title closed ` + gqlFields + `
      comments(last: 50) { nodes { ` + gqlFields + ` replies(first: 30) { nodes { ` + gqlFields + ` } } } }
    }
  }
}`

const discussionSearch = `query($q: String!) {
  search(query: $q, type: DISCUSSION, first: 10) { nodes { ... on Discussion { number title } } }
}`

func reactionsOf(groups []gqlReactionGroup) (counts map[string]int, mine map[string]string) {
	counts, mine = map[string]int{}, map[string]string{}
	for _, g := range groups {
		k := restReaction(g.Content)
		if k == "" {
			continue
		}
		if g.Reactors.TotalCount > 0 {
			counts[k] = g.Reactors.TotalCount
		}
		if g.ViewerHasReacted {
			mine[k] = ""
		}
	}
	return counts, mine
}

func author(u *ghUser) ghUser {
	if u == nil {
		return ghUser{Login: "ghost"}
	}
	return *u
}

func (a *Account) fetchDiscussion(ctx context.Context, convID int64, r store.GitHubThreadRef, ts *ThreadState, notify bool, users map[string]bool) error {
	var out struct {
		Repository struct {
			Discussion *struct {
				gqlComment
				Title    string `json:"title"`
				Closed   bool   `json:"closed"`
				Comments struct {
					Nodes []gqlComment `json:"nodes"`
				} `json:"comments"`
			} `json:"discussion"`
		} `json:"repository"`
	}
	if err := a.client.GraphQL(ctx, discussionQuery, map[string]any{"owner": r.Owner, "name": r.Repo, "number": r.Number}, &out); err != nil {
		return err
	}
	d := out.Repository.Discussion
	if d == nil {
		return nil
	}
	ts.Title, ts.URL, ts.NodeID = d.Title, d.URL, d.ID
	ts.State = "open"
	if d.Closed {
		ts.State = "closed"
	}
	store1 := func(typ, suffix string, c *gqlComment) error {
		counts, mine := reactionsOf(c.ReactionGroups)
		p := &Payload{Type: typ, ID: c.DatabaseID, NodeID: c.ID, Body: c.Body, URL: c.URL, UpdatedAt: c.UpdatedAt,
			Reactions: counts, MyReactions: mine}
		return a.storeItem(ctx, convID, r, suffix, author(c.Author), c.CreatedAt, p, notify, users)
	}
	if err := store1("opening", "opening/"+itoa(int64(r.Number)), &d.gqlComment); err != nil {
		return err
	}
	for i := range d.Comments.Nodes {
		c := &d.Comments.Nodes[i]
		if err := store1("comment", "comment/"+c.ID, c); err != nil {
			return err
		}
		if c.Replies != nil {
			for j := range c.Replies.Nodes {
				if err := store1("comment", "comment/"+c.Replies.Nodes[j].ID, &c.Replies.Nodes[j]); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// findDiscussion finds a discussion's number by its exact title.
func (a *Account) findDiscussion(ctx context.Context, owner, name, title string) (int, error) {
	var out struct {
		Search struct {
			Nodes []struct {
				Number int    `json:"number"`
				Title  string `json:"title"`
			} `json:"nodes"`
		} `json:"search"`
	}
	q := "repo:" + owner + "/" + name + " in:title \"" + strings.ReplaceAll(title, `"`, ``) + "\""
	if err := a.client.GraphQL(ctx, discussionSearch, map[string]any{"q": q}, &out); err != nil {
		return 0, err
	}
	for _, n := range out.Search.Nodes {
		if n.Title == title {
			return n.Number, nil
		}
	}
	return 0, nil
}
