package people

import (
	"context"
	"errors"
	"sort"
	"strings"
)

// Cluster is a connected component of the suggestion graph: persons that all look like the same
// person, shown as one suggestion card (people.md "Suggestions").
type Cluster struct {
	// ID derives from the identities of every member, so it survives recomputation while the
	// members stay the same.
	ID string `json:"id"`
	// PersonIDs are the members, in ascending order.
	PersonIDs []int64 `json:"person_ids"`
	// Reasons are the distinct reasons of the cluster's pairs, the strongest first.
	Reasons []string `json:"reasons"`
	// Score is the highest score of the cluster's pairs.
	Score int `json:"score"`
	// Pairs are the open suggestions inside the cluster.
	Pairs []*Suggestion `json:"-"`
	// firstRef breaks score ties without depending on person rows replaced by a merge and undo.
	firstRef Ref
	// degree counts each member's pairs, for choosing the anchor.
	degree map[int64]int
}

// clusterSuggestions groups pair suggestions into connected components: two persons are in the same
// cluster when a chain of suggestions links them. Clusters come out sorted by score, highest first,
// then by their first source identity.
func clusterSuggestions(sugg []*Suggestion) []*Cluster {
	parent := map[int64]int64{}
	var find func(int64) int64
	find = func(x int64) int64 {
		p, ok := parent[x]
		if !ok {
			parent[x] = x
			return x
		}
		if p == x {
			return x
		}
		r := find(p)
		parent[x] = r
		return r
	}
	for _, s := range sugg {
		a, b := find(s.PersonIDs[0]), find(s.PersonIDs[1])
		if a != b {
			parent[max(a, b)] = min(a, b)
		}
	}
	byRoot := map[int64]*Cluster{}
	refs := map[int64][]Ref{}
	for _, s := range sugg {
		r := find(s.PersonIDs[0])
		c := byRoot[r]
		if c == nil {
			c = &Cluster{Score: s.Score, degree: map[int64]int{}}
			byRoot[r] = c
		}
		c.Pairs = append(c.Pairs, s)
		c.degree[s.PersonIDs[0]]++
		c.degree[s.PersonIDs[1]]++
		c.Score = max(c.Score, s.Score)
		refs[s.PersonIDs[0]], refs[s.PersonIDs[1]] = s.refsA, s.refsB
	}
	out := make([]*Cluster, 0, len(byRoot))
	for _, c := range byRoot {
		var all []Ref
		for p := range c.degree {
			c.PersonIDs = append(c.PersonIDs, p)
			all = append(all, refs[p]...)
		}
		for _, ref := range all {
			if c.firstRef == (Ref{}) || ref.less(c.firstRef) {
				c.firstRef = ref
			}
		}
		sort.Slice(c.PersonIDs, func(i, j int) bool { return c.PersonIDs[i] < c.PersonIDs[j] })
		c.ID = suggestionID(all, nil)
		// Reasons from the strongest pair down, each once.
		pairs := append([]*Suggestion(nil), c.Pairs...)
		sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].Score > pairs[j].Score })
		seen := map[string]bool{}
		pictures := false
		for _, s := range pairs {
			pictures = pictures || s.pictureEvidence || s.Reason == similarPictureReason
			if s.Reason != "" && s.Reason != similarPictureReason && !seen[s.Reason] {
				seen[s.Reason] = true
				c.Reasons = append(c.Reasons, s.Reason)
			}
		}
		if pictures {
			c.Reasons = append(c.Reasons, similarPictureReason)
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].firstRef.less(out[j].firstRef)
	})
	return out
}

// Clusters returns the open suggestions grouped into clusters.
func (e *Engine) Clusters() []*Cluster {
	return clusterSuggestions(e.Suggestions())
}

// ClusterView is a cluster with its members, anchor first, for a suggestion card.
type ClusterView struct {
	ID string `json:"id"`
	// Title is the anchor's display name, the cluster's most likely name.
	Title   string           `json:"title"`
	Reasons []string         `json:"reasons"`
	Persons []*PersonSummary `json:"persons"`
	// Details holds what identifies each member beyond its identities, in the order of Persons.
	Details []*MemberDetail `json:"details"`
}

