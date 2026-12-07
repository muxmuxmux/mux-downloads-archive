package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"most/core/sources/github"
	"most/core/store"
)

const EdgeGHThread = "gh_thread"
const maxGHWriters = 10

// linkGitHub uses concrete participant evidence from the saved issue or pull request. Conversation
// IDs keep one account's history distinct from another account's view of the same item.
func (g *Graph) linkGitHub(ctx context.Context, n *network, profileID string, link func(x, y int64, kind string, w, max float64, ev string)) error {
	if !g.SourceOn(ctx, SourceGitHub) {
		return nil
	}
	participants, err := store.New(g.main).GitHubDiscussionParticipantsInProfile(ctx, profileID)
	if err != nil {
		return err
	}
	for start := 0; start < len(participants); {
		first := participants[start]
		end := start + 1
		people := map[int64]bool{}
		for end < len(participants) && participants[end].ConversationID == first.ConversationID {
			end++
		}
		for _, p := range participants[start:end] {
			if p.PersonID != 0 && n.persons[p.PersonID] != nil {
				people[p.PersonID] = true
			}
		}
		start = end
		if len(people) > maxGHWriters-1 {
			continue
		}
		evidence := fmt.Sprintf("%s#%d", first.Repo, first.Number)
		for person := range people {
			n.linkMe(person, EdgeGHThread, 0.25, 1.5, evidence)
			for other := range people {
				if person < other {
					link(person, other, EdgeGHThread, 0.25, 1.5, evidence)
				}
			}
		}
	}
	return nil
}

func describeGitHub(k *EdgeKind, plural func(int, string, string) string) (string, []Evidence) {
	var why []Evidence
	for _, ev := range k.Evidence {
		why = append(why, Evidence{Source: SourceGitHub, Label: "Both participated in " + ev})
	}
	return plural(k.Count, "GitHub issue or pull request", "GitHub issues or pull requests") + " together", why
}

// GitHubTogether is one repository with a shared issue or pull request.
type GitHubTogether struct {
	Repo string `json:"repo"`
	Line string `json:"line"`
}

type GitHubSection struct {
	Login    string            `json:"login"`
	Name     string            `json:"name,omitempty"`
	URL      string            `json:"url"`
	Profile  *github.Profile   `json:"profile,omitempty"`
	Together []GitHubTogether  `json:"together"`
	Reviews  string            `json:"reviews,omitempty"`
	Groups   []string          `json:"groups"`
	Relation string            `json:"relation,omitempty"`
	Sources  map[string]string `json:"sources,omitempty"`
}

// GitHub displays observed profile fields and labels only actual shared items as Together.
func (g *Graph) GitHub(ctx context.Context, personID int64) ([]GitHubSection, error) {
	return g.GitHubProfile(ctx, personID, "")
}

func (g *Graph) GitHubProfile(ctx context.Context, personID int64, profileID string) ([]GitHubSection, error) {
	out := []GitHubSection{}
	if g.State() != StateOn || !g.SourceOn(ctx, SourceGitHub) {
		return out, nil
	}
	rows, err := g.main.QueryContext(ctx, `SELECT i.native_id,i.display_name,COALESCE(json_extract(i.extra,'$.github'),'')
		FROM most_identity i JOIN most_person_identity pi ON pi.identity_id=i.id
		WHERE pi.person_id=? AND i.network='github' ORDER BY i.native_id`, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		section := GitHubSection{Together: []GitHubTogether{}, Groups: []string{}}
		var profile string
		if err := rows.Scan(&section.Login, &section.Name, &profile); err != nil {
			return nil, err
		}
		section.URL = "https://github.com/" + section.Login
		if profile != "" {
			var p github.Profile
			if json.Unmarshal([]byte(profile), &p) == nil {
				section.Profile = &p
			}
		}
		out = append(out, section)
	}
	if err = rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	participants, err := store.New(g.main).GitHubDiscussionParticipantsInProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	for i := range out {
		section := &out[i]
		counts := map[string]int{}
		for _, p := range participants {
			if p.PersonID == personID && p.Login == section.Login {
				counts[p.Repo]++
			}
		}
		if len(counts) == 0 {
			continue
		}
		section.Relation = store.GitHubDiscussionRelation
		for repo, count := range counts {
			label := "shared issue or pull request"
			if count > 1 {
				label = "shared issues or pull requests"
			}
			section.Together = append(section.Together, GitHubTogether{Repo: repo, Line: fmt.Sprintf("%s · %d %s", repo, count, label)})
		}
		sort.Slice(section.Together, func(i, j int) bool {
			a, b := section.Together[i].Repo, section.Together[j].Repo
			if counts[a] != counts[b] {
				return counts[a] > counts[b]
			}
			return a < b
		})
	}
	return out, nil
}
