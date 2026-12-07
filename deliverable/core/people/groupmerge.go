package people

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Merging the same group across networks (people.md "Group merging", views.md "Merged groups").
// Merges are always manual: the merge-op log's group ops decide which group conversations form one
// merged group, and matching groups only become suggestions.

// Group op kinds of the merge-op log. Their args name conversations by native (room) ID.
const (
	OpGroupMerge   = "group_merge"
	OpGroupSplit   = "group_split"
	OpGroupDismiss = "group_dismiss"
)

// GroupSuggestion proposes merging two group conversations on different networks.
type GroupSuggestion struct {
	// ID is derived from the two conversations' native IDs, so it survives recomputation.
	ID              string   `json:"id"`
	ConversationIDs [2]int64 `json:"conversation_ids"`
	// Reason is the plain-language reason: "Same members", "All but one member in common" or
	// "Same name, most members in common".
	Reason  string `json:"reason"`
	natives [2]string
}

type groupConv struct {
	id             int64
	nativeID       string
	network, title string
	curGroup       int64
	members        map[int64]bool // other persons
}

func convPair(a, b string) [2]string {
	if a > b {
		a, b = b, a
	}
	return [2]string{a, b}
}

// mergedGroups replays the group ops: every pair of conversations takes the state of the latest
// op naming it (merge = together, split = apart), and together pairs are joined. It returns each
// conversation's set label, and the pairs kept apart or dismissed.
func mergedGroups(ops []Op) (sets map[string]string, apart, dismissed map[[2]string]bool) {
	type state struct {
		together bool
		seq      int
	}
	pairs := map[[2]string]state{}
	apart, dismissed = map[[2]string]bool{}, map[[2]string]bool{}
	for seq, op := range ops {
		switch op.Kind {
		case OpGroupMerge:
			c := op.Args.Conversations
			for a := 0; a < len(c); a++ {
				for b := a + 1; b < len(c); b++ {
					if c[a] != c[b] {
						pairs[convPair(c[a], c[b])] = state{true, seq}
					}
				}
			}
		case OpGroupSplit:
			for _, off := range op.Args.ConvOff {
				for _, from := range op.Args.ConvFrom {
					if off != from {
						pairs[convPair(off, from)] = state{false, seq}
					}
				}
			}
		case OpGroupDismiss:
			c := op.Args.Conversations
			for a := 0; a < len(c); a++ {
				for b := a + 1; b < len(c); b++ {
					dismissed[convPair(c[a], c[b])] = true
				}
			}
		}
	}
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		if p, ok := parent[x]; ok && p != x {
			r := find(p)
			parent[x] = r
			return r
		}
		parent[x] = x
		return x
	}
	keys := make([][2]string, 0, len(pairs))
	for k := range pairs {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i][0] < keys[j][0] || (keys[i][0] == keys[j][0] && keys[i][1] < keys[j][1])
	})
	for _, k := range keys {
		if pairs[k].together {
			ra, rb := find(k[0]), find(k[1])
			if ra != rb {
				if ra < rb {
					parent[rb] = ra
				} else {
					parent[ra] = rb
				}
			}
		} else {
			apart[k] = true
		}
	}
	sets = map[string]string{}
	for x := range parent {
		sets[x] = find(x)
	}
	return sets, apart, dismissed
}

