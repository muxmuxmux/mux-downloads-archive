package portablebackup

import (
	"context"
	"database/sql"
	"strings"
)

type identityReference struct{ table, column string }

// Only structurally declared identity IDs are candidates. The lookup never
// copies account records, identity attributes, names, contact keys or blobs.
var carriedIdentityUsers = []identityReference{
	{"carried_identity_keys", "identity_id"},
	{"carried_person_identities", "identity_id"},
	{"carried_directory_links", "identity_id"},
	{"carried_conversation_members", "identity_id"},
	{"carried_messages", "sender_id"},
	{"carried_message_participants", "identity_id"},
	{"carried_google_photo_faces", "identity_id"},
}

func carriedIdentityReferences() string {
	queries := make([]string, 0, len(carriedIdentityUsers))
	for _, ref := range carriedIdentityUsers {
		queries = append(queries, "SELECT archive_id,"+ref.column+" FROM "+ref.table+" WHERE "+ref.column+" IS NOT NULL")
	}
	return "(" + strings.Join(queries, " UNION ") + ")"
}

func recordIdentityRefs(ctx context.Context, tx *sql.Tx, archiveID string) error {
	// Join only the already selected identities, so recovery references cannot
	// widen the user's category or network filter.
	query := "WITH referenced(archive_id,identity_id) AS " + carriedIdentityReferences() +
		" INSERT OR IGNORE INTO " + carriedIdentityRefs +
		" SELECT r.archive_id,i.id,i.network,i.native_id FROM referenced r JOIN identities i ON i.id=r.identity_id WHERE r.archive_id=?"
	_, err := tx.ExecContext(ctx, query, archiveID)
	return err
}

func validateIdentityRefs(ctx context.Context, db *sql.DB) error {
	var invalid bool
	query := "WITH referenced(archive_id,identity_id) AS " + carriedIdentityReferences() +
		" SELECT EXISTS(SELECT 1 FROM " + carriedIdentityRefs + " r WHERE " +
		"length(r.network) NOT BETWEEN 1 AND 80 OR r.network GLOB '*[^a-z0-9_-]*' OR " +
		"(r.archive_id,r.identity_id) NOT IN (SELECT archive_id,identity_id FROM referenced))"
	if err := db.QueryRowContext(ctx, query).Scan(&invalid); err != nil {
		return err
	}
	if invalid {
		return errInvalid
	}
	return nil
}
