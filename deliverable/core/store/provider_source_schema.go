package store

const providerSourceSchema = `
CREATE TABLE IF NOT EXISTS most_provider_stream (
    id INTEGER PRIMARY KEY,
    epoch TEXT NOT NULL DEFAULT (lower(hex(randomblob(16)))),
    account_id TEXT NOT NULL REFERENCES most_account(id) ON DELETE CASCADE,
    collection TEXT NOT NULL,
    scope TEXT NOT NULL DEFAULT '',
    schema_version INTEGER NOT NULL CHECK(schema_version >= 0),
    revision INTEGER NOT NULL CHECK(revision > 0),
    coverage TEXT NOT NULL CHECK(coverage IN ('snapshot', 'partial', 'delta', 'legacy')),
    cursor TEXT NOT NULL,
    accepted INTEGER NOT NULL CHECK(accepted >= 0),
    committed_ts INTEGER NOT NULL,
    UNIQUE (account_id, collection, scope)
);
CREATE TABLE IF NOT EXISTS most_provider_record (
    stream_id INTEGER NOT NULL REFERENCES most_provider_stream(id) ON DELETE CASCADE,
    native_key TEXT NOT NULL,
    kind TEXT NOT NULL,
    identity_id INTEGER REFERENCES most_identity(id) ON DELETE CASCADE,
    archive_ordinal INTEGER,
    revision INTEGER NOT NULL,
    PRIMARY KEY (stream_id, native_key)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS most_provider_record_identity ON most_provider_record(identity_id) WHERE identity_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS most_provider_fact (
    stream_id INTEGER NOT NULL,
    native_key TEXT NOT NULL,
    predicate TEXT NOT NULL,
    value_type TEXT NOT NULL,
    value TEXT NOT NULL,
    PRIMARY KEY (stream_id, native_key, predicate, value),
    FOREIGN KEY (stream_id, native_key) REFERENCES most_provider_record(stream_id, native_key) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS most_provider_fact_value ON most_provider_fact(predicate, value, stream_id);

INSERT OR IGNORE INTO most_provider_stream (account_id,collection,schema_version,revision,coverage,cursor,accepted,committed_ts)
SELECT a.id,'linkedin.archive.connections',0,1,'legacy','',COUNT(*),MAX(s.last_seen)
FROM most_identity_source s JOIN most_account a ON s.account_id='file-import/'||a.id
JOIN most_identity i ON i.id=s.identity_id
WHERE a.network='linkedin' AND s.origin='directory' AND i.network='linkedin' AND i.native_id LIKE 'owner/%'
GROUP BY a.id;

INSERT OR IGNORE INTO most_provider_record (stream_id,native_key,kind,identity_id,revision)
SELECT p.id,i.native_id,'identity',i.id,1 FROM most_provider_stream p
JOIN most_identity_source s ON s.account_id='file-import/'||p.account_id AND s.origin='directory'
JOIN most_identity i ON i.id=s.identity_id
WHERE p.coverage='legacy' AND p.collection='linkedin.archive.connections' AND i.network='linkedin' AND i.native_id LIKE 'owner/%';

INSERT OR IGNORE INTO most_provider_fact (stream_id,native_key,predicate,value_type,value)
SELECT r.stream_id,r.native_key,field.key,CASE field.key
  WHEN 'contact.profile_url' THEN 'url' WHEN 'connection.date' THEN 'date' ELSE 'text' END,field.value
FROM most_provider_record r JOIN most_provider_stream p ON p.id=r.stream_id
JOIN most_identity i ON i.id=r.identity_id
JOIN most_identity_source s ON s.identity_id=i.id AND s.account_id='file-import/'||p.account_id AND s.origin='directory'
JOIN json_each(json_object('contact.name',i.display_name,'contact.profile_url',json_extract(i.extra,'$.export_url'),
  'employment.company',json_extract(i.extra,'$.export_company'),'employment.title',json_extract(i.extra,'$.export_position'),
  'connection.date',json_extract(i.extra,'$.export_date'),'relationship.kind',s.relation)) field
WHERE p.coverage='legacy' AND field.type='text' AND field.value<>'';

INSERT OR IGNORE INTO most_provider_fact (stream_id,native_key,predicate,value_type,value)
SELECT r.stream_id,r.native_key,'contact.email','email',k.value
FROM most_provider_record r JOIN most_identity_key k ON k.identity_id=r.identity_id
JOIN most_provider_stream p ON p.id=r.stream_id WHERE p.coverage='legacy' AND k.type='email';

INSERT OR IGNORE INTO most_provider_stream (account_id,collection,schema_version,revision,coverage,cursor,accepted,committed_ts)
SELECT h.account_id,'linkedin.archive.'||h.kind||'s',0,1,'legacy','',COUNT(*),0
FROM most_linkedin_archive h WHERE h.kind IN ('message','invitation') GROUP BY h.account_id,h.kind;

INSERT OR IGNORE INTO most_provider_record (stream_id,native_key,kind,archive_ordinal,revision)
SELECT p.id,printf('%016x',h.ordinal),h.kind,h.ordinal,1
FROM most_linkedin_archive h JOIN most_provider_stream p
ON h.account_id=p.account_id AND p.collection='linkedin.archive.'||h.kind||'s' WHERE p.coverage='legacy';

INSERT OR IGNORE INTO most_provider_fact (stream_id,native_key,predicate,value_type,value)
SELECT r.stream_id,r.native_key,field.key,CASE field.key
  WHEN 'history.occurred_at' THEN 'instant' WHEN 'message.conversation' THEN 'source_key' ELSE 'text' END,field.value
FROM most_provider_record r JOIN most_provider_stream p ON p.id=r.stream_id
JOIN most_linkedin_archive h ON h.account_id=p.account_id AND h.kind=r.kind AND h.ordinal=r.archive_ordinal
JOIN json_each(json_object('history.occurred_at',CASE WHEN h.ts<>0 THEN CAST(h.ts AS TEXT) END,
  'message.conversation',CASE WHEN r.kind='message' THEN json_extract(h.data,'$.conversation') END,
  'request.direction',CASE WHEN r.kind='invitation' THEN lower(json_extract(h.data,'$.direction')) END,
  'request.actionability',CASE WHEN r.kind='invitation' THEN 'historical' END)) field
WHERE p.coverage='legacy' AND field.type='text' AND field.value<>'';
`
