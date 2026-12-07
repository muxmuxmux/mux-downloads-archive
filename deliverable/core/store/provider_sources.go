package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"most/core/knowledge"
)

const providerPageSize = 50

// Provider facts use stable predicates and value types, independent of provider names and columns.
var providerFactTypes = map[string]string{
	"contact.name":             "text",
	"contact.profile_url":      "url",
	"contact.avatar_ref":       "asset_ref",
	"contact.email":            "email",
	"contact.phone":            "phone",
	"contact.postal":           "text",
	"contact.website":          "url",
	"contact.birthday":         "date",
	"contact.anniversary":      "date",
	"contact.pronouns":         "text",
	"profile.username":         "text",
	"profile.nickname":         "text",
	"profile.headline":         "text",
	"profile.bio":              "text",
	"profile.status":           "text",
	"profile.workspace":        "text",
	"profile.timezone":         "text",
	"profile.location":         "text",
	"profile.verified":         "text",
	"profile.language":         "text",
	"employment.department":    "text",
	"employment.occupation":    "text",
	"profile.gender":           "text",
	"profile.pronouns":         "text",
	"employment.company":       "text",
	"employment.title":         "text",
	"connection.date":          "date",
	"connection.followed_on":   "date",
	"connection.following_on":  "date",
	"relationship.kind":        "text",
	"relationship.follows_you": "boolean",
	"relationship.you_follow":  "boolean",
	"message.conversation":     "source_key",
	"history.occurred_at":      "instant",
	"history.from_url":         "url",
	"history.to_url":           "url",
	"request.direction":        "text",
	"request.actionability":    "text",
	"request.open_url":         "url",
	"request.state":            "text",
	"steam.avatar_hash":        "text",
}

func addProviderFact(r *knowledge.Record, predicate, value string) {
	if value != "" {
		r.Facts = append(r.Facts, knowledge.Fact{Predicate: predicate, Value: value, ValueType: providerFactTypes[predicate]})
	}
}

// applyProviderBatch is part of the transaction that writes the provider's canonical rows. A
// non-snapshot batch replaces only the records and predicates it carries.
func applyProviderBatch(ctx context.Context, tx *sql.Tx, batch knowledge.Batch) error {
	seen := make(map[string]struct{}, len(batch.Records))
	for _, record := range batch.Records {
		if record.NativeKey == "" || record.Kind == "" {
			return errors.New("a provider record has no source identity")
		}
		if _, duplicate := seen[record.NativeKey]; duplicate {
			return errors.New("a provider batch contains a duplicate source identity")
		}
		seen[record.NativeKey] = struct{}{}
		for _, predicate := range record.ClearFields {
			if providerFactTypes[predicate] == "" {
				return errors.New("a provider field clear does not match a predicate")
			}
		}
		for _, fact := range record.Facts {
			if fact.ValueType == "" || providerFactTypes[fact.Predicate] != fact.ValueType || fact.Value == "" {
				return errors.New("a provider fact does not match its predicate type")
			}
		}
	}
	var streamID, revision int64
	err := tx.QueryRowContext(ctx, `INSERT INTO most_provider_stream
		(account_id,collection,scope,schema_version,revision,coverage,cursor,accepted,committed_ts)
		VALUES (?,?,?,?,1,?,?,?,?) ON CONFLICT (account_id,collection,scope) DO UPDATE SET
		schema_version=excluded.schema_version, revision=revision+1, coverage=excluded.coverage,
		cursor=excluded.cursor, accepted=excluded.accepted, committed_ts=excluded.committed_ts
		RETURNING id,revision`, batch.AccountID, batch.Collection, batch.Scope, batch.SchemaVersion,
		batch.Coverage, batch.Cursor, len(batch.Records), now()).Scan(&streamID, &revision)
	if err != nil {
		return err
	}
	// Limit each JSON value so a large import does not take a second unbounded serialization.
	for records := range slices.Chunk(batch.Records, 256) {
		if err = applyProviderRecords(ctx, tx, streamID, revision, batch.Coverage == knowledge.Snapshot && !batch.RetainOmittedFields, records); err != nil {
			return err
		}
	}
	if batch.Coverage == knowledge.Snapshot {
		_, err = tx.ExecContext(ctx, `DELETE FROM most_provider_record WHERE stream_id=? AND revision<>?`, streamID, revision)
	}
	return err
}

