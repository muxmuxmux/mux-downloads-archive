package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"strings"

	"most/core/knowledge"
)

const (
	SteamRosterCollection   = "steam.friends"
	SteamRequestsCollection = "steam.incoming_requests"
	// SteamNicknamesCollection holds the user's own Steam labels for confirmed friends.
	SteamNicknamesCollection = "steam.nicknames"
)

func isSteamAccount(account string) bool { return strings.HasPrefix(account, "steam/") }

func needsSteamCapture(ctx context.Context, tx *sql.Tx, account, collection string, changed bool) (bool, error) {
	if changed {
		return true, nil
	}
	var exists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM most_provider_stream
		WHERE account_id=? AND collection=? AND scope='')`, account, collection).Scan(&exists)
	return !exists, err
}

func recordSteamRoster(ctx context.Context, tx *sql.Tx, account string, entries []DirectoryEntry, ids []int64, changed bool) error {
	needed, err := needsSteamCapture(ctx, tx, account, SteamRosterCollection, changed)
	if err != nil || !needed {
		return err
	}
	type avatar struct{ hash, uri string }
	avatars := make(map[int64]avatar)
	rows, err := tx.QueryContext(ctx, `SELECT i.id,json_extract(i.extra,'$.steam_avatar_applied'),i.avatar
		FROM most_identity_source src JOIN most_identity i ON i.id=src.identity_id
		WHERE src.account_id=? AND src.origin='directory' AND src.relation='friend' AND i.network='steam'
		AND i.avatar<>'' AND i.avatar=json_extract(i.extra,'$.steam_avatar_ref')
		AND COALESCE(json_extract(i.extra,'$.steam_avatar_applied'),'')<>''`, account)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var applied avatar
		if err := rows.Scan(&id, &applied.hash, &applied.uri); err != nil {
			rows.Close()
			return err
		}
		avatars[id] = applied
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	batch := knowledge.Batch{AccountID: account, Collection: SteamRosterCollection, SchemaVersion: 1,
		Coverage: knowledge.Snapshot, RetainOmittedFields: true, Records: make([]knowledge.Record, 0, len(entries))}
	for index, entry := range entries {
		record := knowledge.Record{NativeKey: entry.NativeID, Kind: "identity", IdentityID: &ids[index]}
		addProviderFact(&record, "relationship.kind", "friend")
		addProviderFact(&record, "contact.name", entry.Name)
		hash := entry.Extra["steam_avatar_expected"]
		addProviderFact(&record, "steam.avatar_hash", hash)
		if applied, ok := avatars[ids[index]]; ok && applied.hash == hash {
			addProviderFact(&record, "contact.avatar_ref", applied.uri)
		}
		batch.Records = append(batch.Records, record)
	}
	return applyProviderBatch(ctx, tx, batch)
}

func recordSteamRequests(ctx context.Context, tx *sql.Tx, account string, requests []*StoredRequest, changed bool) error {
	needed, err := needsSteamCapture(ctx, tx, account, SteamRequestsCollection, changed)
	if err != nil || !needed {
		return err
	}
	batch := knowledge.Batch{AccountID: account, Collection: SteamRequestsCollection, SchemaVersion: 1,
		Coverage: knowledge.Snapshot, Records: make([]knowledge.Record, 0, len(requests))}
	seen := make(map[string]bool, len(requests))
	for _, request := range requests {
		if request.Kind != RequestFriend || seen[request.NativeID] {
			continue
		}
		seen[request.NativeID] = true
		record := knowledge.Record{NativeKey: request.NativeID, Kind: "request"}
		addProviderFact(&record, "contact.name", request.Name)
		addProviderFact(&record, "request.direction", "incoming")
		addProviderFact(&record, "request.state", "pending")
		addProviderFact(&record, "request.actionability", "open_in_app")
		addProviderFact(&record, "request.open_url", request.URL)
		batch.Records = append(batch.Records, record)
	}
	return applyProviderBatch(ctx, tx, batch)
}

func recordSteamAvatar(ctx context.Context, tx *sql.Tx, account string, identityID int64, hash, uri string) error {
	var peer string
	err := tx.QueryRowContext(ctx, `SELECT r.native_key FROM most_provider_stream p
		JOIN most_provider_record r ON r.stream_id=p.id WHERE p.account_id=? AND p.collection=? AND p.scope=''
		AND r.identity_id=?`, account, SteamRosterCollection, identityID).Scan(&peer)
	if errors.Is(err, sql.ErrNoRows) {
		// A captured complete roster will attach any matching verified cached avatar later.
		return nil
	}
	if err != nil {
		return err
	}
	record := knowledge.Record{NativeKey: peer, Kind: "identity", IdentityID: &identityID}
	addProviderFact(&record, "steam.avatar_hash", hash)
	if uri == "" {
		record.ClearFields = []string{"contact.avatar_ref"}
	} else {
		addProviderFact(&record, "contact.avatar_ref", uri)
	}
	return applyProviderBatch(ctx, tx, knowledge.Batch{AccountID: account, Collection: SteamRosterCollection,
		SchemaVersion: 1, Coverage: knowledge.Delta, Records: []knowledge.Record{record}})
}

// ReplaceSteamNicknames keeps the user's own Steam nickname for each confirmed friend of the
// account. A nil map keeps the saved nicknames of current friends. It reports a change only when
// the saved evidence differs, so frequent roster pushes do not rewrite it.
func (s *Store) ReplaceSteamNicknames(ctx context.Context, account string, nicknames map[string]string) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	type label struct {
		identity int64
		nickname string
	}
	current := map[string]label{}
	var exists bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM most_provider_stream
		WHERE account_id=? AND collection=? AND scope='')`, account, SteamNicknamesCollection).Scan(&exists); err != nil {
		return false, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.native_key, r.identity_id, f.value FROM most_provider_stream p
		JOIN most_provider_record r ON r.stream_id=p.id
		JOIN most_provider_fact f ON f.stream_id=r.stream_id AND f.native_key=r.native_key
		WHERE p.account_id=? AND p.collection=? AND p.scope='' AND f.predicate='profile.nickname'
			AND r.identity_id IS NOT NULL`, account, SteamNicknamesCollection)
	if err != nil {
		return false, err
	}
	for rows.Next() {
		var peer string
		var saved label
		if err = rows.Scan(&peer, &saved.identity, &saved.nickname); err != nil {
			rows.Close()
			return false, err
		}
		current[peer] = saved
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, err
	}
	if nicknames == nil {
		nicknames = make(map[string]string, len(current))
		for peer, saved := range current {
			nicknames[peer] = saved.nickname
		}
	}
	rows, err = tx.QueryContext(ctx, `SELECT DISTINCT i.native_id, i.id FROM most_identity_source src
		JOIN most_identity i ON i.id=src.identity_id
		WHERE src.account_id=? AND src.origin='directory' AND src.relation='friend' AND i.network='steam'
		ORDER BY i.native_id`, account)
	if err != nil {
		return false, err
	}
	next := map[string]label{}
	var peers []string
	for rows.Next() {
		var peer string
		var id int64
		if err = rows.Scan(&peer, &id); err != nil {
			rows.Close()
			return false, err
		}
		if nickname := nicknames[peer]; nickname != "" {
			next[peer] = label{id, nickname}
			peers = append(peers, peer)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, err
	}
	if exists && maps.Equal(current, next) {
		return false, nil
	}
	if !exists && len(next) == 0 {
		return false, nil
	}
	batch := knowledge.Batch{AccountID: account, Collection: SteamNicknamesCollection, SchemaVersion: 1,
		Coverage: knowledge.Snapshot, Records: make([]knowledge.Record, 0, len(next))}
	for _, peer := range peers {
		saved := next[peer]
		record := knowledge.Record{NativeKey: peer, Kind: "identity", IdentityID: &saved.identity}
		addProviderFact(&record, "profile.nickname", saved.nickname)
		batch.Records = append(batch.Records, record)
	}
	if err = applyProviderBatch(ctx, tx, batch); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	s.identityChanged(0)
	return true, nil
}
