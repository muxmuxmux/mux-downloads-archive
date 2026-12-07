package graph

import (
	"context"
	"fmt"
	"math"
	"time"
)

// rosterMember is one person's time in a roster group.
type rosterMember struct {
	person      int64
	first, last int64 // Unix ms
	left        bool
}

// linkRosters adds links from groups without a chat and historical links from linked rosters.
// Members must have been in the group together. A group seen over several years names them:
// "Climbing (2019–2022)" (graph.md "Edge kinds").
func (g *Graph) linkRosters(ctx context.Context, n *network, link func(x, y int64, kind string, w, max float64, ev string)) error {
	rows, err := g.main.QueryContext(ctx, `SELECT gr.id, gr.kind, gr.title, gr.size, gr.left_at IS NOT NULL, pi.person_id,
		MIN(m.first_seen, COALESCE(m.first_ts, m.first_seen)), MAX(m.last_seen, COALESCE(m.last_ts, 0)),
		m.left_at IS NOT NULL OR gr.left_at IS NOT NULL, c.id IS NOT NULL
		FROM most_roster_group gr JOIN most_roster_member m ON m.group_id = gr.id
		JOIN most_person_identity pi ON pi.identity_id = m.identity_id
		LEFT JOIN most_conversation c ON c.id = gr.conversation_id AND c.account_id = gr.account_id
		WHERE gr.conversation_id IS NULL OR (c.kind = 'group' AND gr.complete AND NOT EXISTS (
			SELECT 1 FROM most_archive a WHERE a.thread_key = 'conv:' || c.native_id AND a.archived = 1))
		ORDER BY gr.id, pi.person_id`)
	if err != nil {
		return err
	}
	type group struct {
		kind    string
		title   string
		size    int
		left    bool
		linked  bool
		members map[int64]*rosterMember
	}
	var order []int64
	groups := map[int64]*group{}
	for rows.Next() {
		var id, person, first, last int64
		var kind, title string
		var size int
		var groupLeft, memberLeft, linked bool
		if err = rows.Scan(&id, &kind, &title, &size, &groupLeft, &person, &first, &last, &memberLeft, &linked); err != nil {
			rows.Close()
			return err
		}
		gr := groups[id]
		if gr == nil {
			gr = &group{kind: kind, title: title, size: size, left: groupLeft, linked: linked, members: map[int64]*rosterMember{}}
			groups[id] = gr
			order = append(order, id)
		}
		m := gr.members[person]
		if m == nil {
			gr.members[person] = &rosterMember{person: person, first: first, last: last, left: memberLeft}
			continue
		}
		// A person with two identities in one group: their whole time in it.
		m.first, m.last, m.left = min(m.first, first), max(m.last, last), m.left && memberLeft
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range order {
		gr := groups[id]
		var members []*rosterMember
		self := false
		for _, m := range gr.members {
			if n.isSelf[m.person] {
				self = true
				continue
			}
			members = append(members, m)
		}
		if gr.kind == "dm" {
			// A one-to-one thread only the history pass found: a chat of unknown length.
			for _, m := range members {
				n.linkMe(m.person, EdgeChat, chatWeight(1), float64(maxChatWeight), "Chatted ("+rosterYears(m.first, m.last)+")")
			}
			continue
		}
		size := max(gr.size, len(gr.members)+boolInt(!self))
		if size > maxGroupSize || gr.title == "" && len(members) == 0 {
			continue
		}
		if gr.title == "" {
			gr.title = "A group" // known only from history, which carries no name
		}
		w := 2 / math.Log2(float64(size)+1)
		if !gr.linked && !gr.left {
			for _, m := range members {
				if !m.left {
					n.linkMe(m.person, EdgeGroup, w, 99, gr.title)
				}
			}
		}
		for i := range members {
			for j := i + 1; j < len(members); j++ {
				a, b := members[i], members[j]
				if gr.linked && !a.left && !b.left {
					continue // The current chat group already supplies this link.
				}
				from, to := max(a.first, b.first), min(a.last, b.last)
				if from > to {
					continue // never in it at the same time
				}
				ev := gr.title
				if a.left || b.left || gr.left {
					ev = rosterSpan(gr.title, from, to)
				}
				link(a.person, b.person, EdgeGroup, w, 99, ev)
			}
		}
	}
	return nil
}

// rosterSpan names a group with the years two people were in it together.
func rosterSpan(title string, from, to int64) string {
	return fmt.Sprintf("%s (%s)", title, rosterYears(from, to))
}

// rosterYears is "2019" or "2019–2022".
func rosterYears(from, to int64) string {
	y1, y2 := time.UnixMilli(from).Year(), time.UnixMilli(to).Year()
	if y1 == y2 {
		return fmt.Sprint(y1)
	}
	return fmt.Sprintf("%d–%d", y1, y2)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
