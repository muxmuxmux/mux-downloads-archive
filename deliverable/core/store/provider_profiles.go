package store

import (
	"context"
	"database/sql"
	"errors"

	"most/core/knowledge"
)

func applyDirectoryProfiles(ctx context.Context, tx *sql.Tx, accountID string, entries []DirectoryEntry, ids []int64) error {
	var batch knowledge.Batch
	seen := make(map[string]bool)
	for i, entry := range entries {
		if len(entry.ProfileFacts) == 0 || seen[entry.NativeID] {
			continue
		}
		if batch.Collection == "" {
			var network string
			if err := tx.QueryRowContext(ctx, `SELECT network FROM most_account WHERE id=?`, accountID).Scan(&network); err != nil {
				return err
			}
			batch = knowledge.Batch{AccountID: accountID, Collection: network + ".profile", Scope: OriginDirectory,
				SchemaVersion: 1, Coverage: knowledge.Partial}
		}
		if batch.Collection != entry.Network+".profile" {
			return errors.New("directory profile belongs to another network")
		}
		seen[entry.NativeID] = true
		batch.Records = append(batch.Records, knowledge.Record{NativeKey: entry.NativeID, Kind: "identity", IdentityID: &ids[i], Facts: entry.ProfileFacts})
	}
	if len(batch.Records) == 0 {
		return nil
	}
	return applyProviderBatch(ctx, tx, batch)
}

func removeUnseenDirectoryProfiles(ctx context.Context, tx *sql.Tx, accountID string) error {
	const streams = `(SELECT p.id FROM most_provider_stream p JOIN most_account a ON a.id=p.account_id
		WHERE p.account_id=? AND p.collection=a.network||'.profile' AND p.scope='directory')`
	res, err := tx.ExecContext(ctx, `DELETE FROM most_provider_record AS r WHERE r.stream_id IN `+streams+`
		AND NOT EXISTS (SELECT 1 FROM most_identity_source s WHERE s.identity_id=r.identity_id AND s.account_id=? AND s.origin='directory')`, accountID, accountID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE most_provider_stream SET revision=revision+1, committed_ts=?, accepted=0 WHERE id IN `+streams, now(), accountID)
	return err
}

// RecordProviderProfile stores a successful exact-account profile observation. An omitted
// property leaves earlier evidence intact, and a missing source means an in-flight read lost scope.
func (s *Store) RecordProviderProfile(ctx context.Context, accountID, network, nativeID string, facts []knowledge.Fact) (bool, error) {
	return s.RecordProviderProfileFields(ctx, accountID, network, nativeID, facts, nil)
}

// RecordProviderProfileFields is RecordProviderProfile that also clears the named predicates the
// provider now reports empty. A clear of a field never stored writes nothing.
func (s *Store) RecordProviderProfileFields(ctx context.Context, accountID, network, nativeID string, facts []knowledge.Fact, clear []string) (bool, error) {
	if len(facts) == 0 && len(clear) == 0 {
		return false, nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var identityID int64
	err = tx.QueryRowContext(ctx, `SELECT i.id FROM most_identity i JOIN most_account a ON a.id=? AND a.network=i.network
		WHERE i.network=? AND i.native_id=? AND EXISTS (SELECT 1 FROM most_identity_source src WHERE src.identity_id=i.id AND src.account_id=a.id)`,
		accountID, network, nativeID).Scan(&identityID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var stored []string
	for _, predicate := range clear {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_provider_fact f JOIN most_provider_stream p ON p.id=f.stream_id
			WHERE p.account_id=? AND p.collection=? AND p.scope='refresh' AND f.native_key=? AND f.predicate=?)`,
			accountID, network+".profile", nativeID, predicate).Scan(&exists); err != nil {
			return false, err
		}
		if exists {
			stored = append(stored, predicate)
		}
	}
	if len(facts) == 0 && len(stored) == 0 {
		return false, nil
	}
	if err = applyProviderBatch(ctx, tx, knowledge.Batch{AccountID: accountID, Collection: network + ".profile", Scope: "refresh",
		SchemaVersion: 1, Coverage: knowledge.Partial, Records: []knowledge.Record{{NativeKey: nativeID, Kind: "identity", IdentityID: &identityID,
			Facts: facts, ClearFields: stored}}}); err != nil {
		return false, err
	}
	err = tx.Commit()
	return err == nil, err
}