func applyProviderRecords(ctx context.Context, tx *sql.Tx, streamID, revision int64, snapshot bool, records []knowledge.Record) error {
	data, err := json.Marshal(records)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO most_provider_record
		(stream_id,native_key,kind,identity_id,archive_ordinal,revision)
		SELECT ?,value->>'native_key',value->>'kind',value->>'identity_id',value->>'archive_ordinal',?
		FROM json_each(?) WHERE true ON CONFLICT (stream_id,native_key) DO UPDATE SET
		kind=excluded.kind, identity_id=excluded.identity_id, archive_ordinal=excluded.archive_ordinal,
		revision=excluded.revision`, streamID, revision, string(data)); err != nil {
		return err
	}
	deleteCovered := `WITH incoming AS (SELECT value FROM json_each(?))
		DELETE FROM most_provider_fact WHERE stream_id=? AND (native_key,predicate) IN (
			SELECT r.value->>'native_key',f.value->>'predicate' FROM incoming r JOIN json_each(r.value->'facts') f
			WHERE f.type='object'
			UNION ALL
			SELECT r.value->>'native_key',f.value FROM incoming r JOIN json_each(r.value->'clear_fields') f
		)`
	if snapshot {
		deleteCovered = `WITH incoming AS (SELECT value FROM json_each(?))
			DELETE FROM most_provider_fact WHERE stream_id=? AND native_key IN (SELECT value->>'native_key' FROM incoming)`
	}
	if _, err = tx.ExecContext(ctx, deleteCovered, string(data), streamID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO most_provider_fact (stream_id,native_key,predicate,value_type,value,observed_revision)
		SELECT ?, record.value->>'native_key', fact.value->>'predicate', fact.value->>'value_type', fact.value->>'value',?
		FROM json_each(?) record JOIN json_each(record.value->'facts') fact WHERE fact.type='object'
		ON CONFLICT DO NOTHING`, streamID, revision, string(data))
	return err
}

// ProviderSourceCoverage exposes counts from one read snapshot; a graph render limit never
// changes them. Accounts outside the requested profile do not contribute evidence or counts.
func (s *Store) ProviderSourceCoverage(ctx context.Context, profileID, accountID string) ([]knowledge.Coverage, error) {
	snapshot, closeSnapshot, err := s.readSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer closeSnapshot()
	accounts, all, err := snapshot.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	accountIDs := make([]string, 0, len(accounts))
	for id := range accounts {
		accountIDs = append(accountIDs, id)
	}
	allowed, _ := json.Marshal(accountIDs)
	rows, err := snapshot.queryer().QueryContext(ctx, `SELECT p.account_id,p.collection,p.scope,p.schema_version,
		p.revision,p.coverage,p.accepted,p.committed_ts,COUNT(DISTINCT r.native_key),
		COUNT(DISTINCT r.identity_id),COUNT(DISTINCT pi.person_id)
		FROM most_provider_stream p LEFT JOIN most_provider_record r ON r.stream_id=p.id
		LEFT JOIN most_person_identity pi ON pi.identity_id=r.identity_id
		WHERE (?='' OR p.account_id=?) AND (? OR p.account_id IN (SELECT value FROM json_each(?)))
		GROUP BY p.id ORDER BY p.account_id,p.collection,p.scope`, accountID, accountID, all, string(allowed))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []knowledge.Coverage{}
	for rows.Next() {
		var coverage knowledge.Coverage
		if err = rows.Scan(&coverage.AccountID, &coverage.Collection, &coverage.Scope, &coverage.SchemaVersion,
			&coverage.Revision, &coverage.Coverage, &coverage.Accepted, &coverage.CommittedTS, &coverage.Records,
			&coverage.Identities, &coverage.People); err != nil {
			return nil, err
		}
		result = append(result, coverage)
	}
	return result, rows.Err()
}

