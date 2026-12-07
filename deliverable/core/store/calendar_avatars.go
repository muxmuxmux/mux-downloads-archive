package store

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
)

const calendarAvatarFaces = 4

type calendarAvatarPerson struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Role  string `json:"role"`
}

func calendarAvatarPeople(payload []byte) []calendarAvatarPerson {
	var event struct {
		Organizer *calendarAvatarPerson  `json:"organizer"`
		Attendees []calendarAvatarPerson `json:"attendees"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return nil
	}
	people := event.Attendees
	if event.Organizer != nil {
		people = append([]calendarAvatarPerson{*event.Organizer}, people...)
	}
	seen := map[string]bool{}
	out := make([]calendarAvatarPerson, 0, calendarAvatarFaces)
	for _, person := range people {
		person.Name = strings.TrimSpace(person.Name)
		person.Email = strings.ToLower(strings.TrimSpace(person.Email))
		key := person.Email
		if key == "" {
			key = strings.ToLower(person.Name)
		}
		if person.Role == "resource" || key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, person)
		// Extra rows cover a small number of different addresses of one canonical contact.
		if len(out) == calendarAvatarFaces*2 {
			break
		}
	}
	return out
}

// CalendarEventAvatarMembers reads only a saved event visible in this profile.
func (s *Store) CalendarEventAvatarMembers(ctx context.Context, itemID int64, profileID string) ([]AvatarMember, error) {
	out := []AvatarMember{}
	if itemID <= 0 || profileID == "" {
		return out, nil
	}
	it, err := s.GetItem(ctx, itemID)
	if err != nil || it == nil || it.Kind != "event" || it.Redacted {
		return out, err
	}
	conv, err := s.ConversationLite(ctx, it.ConversationID)
	if err != nil || conv == nil || conv.Kind != ConversationKindEvent {
		return out, err
	}
	membership, err := s.LoadMembership(ctx)
	if err != nil || profileID != EverythingProfile && membership.Profile(profileID) == nil || !membership.In(conv, profileID) {
		return out, err
	}
	people := calendarAvatarPeople(it.Payload)
	contacts, err := s.calendarAvatarContacts(ctx, profileID, [][]calendarAvatarPerson{people})
	if err != nil {
		return nil, err
	}
	return calendarAvatarMembers(people, contacts), nil
}

// CalendarParticipantChats resolves unique exact address evidence before looking for a canonical
// chat. A second contact with the address stays ambiguous even if only one of them has a chat.
func (s *Store) CalendarParticipantChats(ctx context.Context, profileID string, emails []string) (map[string]AvatarMember, error) {
	out := map[string]AvatarMember{}
	if profileID == "" || len(emails) == 0 {
		return out, nil
	}
	membership, err := s.LoadMembership(ctx)
	if err != nil || profileID != EverythingProfile && membership.Profile(profileID) == nil {
		return out, err
	}
	people := make([]calendarAvatarPerson, 0, len(emails))
	for _, email := range emails {
		people = append(people, calendarAvatarPerson{Email: email})
	}
	contacts, err := s.calendarAvatarContacts(ctx, profileID, [][]calendarAvatarPerson{people})
	if err != nil || len(contacts) == 0 {
		return out, err
	}
	ids := make([]any, 0, len(contacts))
	seen := map[int64]bool{}
	for _, contact := range contacts {
		if !seen[contact.PersonID] {
			seen[contact.PersonID] = true
			ids = append(ids, contact.PersonID)
		}
	}
	allowed, all, err := s.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	conversations, err := s.liteConversations(ctx, `c.thread_kind = 'person' AND c.kind IN ('dm', 'email_thread')
		AND c.last_activity_ts > 0
		AND NOT EXISTS (SELECT 1 FROM most_request_chat r WHERE r.conversation_id = c.id)
		AND c.thread_person_id IN (SELECT id FROM most_person WHERE NOT is_self AND id IN (`+placeholders(len(ids))+`))`, ids...)
	if err != nil {
		return nil, err
	}
	eligible := map[int64]bool{}
	for _, conv := range conversations {
		if conv.ThreadPersonID != nil && (all || allowed[conv.AccountID]) && membership.In(conv, profileID) {
			eligible[*conv.ThreadPersonID] = true
		}
	}
	for email, contact := range contacts {
		if eligible[contact.PersonID] {
			out[email] = contact
		}
	}
	return out, nil
}

func (s *Store) applyCalendarAvatarMembers(ctx context.Context, threads []*Thread, profileID string) error {
	events := map[int64]*Thread{}
	var ids []int64
	for _, thread := range threads {
		if thread.Kind == "standalone" && thread.ConversationKind == ConversationKindEvent {
			events[thread.ConversationID] = thread
			ids = append(ids, thread.ConversationID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	people := map[int64][]calendarAvatarPerson{}
	var all [][]calendarAvatarPerson
	for batch := range slices.Chunk(ids, 300) {
		args := []any{now()}
		for _, id := range batch {
			args = append(args, id)
		}
		rows, err := s.DB.QueryContext(ctx, `
			SELECT c.id, (SELECT it.payload FROM most_item it WHERE it.conversation_id = c.id
				AND it.kind = 'event' AND it.relation_type = '' AND json_valid(it.payload) AND `+EventSurfacedSQL+`
				ORDER BY it.ts DESC, it.id DESC LIMIT 1)
			FROM most_conversation c WHERE c.id IN (`+placeholders(len(batch))+`)`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var payload []byte
			if err := rows.Scan(&id, &payload); err != nil {
				rows.Close()
				return err
			}
			if list := calendarAvatarPeople(payload); len(list) > 0 {
				people[id] = list
				all = append(all, list)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	contacts, err := s.calendarAvatarContacts(ctx, profileID, all)
	if err != nil {
		return err
	}
	for id, list := range people {
		events[id].AvatarMembers = calendarAvatarMembers(list, contacts)
	}
	return nil
}

func (s *Store) calendarAvatarContacts(ctx context.Context, profileID string, lists [][]calendarAvatarPerson) (map[string]AvatarMember, error) {
	wanted := map[string]bool{}
	var emails []string
	for _, list := range lists {
		for _, person := range list {
			if email := person.Email; strings.Contains(email, "@") && len(email) <= 320 && !wanted[email] {
				wanted[email] = true
				emails = append(emails, email)
			}
		}
	}
	out := map[string]AvatarMember{}
	if len(emails) == 0 {
		return out, nil
	}
	allowed, all, err := s.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	accounts, err := personMultiAccountJSON(allowed)
	if err != nil {
		return nil, err
	}
	for batch := range slices.Chunk(emails, 300) {
		args := make([]any, 0, len(batch)+4)
		for _, email := range batch {
			args = append(args, email)
		}
		args = append(args, all, accounts, all, accounts)
		rows, err := s.DB.QueryContext(ctx, `
			SELECT DISTINCT k.value, p.id, p.display_name, p.avatar
			FROM most_identity_key k JOIN most_identity i ON i.id = k.identity_id
			JOIN most_person_identity pi ON pi.identity_id = i.id JOIN most_person p ON p.id = pi.person_id
			WHERE k.type = 'email' AND k.value IN (`+placeholders(len(batch))+`) AND (
				i.network IN ('androidcontacts', 'maccontacts', 'qrcontacts')
				OR EXISTS (SELECT 1 FROM most_identity_source src JOIN most_account a ON a.id = src.account_id
					WHERE src.identity_id = i.id AND src.origin NOT IN ('search', 'lookup')
					AND (? OR src.account_id IN (SELECT value FROM json_each(?))))
				OR EXISTS (SELECT 1 FROM most_conversation_identity ci JOIN most_conversation c ON c.id = ci.conversation_id
					JOIN most_account a ON a.id = c.account_id
					WHERE ci.identity_id = i.id AND c.kind IN ('dm', 'group')
					AND (? OR c.account_id IN (SELECT value FROM json_each(?)))
					AND NOT EXISTS (SELECT 1 FROM most_request_chat r WHERE r.conversation_id = c.id))
			) ORDER BY k.value, p.id`, args...)
		if err != nil {
			return nil, err
		}
		ambiguous := map[string]bool{}
		for rows.Next() {
			var email string
			var member AvatarMember
			if err := rows.Scan(&email, &member.PersonID, &member.Name, &member.Avatar); err != nil {
				rows.Close()
				return nil, err
			}
			if ambiguous[email] {
				continue
			}
			if _, found := out[email]; found {
				ambiguous[email] = true
				delete(out, email)
			} else {
				out[email] = member
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func calendarAvatarMembers(people []calendarAvatarPerson, contacts map[string]AvatarMember) []AvatarMember {
	out := []AvatarMember{}
	seen := map[int64]bool{}
	for i, person := range people {
		member, found := contacts[person.Email]
		if !found {
			member.PersonID = -int64(i + 1)
		}
		if seen[member.PersonID] {
			continue
		}
		if member.Name == "" {
			member.Name = person.Name
		}
		if member.Name == "" {
			member.Name = person.Email
		}
		seen[member.PersonID] = true
		out = append(out, member)
		if len(out) == calendarAvatarFaces {
			break
		}
	}
	return out
}