func (e *Engine) loadGroupConversations(ctx context.Context) ([]*groupConv, map[int64]bool, error) {
	rows, err := e.s.DB.QueryContext(ctx, `
		SELECT c.id, c.native_id, COALESCE(a.network, ''), c.title, COALESCE(c.thread_group_id, 0), c.thread_kind, c.kind
		FROM most_conversation c LEFT JOIN most_account a ON a.id = c.account_id
		WHERE c.thread_kind = 'group' OR c.thread_group_id IS NOT NULL ORDER BY c.id`)
	if err != nil {
		return nil, nil, err
	}
	var all []*groupConv
	eligible := map[int64]bool{}
	for rows.Next() {
		g := &groupConv{members: map[int64]bool{}}
		var threadKind, kind string
		if err = rows.Scan(&g.id, &g.nativeID, &g.network, &g.title, &g.curGroup, &threadKind, &kind); err != nil {
			rows.Close()
			return nil, nil, err
		}
		all = append(all, g)
		if threadKind == "group" && kind == "group" {
			eligible[g.id] = true
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	return all, eligible, nil
}

// groupThreads writes thread_group_id for merged groups and recomputes group suggestions. It runs
// after classification, so only native group chats take part.
func (e *Engine) groupThreads(ctx context.Context, snap *snapshot, personOf map[int64]int64, selfPersons map[int64]bool) ([]int64, []*GroupSuggestion, error) {
	db := e.s.DB
	all, eligible, err := e.loadGroupConversations(ctx)
	if err != nil {
		return nil, nil, err
	}
	sets, apart, dismissed := mergedGroups(snap.ops)

	// Anchor of each merged set: its eligible member with the lowest row ID, when it has two or more.
	bySet := map[string][]*groupConv{}
	for _, g := range all {
		if eligible[g.id] {
			if s, ok := sets[g.nativeID]; ok {
				bySet[s] = append(bySet[s], g)
			}
		}
	}
	want := map[int64]int64{}
	for _, members := range bySet {
		if len(members) < 2 {
			continue
		}
		anchor := members[0].id // all is ordered by id
		for _, g := range members {
			want[g.id] = anchor
		}
	}
	memberRows, err := pairsQuery(ctx, db, `SELECT conversation_id, identity_id FROM most_conversation_identity`)
	if err != nil {
		return nil, nil, err
	}
	events, err := e.eventGroups(ctx, all, eligible, bySet, want, memberRows, personOf, selfPersons)
	if err != nil {
		return nil, nil, err
	}
	var changed []int64
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, ev := range events {
		if ev.kind == ev.curKind && ev.group == ev.curGroup {
			continue
		}
		var v any
		if ev.group != 0 {
			v = ev.group
		}
		if _, err = tx.ExecContext(ctx, `UPDATE most_conversation SET thread_kind = ?, thread_person_id = NULL, thread_group_id = ? WHERE id = ?`,
			ev.kind, v, ev.id); err != nil {
			return nil, nil, err
		}
		changed = append(changed, ev.id)
	}
	for _, g := range all {
		if _, ok := events[g.id]; ok || want[g.id] == g.curGroup {
			continue
		}
		var v any
		if w := want[g.id]; w != 0 {
			v = w
		}
		if _, err = tx.ExecContext(ctx, `UPDATE most_conversation SET thread_group_id = ? WHERE id = ?`, v, g.id); err != nil {
			return nil, nil, err
		}
		changed = append(changed, g.id)
	}
	if err = tx.Commit(); err != nil {
		return nil, nil, err
	}

	return changed, possibleGroupSuggestions(all, eligible, memberRows, personOf, selfPersons, want, apart, dismissed), nil
}

// possibleGroupSuggestions compares saved contact membership across networks. Both the
// classifier and a read-only refresh use the same evidence and exclusions.
func possibleGroupSuggestions(all []*groupConv, eligible map[int64]bool, memberRows map[int64][]int64,
	personOf map[int64]int64, selfPersons map[int64]bool, anchors map[int64]int64, apart, dismissed map[[2]string]bool,
) []*GroupSuggestion {
	var cands []*groupConv
	for _, g := range all {
		if !eligible[g.id] {
			continue
		}
		for _, ident := range memberRows[g.id] {
			if p, ok := personOf[ident]; ok && !selfPersons[p] {
				g.members[p] = true
			}
		}
		cands = append(cands, g)
	}
	anchorOf := func(g *groupConv) int64 {
		if anchor := anchors[g.id]; anchor != 0 {
			return anchor
		}
		return g.id
	}
	var sugg []*GroupSuggestion
	suggestedSets := map[[2]int64]bool{}
	for i, a := range cands {
		for _, b := range cands[i+1:] {
			if a.network == b.network || !membersComplete(a) || !membersComplete(b) {
				continue
			}
			sa, sb := anchorOf(a), anchorOf(b)
			if sa == sb {
				continue
			}
			k := convPair(a.nativeID, b.nativeID)
			if apart[k] || dismissed[k] {
				continue
			}
			reason := groupMatch(a, b)
			if reason == "" {
				continue
			}
			pair := [2]int64{min(sa, sb), max(sa, sb)}
			if suggestedSets[pair] {
				continue
			}
			suggestedSets[pair] = true
			h := sha256.Sum256([]byte("group\x00" + k[0] + "\x00" + k[1]))
			sugg = append(sugg, &GroupSuggestion{ID: "g" + hex.EncodeToString(h[:8]), ConversationIDs: [2]int64{a.id, b.id},
				Reason: reason, natives: k})
		}
	}
	return sugg
}

// fullMemberLists are the networks whose bridges hand most a group's complete member list
// (people.md "Group merging"). Telegram syncs only the first members of bigger groups and none of
// a group that hides its members, Slack caps channel member lists, Discord channels and IRC and
// XMPP rooms list who is present rather than who is a member, and LINE does not say; most cannot
// tell a complete list from a partial one there, so their groups are never suggested.
var fullMemberLists = map[string]bool{
	"whatsapp": true, "signal": true, "gmessages": true, "messenger": true, "instagram": true,
	"linkedin": true, "x": true, "matrix": true, "reddit": true,
}

// membersComplete reports whether a group's member list is complete enough to compare: its network
// hands over full member lists, and the list has arrived (at least two other members known).
func membersComplete(g *groupConv) bool {
	return fullMemberLists[g.network] && len(g.members) >= 2
}

// groupMatch says why two groups look like the same group, or "" (people.md "Group merging").
func groupMatch(a, b *groupConv) string {
	shared := 0
	for p := range a.members {
		if b.members[p] {
			shared++
		}
	}
	// Every reason needs at least 2 shared members; most pairs share none, so the titles are only
	// compared for the few that do.
	if shared < 2 {
		return ""
	}
	na, nb := len(a.members), len(b.members)
	switch {
	case shared >= 2 && shared == na && shared == nb:
		return "Same members"
	case shared >= 2 && (na+nb-2*shared) == 1:
		return "All but one member in common"
	}
	ta, tb := strings.Join(nameWords(a.title), " "), strings.Join(nameWords(b.title), " ")
	if ta != "" && ta == tb && shared >= 2 && 2*shared >= min(na, nb) {
		return "Same name, most members in common"
	}
	return ""
}

func sameGroupSuggestions(a, b []*GroupSuggestion) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].ConversationIDs != b[i].ConversationIDs || a[i].Reason != b[i].Reason {
			return false
		}
	}
	return true
}

