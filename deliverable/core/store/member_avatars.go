package store

import (
	"context"
	"encoding/json"
	"slices"
)

// AvatarMember is the small, local projection used by group and Blast avatar collages.
type AvatarMember struct {
	PersonID int64  `json:"person_id"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar,omitempty"`
}

// NotificationConversationAvatar reads the exact room or thread already authorized by
// notification delivery. Linked rooms and other provider accounts do not contribute.
func (s *Store) NotificationConversationAvatar(ctx context.Context, conv *Conversation) (string, []AvatarMember, error) {
	if conv.Kind != "group" && conv.Kind != "email_thread" && !(conv.Kind == "thread" && conv.Network == GitHubNetwork) {
		return conv.Avatar, nil, nil
	}
	choice, err := s.GroupPhoto(ctx, []string{conv.NativeID})
	if err != nil {
		return conv.Avatar, nil, err
	}
	if picture := GroupAvatar(choice, []*Conversation{conv}, conv.Avatar); picture != "" {
		return picture, nil, nil
	}

	accounts := map[string]bool{conv.AccountID: true}
	var members map[int64][]AvatarMember
	if conv.Kind == "group" {
		allowed, _ := json.Marshal(accounts)
		members, err = s.avatarMembers(ctx, `
			WITH candidates AS (
				SELECT c.id AS conversation_id, COALESCE(p.id, -i.id) AS person_id, i.id AS identity_id,
					i.display_name AS name, COALESCE(NULLIF(i.avatar, ''), `+scopedContactAvatarSQL+`, '') AS avatar
				FROM most_conversation c
				JOIN most_account a ON a.id = c.account_id
				JOIN most_conversation_identity ci ON ci.conversation_id = c.id
				JOIN most_identity i ON i.id = ci.identity_id
				LEFT JOIN most_person_identity pi ON pi.identity_id = i.id
				LEFT JOIN most_person p ON p.id = pi.person_id
				WHERE c.id = ? AND c.account_id = ? AND c.kind = 'group' AND COALESCE(p.is_self, 0) = 0
					AND LOWER(i.native_id) <> LOWER(TRIM(a.remote_name))
					AND NOT EXISTS (SELECT 1 FROM most_self_identity self
						WHERE self.network = i.network AND self.native_id = i.native_id AND self.state = 'mine')
			), ranked AS (
				SELECT *, ROW_NUMBER() OVER (PARTITION BY person_id
					ORDER BY (avatar <> '') DESC, (name <> '') DESC, identity_id) AS slot
				FROM candidates
			)
			SELECT conversation_id, person_id, name, avatar FROM ranked
			WHERE slot = 1 ORDER BY (person_id < 0), person_id LIMIT ?`,
			string(allowed), conv.ID, conv.AccountID, participantAvatarLimit)
	} else {
		members, err = s.threadParticipantsInScope(ctx, []int64{conv.ID}, accounts, false, conv.AccountID, participantAvatarLimit)
	}
	roster := members[conv.ID]
	if len(roster) < 2 {
		return "", nil, err
	}
	return "", roster, err
}

// applyGroupAvatarMembers reads the current canonical membership in batches for returned rows
// that need a collage, including every member conversation of a merged group.
func (s *Store) applyGroupAvatarMembers(ctx context.Context, threads []*Thread) error {
	groups := map[int64]*Thread{}
	var ids []any
	for _, t := range threads {
		if t.Kind == "group" && t.ConversationKind == "group" && t.Avatar == "" {
			id := t.GroupID
			if id == 0 {
				id = t.ConversationID
			}
			groups[id] = t
			ids = append(ids, id)
		}
	}
	for batch := range slices.Chunk(ids, 400) {
		members, err := s.avatarMembers(ctx, `
			SELECT DISTINCT COALESCE(c.thread_group_id, c.id) AS avatar_id, p.id, p.display_name, p.avatar
			FROM most_conversation c
			JOIN most_conversation_identity ci ON ci.conversation_id = c.id
			JOIN most_person_identity pi ON pi.identity_id = ci.identity_id
			JOIN most_person p ON p.id = pi.person_id AND p.is_self = 0
			WHERE c.kind = 'group' AND
				(c.thread_group_id IN (`+placeholders(len(batch))+`) OR
				(c.thread_group_id IS NULL AND c.id IN (`+placeholders(len(batch))+`)))
			ORDER BY avatar_id, p.id`, append(slices.Clone(batch), batch...)...)
		if err != nil {
			return err
		}
		for id, group := range members {
			groups[id].AvatarMembers = group
		}
	}
	return nil
}

// BlastAvatarMembers resolves stable saved keys against the current local audience for one Blast,
// or all saved Blasts when blastID is zero. It does not resolve delivery routes or read chat bodies.
func (s *Store) BlastAvatarMembers(ctx context.Context, blastID int64) (map[int64][]AvatarMember, error) {
	audience := "SELECT group_id, thread_key, conversation_key FROM most_blast_member"
	var args []any
	if blastID != 0 {
		audience += " WHERE group_id = ?"
		args = append(args, blastID)
	}
	return s.avatarMembers(ctx, `
		WITH audience AS (`+audience+`),
		person_keys AS (
			SELECT group_id, SUBSTR(thread_key, 8) AS ref FROM audience WHERE thread_key GLOB 'person:*/*'
		),
		conv_keys AS (
			SELECT a.group_id, a.conversation_key, c.id, c.kind, c.thread_kind, c.thread_person_id, c.thread_group_id
			FROM audience a JOIN most_conversation c ON c.native_id = SUBSTR(a.thread_key, 6)
			WHERE a.thread_key GLOB 'conv:*'
		),
		resolved AS (
			SELECT k.group_id, pi.person_id FROM person_keys k
			JOIN most_identity i ON i.network = SUBSTR(k.ref, 1, INSTR(k.ref, '/') - 1)
				AND i.native_id = SUBSTR(k.ref, INSTR(k.ref, '/') + 1)
			JOIN most_person_identity pi ON pi.identity_id = i.id
			UNION
			SELECT group_id, thread_person_id FROM conv_keys WHERE thread_kind = 'person'
			UNION
			SELECT k.group_id, pi.person_id FROM conv_keys k
			JOIN most_conversation c ON (c.id = k.id OR c.thread_group_id = k.thread_group_id)
				AND c.kind = 'group' AND (k.conversation_key = '' OR c.native_id = SUBSTR(k.conversation_key, 6))
			JOIN most_conversation_identity ci ON ci.conversation_id = c.id
			JOIN most_person_identity pi ON pi.identity_id = ci.identity_id
			WHERE k.kind = 'group' AND k.thread_kind = 'group'
		)
		SELECT r.group_id, p.id, p.display_name, p.avatar FROM resolved r
		JOIN most_person p ON p.id = r.person_id AND p.is_self = 0
		ORDER BY r.group_id, p.id`, args...)
}

func (s *Store) avatarMembers(ctx context.Context, query string, args ...any) (map[int64][]AvatarMember, error) {
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]AvatarMember{}
	for rows.Next() {
		var groupID int64
		var member AvatarMember
		if err = rows.Scan(&groupID, &member.PersonID, &member.Name, &member.Avatar); err != nil {
			return nil, err
		}
		out[groupID] = append(out[groupID], member)
	}
	return out, rows.Err()
}
