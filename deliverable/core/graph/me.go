package graph

import (
	"context"
	"math"
	"sort"

	"most/core/store"
)

// The user on the Graph page (graph.md "Show me" and "Links to the user"): every self person as
// one node, linked to the people the user has a direct relationship with. These links are kept
// apart from the edges, so circles, bridges, Connections and strengths never see them.

const (
	// maxChatWeight caps a chat link: log₂(1 + n) ÷ 2 reaches it at 255 messages.
	maxChatWeight = 4
	maxCallWeight = 3
)

// chatWeight is a chat link's weight for n messages and emails: log₂(1 + n) ÷ 2, at most 4.
func chatWeight(n int) float64 {
	return math.Min(maxChatWeight, math.Log2(1+float64(n))/2)
}

// loadMe finds the self persons: the user is the lowest-numbered, with the first picture any of
// them has.
func (g *Graph) loadMe(ctx context.Context, n *network) error {
	rows, err := g.main.QueryContext(ctx, `SELECT id FROM most_person WHERE is_self = 1 ORDER BY id`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(ids) == 0 {
		return err
	}
	ps, err := g.loadPeople(ctx, ids, nil)
	if err != nil {
		return err
	}
	for _, id := range ids {
		n.isSelf[id] = true
		p := ps.byID[id]
		if p == nil {
			// A self person with no identity left: its ID still stands for the user.
			p = &Person{ID: id, self: true}
		}
		if n.me == nil {
			me := *p
			n.me = &me
		}
		if n.me.Avatar == "" && p.Avatar != "" {
			n.me.Avatar = p.Avatar
		}
		if n.me.Name == "" && p.Name != "" {
			n.me.Name = p.Name
		}
	}
	return nil
}

// linkMeThreads adds chat and call links from the user's own thread with each person. The emails
// the history pass counted from headers join the stored ones as the larger of the two counts, so an
// email is never counted twice (graph.md "Links to the user").
func (g *Graph) linkMeThreads(ctx context.Context, n *network, since int64) error {
	if n.me == nil {
		return nil
	}
	type counts struct{ messages, emails, calls int }
	byPerson := map[int64]*counts{}
	of := func(pid int64) *counts {
		c := byPerson[pid]
		if c == nil {
			c = &counts{}
			byPerson[pid] = c
		}
		return c
	}
	rows, err := g.main.QueryContext(ctx, `SELECT c.thread_person_id, it.kind, COUNT(*)
		FROM most_conversation c JOIN most_item it ON it.conversation_id = c.id
		WHERE c.thread_kind = 'person' AND c.thread_person_id IS NOT NULL
			AND it.relation_type = '' AND it.kind IN ('message', 'email', 'call') AND it.ts >= ?
			AND NOT (it.kind = 'email' AND `+store.BulkMailItem+`)
		GROUP BY 1, 2 ORDER BY 1, 2`, since)
	if err != nil {
		return err
	}
	for rows.Next() {
		var pid int64
		var kind string
		var count int
		if err = rows.Scan(&pid, &kind, &count); err != nil {
			rows.Close()
			return err
		}
		c := of(pid)
		switch kind {
		case "call":
			c.calls += count
		case "email":
			c.emails += count
		default:
			c.messages += count
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	history, err := g.mailCorrespondentCounts(ctx, since, false)
	if err != nil {
		return err
	}
	for pid, h := range history {
		if c := of(pid); h > c.emails {
			c.emails = h
		}
	}
	pids := make([]int64, 0, len(byPerson))
	for pid := range byPerson {
		pids = append(pids, pid)
	}
	sort.Slice(pids, func(i, j int) bool { return pids[i] < pids[j] })
	for _, pid := range pids {
		c := byPerson[pid]
		if chat := c.messages + c.emails; chat > 0 {
			n.linkMe(pid, EdgeChat, chatWeight(chat), maxChatWeight, "")
			if e := n.meEdges[pid]; e != nil && e.kinds[EdgeChat] != nil {
				e.kinds[EdgeChat].Count = chat
			}
		}
		if c.calls > 0 {
			n.linkMe(pid, EdgeCall, math.Min(maxCallWeight, float64(c.calls)), maxCallWeight, "")
			if e := n.meEdges[pid]; e != nil && e.kinds[EdgeCall] != nil {
				e.kinds[EdgeCall].Count = c.calls
			}
		}
	}
	return nil
}

// calendarAccountsSQL tells the history pass's calendar rows (shared events) from its email rows
// (data-model.md "Email correspondents"), by account ID.
const calendarAccountsSQL = `(SELECT id FROM most_account WHERE kind = 'calendar')`

// historyAccounts is the account filter for the email rows (calendar false) or the calendar rows.
func historyAccounts(column string, calendar bool) string {
	if calendar {
		return column + " IN " + calendarAccountsSQL
	}
	return column + " NOT IN " + calendarAccountsSQL
}

// mailCorrespondentCounts is, by person, the emails (calendar false) or the events the history pass
// counted between the user and them (received plus sent, over every account), for correspondents
// whose last one is since or later. A self person counts for no one.
func (g *Graph) mailCorrespondentCounts(ctx context.Context, since int64, calendar bool) (map[int64]int, error) {
	rows, err := g.main.QueryContext(ctx, `SELECT pi.person_id, SUM(mc.received + mc.sent)
		FROM most_mail_correspondent mc JOIN most_person_identity pi ON pi.identity_id = mc.identity_id
		JOIN most_person p ON p.id = pi.person_id AND p.is_self = 0
		WHERE mc.last_ts >= ? AND `+historyAccounts("mc.account_id", calendar)+` GROUP BY 1`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var pid int64
		var count int
		if err = rows.Scan(&pid, &count); err != nil {
			return nil, err
		}
		out[pid] = count
	}
	return out, rows.Err()
}

// mailPairCounts is, by pair of people, how many emails (calendar false) or events the history
// pass counted with both on them, for pairs whose last one is since or later.
func (g *Graph) mailPairCounts(ctx context.Context, since int64, calendar bool) (map[pair]int, error) {
	rows, err := g.main.QueryContext(ctx, `SELECT pa.person_id, pb.person_id, SUM(mp.messages)
		FROM most_mail_pair mp JOIN most_person_identity pa ON pa.identity_id = mp.a
		JOIN most_person_identity pb ON pb.identity_id = mp.b
		WHERE mp.last_ts >= ? AND pa.person_id <> pb.person_id AND `+historyAccounts("mp.account_id", calendar)+` GROUP BY 1, 2`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[pair]int{}
	for rows.Next() {
		var a, b int64
		var count int
		if err = rows.Scan(&a, &b, &count); err != nil {
			return nil, err
		}
		out[pairOf(a, b)] += count
	}
	return out, rows.Err()
}

// NetworkMe is the user on the Graph page, for Show me: the self person to draw and their links
// to the people in the result (A is the user).
type NetworkMe struct {
	Person Person        `json:"person"`
	Links  []NetworkLink `json:"links"`
}

// networkMe is the user and their links to the people [in], by person ID.
func networkMe(n *network, in map[int64]bool) *NetworkMe {
	if n.me == nil {
		return nil
	}
	out := &NetworkMe{Person: *n.me, Links: []NetworkLink{}}
	for other, e := range n.meEdges {
		if in[other] {
			out.Links = append(out.Links, NetworkLink{A: n.me.ID, B: other, Weight: math.Round(e.weight*10) / 10})
		}
	}
	sort.Slice(out.Links, func(i, j int) bool { return out.Links[i].B < out.Links[j].B })
	return out
}
