package store

import (
	"context"
	"encoding/json"
	"slices"
)

const participantAvatarLimit = 4

const scopedContactAvatarSQL = `(SELECT card.avatar FROM most_person_identity links
	JOIN most_identity card ON card.id = links.identity_id
	WHERE links.person_id = p.id AND card.avatar <> '' AND
		(card.network IN ('androidcontacts', 'maccontacts', 'qrcontacts') OR EXISTS (
			SELECT 1 FROM most_identity_source src JOIN json_each(?) acc ON acc.key = src.account_id
			WHERE src.identity_id = card.id AND src.origin NOT IN ('search', 'lookup')
		))
	ORDER BY card.network NOT IN ('androidcontacts', 'maccontacts', 'qrcontacts'), card.id LIMIT 1)`

const githubVisibleContributorSQL = `it.from_me = 0 AND i.network = 'github'
	AND i.native_id <> 'ghost' AND i.native_id NOT LIKE '%[bot]'
	AND CASE WHEN json_valid(it.payload) THEN
		json_extract(it.payload, '$.type') IN ('opening', 'comment', 'review', 'review_comment')
		AND COALESCE(json_extract(it.payload, '$.review_state'), '') NOT IN ('PENDING', 'DISMISSED')
	END`

// GitHubThreadAuthors returns stored contributors in profile lookup order.
func (s *Store) GitHubThreadAuthors(ctx context.Context, conversationID int64, account string) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT i.id FROM most_item it
		JOIN most_identity i ON i.id = it.sender_identity_id
		WHERE it.conversation_id = ? AND it.account_id = ? AND it.kind = 'github'
		AND `+searchableItemSQL+` AND `+githubVisibleContributorSQL+`
		GROUP BY i.id
		ORDER BY MAX(json_extract(it.payload, '$.type') = 'opening') DESC, MAX(it.ts) DESC, i.id
		LIMIT 100`, conversationID, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var identity int64
		if err := rows.Scan(&identity); err != nil {
			return nil, err
		}
		out = append(out, identity)
	}
	return out, rows.Err()
}

// ThreadAvatarMembers projects visible email header participants and GitHub contributors.
// Callers select the exact conversations in the active profile.
func (s *Store) ThreadAvatarMembers(ctx context.Context, conversationIDs []int64, profileID string) (map[int64][]AvatarMember, error) {
	return s.threadParticipants(ctx, conversationIDs, profileID, participantAvatarLimit)
}

// ThreadParticipants returns the full roster for the profile of one visible thread.
func (s *Store) ThreadParticipants(ctx context.Context, conversationID int64, profileID string) ([]AvatarMember, error) {
	members, err := s.threadParticipants(ctx, []int64{conversationID}, profileID, 0)
	return members[conversationID], err
}

func (s *Store) threadParticipants(ctx context.Context, conversationIDs []int64, profileID string, limit int) (map[int64][]AvatarMember, error) {
	if len(conversationIDs) == 0 {
		return map[int64][]AvatarMember{}, nil
	}
	accounts, all, err := s.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	return s.threadParticipantsInScope(ctx, conversationIDs, accounts, all, "", limit)
}

func (s *Store) threadParticipantsInScope(ctx context.Context, conversationIDs []int64, accounts map[string]bool, all bool, exactAccount string, limit int) (map[int64][]AvatarMember, error) {
	out := map[int64][]AvatarMember{}
	allowed, err := json.Marshal(accounts)
	if err != nil {
		return nil, err
	}
	for batch := range slices.Chunk(conversationIDs, 400) {
		args := []any{all, exactAccount == "", all, string(allowed), exactAccount, exactAccount}
		for _, id := range batch {
			args = append(args, id)
		}
		rows, err := s.DB.QueryContext(ctx, `
			SELECT c.id, COALESCE(p.id, -i.id),
				COALESCE(CASE WHEN ? THEN NULLIF(p.display_name, '') END, NULLIF(i.display_name, ''),
					CASE WHEN ? THEN i.native_id END, ''),
				COALESCE(CASE WHEN ? THEN NULLIF(CASE WHEN it.kind = 'email' AND ii.role = 'from'
					THEN `+emailSenderAvatarSQL+` ELSE p.avatar END, '') END, NULLIF(i.avatar, ''),
					`+scopedContactAvatarSQL+`,
					MAX(CASE WHEN it.kind = 'email' AND it.from_me = 0 AND ii.role = 'from'
						AND it.sender_identity_id = i.id THEN `+selectedEmailSenderLogoSQL+` END), ''),
				CASE WHEN MAX(it.kind = 'email') = 1 AND INSTR(i.native_id, '@') > 0 THEN LOWER(i.native_id) ELSE '' END
			FROM most_conversation c
			JOIN most_item it ON it.conversation_id = c.id AND it.account_id = c.account_id
			LEFT JOIN most_item_identity ii ON it.kind = 'email' AND ii.item_id = it.id AND ii.role IN ('from', 'to', 'cc')
			JOIN most_identity i ON i.id = CASE it.kind WHEN 'email' THEN ii.identity_id ELSE it.sender_identity_id END
			JOIN most_account a ON a.id = c.account_id
			LEFT JOIN most_person_identity pi ON pi.identity_id = i.id
			LEFT JOIN most_person p ON p.id = pi.person_id
			WHERE (? = '' OR c.account_id = ?) AND c.id IN (`+placeholders(len(batch))+`) AND `+searchableItemSQL+`
				AND ((c.kind = 'email_thread' AND it.kind = 'email' AND NOT (it.from_me = 1 AND ii.role = 'from'))
					OR (c.kind = 'thread' AND a.network = 'github' AND it.kind = 'github' AND `+githubVisibleContributorSQL+`))
				AND COALESCE(p.is_self, 0) = 0 AND LOWER(i.native_id) <> LOWER(TRIM(a.remote_name))
				AND NOT EXISTS (SELECT 1 FROM most_self_identity self
					WHERE self.network = i.network AND self.native_id = i.native_id AND self.state = 'mine')
			GROUP BY c.id, i.id
			ORDER BY c.id, MAX(CASE WHEN it.kind = 'github' AND json_extract(it.payload, '$.type') = 'opening'
				THEN 1 ELSE 0 END) DESC, MAX(it.ts) DESC, i.id`, args...)
		if err != nil {
			return nil, err
		}
		type candidate struct {
			AvatarMember
			address string
		}
		members := map[int64][]candidate{}
		var order []int64
		for rows.Next() {
			var id int64
			var m candidate
			if err = rows.Scan(&id, &m.PersonID, &m.Name, &m.Avatar, &m.address); err != nil {
				rows.Close()
				return nil, err
			}
			if _, ok := members[id]; !ok {
				order = append(order, id)
			}
			members[id] = append(members[id], m)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
		// A participant without a picture may show their domain's authenticated website icon.
		type slot struct {
			conv  int64
			index int
		}
		var missing []slot
		addresses := map[slot][]string{}
		for _, id := range order {
			var roster []AvatarMember
			positions := map[int64]int{}
			for _, c := range members[id] {
				if i, seen := positions[c.PersonID]; seen {
					if roster[i].Avatar == "" && c.Avatar != "" {
						roster[i].Avatar = c.Avatar
					}
					if c.address != "" {
						addresses[slot{id, i}] = append(addresses[slot{id, i}], c.address)
					}
				} else if limit == 0 || len(roster) < limit {
					positions[c.PersonID] = len(roster)
					if c.address != "" {
						addresses[slot{id, len(roster)}] = append(addresses[slot{id, len(roster)}], c.address)
					}
					roster = append(roster, c.AvatarMember)
				}
			}
			out[id] = roster
			for i, m := range roster {
				if m.Avatar == "" {
					missing = append(missing, slot{id, i})
				}
			}
		}
		if len(missing) > 0 && s.ParticipantIcons != nil {
			recipients := map[string]int64{}
			for _, sl := range missing {
				person := out[sl.conv][sl.index].PersonID
				if person < 0 {
					person = 0
				}
				for _, a := range addresses[sl] {
					recipients[a] = person
				}
			}
			if len(recipients) > 0 {
				icons, err := s.ParticipantIcons(ctx, recipients)
				if err != nil {
					return nil, err
				}
				for _, sl := range missing {
					for _, a := range addresses[sl] {
						if icon := icons[a]; icon != "" {
							out[sl.conv][sl.index].Avatar = icon
							break
						}
					}
				}
			}
		}
		// A thread without participant identities uses its header addresses instead of the generic
		// mail avatar.
		var empty []int64
		for _, id := range batch {
			if len(out[id]) == 0 {
				empty = append(empty, id)
			}
		}
		if len(empty) > 0 && s.HeaderParticipants != nil {
			fallback, err := s.HeaderParticipants(ctx, empty, exactAccount, limit)
			if err != nil {
				return nil, err
			}
			for id, members := range fallback {
				if len(members) > 0 {
					out[id] = members
				}
			}
		}
	}
	return out, nil
}
