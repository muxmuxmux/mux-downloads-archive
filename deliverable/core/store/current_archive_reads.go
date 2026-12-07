package store

import (
	"context"
	"encoding/json"
)

type CurrentArchivePage[T any] struct {
	Rows []T   `json:"rows"`
	Next int64 `json:"next_cursor,omitempty"`
}

type CurrentArchiveContactView struct {
	ID         int64                        `json:"id"`
	Name       string                       `json:"name"`
	ImportedAt int64                        `json:"imported_at"`
	Identities []CurrentArchiveIdentityView `json:"identities"`
}

type CurrentArchiveIdentityView struct {
	Network string                `json:"network"`
	Name    string                `json:"name"`
	Fields  []CurrentArchiveField `json:"fields,omitempty"`
}

type CurrentArchiveConversationView struct {
	ID         int64  `json:"id"`
	Network    string `json:"network"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	ImportedAt int64  `json:"imported_at"`
	LastTS     int64  `json:"last_ts"`
	Messages   int64  `json:"messages"`
}

type CurrentArchiveItemView struct {
	ID                    int64                           `json:"id"`
	Kind                  string                          `json:"kind"`
	SenderName            string                          `json:"sender_name,omitempty"`
	Timestamp             int64                           `json:"timestamp"`
	Summary               string                          `json:"summary"`
	Outgoing              bool                            `json:"outgoing"`
	Retained              bool                            `json:"retained"`
	RelationType          string                          `json:"relation_type,omitempty"`
	Attachment            string                          `json:"attachment,omitempty"`
	Participants          []CurrentArchiveParticipantView `json:"participants,omitempty"`
	AttachmentUnavailable bool                            `json:"attachment_unavailable,omitempty"`
}

func currentArchiveScope(profileID string, limit int) (owner string, all bool, pageSize int) {
	if profileID == "" {
		profileID = GlobalProfile
	}
	if limit <= 0 {
		limit = 50
	}
	return profileID, profileID == EverythingProfile, min(limit, 200)
}

func (s *Store) CurrentArchiveContacts(ctx context.Context, profileID string, after int64, limit int, query string, contactID int64) (CurrentArchivePage[CurrentArchiveContactView], error) {
	owner, all, pageSize := currentArchiveScope(profileID, limit)
	out := CurrentArchivePage[CurrentArchiveContactView]{Rows: []CurrentArchiveContactView{}}
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT c.id,c.name,a.imported_ts,COALESCE((
			SELECT json_group_array(json_object('network',network,'name',name,'fields',json(fields)) ORDER BY source_id)
			FROM most_current_archive_identity WHERE contact_id=c.id
		),'[]')
		FROM most_current_archive_contact c JOIN most_current_archive a ON a.id=c.archive_id
		WHERE (? OR a.profile_id=?) AND c.id>? AND (?=0 OR c.id=?)
			AND (?='' OR instr(lower(c.name),lower(?))>0 OR EXISTS(
				SELECT 1 FROM most_current_archive_identity i WHERE i.contact_id=c.id AND instr(lower(i.name),lower(?))>0))
		ORDER BY c.id LIMIT ?`, all, owner, after, contactID, contactID, query, query, query, pageSize+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var contact CurrentArchiveContactView
		var identities string
		if err = rows.Scan(&contact.ID, &contact.Name, &contact.ImportedAt, &identities); err != nil {
			return out, err
		}
		if len(out.Rows) == pageSize {
			out.Next = out.Rows[len(out.Rows)-1].ID
			break
		}
		if err = json.Unmarshal([]byte(identities), &contact.Identities); err != nil {
			return out, err
		}
		out.Rows = append(out.Rows, contact)
	}
	return out, rows.Err()
}

// currentArchiveLiveMatch starts with the selected live conversation. Source account,
// provider login, network and native ID must all agree. Nothing here confers a route.
const currentArchiveLiveMatch = `SELECT 1 FROM most_conversation live
	JOIN most_account account ON account.id=live.account_id
	WHERE live.id=? AND live.account_id=c.account_id AND account.network=c.network
		AND c.provider_id<>'' AND account.login_id=c.provider_id AND live.native_id=c.native_id AND live.kind=c.kind`

