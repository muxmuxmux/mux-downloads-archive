package people

import (
	"sort"
	"strings"
)

// Ref names an identity the way the merge-op log does: by (network, native_id), never by local row
// ID, so a log replays the same on another device (people.md).
type Ref struct {
	Network  string `json:"network"`
	NativeID string `json:"native_id"`
}

func (r Ref) less(o Ref) bool {
	if r.Network != o.Network {
		return r.Network < o.Network
	}
	return r.NativeID < o.NativeID
}

// Op kinds of the merge-op log.
const (
	OpMerge   = "merge"
	OpSplit   = "split"
	OpRename  = "rename"
	OpDismiss = "dismiss"
)

// Op is one entry of the append-only merge-op log.
type Op struct {
	ID   string `json:"op_id"`
	TS   int64  `json:"ts"`
	Kind string `json:"kind"`
	Args OpArgs `json:"args"`
}

// OpArgs are the arguments of an op; which fields are set depends on the kind.
type OpArgs struct {
	// merge: identities that belong together. rename: the person's identities.
	Identities []Ref `json:"identities,omitempty"`
	// split: the identities split off, and the identities they were split from.
	Off  []Ref `json:"off,omitempty"`
	From []Ref `json:"from,omitempty"`
	// rename: the new name ("" returns to the automatic name).
	Name string `json:"name,omitempty"`
	// rename: the linked identity whose current name to use.
	NameSource *Ref `json:"name_source,omitempty"`
	// dismiss: the identities of the two persons of a dismissed suggestion.
	A []Ref `json:"a,omitempty"`
	B []Ref `json:"b,omitempty"`
	// group_merge, group_dismiss: conversations by native (room) ID (people.md "Group merging").
	Conversations []string `json:"conversations,omitempty"`
	// group_split: the conversation split off, and the conversations it was split from.
	ConvOff  []string `json:"conv_off,omitempty"`
	ConvFrom []string `json:"conv_from,omitempty"`
}

// member is one identity as the grouping sees it.
type member struct {
	ID     int64
	Ref    Ref
	Keys   []string // match keys, see matchKey
	Self   bool     // group with the canonical self person
	Marked bool     // suspend ordinary links while an explicit mark is active
}

type pair [2]int

func mkPair(a, b int) pair {
	if a > b {
		a, b = b, a
	}
	return pair{a, b}
}

// grouping is the result of group: members partitioned into persons.
type grouping struct {
	// groups lists member indexes; each group is sorted and groups are sorted by first member.
	groups  [][]int
	groupOf []int
	// apart holds the pairs the log keeps apart; dismissed the pairs of dismissed suggestions.
	apart     map[pair]bool
	dismissed map[pair]bool
	// renames maps a group index to its saved name choice.
	renames map[int]nameSelection
	// manual marks members named by a merge or split op.
	manual        map[int]bool
	contactLinked []bool
}

type nameSelection struct {
	custom string
	source *Ref
}