// MemberDetail is the context a suggestion card shows for one member: how many messages its 1:1
// conversations hold, and the account each identity talks through (a Slack identity's workspace).
type MemberDetail struct {
	PersonID int64              `json:"person_id"`
	Messages int                `json:"messages"`
	Accounts []*IdentityAccount `json:"accounts"`
}

// IdentityAccount is an account a 1:1 conversation with the identity belongs to.
type IdentityAccount struct {
	IdentityID int64  `json:"identity_id"`
	AccountID  string `json:"account_id"`
}

// ClusterViews returns the clusters with their members. The anchor is listed first: the member of
// the higher tier, then the one in the most pairs, then the more recently active one; the rest
// follow in the same order (people.md "Suggestions").
func (e *Engine) ClusterViews(ctx context.Context, excluded ...map[int64]bool) ([]*ClusterView, error) {
	suggestions, err := e.viewSuggestions(ctx, excluded...)
	if err != nil {
		return nil, err
	}
	clusters := clusterSuggestions(suggestions)
	out := []*ClusterView{}
	if len(clusters) == 0 {
		return out, nil
	}
	var only []int64
	for _, c := range clusters {
		only = append(only, c.PersonIDs...)
	}
	ps, err := e.loadSummaries(ctx, only)
	if err != nil {
		return nil, err
	}
	projected := map[int64]*PersonSummary{}
	for _, c := range clusters {
		v := &ClusterView{ID: c.ID, Reasons: c.Reasons, Persons: []*PersonSummary{}}
		for _, id := range c.PersonIDs {
			p, err := e.NearbyContact(ctx, ps[id])
			if err != nil {
				return nil, err
			}
			if p != nil {
				v.Persons = append(v.Persons, p)
				projected[id] = p
			}
		}
		if len(v.Persons) < 2 {
			continue
		}
		orderMembers(v.Persons, c.degree)
		v.Title = v.Persons[0].DisplayName
		out = append(out, v)
	}
	details, err := e.MemberDetails(ctx, projected)
	if err != nil {
		return nil, err
	}
	for _, v := range out {
		for _, p := range v.Persons {
			v.Details = append(v.Details, details[p.ID])
		}
	}
	return out, nil
}