func (s *Store) CurrentArchiveConversations(ctx context.Context, profileID string, liveConversationID, after int64, limit int, query string) (CurrentArchivePage[CurrentArchiveConversationView], error) {
	owner, all, pageSize := currentArchiveScope(profileID, limit)
	out := CurrentArchivePage[CurrentArchiveConversationView]{Rows: []CurrentArchiveConversationView{}}
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT c.id,c.network,c.kind,c.title,a.imported_ts,
			COALESCE((SELECT MAX(i.timestamp) FROM most_current_archive_item i WHERE i.conversation_id=c.id),0),
			(SELECT COUNT(*) FROM most_current_archive_item i WHERE i.conversation_id=c.id)
		FROM most_current_archive_conversation c JOIN most_current_archive a ON a.id=c.archive_id
		WHERE (? OR a.profile_id=?) AND c.id>? AND (?='' OR instr(lower(c.title),lower(?))>0)
			AND (?=0 OR EXISTS(`+currentArchiveLiveMatch+`))
		ORDER BY c.id LIMIT ?`, all, owner, after, query, query, liveConversationID, liveConversationID, pageSize+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var conv CurrentArchiveConversationView
		if err = rows.Scan(&conv.ID, &conv.Network, &conv.Kind, &conv.Title, &conv.ImportedAt, &conv.LastTS, &conv.Messages); err != nil {
			return out, err
		}
		if len(out.Rows) == pageSize {
			out.Next = out.Rows[len(out.Rows)-1].ID
			break
		}
		out.Rows = append(out.Rows, conv)
	}
	return out, rows.Err()
}

func (s *Store) CurrentArchiveItems(ctx context.Context, profileID string, archiveConversationID, liveConversationID, after int64, limit int) (CurrentArchivePage[CurrentArchiveItemView], error) {
	owner, all, pageSize := currentArchiveScope(profileID, limit)
	out := CurrentArchivePage[CurrentArchiveItemView]{Rows: []CurrentArchiveItemView{}}
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT i.id,i.kind,i.sender_name,i.timestamp,i.summary,i.outgoing,i.retained,i.relation_type,i.attachment,i.attachment_unavailable,
			CASE WHEN i.kind='email' THEN (
				SELECT json_group_array(json_object('id',p.identity_source_id,'role',p.role,
					'name',coalesce(nullif(identity.name,''),contact.name,''),'contact_id',coalesce(identity.contact_id,0))
					ORDER BY p.identity_source_id,p.role)
				FROM most_current_archive_participant p
				LEFT JOIN most_current_archive_identity identity
					ON identity.archive_id=p.archive_id AND identity.source_id=p.identity_source_id
				LEFT JOIN most_current_archive_contact contact ON contact.id=identity.contact_id
				WHERE p.archive_id=i.archive_id AND p.item_source_id=i.source_id
					AND (p.role<>'bcc' OR i.outgoing=1)
			) ELSE '[]' END
		FROM most_current_archive_item i
		JOIN most_current_archive_conversation c ON c.id=i.conversation_id
		JOIN most_current_archive a ON a.id=c.archive_id
		WHERE c.id=? AND (? OR a.profile_id=?)
			AND (?=0 OR ((i.timestamp,i.id) > (SELECT at.timestamp,at.id FROM most_current_archive_item at
				WHERE at.id=? AND at.conversation_id=c.id)))
			AND (?=0 OR (EXISTS(`+currentArchiveLiveMatch+`) AND NOT EXISTS(
				SELECT 1 FROM most_item live WHERE live.conversation_id=? AND live.account_id=c.account_id
					AND live.native_id=i.native_id AND live.kind=i.kind)))
		ORDER BY i.timestamp,i.id LIMIT ?`, archiveConversationID, all, owner, after, after,
		liveConversationID, liveConversationID, liveConversationID, pageSize+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item CurrentArchiveItemView
		var hash, participants string
		if err = rows.Scan(&item.ID, &item.Kind, &item.SenderName, &item.Timestamp, &item.Summary, &item.Outgoing,
			&item.Retained, &item.RelationType, &hash, &item.AttachmentUnavailable, &participants); err != nil {
			return out, err
		}
		if len(out.Rows) == pageSize {
			out.Next = out.Rows[len(out.Rows)-1].ID
			break
		}
		if err = json.Unmarshal([]byte(participants), &item.Participants); err != nil {
			return out, err
		}
		if hash != "" {
			item.Attachment = "mxc://most.local/" + hash
		}
		out.Rows = append(out.Rows, item)
	}
	return out, rows.Err()
}
