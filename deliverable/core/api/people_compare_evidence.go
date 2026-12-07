package api

import (
	"context"
	"encoding/json"

	"most/core/graph"
)

type compareEvidence struct {
	id      int64
	title   string
	network string
	avatar  string
	kind    string
	members map[int64]bool // current membership, or observed participation
}

// Only inspect records owned by an allowed account in a conversation belonging
// to the active profile. Membership is calculated for each source conversation
// independently, so a merged group's off-profile sources cannot add evidence.
func (c *Core) compareConversationEvidence(ctx context.Context, scope newChatScope, selected []int64) ([]compareEvidence, error) {
	ids, err := json.Marshal(selected)
	if err != nil {
		return nil, err
	}
	conversations, err := json.Marshal(scope.conversations)
	if err != nil {
		return nil, err
	}
	accounts, err := json.Marshal(scope.accounts)
	if err != nil {
		return nil, err
	}
	rows, err := c.reads.DB.QueryContext(ctx, `
		WITH selected(id) AS MATERIALIZED (SELECT value FROM json_each(?)),
		accounts(id) AS MATERIALIZED (SELECT key FROM json_each(?)),
		conversations(id) AS MATERIALIZED (SELECT CAST(key AS INTEGER) FROM json_each(?)),
		visible AS MATERIALIZED (
			SELECT c.id, c.native_id, c.title, c.kind, c.thread_kind, a.network, c.avatar FROM most_conversation c
			JOIN most_account a ON a.id = c.account_id
			WHERE (? OR (c.id IN conversations AND c.account_id IN accounts))
				AND NOT c.archived
				AND NOT EXISTS (
					SELECT 1 FROM most_archive ar WHERE ar.thread_key = 'conv:' || c.native_id AND ar.archived = 1)
				AND NOT EXISTS (
					SELECT 1 FROM most_request_chat rq WHERE rq.conversation_id = c.id)
		),
		selected_identities(id) AS MATERIALIZED (
			SELECT DISTINCT pi.identity_id FROM selected s JOIN most_person_identity pi ON pi.person_id = s.id
		),
		relevant_groups(id) AS MATERIALIZED (
			SELECT v.id FROM selected_identities si JOIN most_conversation_identity ci ON ci.identity_id = si.id
			JOIN visible v ON v.id = ci.conversation_id WHERE v.kind = 'group'
			UNION
			SELECT v.id FROM selected_identities si JOIN most_identity i ON i.id = si.id AND i.mxid <> ''
			JOIN most_mx_state st ON st.state_key = i.mxid AND st.type = 'm.room.member'
			JOIN visible v ON v.native_id = st.room_id AND v.network = i.network
			WHERE v.kind = 'group' AND CASE WHEN json_valid(st.content)
				THEN json_extract(st.content, '$.membership') = 'join' ELSE 0 END
			UNION
			SELECT v.id FROM selected_identities si JOIN most_item it ON it.sender_identity_id = si.id
			JOIN visible v ON v.id = it.conversation_id
			WHERE v.kind = 'group' AND it.kind = 'message' AND it.relation_type = ''
				AND (? OR it.account_id IN accounts)
		),
		group_members AS MATERIALIZED (
			SELECT v.id, pi.person_id, 0 AS current
			FROM relevant_groups rg JOIN visible v ON v.id = rg.id JOIN most_conversation_identity ci ON ci.conversation_id = v.id
			JOIN most_person_identity pi ON pi.identity_id = ci.identity_id WHERE v.kind = 'group'
			UNION
			SELECT v.id, pi.person_id, 1
			FROM relevant_groups rg JOIN visible v ON v.id = rg.id JOIN most_mx_state st ON st.room_id = v.native_id AND st.type = 'm.room.member'
			JOIN most_identity i ON i.mxid = st.state_key AND i.network = v.network
			JOIN most_person_identity pi ON pi.identity_id = i.id
			WHERE v.kind = 'group' AND CASE WHEN json_valid(st.content)
				THEN json_extract(st.content, '$.membership') = 'join' ELSE 0 END
			UNION
			SELECT v.id, pi.person_id, 0
			FROM relevant_groups rg JOIN visible v ON v.id = rg.id JOIN most_item it ON it.conversation_id = v.id
			JOIN most_person_identity pi ON pi.identity_id = it.sender_identity_id
			WHERE v.kind = 'group' AND it.kind = 'message' AND it.relation_type = ''
				AND (? OR it.account_id IN accounts)
		),
		relevant_items AS MATERIALIZED (
			SELECT DISTINCT it.id, v.network, it.kind, it.summary, v.id AS conversation_id
			FROM selected s JOIN most_person_identity pi ON pi.person_id = s.id
			JOIN most_item_identity ii ON ii.identity_id = pi.identity_id
			JOIN most_item it ON it.id = ii.item_id JOIN visible v ON v.id = it.conversation_id
			WHERE it.relation_type = '' AND (? OR it.account_id IN accounts)
				AND ((it.kind = 'email' AND ii.role IN ('from','to','cc'))
					OR (it.kind = 'event' AND ii.role IN ('host','attendee')))
		),
		email_groups AS MATERIALIZED (
			SELECT DISTINCT v.id, v.title, v.network, v.avatar
			FROM relevant_items it JOIN visible v ON v.id = it.conversation_id
			WHERE it.kind = 'email' AND v.thread_kind = 'group'
				AND v.kind NOT IN ('dm','group')
		)
		SELECT v.id, v.title, v.network, v.avatar, 'group', m.person_id, MAX(m.current)
		FROM relevant_groups rg JOIN visible v ON v.id = rg.id JOIN group_members m ON m.id = v.id
		GROUP BY v.id, m.person_id
		UNION ALL
		SELECT it.id, it.summary, it.network, '', CASE it.kind WHEN 'email' THEN 'thread' ELSE 'meeting' END, pi.person_id, 0
		FROM relevant_items it JOIN most_item_identity ii ON ii.item_id = it.id
		JOIN most_person_identity pi ON pi.identity_id = ii.identity_id
		WHERE (it.kind = 'email' AND ii.role IN ('from','to','cc'))
			OR (it.kind = 'event' AND ii.role IN ('host','attendee'))
		GROUP BY it.id, pi.person_id
		UNION ALL
		SELECT g.id, g.title, g.network, g.avatar, 'email_group', pi.person_id, 0
		FROM email_groups g JOIN most_item it ON it.conversation_id = g.id
		JOIN most_item_identity ii ON ii.item_id = it.id
		JOIN most_person_identity pi ON pi.identity_id = ii.identity_id
		WHERE it.kind = 'email' AND it.relation_type = ''
			AND ii.role IN ('from','to','cc') AND (? OR it.account_id IN accounts)
		GROUP BY g.id, pi.person_id
		ORDER BY 5, 1, 6`, string(ids), string(accounts), string(conversations), scope.all, scope.all, scope.all, scope.all, scope.all)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []compareEvidence
	for rows.Next() {
		var record compareEvidence
		var personID int64
		var current bool
		if err := rows.Scan(&record.id, &record.title, &record.network, &record.avatar, &record.kind, &personID, &current); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].id != record.id || out[len(out)-1].kind != record.kind {
			record.members = map[int64]bool{}
			out = append(out, record)
		}
		out[len(out)-1].members[personID] = current && record.kind == graph.EdgeGroup
	}
	return out, rows.Err()
}