// MemberDetails counts each person's 1:1 messages and finds the accounts of each identity's 1:1
// conversations.
func (e *Engine) MemberDetails(ctx context.Context, ps map[int64]*PersonSummary) (map[int64]*MemberDetail, error) {
	out := map[int64]*MemberDetail{}
	if len(ps) == 0 {
		return out, nil
	}
	owner := map[int64]int64{}
	args := make([]any, 0, len(ps))
	for id, p := range ps {
		out[id] = &MemberDetail{PersonID: id, Accounts: []*IdentityAccount{}}
		args = append(args, id)
		for _, ii := range p.Identities {
			owner[ii.ID] = id
		}
	}
	in := strings.TrimSuffix(strings.Repeat("?,", len(ps)), ",")
	rows, err := e.s.DB.QueryContext(ctx, `
		SELECT c.thread_person_id, COUNT(*) FROM most_item it JOIN most_conversation c ON c.id = it.conversation_id
		WHERE c.thread_kind = 'person' AND it.relation_type = '' AND c.thread_person_id IN (`+in+`)
		GROUP BY c.thread_person_id`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var pid int64
		var n int
		if err = rows.Scan(&pid, &n); err != nil {
			rows.Close()
			return nil, err
		}
		if d := out[pid]; d != nil {
			d.Messages = n
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows, err = e.s.DB.QueryContext(ctx, `
		SELECT DISTINCT ci.identity_id, c.account_id FROM most_conversation_identity ci
		JOIN most_conversation c ON c.id = ci.conversation_id
		WHERE c.thread_kind = 'person' AND c.thread_person_id IN (`+in+`)
		ORDER BY ci.identity_id, c.account_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		a := &IdentityAccount{}
		if err = rows.Scan(&a.IdentityID, &a.AccountID); err != nil {
			return nil, err
		}
		if pid, ok := owner[a.IdentityID]; ok {
			out[pid].Accounts = append(out[pid].Accounts, a)
		}
	}
	return out, rows.Err()
}

// orderMembers sorts a cluster's members anchor first: by tier, then pair count, then recent
// activity, then ID.
func orderMembers(ps []*PersonSummary, degree map[int64]int) {
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := ps[i], ps[j]
		if ra, rb := tierRank(a), tierRank(b); ra != rb {
			return ra < rb
		}
		if degree[a.ID] != degree[b.ID] {
			return degree[a.ID] > degree[b.ID]
		}
		if a.LastActivityTS != b.LastActivityTS {
			return a.LastActivityTS > b.LastActivityTS
		}
		return a.ID < b.ID
	})
}

// personRefs returns the identities of each person.
func (e *Engine) personRefs(ctx context.Context, personIDs []int64) ([][]Ref, error) {
	out := make([][]Ref, 0, len(personIDs))
	seen := map[int64]bool{}
	for _, id := range personIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		members, err := e.personIdentityIDs(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(members) == 0 {
			return nil, errors.New("no such person")
		}
		refs, err := e.refsOfIdentities(ctx, members)
		if err != nil {
			return nil, err
		}
		out = append(out, refs)
	}
	return out, nil
}

// MergeCluster merges the chosen members of a suggestion card into one person and dismisses each
// chosen member against each of the rest, so the merged person leaves the card (people.md
// "Suggestions").
func (e *Engine) MergeCluster(ctx context.Context, chosen, rest []int64) (int64, *Change, error) {
	p, change, _, err := e.MergeClusterOps(ctx, chosen, rest)
	return p, change, err
}

// MergeClusterOps is MergeCluster returning the IDs of the ops it wrote, which UndoOps removes.
func (e *Engine) MergeClusterOps(ctx context.Context, chosen, rest []int64) (int64, *Change, []string, error) {
	if len(chosen) < 2 {
		return 0, nil, nil, errors.New("select at least two contacts to merge")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	chosenRefs, err := e.personRefs(ctx, chosen)
	var restRefs [][]Ref
	if err == nil {
		restRefs, err = e.personRefs(ctx, rest)
	}
	var ids []string
	if err == nil {
		ids, err = e.dismissPairsIDs(ctx, chosenRefs, restRefs)
	}
	if err != nil {
		return 0, nil, ids, err
	}
	p, change, id, err := e.mergeLocked(ctx, chosen, nil)
	if id != "" {
		ids = append(ids, id)
	}
	return p, change, ids, err
}

// DismissCluster dismisses every given person against every other, so none of them is suggested
// against another again (people.md "Suggestions").
func (e *Engine) DismissCluster(ctx context.Context, personIDs []int64) (*Change, error) {
	change, _, err := e.DismissClusterOps(ctx, personIDs)
	return change, err
}

// DismissClusterOps is DismissCluster returning the IDs of the ops it wrote, which UndoOps removes.
func (e *Engine) DismissClusterOps(ctx context.Context, personIDs []int64) (*Change, []string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	refs, err := e.personRefs(ctx, personIDs)
	if err != nil {
		return nil, nil, err
	}
	if len(refs) < 2 {
		return nil, nil, errors.New("nothing to dismiss")
	}
	var ids []string
	for i := range refs {
		more, err := e.dismissPairsIDs(ctx, refs[i:i+1], refs[i+1:])
		ids = append(ids, more...)
		if err != nil {
			return nil, ids, err
		}
	}
	change, err := e.recomputeLocked(ctx)
	return change, ids, err
}

// dismissPairs writes one dismiss op for every pair of a person in as and a person in bs.
func (e *Engine) dismissPairs(ctx context.Context, as, bs [][]Ref) error {
	_, err := e.dismissPairsIDs(ctx, as, bs)
	return err
}

func (e *Engine) dismissPairsIDs(ctx context.Context, as, bs [][]Ref) ([]string, error) {
	var ids []string
	for _, a := range as {
		for _, b := range bs {
			id, err := e.appendOpID(ctx, OpDismiss, OpArgs{A: a, B: b})
			if err != nil {
				return ids, err
			}
			ids = append(ids, id)
		}
	}
	return ids, nil
}
