package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
)

const archiveContactDecisionsSchema = `
CREATE TABLE IF NOT EXISTS most_archive_contact_decision (
	archive_id TEXT NOT NULL REFERENCES most_current_archive(id) ON DELETE CASCADE,
	op_id TEXT NOT NULL,
	ts INTEGER NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('merge','split')),
	args TEXT NOT NULL,
	PRIMARY KEY (archive_id, op_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS most_archive_contact_decision_id_idx ON most_archive_contact_decision(op_id);
CREATE TABLE IF NOT EXISTS most_archive_contact_superseded (
	archive_contact_id INTEGER PRIMARY KEY REFERENCES most_current_archive_contact(id) ON DELETE CASCADE,
	newer_archive_id TEXT NOT NULL REFERENCES most_current_archive(id) ON DELETE CASCADE
);
`

type ArchiveContactDecision struct {
	ID, Kind, Args string
	TS             int64
}

type archiveDecisionRef struct {
	Network  string `json:"network"`
	NativeID string `json:"native_id"`
}

func (d ArchiveContactDecision) Valid() bool {
	if len(d.ID) != 32 || strings.ToLower(d.ID) != d.ID || d.TS <= 0 || d.TS > 253402300799999 || len(d.Args) > 4<<20 {
		return false
	}
	if _, err := hex.DecodeString(d.ID); err != nil {
		return false
	}
	var args struct {
		Identities []archiveDecisionRef `json:"identities"`
		Off        []archiveDecisionRef `json:"off"`
		From       []archiveDecisionRef `json:"from"`
	}
	decoder := json.NewDecoder(bytes.NewBufferString(d.Args))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&args) != nil || decoder.Decode(new(any)) != io.EOF {
		return false
	}
	switch d.Kind {
	case "merge":
		if len(args.Identities) < 2 || len(args.Off)+len(args.From) != 0 {
			return false
		}
	case "split":
		if len(args.Identities) != 0 || len(args.Off) == 0 || len(args.From) == 0 {
			return false
		}
	default:
		return false
	}
	seen := make(map[archiveDecisionRef]bool)
	for _, group := range [][]archiveDecisionRef{args.Identities, args.Off, args.From} {
		for _, ref := range group {
			if seen[ref] || ref.Network == "" || ref.Network == "mux_archive" || len(ref.Network) > 64 ||
				ref.NativeID == "" || len(ref.NativeID) > 4096 {
				return false
			}
			seen[ref] = true
		}
	}
	return true
}

// ArchivePersonSupersededSQL uses the caller's p alias. Rows with a current
// mapping and live people remain visible, even when older evidence is retained.
const ArchivePersonSupersededSQL = `EXISTS (
	SELECT 1 FROM most_archive_person stale WHERE stale.person_id=p.id AND stale.synthetic=1
) AND NOT EXISTS (
	SELECT 1 FROM most_archive_person fresh WHERE fresh.person_id=p.id AND (
		fresh.synthetic=0 OR NOT EXISTS (
			SELECT 1 FROM most_archive_contact_superseded s WHERE s.archive_contact_id=fresh.archive_contact_id
		)
	)
)`

func applyArchiveContactDecisions(ctx context.Context, tx *sql.Tx, archive CurrentArchiveImport, receipt *CurrentArchiveReceipt) error {
	if archive.ContactDecisions == nil {
		return nil
	}
	for decision, err := range archive.ContactDecisions {
		if err != nil {
			return err
		}
		if !decision.Valid() {
			return ErrCurrentArchive
		}
		var exists bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM most_archive_contact_decision d
			JOIN most_current_archive a ON a.id=d.archive_id
			WHERE d.op_id=? AND a.profile_id=? AND (
				d.archive_id=? OR (d.ts=? AND d.kind=? AND d.args=?)
			)
		)`, decision.ID, receipt.ProfileID, archive.ID, decision.TS, decision.Kind, decision.Args).Scan(&exists)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_archive_contact_decision(archive_id,op_id,ts,kind,args)
			VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`, archive.ID, decision.ID, decision.TS, decision.Kind, decision.Args); err != nil {
			return err
		}
		if !exists {
			receipt.ContactDecisionsAdded++
		}
		conflict, err := archiveContactDecisionConflict(ctx, tx, decision)
		if err != nil {
			return err
		}
		if conflict {
			receipt.ContactDecisionConflicts++
		}
	}
	return nil
}

