// Package mailparticipants computes an email thread's participants, its baseline and the
// messages where the participants change (email.md "Thread participants").
package mailparticipants

import (
	"slices"
	"strings"
)

// Role is the header field that names a participant on one message.
type Role string

const (
	RoleFrom Role = "from"
	RoleTo   Role = "to"
	RoleCc   Role = "cc"
	RoleBcc  Role = "bcc"
)

var roleOrder = []Role{RoleFrom, RoleTo, RoleCc, RoleBcc}

func rank(r Role) int { return slices.Index(roleOrder, r) }

// class merges From and To, so a reply that swaps sender and recipient is not a change.
func class(r Role) Role {
	if r == RoleFrom {
		return RoleTo
	}
	return r
}

// Address is one header address.
type Address struct {
	Name string
	Addr string
}

// Message is one visible email of a thread, in time order.
type Message struct {
	ID       int64
	From     Address
	To       []Address
	Cc       []Address
	Bcc      []Address
	BccKnown bool
}

// SelfKey is the key every address of the user shares, so a reply from an alias is no change.
const SelfKey = "\x00self"

// Participant is one participant of one message.
type Participant struct {
	Key  string `json:"-"`
	Addr string `json:"addr"`
	Name string `json:"name,omitempty"`
	Role Role   `json:"role"`
	Self bool   `json:"self,omitempty"`
}

// Normalize lowercases and trims an address for comparison.
func Normalize(addr string) string { return strings.ToLower(strings.TrimSpace(addr)) }

// Of lists the participants of one message, one per address, with the first of From, To, Cc
// and Bcc that names it. Bcc counts only when it is known.
func Of(m Message, self func(string) bool) []Participant {
	var out []Participant
	seen := map[string]bool{}
	add := func(role Role, list []Address) {
		for _, a := range list {
			addr := Normalize(a.Addr)
			if addr == "" {
				continue
			}
			key := addr
			isSelf := self != nil && self(addr)
			if isSelf {
				key = SelfKey
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, Participant{Key: key, Addr: strings.TrimSpace(a.Addr), Name: strings.TrimSpace(a.Name), Role: role, Self: isSelf})
		}
	}
	add(RoleFrom, []Address{m.From})
	add(RoleTo, m.To)
	add(RoleCc, m.Cc)
	if m.BccKnown {
		add(RoleBcc, m.Bcc)
	}
	return out
}

// Visible reports whether a participant is listed: the user only as Cc or Bcc.
func (p Participant) Visible() bool { return !p.Self || class(p.Role) != RoleTo }

// ChangeKind names how a participant differs from the baseline.
type ChangeKind string

const (
	Added   ChangeKind = "added"
	Removed ChangeKind = "removed"
	Moved   ChangeKind = "moved"
)

// Change is one chip on a change point.
type Change struct {
	Kind ChangeKind `json:"kind"`
	Addr string     `json:"addr"`
	Name string     `json:"name,omitempty"`
	Self bool       `json:"self,omitempty"`
	// Role is the role on this message; for a removed participant, its baseline role.
	Role Role `json:"role"`
	// From is the baseline role of a moved participant, with From counted as To.
	From Role `json:"from,omitempty"`
}

// Point is a message whose participants differ from the previous message's.
type Point struct {
	// Restored means the participants are the baseline's again.
	Restored bool     `json:"restored,omitempty"`
	Changes  []Change `json:"changes,omitempty"`
}

// RosterEntry is one participant across the whole thread.
type RosterEntry struct {
	Addr     string `json:"addr"`
	Name     string `json:"name,omitempty"`
	Roles    []Role `json:"roles"`
	Self     bool   `json:"self,omitempty"`
	Baseline bool   `json:"baseline,omitempty"`
}

// Thread is the participant summary of one thread.
type Thread struct {
	// First is the baseline message.
	First    int64           `json:"first_item_id,omitempty"`
	Baseline []Participant   `json:"baseline"`
	Points   map[int64]Point `json:"points"`
	Roster   []RosterEntry   `json:"roster"`
}

// entry is a participant with its comparison role: From and To compare as To, and a sender
// keeps the role they had on the previous message, so a Cc participant's reply is no change.
type entry struct {
	Participant
	cls Role
}

type state map[string]entry

func (s state) equal(o state) bool {
	if len(s) != len(o) {
		return false
	}
	for k, p := range s {
		q, ok := o[k]
		if !ok || q.cls != p.cls {
			return false
		}
	}
	return true
}

