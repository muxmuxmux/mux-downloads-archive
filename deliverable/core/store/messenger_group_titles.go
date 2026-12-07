package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

const messengerGroupFallback = "Messenger group"

func (s *Store) fillMessengerThreadTitles(ctx context.Context, threads []*Thread, sources map[string][]*Conversation) error {
	var copies []*Conversation
	var unnamed []*Thread
	for _, thread := range threads {
		rooms := sources[thread.ID]
		if thread.Kind == "group" && len(rooms) > 0 && rooms[0].NeedsMessengerGroupTitle() {
			copy := *rooms[0]
			copies = append(copies, &copy)
			unnamed = append(unnamed, thread)
		}
	}
	if err := s.FillMessengerGroupTitles(ctx, copies); err != nil {
		return err
	}
	for i, thread := range unnamed {
		thread.Title = copies[i].Title
	}
	return nil
}

func (c *Conversation) markMessengerTitle(sourceTitle string) {
	c.messengerTitleMissing = c.Network == "messenger" && c.Kind == "group" && c.ThreadKind == "group" && strings.TrimSpace(sourceTitle) == ""
}

// NeedsMessengerGroupTitle distinguishes the Store's legacy participant fallback from a
// provider title, even if the provider has supplied the exact same words as a fallback.
func (c *Conversation) NeedsMessengerGroupTitle() bool {
	return c.messengerTitleMissing
}

// FillMessengerGroupTitles fills empty titles on response copies from rooms the caller has
// already scoped. It reads the joined roster and leaves the saved provider title untouched.
func (s *Store) FillMessengerGroupTitles(ctx context.Context, convs []*Conversation) error {
	seen := map[int64]bool{}
	var ids []any
	for _, c := range convs {
		if c.NeedsMessengerGroupTitle() && !seen[c.ID] {
			seen[c.ID] = true
			ids = append(ids, c.ID)
		}
	}
	names := map[int64][]string{}
	for batch := range slices.Chunk(ids, 400) {
		rows, err := s.DB.QueryContext(ctx, `
			SELECT c.id, i.display_name,
				COALESCE(json_extract(CASE WHEN json_valid(st.content) THEN st.content ELSE '{}' END, '$.displayname'), '')
			FROM most_conversation c
			JOIN most_account a ON a.id = c.account_id
			JOIN most_mx_state st ON st.room_id = c.native_id AND st.type = 'm.room.member'
			JOIN most_identity i ON i.mxid = st.state_key AND i.network = a.network
			WHERE c.id IN (`+placeholders(len(batch))+`) AND a.network = 'messenger'
				AND json_extract(CASE WHEN json_valid(st.content) THEN st.content ELSE '{}' END, '$.membership') = 'join'
				AND a.id <> 'messenger:' || i.native_id AND COALESCE(a.login_id, '') <> i.native_id
				AND NOT EXISTS (SELECT 1 FROM most_person_identity pi JOIN most_person p ON p.id = pi.person_id
					WHERE pi.identity_id = i.id AND p.is_self = 1)
				AND NOT EXISTS (SELECT 1 FROM most_self_identity self
					WHERE self.network = i.network AND self.native_id = i.native_id AND self.state = 'mine')`, batch...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var identity, room string
			if err = rows.Scan(&id, &identity, &room); err != nil {
				rows.Close()
				return err
			}
			name := messengerMemberName(identity)
			if name == "" {
				name = messengerMemberName(room)
			}
			if name != "" {
				names[id] = append(names[id], name)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for _, c := range convs {
		if c.NeedsMessengerGroupTitle() {
			c.Title = messengerMemberTitle(names[c.ID])
		}
	}
	return nil
}

func messengerMemberName(name string) string {
	name = strings.TrimSpace(name)
	if !strings.ContainsFunc(name, unicode.IsLetter) || strings.Contains(name, "@") ||
		strings.EqualFold(name, "Unknown") || strings.EqualFold(name, "You") {
		return ""
	}
	name = strings.Fields(name)[0]
	if runes := []rune(name); len(runes) > 18 {
		name = string(runes[:17]) + "…"
	}
	return name
}

func messengerMemberTitle(names []string) string {
	if len(names) == 0 {
		return messengerGroupFallback
	}
	slices.SortFunc(names, func(a, b string) int {
		if folded := strings.Compare(strings.ToLower(a), strings.ToLower(b)); folded != 0 {
			return folded
		}
		return strings.Compare(a, b)
	})
	count := min(3, len(names))
	title := strings.Join(names[:count], ", ")
	if count < len(names) {
		title += fmt.Sprintf(" +%d", len(names)-count)
	}
	return title
}
