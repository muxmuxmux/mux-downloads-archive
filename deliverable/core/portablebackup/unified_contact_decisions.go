package portablebackup

import (
	"context"
	"database/sql"

	"most/core/store"
)

func scanArchiveContactDecision(row *sql.Rows, value *store.ArchiveContactDecision) error {
	if err := row.Scan(&value.ID, &value.TS, &value.Kind, &value.Args); err != nil {
		return err
	}
	if !value.Valid() {
		return errInvalid
	}
	return nil
}

func validateArchiveContactDecisions(ctx context.Context, db *sql.DB) error {
	const selectRows = "SELECT op_id,timestamp,kind,args FROM "
	const all = selectRows + "contact_decisions UNION ALL " + selectRows + "carried_contact_decisions"
	for _, err := range archiveRows(ctx, db, all, scanArchiveContactDecision) {
		if err != nil {
			return err
		}
	}
	return nil
}

func setArchiveContactDecisions(ctx context.Context, db *sql.DB, prefix string, preview *CurrentArchivePreview, archive *store.CurrentArchiveImport) error {
	var count int64
	if err := db.QueryRowContext(ctx, prependArchiveScope(prefix, "SELECT count(*) FROM contact_decisions")).Scan(&count); err != nil {
		return err
	}
	preview.ContactDecisions += count
	if count > 0 {
		archive.ContactDecisions = archiveRows(ctx, db,
			prependArchiveScope(prefix, "SELECT op_id,timestamp,kind,args FROM contact_decisions ORDER BY timestamp,op_id"),
			scanArchiveContactDecision)
	}
	return nil
}