// Compute builds the thread summary of messages in time order. self reports the user's own
// normalised addresses.
func Compute(messages []Message, self func(string) bool) Thread {
	t := Thread{Baseline: []Participant{}, Points: map[int64]Point{}, Roster: []RosterEntry{}}
	if len(messages) == 0 {
		return t
	}
	t.First = messages[0].ID
	names := map[string]string{}
	roster := map[string]*RosterEntry{}
	var order []string
	var baseline, prev state
	for i, m := range messages {
		list := Of(m, self)
		cur := state{}
		for _, p := range list {
			cls := class(p.Role)
			if previous, ok := prev[p.Key]; ok && p.Role == RoleFrom {
				cls = previous.cls
			}
			cur[p.Key] = entry{p, cls}
			if names[p.Key] == "" && p.Name != "" {
				names[p.Key] = p.Name
			}
			e, ok := roster[p.Key]
			if !ok {
				e = &RosterEntry{Addr: p.Addr, Self: p.Self, Baseline: i == 0}
				roster[p.Key] = e
				order = append(order, p.Key)
			}
			if !slices.Contains(e.Roles, p.Role) {
				e.Roles = append(e.Roles, p.Role)
			}
		}
		if prev != nil {
			for k, p := range prev {
				if _, ok := cur[k]; ok {
					continue
				}
				// Unknown is not removed: an unlisted Bcc or user keeps its previous role.
				if (p.cls == RoleBcc && !m.BccKnown) || k == SelfKey {
					cur[k] = p
				}
			}
		}
		if i == 0 {
			baseline = cur
			for _, p := range list {
				t.Baseline = append(t.Baseline, p)
			}
		} else if !cur.equal(prev) {
			t.Points[m.ID] = diff(baseline, cur, list, names)
		}
		prev = cur
	}
	baseRank := map[string]int{}
	for k, p := range baseline {
		baseRank[k] = rank(p.Role)
	}
	var keys []string
	for _, k := range order {
		e := roster[k]
		e.Name = names[k]
		slices.SortFunc(e.Roles, func(a, b Role) int { return rank(a) - rank(b) })
		if e.Self {
			// The user appears only as Cc or Bcc.
			e.Roles = slices.DeleteFunc(e.Roles, func(r Role) bool { return class(r) == RoleTo })
			if len(e.Roles) == 0 {
				continue
			}
		}
		keys = append(keys, k)
	}
	// Baseline participants first in their baseline role order, then later ones as they joined.
	slices.SortStableFunc(keys, func(a, b string) int {
		ra, inA := baseRank[a]
		rb, inB := baseRank[b]
		switch {
		case inA && inB:
			return ra - rb
		case inA:
			return -1
		case inB:
			return 1
		}
		return 0
	})
	for _, k := range keys {
		t.Roster = append(t.Roster, *roster[k])
	}
	return t
}

func diff(baseline, cur state, list []Participant, names map[string]string) Point {
	var changes []Change
	name := func(p Participant) string {
		if p.Name != "" {
			return p.Name
		}
		return names[p.Key]
	}
	// Current participants in header order, then carried ones, then removed baseline ones.
	seen := map[string]bool{}
	ordered := append([]Participant{}, list...)
	for _, e := range sortedState(cur) {
		ordered = append(ordered, e.Participant)
	}
	for _, p := range ordered {
		if seen[p.Key] {
			continue
		}
		seen[p.Key] = true
		e := cur[p.Key]
		b, inBase := baseline[p.Key]
		switch {
		case !inBase:
			changes = append(changes, Change{Kind: Added, Addr: e.Addr, Name: name(e.Participant), Self: e.Self, Role: e.Role})
		case b.cls != e.cls:
			role := e.Role
			if role == RoleFrom {
				role = e.cls
			}
			changes = append(changes, Change{Kind: Moved, Addr: e.Addr, Name: name(e.Participant), Self: e.Self, Role: role, From: b.cls})
		}
	}
	for _, b := range sortedState(baseline) {
		if _, ok := cur[b.Key]; !ok {
			changes = append(changes, Change{Kind: Removed, Addr: b.Addr, Name: name(b.Participant), Self: b.Self, Role: b.Role})
		}
	}
	return Point{Restored: len(changes) == 0, Changes: changes}
}

func sortedState(s state) []entry {
	out := make([]entry, 0, len(s))
	for _, e := range s {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b entry) int {
		if d := rank(a.Role) - rank(b.Role); d != 0 {
			return d
		}
		return strings.Compare(a.Key, b.Key)
	})
	return out
}