// GroupSuggestions returns the open group suggestions of the last recomputation.
func (e *Engine) GroupSuggestions() []*GroupSuggestion {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]*GroupSuggestion(nil), e.groupSuggestions...)
}

// groupNatives returns the native IDs of conversations, checking that each can be merged, plus
// every member of the merged groups they already belong to.
func (e *Engine) groupNatives(ctx context.Context, convIDs []int64) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, id := range convIDs {
		var native, kind, threadKind string
		var group sql.NullInt64
		err := e.s.DB.QueryRowContext(ctx, `SELECT native_id, kind, thread_kind, thread_group_id FROM most_conversation WHERE id = ?`, id).
			Scan(&native, &kind, &threadKind, &group)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("no such conversation")
		} else if err != nil {
			return nil, err
		}
		if kind != "group" || threadKind != "group" {
			return nil, errors.New("only group chats can be merged")
		}
		add(native)
		if group.Valid {
			rows, err := e.s.DB.QueryContext(ctx, `SELECT native_id FROM most_conversation
				WHERE thread_group_id = ? AND kind = 'group' AND thread_kind = 'group' ORDER BY id`, group.Int64)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var n string
				if err = rows.Scan(&n); err != nil {
					rows.Close()
					return nil, err
				}
				add(n)
			}
			rows.Close()
			if err = rows.Err(); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// GroupPairExclusions carries durable split and dismissal intent across suggestion algorithms.
type GroupPairExclusions map[[2]string]bool

func (d GroupPairExclusions) Contains(a, b string) bool { return d[convPair(a, b)] }

func (e *Engine) GroupPairExclusions(ctx context.Context) (GroupPairExclusions, error) {
	ops, err := loadOps(ctx, e.s.DB)
	if err != nil {
		return nil, err
	}
	_, apart, dismissed := mergedGroups(ops)
	for pair := range dismissed {
		apart[pair] = true
	}
	return apart, nil
}