// Only an authenticated snapshot of the same installation may supersede an
// archive-owned contact. All of its exact original identities must be present
// and a later explicit decision must address at least one of them.
func supersedeArchiveContactGroups(ctx context.Context, tx *sql.Tx, archive CurrentArchiveImport) error {
	if archive.Origin == "" || archive.Contacts == nil {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO most_archive_contact_superseded(archive_contact_id,newer_archive_id)
		SELECT old.archive_contact_id,newer.archive_id
		FROM most_archive_origin oldOrigin
		JOIN most_archive_origin newer ON oldOrigin.origin=newer.origin AND oldOrigin.archive_id<>newer.archive_id
		JOIN most_current_archive owner ON owner.id=newer.archive_id
		JOIN most_current_archive_contact oldContact ON oldContact.archive_id=oldOrigin.archive_id
		JOIN most_archive_person old ON old.archive_contact_id=oldContact.id AND old.synthetic=1 AND old.profile_id=owner.profile_id
		WHERE (oldOrigin.archive_id=@archive OR newer.archive_id=@archive)
			AND EXISTS(SELECT 1 FROM most_current_archive_identity i WHERE i.contact_id=oldContact.id)
			AND NOT EXISTS(SELECT 1 FROM most_current_archive_identity i WHERE i.contact_id=oldContact.id
				AND NOT EXISTS(SELECT 1 FROM most_current_archive_identity n WHERE n.archive_id=newer.archive_id
					AND n.network=i.network AND n.native_id=i.native_id))
			AND EXISTS (
				SELECT 1 FROM most_archive_contact_decision d
				JOIN most_current_archive_identity i ON i.contact_id=oldContact.id
				JOIN json_each(d.args) groups
				JOIN json_each(groups.value) ref
				WHERE d.archive_id=newer.archive_id
					AND d.ts>coalesce((SELECT max(ts) FROM most_archive_contact_decision prior WHERE prior.archive_id=oldOrigin.archive_id),0)
					AND ref.value->>'$.network'=i.network AND ref.value->>'$.native_id'=i.native_id
			)
		ORDER BY newer.archive_id
		ON CONFLICT DO NOTHING`, sql.Named("archive", archive.ID))
	return err
}

// ArchiveContactConflictCount describes the live grouping the incoming
// archive will leave in place. Decisions use exact identities only.
func (s *Store) ArchiveContactConflictCount(ctx context.Context, input CurrentArchiveImport) (int64, error) {
	total, err := archiveContactConflictCount(ctx, s.queryer(), input)
	if err != nil {
		return 0, err
	}
	for _, carried := range input.Carried {
		count, err := archiveContactConflictCount(ctx, s.queryer(), carried)
		if err != nil {
			return 0, err
		}
		total += count
	}
	return total, nil
}

func archiveContactConflictCount(ctx context.Context, db readQueryer, input CurrentArchiveImport) (int64, error) {
	if input.ContactDecisions == nil {
		return 0, nil
	}
	var count int64
	for decision, err := range input.ContactDecisions {
		if err != nil {
			return 0, err
		}
		conflict, err := archiveContactDecisionConflict(ctx, db, decision)
		if err != nil {
			return 0, err
		}
		if conflict {
			count++
		}
	}
	return count, nil
}

func archiveContactDecisionConflict(ctx context.Context, db readQueryer, d ArchiveContactDecision) (bool, error) {
	var conflict bool
	err := db.QueryRowContext(ctx, `
		WITH mapped AS MATERIALIZED (
			SELECT groups.key AS side,link.person_id
			FROM json_each(?) groups JOIN json_each(groups.value) ref
			LEFT JOIN most_identity i ON i.network=ref.value->>'$.network' AND i.native_id=ref.value->>'$.native_id'
			LEFT JOIN most_person_identity link ON link.identity_id=i.id
		)
		SELECT CASE ?
			WHEN 'merge' THEN (SELECT count(DISTINCT person_id)>1 OR
				(count(person_id)>0 AND count(person_id)<count(*)) FROM mapped)
			ELSE EXISTS(SELECT 1 FROM mapped a JOIN mapped b ON a.person_id=b.person_id
				WHERE a.side='off' AND b.side='from')
		END`, d.Args, d.Kind).Scan(&conflict)
	return conflict, err
}