type providerRecordCursor struct {
	Stream  int64  `json:"s"`
	Epoch   string `json:"e"`
	Rev     int64  `json:"r"`
	LastKey string `json:"k"`
}

func (s *Store) ProviderSourceRecords(ctx context.Context, p knowledge.RecordQuery) (knowledge.RecordPage, error) {
	page := knowledge.RecordPage{Records: []knowledge.Record{}}
	if p.AccountID == "" || p.Collection == "" {
		return page, knowledge.ErrRequiredScope
	}
	if p.Limit < 0 || p.Limit > 200 {
		return page, knowledge.ErrInvalidPage
	}
	if p.Limit == 0 {
		p.Limit = providerPageSize
	}
	snapshot, closeSnapshot, err := s.readSnapshot(ctx)
	if err != nil {
		return page, err
	}
	defer closeSnapshot()
	accounts, all, err := snapshot.ProfileAccounts(ctx, p.ProfileID)
	if err != nil || !all && !accounts[p.AccountID] {
		return page, err
	}
	var streamID int64
	var streamEpoch string
	q := snapshot.queryer()
	err = q.QueryRowContext(ctx, `SELECT id,epoch,revision FROM most_provider_stream WHERE account_id=? AND collection=? AND scope=?`,
		p.AccountID, p.Collection, p.Scope).Scan(&streamID, &streamEpoch, &page.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return page, nil
	}
	if err != nil {
		return page, err
	}
	var cursor providerRecordCursor
	if p.After != "" {
		raw, decodeErr := base64.RawURLEncoding.DecodeString(p.After)
		if decodeErr != nil || json.Unmarshal(raw, &cursor) != nil || cursor.Stream != streamID || cursor.Epoch != streamEpoch ||
			cursor.Rev != page.Revision || cursor.LastKey == "" {
			return page, knowledge.ErrSourceChanged
		}
	}
	rows, err := q.QueryContext(ctx, `WITH selected AS (
		SELECT native_key,kind,identity_id,archive_ordinal,revision FROM most_provider_record
		WHERE stream_id=? AND native_key>? ORDER BY native_key LIMIT ?
	) SELECT r.native_key,r.kind,r.identity_id,r.archive_ordinal,r.revision,
		COALESCE(f.predicate,''),COALESCE(f.value_type,''),COALESCE(f.value,''),COALESCE(f.observed_revision,0)
		FROM selected r LEFT JOIN most_provider_fact f ON f.stream_id=? AND f.native_key=r.native_key
		ORDER BY r.native_key,f.predicate,f.value`, streamID, cursor.LastKey, p.Limit+1, streamID)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var record knowledge.Record
		var fact knowledge.Fact
		if err = rows.Scan(&record.NativeKey, &record.Kind, &record.IdentityID, &record.ArchiveOrdinal, &record.Revision,
			&fact.Predicate, &fact.ValueType, &fact.Value, &fact.ObservedRevision); err != nil {
			return page, err
		}
		if len(page.Records) == 0 || page.Records[len(page.Records)-1].NativeKey != record.NativeKey {
			if len(page.Records) == p.Limit {
				next := providerRecordCursor{Stream: streamID, Epoch: streamEpoch, Rev: page.Revision,
					LastKey: page.Records[len(page.Records)-1].NativeKey}
				data, _ := json.Marshal(next)
				page.Next = base64.RawURLEncoding.EncodeToString(data)
				break
			}
			record.Facts = []knowledge.Fact{}
			page.Records = append(page.Records, record)
		}
		if fact.Predicate != "" {
			current := &page.Records[len(page.Records)-1]
			current.Facts = append(current.Facts, fact)
		}
	}
	return page, rows.Err()
}

func providerInstant(timestamp int64) string {
	return strconv.FormatInt(timestamp, 10)
}
