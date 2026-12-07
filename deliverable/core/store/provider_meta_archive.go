package store

import (
	"context"
	"database/sql"

	"most/core/knowledge"
)

const (
	FacebookFriendCollection        = "facebook.archive.friends"
	InstagramRelationshipCollection = "instagram.archive.relationships"
)

func recordMetaArchive(ctx context.Context, tx *sql.Tx, owner, network string, incoming []DirectoryEntry, ids []int64, incremental bool) error {
	collection := FacebookFriendCollection
	if network == "instagram" {
		collection = InstagramRelationshipCollection
	}
	batch := knowledge.Batch{AccountID: owner, Collection: collection, SchemaVersion: 1, Coverage: knowledge.Snapshot,
		Records: make([]knowledge.Record, 0, len(incoming))}
	if incremental {
		batch.Coverage = knowledge.Partial
	}
	for i, row := range incoming {
		record := knowledge.Record{NativeKey: row.NativeID, Kind: "identity", IdentityID: &ids[i]}
		addProviderFact(&record, "contact.name", row.Name)
		addProviderFact(&record, "contact.profile_url", row.Extra["export_url"])
		if network == "messenger" {
			addProviderFact(&record, "relationship.kind", row.Relation)
			addProviderFact(&record, "connection.date", row.Extra["export_date"])
		} else {
			if row.Relation == "follower" || row.Relation == "mutual_follow" {
				addProviderFact(&record, "relationship.follows_you", "true")
				addProviderFact(&record, "connection.followed_on", row.Extra["export_followed_on"])
			}
			if row.Relation == "following" || row.Relation == "mutual_follow" {
				addProviderFact(&record, "relationship.you_follow", "true")
				addProviderFact(&record, "connection.following_on", row.Extra["export_following_on"])
			}
		}
		batch.Records = append(batch.Records, record)
	}
	return applyProviderBatch(ctx, tx, batch)
}

func forgetMetaProviderStreams(ctx context.Context, tx *sql.Tx, owner string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM most_provider_stream WHERE account_id=? AND collection IN (?,?)`,
		owner, FacebookFriendCollection, InstagramRelationshipCollection)
	return err
}

// Some migrations replay after an interrupted or restored version marker. Keep the column and
// existing observations when that marker is older than the installed table.
func ensureProviderFactRevision(ctx context.Context, tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM pragma_table_info('most_provider_fact') WHERE name='observed_revision')`).Scan(&exists); err != nil || exists {
		return err
	}
	_, err := tx.ExecContext(ctx, `ALTER TABLE most_provider_fact ADD COLUMN observed_revision INTEGER NOT NULL DEFAULT 0`)
	return err
}

const providerMetaArchiveSchema = `
UPDATE most_provider_fact AS f SET observed_revision=(
  SELECT r.revision FROM most_provider_record r WHERE r.stream_id=f.stream_id AND r.native_key=f.native_key
) WHERE observed_revision=0;

INSERT OR IGNORE INTO most_provider_stream (account_id,collection,schema_version,revision,coverage,cursor,accepted,committed_ts)
SELECT a.id,CASE a.network WHEN 'messenger' THEN '` + FacebookFriendCollection + `' ELSE '` + InstagramRelationshipCollection + `' END,
  0,1,'legacy','',COUNT(*),MAX(s.last_seen)
FROM most_identity_source s JOIN most_account a ON s.account_id='file-import/'||a.id
JOIN most_identity i ON i.id=s.identity_id
WHERE s.origin='directory' AND ((a.network='messenger' AND i.network='` + FacebookExportNetwork + `') OR
  (a.network='instagram' AND i.network='` + InstagramExportNetwork + `')) GROUP BY a.id;

INSERT OR IGNORE INTO most_provider_record (stream_id,native_key,kind,identity_id,revision)
SELECT p.id,i.native_id,'identity',i.id,1 FROM most_provider_stream p
JOIN most_identity_source s ON s.account_id='file-import/'||p.account_id AND s.origin='directory'
JOIN most_identity i ON i.id=s.identity_id
WHERE p.coverage='legacy' AND ((p.collection='` + FacebookFriendCollection + `' AND i.network='` + FacebookExportNetwork + `') OR
  (p.collection='` + InstagramRelationshipCollection + `' AND i.network='` + InstagramExportNetwork + `'));

INSERT OR IGNORE INTO most_provider_fact (stream_id,native_key,predicate,value_type,value,observed_revision)
SELECT r.stream_id,r.native_key,field.key,CASE field.key
  WHEN 'contact.profile_url' THEN 'url'
  WHEN 'relationship.follows_you' THEN 'boolean' WHEN 'relationship.you_follow' THEN 'boolean'
  WHEN 'connection.date' THEN 'date' WHEN 'connection.followed_on' THEN 'date' WHEN 'connection.following_on' THEN 'date'
  ELSE 'text' END,field.value,1
FROM most_provider_record r JOIN most_provider_stream p ON p.id=r.stream_id
JOIN most_identity i ON i.id=r.identity_id
JOIN most_identity_source s ON s.identity_id=i.id AND s.account_id='file-import/'||p.account_id AND s.origin='directory'
JOIN json_each(json_object('contact.name',i.display_name,'contact.profile_url',json_extract(i.extra,'$.export_url'),
  'relationship.kind',CASE WHEN p.collection='` + FacebookFriendCollection + `' THEN s.relation END,
  'connection.date',json_extract(i.extra,'$.export_date'),
  'relationship.follows_you',CASE WHEN s.relation IN ('follower','mutual_follow') THEN 'true' END,
  'relationship.you_follow',CASE WHEN s.relation IN ('following','mutual_follow') THEN 'true' END,
  'connection.followed_on',json_extract(i.extra,'$.export_followed_on'),
  'connection.following_on',json_extract(i.extra,'$.export_following_on'))) field
WHERE p.coverage='legacy' AND p.collection IN ('` + FacebookFriendCollection + `','` + InstagramRelationshipCollection + `')
AND field.type='text' AND field.value<>'';
`
