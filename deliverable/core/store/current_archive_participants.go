package store

import (
	"context"
	"database/sql"
	"iter"
)

const currentArchiveParticipantsSchema = `
CREATE TABLE IF NOT EXISTS most_current_archive_member (
	archive_id TEXT NOT NULL,
	conversation_source_id INTEGER NOT NULL,
	identity_source_id INTEGER NOT NULL,
	PRIMARY KEY (archive_id, conversation_source_id, identity_source_id),
	FOREIGN KEY (archive_id, conversation_source_id)
		REFERENCES most_current_archive_conversation(archive_id, source_id) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS most_current_archive_participant (
	archive_id TEXT NOT NULL,
	item_source_id INTEGER NOT NULL,
	identity_source_id INTEGER NOT NULL,
	role TEXT NOT NULL CHECK (role IN ('from','to','cc','bcc')),
	PRIMARY KEY (archive_id, item_source_id, identity_source_id, role),
	FOREIGN KEY (archive_id, item_source_id)
		REFERENCES most_current_archive_item(archive_id, source_id) ON DELETE CASCADE
) WITHOUT ROWID;
`

type CurrentArchiveParticipant struct {
	ParentSourceID, IdentitySourceID int64
	Role                             string
}

func applyCurrentArchiveParticipants(ctx context.Context, tx *sql.Tx, archive CurrentArchiveImport, receipt *CurrentArchiveReceipt) error {
	for _, projection := range []struct {
		rows   iter.Seq2[CurrentArchiveParticipant, error]
		insert string
		count  *int64
	}{
		{archive.Members, `INSERT INTO most_current_archive_member (archive_id,conversation_source_id,identity_source_id) VALUES (?,?,?) ON CONFLICT DO NOTHING`, &receipt.MembersAdded},
		{archive.Participants, `INSERT INTO most_current_archive_participant (archive_id,item_source_id,identity_source_id,role) VALUES (?,?,?,?) ON CONFLICT DO NOTHING`, &receipt.ParticipantsAdded},
	} {
		if projection.rows == nil {
			continue
		}
		stmt, err := tx.PrepareContext(ctx, projection.insert)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for row, err := range projection.rows {
			if err != nil {
				return err
			}
			if row.ParentSourceID <= 0 || row.IdentitySourceID <= 0 {
				return ErrCurrentArchive
			}
			args := []any{archive.ID, row.ParentSourceID, row.IdentitySourceID}
			if row.Role != "" {
				args = append(args, row.Role)
			}
			result, err := stmt.ExecContext(ctx, args...)
			if err != nil {
				return err
			}
			added, err := result.RowsAffected()
			if err != nil {
				return err
			}
			*projection.count += added
		}
	}
	return nil
}

type CurrentArchiveParticipantView struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role,omitempty"`
	ContactID int64  `json:"contact_id,omitempty"`
}

func (s *Store) CurrentArchiveMembers(ctx context.Context, profileID string, conversation, after int64, limit int) (CurrentArchivePage[CurrentArchiveParticipantView], error) {
	owner, all, pageSize := currentArchiveScope(profileID, limit)
	out := CurrentArchivePage[CurrentArchiveParticipantView]{Rows: []CurrentArchiveParticipantView{}}
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT m.identity_source_id,coalesce(nullif(i.name,''),contact.name,''),coalesce(i.contact_id,0)
		FROM most_current_archive_conversation c JOIN most_current_archive a ON a.id=c.archive_id
		JOIN most_current_archive_member m ON m.archive_id=c.archive_id AND m.conversation_source_id=c.source_id
		LEFT JOIN most_current_archive_identity i ON i.archive_id=m.archive_id AND i.source_id=m.identity_source_id
		LEFT JOIN most_current_archive_contact contact ON contact.id=i.contact_id
		WHERE c.id=? AND (? OR a.profile_id=?) AND m.identity_source_id>?
		ORDER BY m.identity_source_id LIMIT ?`, conversation, all, owner, after, pageSize+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var member CurrentArchiveParticipantView
		if err = rows.Scan(&member.ID, &member.Name, &member.ContactID); err != nil {
			return out, err
		}
		if len(out.Rows) == pageSize {
			out.Next = out.Rows[len(out.Rows)-1].ID
			break
		}
		out.Rows = append(out.Rows, member)
	}
	return out, rows.Err()
}