// group partitions members (sorted by Ref) into persons, deterministically:
//
//  1. Pairs of identities get the state of the latest op that names them: merge puts every pair of
//     its identities together; split puts every split-off identity apart from every identity it
//     was split from, and keeps the split-off identities together.
//  2. Manual "together" pairs are joined first, in op order, then identities that share a match
//     key, in key order.
//  3. No join ever puts two identities that are kept apart into one person, so splits are never
//     re-merged by a shared key.
func group(members []member, ops []Op) *grouping {
	idx := make(map[Ref]int, len(members))
	for i, m := range members {
		idx[m.Ref] = i
	}
	resolve := func(refs []Ref) []int {
		var out []int
		seen := map[int]bool{}
		for _, r := range refs {
			if i, ok := idx[r]; ok && !seen[i] {
				seen[i] = true
				out = append(out, i)
			}
		}
		sort.Ints(out)
		return out
	}

	type state struct {
		together bool
		seq      int
	}
	pairs := map[pair]state{}
	g := &grouping{apart: map[pair]bool{}, dismissed: map[pair]bool{}, renames: map[int]nameSelection{}, manual: map[int]bool{}}
	for seq, op := range ops {
		switch op.Kind {
		case OpMerge:
			ids := resolve(op.Args.Identities)
			for a := 0; a < len(ids); a++ {
				g.manual[ids[a]] = true
				for b := a + 1; b < len(ids); b++ {
					pairs[mkPair(ids[a], ids[b])] = state{true, seq}
				}
			}
		case OpSplit:
			off, from := resolve(op.Args.Off), resolve(op.Args.From)
			for a := 0; a < len(off); a++ {
				g.manual[off[a]] = true
				for b := a + 1; b < len(off); b++ {
					pairs[mkPair(off[a], off[b])] = state{true, seq}
				}
				for _, f := range from {
					if f != off[a] {
						pairs[mkPair(off[a], f)] = state{false, seq}
					}
				}
			}
			for _, f := range from {
				g.manual[f] = true
			}
		case OpDismiss:
			for _, a := range resolve(op.Args.A) {
				for _, b := range resolve(op.Args.B) {
					if a != b {
						g.dismissed[mkPair(a, b)] = true
					}
				}
			}
		}
	}

	n := len(members)
	parent := make([]int, n)
	comp := make([][]int, n)
	apartOf := make([][]int, n)
	for i := range parent {
		parent[i] = i
		comp[i] = []int{i}
	}
	var together []pair
	for p, st := range pairs {
		if st.together {
			together = append(together, p)
		} else {
			g.apart[p] = true
			apartOf[p[0]] = append(apartOf[p[0]], p[1])
			apartOf[p[1]] = append(apartOf[p[1]], p[0])
		}
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	union := func(a, b int) bool {
		if members[a].Marked || members[b].Marked {
			return false
		}
		ra, rb := find(a), find(b)
		if ra == rb {
			return true
		}
		if len(comp[ra]) > len(comp[rb]) {
			ra, rb = rb, ra
		}
		for _, m := range comp[ra] {
			for _, x := range apartOf[m] {
				if find(x) == rb {
					return false
				}
			}
		}
		if ra > rb { // keep the lower index as root, for stable iteration
			ra, rb = rb, ra
		}
		parent[rb] = ra
		comp[ra] = append(comp[ra], comp[rb]...)
		comp[rb] = nil
		return true
	}

	sort.Slice(together, func(i, j int) bool {
		si, sj := pairs[together[i]].seq, pairs[together[j]].seq
		if si != sj {
			return si < sj
		}
		if together[i][0] != together[j][0] {
			return together[i][0] < together[j][0]
		}
		return together[i][1] < together[j][1]
	})
	for _, p := range together {
		union(p[0], p[1])
	}

	byKey := map[string][]int{}
	for i, m := range members {
		for _, k := range m.Keys {
			byKey[k] = append(byKey[k], i)
		}
	}
	keys := make([]string, 0, len(byKey))
	for k, ids := range byKey {
		if len(ids) > 1 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	// A name link (people.md rule 3) never joins a pair whose name suggestion the user dismissed.
	dismissedBetween := func(a, b int) bool {
		ra, rb := find(a), find(b)
		for _, x := range comp[ra] {
			for _, y := range comp[rb] {
				if g.dismissed[mkPair(x, y)] {
					return true
				}
			}
		}
		return false
	}
	// A name link never joins anyone to the user: a namesake of the user's own card stays apart.
	// Keys sort before or after the name keys, so the user's side is found from every other key.
	selfSide := selfByKeys(members)
	hasSelf := func(a int) bool {
		if selfSide[a] {
			return true
		}
		for _, x := range comp[find(a)] {
			if members[x].Self {
				return true
			}
		}
		return false
	}
	for _, k := range keys {
		ids := byKey[k]
		if strings.HasPrefix(k, nameKeyPrefix) {
			for _, other := range ids[1:] {
				if !dismissedBetween(ids[0], other) && !hasSelf(ids[0]) && !hasSelf(other) {
					union(ids[0], other)
				}
			}
			continue
		}
		for _, other := range ids[1:] {
			if !union(ids[0], other) {
				// Kept apart from the first holder; still join any other holder that allows it.
				for _, alt := range ids[1:] {
					if alt != other && union(alt, other) {
						break
					}
				}
			}
		}
	}

	g.groupOf = make([]int, n)
	g.contactLinked = make([]bool, n)
	for _, ids := range comp {
		if len(ids) < 2 {
			continue
		}
		for _, i := range ids {
			if IsContactNetwork(members[i].Ref.Network) {
				for _, member := range ids {
					g.contactLinked[member] = true
				}
				break
			}
		}
	}
	// Self marks overlay the ordinary groups. Keep their links in the merge log so a
	// subsequent unmark recomputes the original groups.
	selfRoots := map[int]bool{}
	selfRoot := -1
	for i, m := range members {
		if m.Self {
			selfRoot = find(i)
			selfRoots[selfRoot] = true
		}
	}
	roots := map[int][]int{}
	for i := 0; i < n; i++ {
		r := find(i)
		if selfRoots[r] {
			r = selfRoot
		}
		roots[r] = append(roots[r], i)
	}
	for _, ids := range roots {
		sort.Ints(ids)
		g.groups = append(g.groups, ids)
	}
	sort.Slice(g.groups, func(i, j int) bool { return g.groups[i][0] < g.groups[j][0] })
	for gi, ids := range g.groups {
		for _, i := range ids {
			g.groupOf[i] = gi
		}
	}

	for _, op := range ops {
		if op.Kind != OpRename {
			continue
		}
		counts := map[int]int{}
		for _, i := range resolve(op.Args.Identities) {
			counts[g.groupOf[i]]++
		}
		best, bestN := -1, 0
		for gi, c := range counts {
			if c > bestN || (c == bestN && gi < best) {
				best, bestN = gi, c
			}
		}
		if best < 0 {
			continue
		}
		if op.Args.Name == "" && op.Args.NameSource == nil {
			delete(g.renames, best)
		} else {
			g.renames[best] = nameSelection{custom: op.Args.Name, source: op.Args.NameSource}
		}
	}
	return g
}

// keptApart reports whether the log keeps any member of a apart from any member of b.
func (g *grouping) keptApart(a, b []int) bool {
	for _, x := range a {
		for _, y := range b {
			if g.apart[mkPair(x, y)] {
				return true
			}
		}
	}
	return false
}

func (g *grouping) wasDismissed(a, b []int) bool {
	for _, x := range a {
		for _, y := range b {
			if g.dismissed[mkPair(x, y)] {
				return true
			}
		}
	}
	return false
}

// selfByKeys marks the members that share a key other than a name key, directly or through
// others, with a member that is the user.
func selfByKeys(members []member) []bool {
	parent := make([]int, len(members))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	holder := map[string]int{}
	for i, m := range members {
		for _, k := range m.Keys {
			if strings.HasPrefix(k, nameKeyPrefix) {
				continue
			}
			if j, ok := holder[k]; ok {
				if ri, rj := find(i), find(j); ri != rj {
					parent[ri] = rj
				}
			} else {
				holder[k] = i
			}
		}
	}
	selfRoot := map[int]bool{}
	for i, m := range members {
		if m.Self {
			selfRoot[find(i)] = true
		}
	}
	out := make([]bool, len(members))
	for i := range members {
		out[i] = selfRoot[find(i)]
	}
	return out
}