// ApplyGroupSuggestionReview applies one reviewed link and its dismissals atomically. Every
// anchor must still represent precisely the native group rooms shown during review.
func (e *Engine) ApplyGroupSuggestionReview(ctx context.Context, expected map[int64][]string, chosen []int64,
	dismiss [][2]string,
) (int64, *Change, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, natives := range expected {
		current, err := e.groupNatives(ctx, []int64{id})
		if err != nil {
			return 0, nil, err
		}
		slices.Sort(current)
		if !slices.Equal(current, natives) {
			return 0, nil, errors.New("the linked group rooms changed; review the suggestions again")
		}
	}
	var natives []string
	if len(chosen) > 0 {
		excluded, err := e.GroupPairExclusions(ctx)
		if err != nil {
			return 0, nil, err
		}
		for i, a := range chosen {
			for _, b := range chosen[i+1:] {
				for _, ar := range expected[a] {
					for _, br := range expected[b] {
						if excluded.Contains(ar, br) {
							return 0, nil, errors.New("these rooms are kept apart")
						}
					}
				}
			}
		}
		natives, err = e.groupNatives(ctx, chosen)
		if err != nil {
			return 0, nil, err
		}
	}
	tx, err := e.s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if len(natives) != 0 {
		if err = appendOpOn(ctx, tx, OpGroupMerge, OpArgs{Conversations: natives}); err != nil {
			return 0, nil, err
		}
	}
	for _, pair := range dismiss {
		if err = appendOpOn(ctx, tx, OpGroupDismiss, OpArgs{Conversations: pair[:]}); err != nil {
			return 0, nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, nil, err
	}
	change, err := e.recomputeLocked(ctx)
	if err != nil || len(chosen) == 0 {
		return 0, change, err
	}
	var anchor int64
	err = e.s.DB.QueryRowContext(ctx, `SELECT COALESCE(thread_group_id, id) FROM most_conversation WHERE id = ?`, chosen[0]).Scan(&anchor)
	return anchor, change, err
}

// MergeGroups merges group conversations (and the merged groups they belong to) into one merged
// group. It returns the merged group's anchor conversation.
func (e *Engine) MergeGroups(ctx context.Context, convIDs []int64) (int64, *Change, error) {
	return e.mergeGroups(ctx, convIDs, nil)
}

// MergeDismissedGroups merges only the original rooms shown in the dismissed suggestion.
func (e *Engine) MergeDismissedGroups(ctx context.Context, convIDs []int64, expected []string) (int64, *Change, error) {
	return e.mergeGroups(ctx, convIDs, expected)
}

func (e *Engine) mergeGroups(ctx context.Context, convIDs []int64, expected []string) (int64, *Change, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	natives, err := e.groupNatives(ctx, convIDs)
	if err != nil {
		return 0, nil, err
	}
	if expected != nil && !slices.Equal(natives, expected) {
		return 0, nil, errors.New("the linked group rooms changed; review the suggestions again")
	}
	if len(natives) < 2 {
		return 0, nil, errors.New("select at least two groups to merge")
	}
	if err = e.appendOp(ctx, OpGroupMerge, OpArgs{Conversations: natives}); err != nil {
		return 0, nil, err
	}
	change, err := e.recomputeLocked(ctx)
	if err != nil {
		return 0, nil, err
	}
	var anchor int64
	err = e.s.DB.QueryRowContext(ctx, `SELECT COALESCE(thread_group_id, id) FROM most_conversation WHERE id = ?`, convIDs[0]).Scan(&anchor)
	return anchor, change, err
}

// SplitGroup puts one conversation of a merged group back as a group of its own.
func (e *Engine) SplitGroup(ctx context.Context, convID int64) (*Change, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var native string
	var group sql.NullInt64
	if err := e.s.DB.QueryRowContext(ctx, `SELECT native_id, thread_group_id FROM most_conversation WHERE id = ?`, convID).Scan(&native, &group); err != nil {
		return nil, errors.New("no such conversation")
	}
	if !group.Valid {
		return nil, errors.New("this group is not merged")
	}
	rows, err := e.s.DB.QueryContext(ctx, `SELECT native_id FROM most_conversation WHERE thread_group_id = ? AND id <> ? ORDER BY id`, group.Int64, convID)
	if err != nil {
		return nil, err
	}
	var from []string
	for rows.Next() {
		var n string
		if err = rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		from = append(from, n)
	}
	rows.Close()
	if err = e.appendOp(ctx, OpGroupSplit, OpArgs{ConvOff: []string{native}, ConvFrom: from}); err != nil {
		return nil, err
	}
	return e.recomputeLocked(ctx)
}

func (e *Engine) findGroupSuggestion(id string) *GroupSuggestion {
	for _, s := range e.groupSuggestions {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// AcceptGroupSuggestion merges the two groups of a suggestion.
func (e *Engine) AcceptGroupSuggestion(ctx context.Context, id string) (int64, *Change, error) {
	e.mu.Lock()
	s := e.findGroupSuggestion(id)
	e.mu.Unlock()
	if s == nil {
		return 0, nil, errors.New("no such suggestion")
	}
	return e.MergeGroups(ctx, s.ConversationIDs[:])
}

// DismissGroupSuggestion hides a group suggestion for good.
func (e *Engine) DismissGroupSuggestion(ctx context.Context, id string) (*Change, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.findGroupSuggestion(id)
	if s == nil {
		return nil, errors.New("no such suggestion")
	}
	if err := e.appendOp(ctx, OpGroupDismiss, OpArgs{Conversations: s.natives[:]}); err != nil {
		return nil, err
	}
	return e.recomputeLocked(ctx)
}

// eventThread is where a calendar event with several other attendees belongs.
type eventThread struct {
	id              int64
	kind, curKind   string
	group, curGroup int64
}

// eventGroups places calendar events with two or more other attendees (calendar-meetings.md "Events
// in threads"): an event whose other attendees, as persons, are exactly the other members of a group
// (a merged group's members together) joins that group's thread; any other stands alone. A single
// group an event joins becomes its own anchor (thread_group_id), so the group's timeline holds both;
// those anchors are added to want. Events with fewer attendees are classify's, unless they still
// carry a group link, which goes.
func (e *Engine) eventGroups(ctx context.Context, all []*groupConv, eligible map[int64]bool, bySet map[string][]*groupConv,
	want map[int64]int64, memberRows map[int64][]int64, personOf map[int64]int64, selfPersons map[int64]bool) (map[int64]*eventThread, error) {
	db := e.s.DB
	rows, err := db.QueryContext(ctx, `SELECT id, thread_kind, COALESCE(thread_group_id, 0) FROM most_conversation WHERE kind = 'event' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	cur := map[int64]*eventThread{}
	for rows.Next() {
		ev := &eventThread{}
		if err = rows.Scan(&ev.id, &ev.curKind, &ev.curGroup); err != nil {
			rows.Close()
			return nil, err
		}
		cur[ev.id] = ev
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(cur) == 0 {
		return nil, err
	}
	attendees, err := pairsQuery(ctx, db, `
		SELECT DISTINCT it.conversation_id, ii.identity_id FROM most_conversation c
		CROSS JOIN most_item it ON it.conversation_id = c.id
		CROSS JOIN most_item_identity ii ON ii.item_id = it.id
		WHERE c.kind = 'event'`)
	if err != nil {
		return nil, err
	}
	key := func(idents ...[]int64) (string, int) {
		set := map[int64]bool{}
		for _, list := range idents {
			for _, ident := range list {
				if p, ok := personOf[ident]; ok && !selfPersons[p] {
					set[p] = true
				}
			}
		}
		ids := make([]int64, 0, len(set))
		for p := range set {
			ids = append(ids, p)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		var b strings.Builder
		for _, p := range ids {
			b.WriteString(strconv.FormatInt(p, 10))
			b.WriteByte(',')
		}
		return b.String(), len(ids)
	}
	// Each group's member set, a merged group's members together; the lowest anchor wins a tie.
	type target struct {
		anchor int64
		single bool
	}
	groups := map[string]target{}
	add := func(k string, n int, t target) {
		if n < 2 {
			return
		}
		if old, ok := groups[k]; !ok || t.anchor < old.anchor {
			groups[k] = t
		}
	}
	for _, members := range bySet {
		if len(members) < 2 {
			continue
		}
		var lists [][]int64
		for _, g := range members {
			lists = append(lists, memberRows[g.id])
		}
		k, n := key(lists...)
		add(k, n, target{anchor: members[0].id})
	}
	for _, g := range all {
		if eligible[g.id] && want[g.id] == 0 {
			k, n := key(memberRows[g.id])
			add(k, n, target{anchor: g.id, single: true})
		}
	}
	out := map[int64]*eventThread{}
	for id, ev := range cur {
		k, n := key(attendees[id])
		if n < 2 {
			if ev.curGroup != 0 {
				ev.kind, ev.group = ev.curKind, 0
				out[id] = ev
			}
			continue
		}
		ev.kind, ev.group = ThreadStandalone, 0
		if t, ok := groups[k]; ok {
			ev.kind, ev.group = ThreadGroup, t.anchor
			if t.single {
				want[t.anchor] = t.anchor
			}
		}
		out[id] = ev
	}
	return out, nil
}
