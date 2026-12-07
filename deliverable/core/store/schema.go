// Package store owns the most_* tables of the local SQLite database (see data-model.md).
// bridgev2 and the network connectors keep their own tables in the same file; this package never
// touches them.
package store

const profileAboutExpiryVersion = 38

// schemaVersion is bumped whenever schema changes. Upgrades are applied in order.
const schemaVersion = 61

const providerFactRevisionVersion = 47

// ftsFive is the full-text table on builds with the sqlite_fts5 tag (all release builds). Plain
// `go test` builds of mattn/go-sqlite3 lack FTS5, so the store falls back to FTS4 there.
const (
	ftsFive = `CREATE VIRTUAL TABLE most_fts USING fts5(text, kind UNINDEXED, ref UNINDEXED, tokenize = 'unicode61 remove_diacritics 2');`
	ftsFour = `CREATE VIRTUAL TABLE most_fts USING fts4(text, kind, ref, notindexed=kind, notindexed=ref, tokenize=unicode61);`

	// The identity index (directory.md "Local search"): one row per identity, rowid = identity ID.
	idFTSFive = `CREATE VIRTUAL TABLE IF NOT EXISTS most_identity_fts USING fts5(text, tokenize = 'unicode61 remove_diacritics 2');`
	idFTSFour = `CREATE VIRTUAL TABLE IF NOT EXISTS most_identity_fts USING fts4(text, tokenize=unicode61);`
)

var upgrades = []string{
	// v1: the Phase 1 model: account, identity, person, conversation, item, activity, FTS.
	`
CREATE TABLE most_account (
	id            TEXT PRIMARY KEY,
	kind          TEXT NOT NULL,
	network       TEXT NOT NULL,
	bridge_id     TEXT,
	login_id      TEXT,
	remote_name   TEXT NOT NULL DEFAULT '',
	state         TEXT NOT NULL DEFAULT '',
	state_error   TEXT NOT NULL DEFAULT '',
	state_message TEXT NOT NULL DEFAULT '',
	created_ts    INTEGER NOT NULL,
	updated_ts    INTEGER NOT NULL
);

CREATE TABLE most_identity (
	id           INTEGER PRIMARY KEY,
	network      TEXT NOT NULL,
	native_id    TEXT NOT NULL,
	mxid         TEXT,
	display_name TEXT NOT NULL DEFAULT '',
	avatar       TEXT NOT NULL DEFAULT '',
	UNIQUE (network, native_id)
);
CREATE UNIQUE INDEX most_identity_mxid_idx ON most_identity(mxid);

CREATE TABLE most_identity_key (
	identity_id INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	type        TEXT NOT NULL,
	value       TEXT NOT NULL,
	PRIMARY KEY (identity_id, type, value)
);
CREATE INDEX most_identity_key_value_idx ON most_identity_key(type, value);

CREATE TABLE most_person (
	id           INTEGER PRIMARY KEY,
	display_name TEXT NOT NULL DEFAULT '',
	avatar       TEXT NOT NULL DEFAULT ''
);

CREATE TABLE most_person_identity (
	person_id   INTEGER NOT NULL REFERENCES most_person(id) ON DELETE CASCADE,
	identity_id INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	source      TEXT NOT NULL,
	confidence  REAL NOT NULL DEFAULT 1,
	PRIMARY KEY (person_id, identity_id)
);
CREATE INDEX most_person_identity_identity_idx ON most_person_identity(identity_id);

CREATE TABLE most_activity (
	id               INTEGER PRIMARY KEY,
	title            TEXT NOT NULL DEFAULT '',
	start_ts         INTEGER,
	thread_kind      TEXT NOT NULL DEFAULT 'standalone',
	thread_person_id INTEGER REFERENCES most_person(id) ON DELETE SET NULL
);

CREATE TABLE most_activity_key (
	activity_id INTEGER NOT NULL REFERENCES most_activity(id) ON DELETE CASCADE,
	type        TEXT NOT NULL,
	value       TEXT NOT NULL,
	PRIMARY KEY (activity_id, type, value)
);
CREATE INDEX most_activity_key_value_idx ON most_activity_key(type, value);

CREATE TABLE most_conversation (
	id               INTEGER PRIMARY KEY,
	account_id       TEXT NOT NULL,
	native_id        TEXT NOT NULL UNIQUE,
	kind             TEXT NOT NULL DEFAULT 'group',
	title            TEXT NOT NULL DEFAULT '',
	avatar           TEXT NOT NULL DEFAULT '',
	last_activity_ts INTEGER NOT NULL DEFAULT 0,
	unread_count     INTEGER NOT NULL DEFAULT 0,
	muted            INTEGER NOT NULL DEFAULT 0,
	archived         INTEGER NOT NULL DEFAULT 0,
	pinned           INTEGER NOT NULL DEFAULT 0,
	thread_kind      TEXT NOT NULL DEFAULT 'group',
	thread_person_id INTEGER REFERENCES most_person(id) ON DELETE SET NULL
);
CREATE INDEX most_conversation_activity_idx ON most_conversation(last_activity_ts);

CREATE TABLE most_conversation_identity (
	conversation_id INTEGER NOT NULL REFERENCES most_conversation(id) ON DELETE CASCADE,
	identity_id     INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	PRIMARY KEY (conversation_id, identity_id)
);

CREATE TABLE most_item (
	id                 INTEGER PRIMARY KEY,
	account_id         TEXT NOT NULL,
	conversation_id    INTEGER NOT NULL REFERENCES most_conversation(id) ON DELETE CASCADE,
	kind               TEXT NOT NULL,
	native_id          TEXT NOT NULL UNIQUE,
	event_type         TEXT NOT NULL DEFAULT '',
	sender_identity_id INTEGER REFERENCES most_identity(id) ON DELETE SET NULL,
	from_me            INTEGER NOT NULL DEFAULT 0,
	ts                 INTEGER NOT NULL,
	summary            TEXT NOT NULL DEFAULT '',
	activity_id        INTEGER REFERENCES most_activity(id) ON DELETE SET NULL,
	payload            TEXT NOT NULL DEFAULT '{}',
	blob_ref           TEXT NOT NULL DEFAULT '',
	relates_to         TEXT NOT NULL DEFAULT '',
	relation_type      TEXT NOT NULL DEFAULT '',
	send_status        TEXT NOT NULL DEFAULT '',
	send_error         TEXT NOT NULL DEFAULT ''
);
CREATE INDEX most_item_conversation_ts_idx ON most_item(conversation_id, ts);
CREATE INDEX most_item_activity_idx ON most_item(activity_id);
CREATE INDEX most_item_relates_idx ON most_item(relates_to) WHERE relates_to <> '';

CREATE TABLE most_item_identity (
	item_id     INTEGER NOT NULL REFERENCES most_item(id) ON DELETE CASCADE,
	identity_id INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	role        TEXT NOT NULL,
	PRIMARY KEY (item_id, identity_id, role)
);
CREATE INDEX most_item_identity_identity_idx ON most_item_identity(identity_id, item_id);

-- localmx's view of Matrix room state (names, avatars, members, power levels) that bridgev2 reads back.
CREATE TABLE most_mx_state (
	room_id   TEXT NOT NULL,
	type      TEXT NOT NULL,
	state_key TEXT NOT NULL,
	sender    TEXT NOT NULL DEFAULT '',
	content   TEXT NOT NULL,
	ts        INTEGER NOT NULL,
	PRIMARY KEY (room_id, type, state_key)
);

{{FTS}}

CREATE TRIGGER most_item_fts_ai AFTER INSERT ON most_item WHEN new.summary <> '' AND new.relation_type = '' BEGIN
	INSERT INTO most_fts(rowid, text, kind, ref) VALUES (new.id * 2, new.summary, 'item', new.id);
END;
CREATE TRIGGER most_item_fts_au AFTER UPDATE OF summary ON most_item WHEN new.relation_type = '' BEGIN
	DELETE FROM most_fts WHERE rowid = old.id * 2;
	INSERT INTO most_fts(rowid, text, kind, ref) VALUES (new.id * 2, new.summary, 'item', new.id);
END;
CREATE TRIGGER most_item_fts_ad AFTER DELETE ON most_item BEGIN
	DELETE FROM most_fts WHERE rowid = old.id * 2;
END;
CREATE TRIGGER most_person_fts_ai AFTER INSERT ON most_person BEGIN
	INSERT INTO most_fts(rowid, text, kind, ref) VALUES (new.id * 2 + 1, new.display_name, 'person', new.id);
END;
CREATE TRIGGER most_person_fts_au AFTER UPDATE OF display_name ON most_person BEGIN
	DELETE FROM most_fts WHERE rowid = old.id * 2 + 1;
	INSERT INTO most_fts(rowid, text, kind, ref) VALUES (new.id * 2 + 1, new.display_name, 'person', new.id);
END;
CREATE TRIGGER most_person_fts_ad AFTER DELETE ON most_person BEGIN
	DELETE FROM most_fts WHERE rowid = old.id * 2 + 1;
END;
`,
	// v2: person grouping, the merge-op log, hub pins and thread lookups (people.md, views.md).
	`
ALTER TABLE most_person ADD COLUMN is_self INTEGER NOT NULL DEFAULT 0;
ALTER TABLE most_person ADD COLUMN include_groups INTEGER NOT NULL DEFAULT 1;
ALTER TABLE most_activity ADD COLUMN cancelled INTEGER NOT NULL DEFAULT 0;

CREATE TABLE most_merge_op (
	op_id TEXT PRIMARY KEY,
	ts    INTEGER NOT NULL,
	kind  TEXT NOT NULL,
	args  TEXT NOT NULL
);
CREATE INDEX most_merge_op_order_idx ON most_merge_op(ts, op_id);

CREATE TABLE most_pin (
	thread_key TEXT PRIMARY KEY,
	pinned     INTEGER NOT NULL,
	position   INTEGER NOT NULL,
	updated_ts INTEGER NOT NULL
);

-- Small key/value bookkeeping, such as one-time data migrations.
CREATE TABLE most_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE INDEX most_conversation_thread_person_idx ON most_conversation(thread_person_id);
CREATE INDEX most_conversation_identity_identity_idx ON most_conversation_identity(identity_id);
CREATE INDEX most_activity_thread_person_idx ON most_activity(thread_person_id);
`,
	// v3: sync state of the native sources (email.md, contacts.md).
	`
CREATE TABLE most_source_state (
	account_id TEXT NOT NULL,
	key        TEXT NOT NULL,
	value      TEXT NOT NULL,
	PRIMARY KEY (account_id, key)
);
CREATE INDEX most_item_account_idx ON most_item(account_id);
`,
	// v4: merged groups (views.md "Merged groups"). Derived from the merge-op log; NULL until the
	// next regrouping fills it, so existing rows need no backfill.
	`
ALTER TABLE most_conversation ADD COLUMN thread_group_id INTEGER;
CREATE INDEX most_conversation_thread_group_idx ON most_conversation(thread_group_id);
`,
	// v5: drafts, archive, reminders, labels and blasts. It only creates new tables, each IF NOT
	// EXISTS, so it is safe on a live database. Every key is a stable thread key (data-model.md).
	curatedSchema,
	// v6: send later on the device (outbound.md). Self-contained: one new table.
	`
CREATE TABLE IF NOT EXISTS most_scheduled_send (
	id              INTEGER PRIMARY KEY,
	conversation_id INTEGER NOT NULL REFERENCES most_conversation(id) ON DELETE CASCADE,
	text            TEXT NOT NULL,
	reply_to        TEXT NOT NULL DEFAULT '',
	due_ts          INTEGER NOT NULL,
	status          TEXT NOT NULL DEFAULT 'pending',
	error           TEXT NOT NULL DEFAULT '',
	item_id         INTEGER,
	sent_ts         INTEGER,
	created_ts      INTEGER NOT NULL,
	updated_ts      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS most_scheduled_send_due_idx ON most_scheduled_send(status, due_ts);
`,
	// v7: item texts and preferences for transcription and translation (data-model.md "Item texts",
	// "Preferences"). New tables only, each IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_item_text (
	item_native_id TEXT NOT NULL,
	kind           TEXT NOT NULL,
	lang           TEXT NOT NULL DEFAULT '',
	source_lang    TEXT NOT NULL DEFAULT '',
	text           TEXT NOT NULL,
	engine         TEXT NOT NULL DEFAULT '',
	updated_ts     INTEGER NOT NULL,
	PRIMARY KEY (item_native_id, kind)
);
CREATE TABLE IF NOT EXISTS most_pref (
	scope      TEXT NOT NULL,
	key        TEXT NOT NULL,
	value      TEXT NOT NULL,
	updated_ts INTEGER NOT NULL,
	PRIMARY KEY (scope, key)
);
`,
	// v8: profiles (data-model.md "Profiles"). New tables only, each IF NOT EXISTS, so it may be
	// renumbered at merge. Global always exists.
	`
CREATE TABLE IF NOT EXISTS most_profile (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL,
	icon        TEXT NOT NULL DEFAULT '',
	color       TEXT NOT NULL DEFAULT '',
	position    INTEGER NOT NULL,
	notify      TEXT NOT NULL DEFAULT 'on',
	muted_until INTEGER NOT NULL DEFAULT 0,
	schedule    TEXT NOT NULL DEFAULT '',
	outside     TEXT NOT NULL DEFAULT 'mute',
	summary_ts  INTEGER NOT NULL DEFAULT 0,
	created_ts  INTEGER NOT NULL,
	updated_ts  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS most_profile_member (
	profile_id TEXT NOT NULL REFERENCES most_profile(id) ON DELETE CASCADE,
	member_key TEXT NOT NULL,
	mode       TEXT NOT NULL DEFAULT 'include',
	added_ts   INTEGER NOT NULL,
	PRIMARY KEY (profile_id, member_key, mode)
);
CREATE INDEX IF NOT EXISTS most_profile_member_key_idx ON most_profile_member(member_key);
INSERT OR IGNORE INTO most_profile (id, name, icon, color, position, created_ts, updated_ts)
	VALUES ('global', 'Global', 'global', '', 0, 0, 0);
`,
	// v9: contact directories (directory.md, data-model.md "Identity sources"): how each account knows
	// an identity, identity extras, person tiers and the identity search index. Self-contained, so it
	// may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_identity_source (
	identity_id INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	account_id  TEXT    NOT NULL,
	origin      TEXT    NOT NULL,
	relation    TEXT    NOT NULL DEFAULT '',
	first_seen  INTEGER NOT NULL,
	last_seen   INTEGER NOT NULL,
	sync_gen    INTEGER NOT NULL DEFAULT 0,
	uses        INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (identity_id, account_id, origin)
);
CREATE INDEX IF NOT EXISTS most_identity_source_account_idx ON most_identity_source(account_id, origin);
ALTER TABLE most_identity ADD COLUMN extra TEXT NOT NULL DEFAULT '{}';
ALTER TABLE most_person ADD COLUMN tier TEXT NOT NULL DEFAULT 'engaged';
INSERT OR IGNORE INTO most_identity_source (identity_id, account_id, origin, first_seen, last_seen)
	SELECT ci.identity_id, c.account_id, 'chat', COALESCE(MIN(c.last_activity_ts), 0), COALESCE(MAX(c.last_activity_ts), 0)
	FROM most_conversation_identity ci JOIN most_conversation c ON c.id = ci.conversation_id
	GROUP BY ci.identity_id, c.account_id;
{{IDFTS}}
INSERT INTO most_identity_fts(rowid, text) SELECT id, display_name || ' ' || COALESCE(json_extract(extra, '$.handle'), '') FROM most_identity;
CREATE TRIGGER IF NOT EXISTS most_identity_fts_ai AFTER INSERT ON most_identity BEGIN
	INSERT INTO most_identity_fts(rowid, text) VALUES (new.id, new.display_name || ' ' || COALESCE(json_extract(new.extra, '$.handle'), ''));
END;
CREATE TRIGGER IF NOT EXISTS most_identity_fts_au AFTER UPDATE OF display_name, extra ON most_identity BEGIN
	DELETE FROM most_identity_fts WHERE rowid = old.id;
	INSERT INTO most_identity_fts(rowid, text) VALUES (new.id, new.display_name || ' ' || COALESCE(json_extract(new.extra, '$.handle'), ''));
END;
CREATE TRIGGER IF NOT EXISTS most_identity_fts_ad AFTER DELETE ON most_identity BEGIN
	DELETE FROM most_identity_fts WHERE rowid = old.id;
END;
`,
	// v10: Snooze replaces Remind me and the notification-less snooze (views.md "Reminders and
	// snooze"): every snooze notifies at its time. Data only, so it may be renumbered at merge.
	`
UPDATE most_reminder SET notify = 1 WHERE notify = 0;
`,
	// v11: voice-note transcripts in the full-text index (views.md "Search"), as rows of kind
	// 'transcript' whose ref is the item, at 2^62 + the item's ID. Self-contained, so it may be
	// renumbered at merge.
	`
INSERT INTO most_fts(rowid, text, kind, ref)
	SELECT 4611686018427387904 + it.id, t.text, 'transcript', it.id
	FROM most_item_text t JOIN most_item it ON it.native_id = t.item_native_id
	WHERE t.kind = 'transcript' AND t.text <> '';
CREATE TRIGGER IF NOT EXISTS most_item_text_fts_ai AFTER INSERT ON most_item_text WHEN new.kind = 'transcript' BEGIN
	INSERT INTO most_fts(rowid, text, kind, ref)
		SELECT 4611686018427387904 + it.id, new.text, 'transcript', it.id FROM most_item it WHERE it.native_id = new.item_native_id;
END;
CREATE TRIGGER IF NOT EXISTS most_item_text_fts_au AFTER UPDATE ON most_item_text WHEN new.kind = 'transcript' BEGIN
	DELETE FROM most_fts WHERE rowid IN (SELECT 4611686018427387904 + it.id FROM most_item it WHERE it.native_id = old.item_native_id);
	INSERT INTO most_fts(rowid, text, kind, ref)
		SELECT 4611686018427387904 + it.id, new.text, 'transcript', it.id FROM most_item it WHERE it.native_id = new.item_native_id;
END;
CREATE TRIGGER IF NOT EXISTS most_item_text_fts_ad AFTER DELETE ON most_item_text WHEN old.kind = 'transcript' BEGIN
	DELETE FROM most_fts WHERE rowid IN (SELECT 4611686018427387904 + it.id FROM most_item it WHERE it.native_id = old.item_native_id);
END;
CREATE TRIGGER IF NOT EXISTS most_item_transcript_fts_ad AFTER DELETE ON most_item BEGIN
	DELETE FROM most_fts WHERE rowid = 4611686018427387904 + old.id;
END;
`,
	// v12: requests (requests.md, data-model.md "Conversation"): the chats that are pending message
	// requests, filled from the stored m.bridge state, and the requests that are not chats. New
	// tables only, each IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_request_chat (
	conversation_id INTEGER PRIMARY KEY REFERENCES most_conversation(id) ON DELETE CASCADE
);
INSERT OR IGNORE INTO most_request_chat (conversation_id) SELECT c.id FROM most_conversation c WHERE c.native_id IN (
	SELECT room_id FROM most_mx_state WHERE type = 'm.bridge' AND state_key = '' AND json_valid(content)
		AND json_extract(content, '$.channel."com.beeper.message_request"') = 1);
CREATE TABLE IF NOT EXISTS most_request (
	id         INTEGER PRIMARY KEY,
	account_id TEXT NOT NULL,
	kind       TEXT NOT NULL,
	native_id  TEXT NOT NULL,
	name       TEXT NOT NULL DEFAULT '',
	handle     TEXT NOT NULL DEFAULT '',
	avatar     TEXT NOT NULL DEFAULT '',
	context    TEXT NOT NULL DEFAULT '',
	url        TEXT NOT NULL DEFAULT '',
	ts         INTEGER NOT NULL,
	notified   INTEGER NOT NULL DEFAULT 0,
	UNIQUE (account_id, kind, native_id)
);
`,
	// v13: the learned reply bank (suggested-replies.md, data-model.md "Reply bank"). New tables
	// only, each IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_reply_group (
	id         INTEGER PRIMARY KEY,
	norm       TEXT NOT NULL UNIQUE,
	intent     TEXT NOT NULL DEFAULT '',
	lang       TEXT NOT NULL DEFAULT '',
	uses       INTEGER NOT NULL DEFAULT 0,
	score      REAL NOT NULL DEFAULT 0,
	score_ts   INTEGER NOT NULL DEFAULT 0,
	last_ts    INTEGER NOT NULL DEFAULT 0,
	pinned     INTEGER NOT NULL DEFAULT 0,
	pin_text   TEXT NOT NULL DEFAULT '',
	suppressed INTEGER NOT NULL DEFAULT 0,
	updated_ts INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS most_reply_variant (
	group_id INTEGER NOT NULL REFERENCES most_reply_group(id) ON DELETE CASCADE,
	text     TEXT NOT NULL,
	uses     INTEGER NOT NULL DEFAULT 0,
	last_ts  INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (group_id, text)
);
CREATE TABLE IF NOT EXISTS most_reply_stat (
	group_id INTEGER NOT NULL REFERENCES most_reply_group(id) ON DELETE CASCADE,
	kind     TEXT NOT NULL,
	key      TEXT NOT NULL,
	uses     INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (group_id, kind, key)
);
CREATE TABLE IF NOT EXISTS most_reply_use (
	item_native_id TEXT PRIMARY KEY,
	group_id       INTEGER NOT NULL REFERENCES most_reply_group(id) ON DELETE CASCADE,
	ts             INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS most_reply_use_group_idx ON most_reply_use(group_id);
`,
	// v14: Tracking (tracking.md, data-model.md "Tracking"): tracked deliveries, flights and
	// bookings, their match keys and the sources that spoke of them. New tables only, each IF NOT
	// EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_tracking (
	id              INTEGER PRIMARY KEY,
	conversation_id INTEGER NOT NULL UNIQUE REFERENCES most_conversation(id) ON DELETE CASCADE,
	kind            TEXT NOT NULL,
	status          TEXT NOT NULL DEFAULT '',
	start_ts        INTEGER NOT NULL DEFAULT 0,
	end_ts          INTEGER NOT NULL DEFAULT 0,
	done_ts         INTEGER NOT NULL DEFAULT 0,
	card            TEXT NOT NULL DEFAULT '{}',
	archived_ts     INTEGER NOT NULL DEFAULT 0,
	service         TEXT NOT NULL DEFAULT '',
	service_ref     TEXT NOT NULL DEFAULT '',
	next_poll_ts    INTEGER NOT NULL DEFAULT 0,
	poll_error      TEXT NOT NULL DEFAULT '',
	created_ts      INTEGER NOT NULL,
	updated_ts      INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS most_tracking_key (
	tracking_id INTEGER NOT NULL REFERENCES most_tracking(id) ON DELETE CASCADE,
	type        TEXT NOT NULL,
	value       TEXT NOT NULL,
	PRIMARY KEY (type, value, tracking_id)
);
CREATE INDEX IF NOT EXISTS most_tracking_key_row_idx ON most_tracking_key(tracking_id);
CREATE TABLE IF NOT EXISTS most_tracking_source (
	tracking_id    INTEGER NOT NULL REFERENCES most_tracking(id) ON DELETE CASCADE,
	item_native_id TEXT NOT NULL,
	ts             INTEGER NOT NULL,
	authenticated  INTEGER NOT NULL DEFAULT 0,
	method         TEXT NOT NULL DEFAULT '',
	finding        TEXT NOT NULL DEFAULT '{}',
	PRIMARY KEY (tracking_id, item_native_id)
);
`,
	// v15: sender logos (sender-logos.md, data-model.md "Sender logos"): Gmail's latest DMARC
	// verdict per sender address and per domain, and the BIMI and website-icon cache per domain.
	// New tables only, each IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_sender_auth (
	address    TEXT PRIMARY KEY,
	domain     TEXT NOT NULL,
	org_domain TEXT NOT NULL,
	result     TEXT NOT NULL,
	ts         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS most_sender_auth_org_idx ON most_sender_auth(org_domain);
CREATE TABLE IF NOT EXISTS most_domain_auth (
	org_domain   TEXT PRIMARY KEY,
	result       TEXT NOT NULL,
	ts           INTEGER NOT NULL,
	last_fail_ts INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS most_sender_logo (
	org_domain TEXT NOT NULL,
	kind       TEXT NOT NULL,
	status     TEXT NOT NULL,
	blob       TEXT NOT NULL DEFAULT '',
	verified   INTEGER NOT NULL DEFAULT 0,
	detail     TEXT NOT NULL DEFAULT '',
	checked_ts INTEGER NOT NULL,
	PRIMARY KEY (org_domain, kind)
);
`,
	// v16: a scheduled message remembers the draft it was translated from (outbound.md "Send
	// later"), for the pending bubble's translate badge. A new table only, IF NOT EXISTS, so it may
	// be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_scheduled_original (
	scheduled_id INTEGER PRIMARY KEY REFERENCES most_scheduled_send(id) ON DELETE CASCADE,
	original     TEXT NOT NULL
);
`,
	// v17: the reply bank's baseline (suggested-replies.md "Confidence", data-model.md "Reply
	// bank"): how many messages the user answered, with any reply, per feature. A new table only,
	// IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_reply_context (
	key  TEXT PRIMARY KEY,
	uses INTEGER NOT NULL DEFAULT 0
);
`,
	// v18: Tracking's trips (tracking.md "Trips"): each item chat that a trip gathers, with the
	// trip's own conversation. New table only, IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_tracking_trip (
	conversation_id      INTEGER PRIMARY KEY REFERENCES most_conversation(id) ON DELETE CASCADE,
	trip_conversation_id INTEGER NOT NULL REFERENCES most_conversation(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS most_tracking_trip_trip_idx ON most_tracking_trip(trip_conversation_id);
`,
	// v19: one-time codes (views.md "One-time codes", data-model.md "One-time codes"): the user's
	// Not a code rules and the recent detections. New tables only, IF NOT EXISTS, so it may be
	// renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_otp_rule (
	id         INTEGER PRIMARY KEY,
	kind       TEXT NOT NULL,
	value      TEXT NOT NULL,
	label      TEXT NOT NULL DEFAULT '',
	created_ts INTEGER NOT NULL,
	UNIQUE (kind, value)
);
CREATE TABLE IF NOT EXISTS most_otp_detection (
	id              INTEGER PRIMARY KEY,
	item_id         INTEGER NOT NULL,
	conversation_id INTEGER NOT NULL,
	network         TEXT NOT NULL DEFAULT '',
	sender          TEXT NOT NULL DEFAULT '',
	sender_name     TEXT NOT NULL DEFAULT '',
	subject         TEXT NOT NULL DEFAULT '',
	masked          TEXT NOT NULL DEFAULT '',
	why             TEXT NOT NULL DEFAULT '',
	score           INTEGER NOT NULL DEFAULT 0,
	ts              INTEGER NOT NULL
);
`,
	// v20: the email threads and texts Tracking folds into its chats in the hub (tracking.md
	// "Folded in the hub"). New table only, IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_tracking_folded (
	conversation_id INTEGER PRIMARY KEY REFERENCES most_conversation(id) ON DELETE CASCADE
);
`,
	// v21: the Google Photos photo index (google-photos.md, data-model.md "Google Photos"): one row
	// per photo, its tagged names, the media entries seen and each archive part's progress. New
	// tables only, IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_gphotos_photo (
	id         INTEGER PRIMARY KEY,
	photo_key  TEXT NOT NULL UNIQUE,
	title      TEXT NOT NULL,
	taken_ts   INTEGER NOT NULL,
	size       INTEGER NOT NULL DEFAULT 0,
	media_path TEXT NOT NULL DEFAULT '',
	city       TEXT NOT NULL DEFAULT '',
	region     TEXT NOT NULL DEFAULT '',
	country    TEXT NOT NULL DEFAULT '',
	lat1       REAL,
	lon1       REAL,
	local_id   TEXT NOT NULL DEFAULT '',
	local_uri  TEXT NOT NULL DEFAULT '',
	updated_ts INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS most_gphotos_photo_taken_idx ON most_gphotos_photo(taken_ts);
CREATE TABLE IF NOT EXISTS most_gphotos_tag (
	photo_id INTEGER NOT NULL REFERENCES most_gphotos_photo(id) ON DELETE CASCADE,
	name_key TEXT NOT NULL,
	PRIMARY KEY (photo_id, name_key)
);
CREATE INDEX IF NOT EXISTS most_gphotos_tag_name_idx ON most_gphotos_tag(name_key, photo_id);
CREATE TABLE IF NOT EXISTS most_gphotos_media (
	path TEXT PRIMARY KEY,
	size INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS most_gphotos_part (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	size       INTEGER NOT NULL DEFAULT 0,
	origin     TEXT NOT NULL,
	export_id  TEXT NOT NULL DEFAULT '',
	part_index INTEGER NOT NULL DEFAULT -1,
	state      TEXT NOT NULL,
	bytes      INTEGER NOT NULL DEFAULT 0,
	sidecars   INTEGER NOT NULL DEFAULT 0,
	photos     INTEGER NOT NULL DEFAULT 0,
	error      TEXT NOT NULL DEFAULT '',
	attempts   INTEGER NOT NULL DEFAULT 0,
	updated_ts INTEGER NOT NULL,
	done_ts    INTEGER NOT NULL DEFAULT 0,
	UNIQUE (name, size)
);
`,
	// v22: the incoming messages learned suggestions showed for (suggested-replies.md "Shown this
	// week", data-model.md "Reply bank"). New table only, IF NOT EXISTS, so it may be renumbered at
	// merge.
	`
CREATE TABLE IF NOT EXISTS most_reply_shown (
	item_native_id TEXT NOT NULL,
	surface        TEXT NOT NULL,
	ts             INTEGER NOT NULL,
	PRIMARY KEY (item_native_id, surface)
);
CREATE INDEX IF NOT EXISTS most_reply_shown_ts_idx ON most_reply_shown(ts);
`,
	// v23: the similar-message model's vectors (suggested-replies.md "Similar messages",
	// data-model.md "Reply bank"): one per message the user answered. New table only, IF NOT
	// EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_reply_vector (
	item_native_id TEXT PRIMARY KEY,
	label          TEXT NOT NULL,
	contact        TEXT NOT NULL DEFAULT '',
	features       TEXT NOT NULL DEFAULT '[]',
	model          TEXT NOT NULL,
	vec            BLOB NOT NULL,
	ts             INTEGER NOT NULL
);
`,
	// v24: the identities the user marked as their own and the candidates they dismissed
	// (people.md "Marking yourself", data-model.md "Person"), and the email items whose direction
	// comes only from such a mark. IF NOT EXISTS only, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_self_identity (
	network   TEXT NOT NULL,
	native_id TEXT NOT NULL,
	state     TEXT NOT NULL,
	ts        INTEGER NOT NULL,
	PRIMARY KEY (network, native_id)
);
CREATE TABLE IF NOT EXISTS most_self_mail (
	item_native_id TEXT PRIMARY KEY
);
CREATE INDEX IF NOT EXISTS most_item_sender_idx ON most_item(sender_identity_id);
`,
	// v25: the phone's own photos (google-photos.md "The phone's own photos"): each MediaStore item's
	// time, folder and place (a gazetteer city and the location rounded to 0.01°), and the people the
	// user accepted or dismissed for a photo. New tables only, IF NOT EXISTS, so it may be renumbered
	// at merge.
	`
CREATE TABLE IF NOT EXISTS most_device_photo (
	id         INTEGER PRIMARY KEY,
	media_id   TEXT NOT NULL UNIQUE,
	uri        TEXT NOT NULL,
	taken_ts   INTEGER NOT NULL,
	mime       TEXT NOT NULL DEFAULT '',
	folder     TEXT NOT NULL DEFAULT '',
	city       TEXT NOT NULL DEFAULT '',
	region     TEXT NOT NULL DEFAULT '',
	country    TEXT NOT NULL DEFAULT '',
	lat2       REAL,
	lon2       REAL,
	scanned_ts INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS most_device_photo_taken_idx ON most_device_photo(taken_ts);
CREATE INDEX IF NOT EXISTS most_device_photo_uri_idx ON most_device_photo(uri);
CREATE TABLE IF NOT EXISTS most_device_photo_person (
	photo_id   INTEGER NOT NULL REFERENCES most_device_photo(id) ON DELETE CASCADE,
	network    TEXT NOT NULL,
	native_id  TEXT NOT NULL,
	state      TEXT NOT NULL,
	decided_ts INTEGER NOT NULL,
	PRIMARY KEY (photo_id, network, native_id)
);
`,
	// v26: the phone photos whose EXIF location was read with ACCESS_MEDIA_LOCATION granted
	// (google-photos.md "The phone's own photos"), so the others are read again once, after the
	// permission is granted. A new table only, IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_device_photo_geo_read (
	photo_id INTEGER PRIMARY KEY REFERENCES most_device_photo(id) ON DELETE CASCADE
);
`,
	// v27: whether each sender address's latest verdict-bearing message was bulk mail
	// (sender-logos.md "Automated senders"). A new table only, IF NOT EXISTS, so it may be
	// renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_sender_bulk (
	address TEXT PRIMARY KEY,
	bulk    INTEGER NOT NULL,
	ts      INTEGER NOT NULL
);
`,
	// v28: the Takeout downloads queued in the core, so an import survives a restart
	// (google-photos.md "Surviving a restart"): the export's account index, user agent and expiry,
	// and each part's resume offset. No URL and no cookie: those live in the secret store. New
	// tables only, IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_gphotos_takeout (
	export_id  TEXT PRIMARY KEY,
	authuser   INTEGER NOT NULL DEFAULT -1,
	user_agent TEXT NOT NULL DEFAULT '',
	handed_ts  INTEGER NOT NULL,
	expires_ts INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS most_gphotos_resume (
	part_id       INTEGER PRIMARY KEY REFERENCES most_gphotos_part(id) ON DELETE CASCADE,
	resume_offset INTEGER NOT NULL DEFAULT 0
);
`,
	// v29: the senders the user unsubscribed from (email.md "Unsubscribe"), user-curated state
	// keyed by address. A new table only, IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_unsubscribe (
	address    TEXT PRIMARY KEY,
	account_id TEXT NOT NULL,
	method     TEXT NOT NULL,
	ts         INTEGER NOT NULL,
	muted      INTEGER NOT NULL DEFAULT 0
);
`,
	// v30: the Map's Photos layer checks, per phone photo, whether it is also a Google Photos photo
	// (google-photos.md "Photos on the Map"); without this index each check scanned every Google
	// Photos photo. An index only, IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE INDEX IF NOT EXISTS most_gphotos_photo_local_uri_idx ON most_gphotos_photo(local_uri);
`,
	// v31: keep existing file imports and their IDs, while treating them as directory people.
	`
UPDATE most_identity
	SET extra = json_set(extra, '$.dir', '1')
	WHERE network IN ('` + LinkedInExportNetwork + `', '` + FacebookExportNetwork + `');
UPDATE most_identity_source
	SET origin = 'directory', relation = CASE WHEN account_id = '` + LinkedInExportNetwork + `:device'
		THEN 'connection' ELSE 'friend' END
	WHERE origin = 'card' AND account_id IN ('` + LinkedInExportNetwork + `:device', '` + FacebookExportNetwork + `:device');
INSERT OR REPLACE INTO most_source_state (account_id, key, value)
	SELECT a.id, 'file_import', json_object('people', COUNT(s.identity_id), 'at', a.updated_ts)
	FROM most_account a LEFT JOIN most_identity_source s ON s.account_id = a.id AND s.origin = 'directory'
	WHERE a.id IN ('` + LinkedInExportNetwork + `:device', '` + FacebookExportNetwork + `:device')
	GROUP BY a.id;
`,
	// v32: email signatures (email.md "Signatures", data-model.md "Email signatures"): per sender
	// address only derived data (line hashes, fingerprints, fields), never email text, and the
	// user's decisions on the fields. New tables only, IF NOT EXISTS, so it may be renumbered at merge.
	`
CREATE TABLE IF NOT EXISTS most_signature_sender (
	address    TEXT PRIMARY KEY,
	name       TEXT NOT NULL DEFAULT '',
	messages   INTEGER NOT NULL DEFAULT 0,
	signed     INTEGER NOT NULL DEFAULT 0,
	confidence REAL NOT NULL DEFAULT 0,
	last_ts    INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS most_signature_print (
	address     TEXT NOT NULL,
	fingerprint TEXT NOT NULL,
	count       INTEGER NOT NULL,
	confidence  REAL NOT NULL,
	last_ts     INTEGER NOT NULL,
	PRIMARY KEY (address, fingerprint)
);
CREATE TABLE IF NOT EXISTS most_signature_line (
	address TEXT NOT NULL,
	hash    TEXT NOT NULL,
	count   INTEGER NOT NULL,
	last_ts INTEGER NOT NULL,
	PRIMARY KEY (address, hash)
);
CREATE TABLE IF NOT EXISTS most_signature_field (
	address  TEXT NOT NULL,
	type     TEXT NOT NULL,
	value    TEXT NOT NULL,
	label    TEXT NOT NULL DEFAULT '',
	hash     TEXT NOT NULL DEFAULT '',
	base     REAL NOT NULL,
	count    INTEGER NOT NULL,
	first_ts INTEGER NOT NULL,
	last_ts  INTEGER NOT NULL,
	PRIMARY KEY (address, type, value)
);
CREATE INDEX IF NOT EXISTS most_signature_field_value_idx ON most_signature_field(type, value);
CREATE TABLE IF NOT EXISTS most_signature_decision (
	address TEXT NOT NULL,
	type    TEXT NOT NULL,
	value   TEXT NOT NULL,
	state   TEXT NOT NULL,
	ts      INTEGER NOT NULL,
	PRIMARY KEY (address, type, value)
);
`,
	// v33: the user's discovery visibility override follows the phone identity.
	`
CREATE TABLE IF NOT EXISTS most_discovery_always_show (
	number TEXT PRIMARY KEY NOT NULL
);
`,
	// v34: reusable Blast groups and the frozen routes and source messages of their sends.
	`
CREATE TABLE IF NOT EXISTS most_blast_group (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	revision INTEGER NOT NULL DEFAULT 1,
	created_ts INTEGER NOT NULL,
	seen_item_id INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS most_blast_member (
	group_id INTEGER NOT NULL REFERENCES most_blast_group(id) ON DELETE CASCADE,
	position INTEGER NOT NULL,
	thread_key TEXT NOT NULL,
	conversation_key TEXT NOT NULL,
	PRIMARY KEY (group_id, position),
	UNIQUE (group_id, thread_key)
);
CREATE TABLE IF NOT EXISTS most_blast_saved_send (
	blast_id INTEGER PRIMARY KEY REFERENCES most_blast(id) ON DELETE CASCADE,
	group_id INTEGER NOT NULL REFERENCES most_blast_group(id) ON DELETE CASCADE,
	review_id TEXT NOT NULL UNIQUE
);
CREATE INDEX IF NOT EXISTS most_blast_saved_send_group_idx ON most_blast_saved_send(group_id);
CREATE TABLE IF NOT EXISTS most_blast_route (
	recipient_id INTEGER PRIMARY KEY REFERENCES most_blast_recipient(id) ON DELETE CASCADE,
	account_id TEXT NOT NULL,
	conversation_native_id TEXT NOT NULL,
	email_address TEXT NOT NULL,
	email_anchor_id INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS most_blast_attempt (
	item_native_id TEXT PRIMARY KEY,
	recipient_id INTEGER NOT NULL REFERENCES most_blast_recipient(id) ON DELETE CASCADE,
	started_ts INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS most_blast_attempt_recipient_idx ON most_blast_attempt(recipient_id);
CREATE INDEX IF NOT EXISTS most_blast_recipient_conversation_idx ON most_blast_recipient(conversation_id, blast_id);
CREATE TABLE IF NOT EXISTS most_blast_held_notice (
	item_id INTEGER PRIMARY KEY REFERENCES most_item(id) ON DELETE CASCADE,
	group_id INTEGER NOT NULL REFERENCES most_blast_group(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS most_blast_template (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	body TEXT NOT NULL
);
`,
	// v35: classify the exact historical WhatsApp status portal ID encoded by localmx.RoomIDFor.
	// Its bridge and item IDs stay intact. No chat or item search can surface the feed.
	`
UPDATE most_conversation SET kind = 'story_feed', thread_kind = 'story_feed',
	thread_person_id = NULL, thread_group_id = NULL, last_activity_ts = 0, unread_count = 0, pinned = 0
	WHERE native_id GLOB '!whatsapp.c3RhdHVzQGJyb2FkY2FzdA.*:most.local'
		AND account_id IN (SELECT id FROM most_account WHERE network = 'whatsapp');
DELETE FROM most_conversation_identity WHERE conversation_id IN (SELECT id FROM most_conversation WHERE kind = 'story_feed');
DELETE FROM most_request_chat WHERE conversation_id IN (SELECT id FROM most_conversation WHERE kind = 'story_feed');
UPDATE most_item SET kind = 'story' WHERE kind = 'message'
	AND conversation_id IN (SELECT id FROM most_conversation WHERE kind = 'story_feed');
DELETE FROM most_fts WHERE kind IN ('item', 'transcript') AND ref IN (
	SELECT it.id FROM most_item it JOIN most_conversation c ON c.id = it.conversation_id WHERE c.kind = 'story_feed');
DROP TRIGGER most_item_fts_ai;
DROP TRIGGER most_item_fts_au;
CREATE TRIGGER most_item_fts_ai AFTER INSERT ON most_item WHEN new.summary <> '' AND new.relation_type = ''
	AND NOT EXISTS (SELECT 1 FROM most_conversation WHERE id = new.conversation_id AND kind = 'story_feed') BEGIN
	INSERT INTO most_fts(rowid, text, kind, ref) VALUES (new.id * 2, new.summary, 'item', new.id);
END;
CREATE TRIGGER most_item_fts_au AFTER UPDATE OF summary ON most_item WHEN new.relation_type = ''
	AND NOT EXISTS (SELECT 1 FROM most_conversation WHERE id = new.conversation_id AND kind = 'story_feed') BEGIN
	DELETE FROM most_fts WHERE rowid = old.id * 2;
	INSERT INTO most_fts(rowid, text, kind, ref) VALUES (new.id * 2, new.summary, 'item', new.id);
END;
CREATE TABLE IF NOT EXISTS most_profile_about (
	account_id  TEXT NOT NULL REFERENCES most_account(id) ON DELETE CASCADE,
	identity_id INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	body        TEXT NOT NULL,
	updated_ts  INTEGER NOT NULL,
	PRIMARY KEY (account_id, identity_id)
);
CREATE INDEX IF NOT EXISTS most_profile_about_identity_idx ON most_profile_about(identity_id);
`,

	// v36: private, local content from confirmed deletes for everyone (data-model.md "Item").
	`
CREATE TABLE IF NOT EXISTS most_deleted_content (
	item_id INTEGER PRIMARY KEY REFERENCES most_item(id) ON DELETE CASCADE,
	body TEXT NOT NULL,
	blob_ref TEXT NOT NULL,
	mime TEXT NOT NULL
);
UPDATE most_item AS target SET summary = '', payload = '{}', blob_ref = ''
WHERE (target.kind IN ('message', 'pending') AND target.relation_type = '' OR target.relation_type IN ('edit', 'live'))
	AND EXISTS (SELECT 1 FROM most_item d WHERE d.relates_to =
		CASE WHEN target.relation_type = '' THEN target.native_id ELSE target.relates_to END
		AND d.relates_to <> '' AND d.conversation_id = target.conversation_id AND d.event_type = 'm.room.redaction'
		AND d.relation_type = 'redaction' AND d.send_status IN ('', 'sent', 'delivered', 'read'));
DELETE FROM most_item_text WHERE EXISTS (
	SELECT 1 FROM most_item d JOIN most_item target ON target.native_id = d.relates_to
	WHERE target.native_id = most_item_text.item_native_id AND target.kind IN ('message', 'pending')
		AND d.relates_to <> '' AND target.relation_type = '' AND d.conversation_id = target.conversation_id AND d.event_type = 'm.room.redaction'
		AND d.relation_type = 'redaction' AND d.send_status IN ('', 'sent', 'delivered', 'read'));
`,
	// v37: indexed invitation revisions and durable mail RSVP submissions.
	`
CREATE TABLE IF NOT EXISTS most_calendar_invite (
	item_id INTEGER NOT NULL REFERENCES most_item(id) ON DELETE CASCADE,
	account_id TEXT NOT NULL REFERENCES most_account(id) ON DELETE CASCADE,
	invite_key TEXT NOT NULL,
	revision TEXT NOT NULL,
	uid TEXT NOT NULL,
	organizer TEXT NOT NULL,
	attendee TEXT NOT NULL,
	recurrence TEXT NOT NULL,
	sequence INTEGER NOT NULL,
	dtstamp INTEGER NOT NULL,
	authoritative INTEGER NOT NULL,
	event TEXT NOT NULL,
	PRIMARY KEY (item_id, invite_key, revision)
);
CREATE INDEX IF NOT EXISTS most_calendar_invite_event ON most_calendar_invite (uid, organizer, attendee);
CREATE TABLE IF NOT EXISTS most_calendar_invite_version (
	account_id TEXT NOT NULL REFERENCES most_account(id) ON DELETE CASCADE,
	series_key TEXT NOT NULL,
	invite_key TEXT NOT NULL,
	revision TEXT NOT NULL,
	sequence INTEGER NOT NULL,
	dtstamp INTEGER NOT NULL,
	method TEXT NOT NULL,
	recurrence_kind TEXT NOT NULL,
	recurrence_time INTEGER NOT NULL,
	range_future INTEGER NOT NULL,
	PRIMARY KEY (account_id, series_key, invite_key, revision)
);
CREATE TABLE IF NOT EXISTS most_calendar_reply (
	account_id TEXT NOT NULL REFERENCES most_account(id) ON DELETE CASCADE,
	invite_key TEXT NOT NULL,
	revision TEXT NOT NULL,
	choice TEXT NOT NULL,
	status TEXT NOT NULL,
	message_id TEXT NOT NULL UNIQUE,
	sent_revision TEXT NOT NULL DEFAULT '',
	sent_choice TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (account_id, invite_key)
);
`,

	// v38: expiry reported by providers for profile status.
	`
ALTER TABLE most_profile_about ADD COLUMN expires_ts INTEGER NOT NULL DEFAULT 0;
`,
	// v39: reconcile a positively saved device calendar event with its one reviewed dispatch.
	`
CREATE TABLE IF NOT EXISTS most_calendar_notice (
	event_key TEXT PRIMARY KEY,
	profile_id TEXT NOT NULL,
	proof TEXT NOT NULL,
	recorded_ts INTEGER NOT NULL,
	blast_id INTEGER UNIQUE REFERENCES most_blast(id),
	review_id TEXT UNIQUE,
	group_id INTEGER,
	room_id INTEGER
);
`,
	// v40: Person multi-send owns its queue separately from saved and legacy blasts.
	`
CREATE TABLE IF NOT EXISTS most_person_multi_send (
	blast_id INTEGER PRIMARY KEY REFERENCES most_blast(id) ON DELETE CASCADE,
	person_id INTEGER NOT NULL,
	profile_id TEXT NOT NULL,
	review_id TEXT NOT NULL UNIQUE
);
CREATE INDEX IF NOT EXISTS most_person_multi_send_person_profile ON most_person_multi_send(person_id, profile_id, blast_id);
`,
	// v41: address-backed Blast routes and the profile that owns a saved audience.
	`
CREATE TABLE IF NOT EXISTS most_blast_group_scope (
	group_id INTEGER PRIMARY KEY REFERENCES most_blast_group(id) ON DELETE CASCADE,
	profile_id TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS most_blast_route_scope (
	recipient_id INTEGER PRIMARY KEY REFERENCES most_blast_route(recipient_id) ON DELETE CASCADE,
	address_route TEXT NOT NULL,
	profile_id TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS most_chat_phone_recipient (
	profile_id TEXT NOT NULL,
	phone TEXT NOT NULL,
	identity_id INTEGER NOT NULL UNIQUE REFERENCES most_identity(id) ON DELETE CASCADE,
	PRIMARY KEY (profile_id, phone)
);
CREATE TRIGGER IF NOT EXISTS most_blast_address_email_move
AFTER UPDATE OF conversation_id ON most_item
WHEN OLD.conversation_id <> NEW.conversation_id AND NEW.kind = 'email'
BEGIN
	UPDATE most_blast_recipient SET conversation_id = NEW.conversation_id
	WHERE id = (SELECT recipient_id FROM most_blast_attempt WHERE item_native_id = NEW.native_id)
	AND item_native_id = NEW.native_id AND conversation_id = OLD.conversation_id
	AND EXISTS (
		SELECT 1 FROM most_blast_route_scope scope JOIN most_blast_route route ON route.recipient_id = scope.recipient_id
		JOIN most_conversation target ON target.id = NEW.conversation_id
		WHERE scope.recipient_id = most_blast_recipient.id AND scope.address_route <> ''
		AND route.account_id = NEW.account_id AND target.account_id = route.account_id
	);
END;
`,
	// v42: freeze optional content with an explicit person multi-send request.
	`
CREATE TABLE IF NOT EXISTS most_person_multi_payload (
	blast_id INTEGER PRIMARY KEY REFERENCES most_person_multi_send(blast_id) ON DELETE CASCADE,
	request_hash TEXT NOT NULL,
	subject TEXT NOT NULL,
	attachment TEXT NOT NULL,
	attachment_bytes BLOB
);
CREATE TRIGGER IF NOT EXISTS most_person_multi_release_attachment
AFTER UPDATE OF send_status ON most_item
WHEN NEW.send_status IN ('sent', 'delivered', 'read')
BEGIN
	UPDATE most_person_multi_payload SET attachment_bytes = NULL
	WHERE attachment_bytes IS NOT NULL AND blast_id = (
		SELECT r.blast_id FROM most_blast_attempt a JOIN most_blast_recipient r ON r.id = a.recipient_id
		WHERE a.item_native_id = NEW.native_id AND r.item_native_id = NEW.native_id
	) AND NOT EXISTS (
		SELECT 1 FROM most_blast_recipient lane
		LEFT JOIN most_item item ON item.native_id = lane.item_native_id
		WHERE lane.blast_id = most_person_multi_payload.blast_id
		AND COALESCE(item.send_status, '') NOT IN ('sent', 'delivered', 'read')
	);
END;

`,
	// v43: bind a positively read calendar save to its one inline audience snapshot.
	`
CREATE UNIQUE INDEX IF NOT EXISTS most_calendar_notice_snapshot
	ON most_calendar_notice(json_extract(proof, '$.snapshot_id'));
`,
	// v44: a discarded route no longer needs the frozen attachment for retry.
	`
DROP TRIGGER IF EXISTS most_person_multi_release_attachment;
CREATE TRIGGER most_person_multi_release_attachment
AFTER UPDATE OF send_status ON most_item
WHEN NEW.send_status IN ('sent', 'delivered', 'read')
BEGIN
	UPDATE most_person_multi_payload SET attachment_bytes = NULL
	WHERE attachment_bytes IS NOT NULL AND blast_id = (
		SELECT r.blast_id FROM most_blast_attempt a JOIN most_blast_recipient r ON r.id = a.recipient_id
		WHERE a.item_native_id = NEW.native_id AND r.item_native_id = NEW.native_id
	) AND NOT EXISTS (
		SELECT 1 FROM most_blast_recipient lane
		LEFT JOIN most_item item ON item.native_id = lane.item_native_id
		WHERE lane.blast_id = most_person_multi_payload.blast_id AND lane.status <> 'discarded'
		AND COALESCE(item.send_status, '') NOT IN ('sent', 'delivered', 'read')
	);
END;
`,
	// v45: the LinkedIn account's read-only export history and verified participant links.
	`
CREATE TABLE IF NOT EXISTS most_linkedin_archive (
	account_id TEXT NOT NULL REFERENCES most_account(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	ordinal INTEGER NOT NULL,
	ts INTEGER NOT NULL,
	data TEXT NOT NULL,
	PRIMARY KEY (account_id, kind, ordinal)
);
CREATE INDEX IF NOT EXISTS most_linkedin_archive_page ON most_linkedin_archive (account_id, kind, ts DESC, ordinal DESC);
CREATE TABLE IF NOT EXISTS most_linkedin_archive_match (
	account_id TEXT NOT NULL REFERENCES most_account(id) ON DELETE CASCADE,
	slug TEXT NOT NULL,
	identity_id INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	PRIMARY KEY (account_id, slug),
	UNIQUE (account_id, identity_id)
);
UPDATE OR IGNORE most_pref SET scope='person:linkedin/' || substr(scope, length('person:` + LinkedInExportNetwork + `/') + 1)
WHERE scope LIKE 'person:` + LinkedInExportNetwork + `/owner/%';
UPDATE most_identity SET network='linkedin'
WHERE network='` + LinkedInExportNetwork + `' AND native_id LIKE 'owner/%';
`,
	// v46: account-scoped provider records and typed evidence, beside the canonical Store rows.
	providerSourceSchema,
	// v47: field-level evidence revisions and Meta archive provenance backfill.
	providerMetaArchiveSchema,
	// v48: exact incoming read positions for group readers.
	`
CREATE TABLE IF NOT EXISTS most_group_read_position (
	conversation_id    INTEGER NOT NULL REFERENCES most_conversation(id) ON DELETE CASCADE,
	reader_identity_id INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	item_native_id     TEXT NOT NULL,
	item_id            INTEGER NOT NULL,
	item_ts            INTEGER NOT NULL,
	PRIMARY KEY (conversation_id, reader_identity_id)
);
CREATE INDEX IF NOT EXISTS most_group_read_position_identity_idx ON most_group_read_position(reader_identity_id);
`,
	// v49: reviewed, read-only contacts and history in the running library.
	currentArchiveSchema,
	// v50: reviewed Graph evidence scoped to its verified archive.
	currentArchiveGraphSchema,
	// v51: local retry authorization for definitely failed chat sends.
	`
CREATE TABLE IF NOT EXISTS most_chat_send (
	item_id      INTEGER PRIMARY KEY REFERENCES most_item(id) ON DELETE CASCADE,
	profile_id   TEXT NOT NULL,
	route_native TEXT NOT NULL,
	target_key   TEXT NOT NULL,
	network      TEXT NOT NULL,
	attempt_ts   INTEGER NOT NULL
);
`,
	// v52: roster and participant links for read-only imported archives.
	currentArchiveParticipantsSchema,
	// v53: private snapshots for interactive native send retries.
	`
CREATE TABLE IF NOT EXISTS most_native_send (
	item_id    INTEGER PRIMARY KEY REFERENCES most_item(id) ON DELETE CASCADE,
	profile_id TEXT NOT NULL,
	snapshot   BLOB NOT NULL,
	attempt    INTEGER NOT NULL DEFAULT 1
);
`,
	// v54: Mux AI rules, claims, budgets and the run log, device-local (mux-ai.md "Rules").
	MuxAIRulesSchema,
	// v55: indexes for the wake policy's per-account mute check, the hub's unread mentions, and
	// recent stickers and type-only search, which scanned every conversation or item.
	`
CREATE INDEX IF NOT EXISTS most_conversation_account_idx ON most_conversation(account_id, muted);
CREATE INDEX IF NOT EXISTS most_conversation_unread_idx ON most_conversation(unread_count) WHERE unread_count > 0;
CREATE INDEX IF NOT EXISTS most_item_ts_idx ON most_item(ts, id) WHERE relation_type = '';
`,
	// v56: Hide, Block in mux and Forget (people.md "Hiding, blocking and forgetting").
	personMarksSchema,
	// v57: the mux assistant's scheduled follow-ups, device-local (mux-ai.md "Scheduled follow-ups").
	MuxAIFollowupsSchema,
	// v58: rosters, the groups each account is in with their members over time (data-model.md
	// "Rosters").
	rosterSchema,
	// v59: email correspondents and co-recipients from the history pass, with each account's
	// Message-ID seen set (data-model.md "Email correspondents").
	mailHistorySchema,
	// v60: canonical read projections and inert account descriptors from portable imports.
	archiveTransferSchema,
	// v61 preserves portable contact decisions and source-local supersession.
	archiveContactDecisionsSchema,
}

// personMarksSchema is the user-curated person marks, forgotten identities and the person action
// history (data-model.md "Person marks"). Marks name identities by (network, native_id) so they
// follow merges and splits.
const personMarksSchema = `
CREATE TABLE IF NOT EXISTS most_person_mark (
	network   TEXT NOT NULL,
	native_id TEXT NOT NULL,
	mark      TEXT NOT NULL,
	ts        INTEGER NOT NULL,
	PRIMARY KEY (network, native_id, mark)
);

CREATE TABLE IF NOT EXISTS most_forgotten_identity (
	network   TEXT NOT NULL,
	native_id TEXT NOT NULL,
	ts        INTEGER NOT NULL,
	PRIMARY KEY (network, native_id)
);

CREATE TABLE IF NOT EXISTS most_person_action (
	id         INTEGER PRIMARY KEY,
	ts         INTEGER NOT NULL,
	kind       TEXT NOT NULL,
	network    TEXT NOT NULL DEFAULT '',
	account_id TEXT NOT NULL DEFAULT '',
	identities TEXT NOT NULL DEFAULT '[]',
	detail     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS most_person_action_ts_idx ON most_person_action(ts);
`

// MuxAIRulesSchema is the Mux AI rules tables. muxrules.Schema must stay identical
// (TestStoreMigrationMatchesSchema). They are device-local: excluded from sync, the portable
// backup, data exports and restore.
const MuxAIRulesSchema = `
CREATE TABLE IF NOT EXISTS most_muxai_rule (
	id               TEXT PRIMARY KEY,
	profile          TEXT NOT NULL,
	revision         INTEGER NOT NULL,
	state            TEXT NOT NULL,
	spec             TEXT NOT NULL,
	creating_turn    TEXT NOT NULL DEFAULT '',
	approval_hash    TEXT NOT NULL DEFAULT '',
	policy_version   INTEGER NOT NULL,
	created_ts       INTEGER NOT NULL,
	updated_ts       INTEGER NOT NULL,
	next_eligible_ts INTEGER NOT NULL DEFAULT 0,
	last_outcome     TEXT NOT NULL DEFAULT '',
	last_run_ts      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS most_muxai_rule_profile_idx ON most_muxai_rule(profile, state);

CREATE TABLE IF NOT EXISTS most_muxai_rule_claim (
	rule_id    TEXT NOT NULL,
	revision   INTEGER NOT NULL,
	event_id   TEXT NOT NULL,
	claimed_ts INTEGER NOT NULL,
	UNIQUE (rule_id, revision, event_id)
);
CREATE INDEX IF NOT EXISTS most_muxai_rule_claim_ts_idx ON most_muxai_rule_claim(claimed_ts);

CREATE TABLE IF NOT EXISTS most_muxai_item_action (
	profile     TEXT NOT NULL,
	event_id    TEXT NOT NULL,
	action_kind TEXT NOT NULL,
	rule_id     TEXT NOT NULL,
	claimed_ts  INTEGER NOT NULL,
	PRIMARY KEY (profile, event_id, action_kind)
);
CREATE INDEX IF NOT EXISTS most_muxai_item_action_ts_idx ON most_muxai_item_action(claimed_ts);

CREATE TABLE IF NOT EXISTS most_muxai_run_log (
	id            INTEGER PRIMARY KEY,
	ts            INTEGER NOT NULL,
	profile       TEXT NOT NULL,
	rule_id       TEXT NOT NULL,
	revision      INTEGER NOT NULL,
	event_ref     TEXT NOT NULL,
	action_kind   TEXT NOT NULL DEFAULT '',
	decision      TEXT NOT NULL,
	action_status TEXT NOT NULL,
	reason        TEXT NOT NULL DEFAULT '',
	provider      TEXT NOT NULL DEFAULT '',
	model         TEXT NOT NULL DEFAULT '',
	tokens        INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS most_muxai_run_log_ts_idx ON most_muxai_run_log(profile, ts);

CREATE TABLE IF NOT EXISTS most_muxai_budget (
	day    TEXT NOT NULL,
	scope  TEXT NOT NULL,
	key    TEXT NOT NULL,
	runs   INTEGER NOT NULL DEFAULT 0,
	tokens INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (day, scope, key)
);

CREATE TABLE IF NOT EXISTS most_muxai_rules_state (
	profile TEXT PRIMARY KEY,
	paused  INTEGER NOT NULL DEFAULT 0
);
`

// curatedSchema holds user-curated state (views.md "Drafts", "Archive", "Reminders and snooze",
// "Labels") and the blast tables (outbound.md).
const curatedSchema = `
CREATE TABLE IF NOT EXISTS most_draft (
	thread_key TEXT PRIMARY KEY,
	text       TEXT NOT NULL,
	updated_ts INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS most_archive (
	thread_key  TEXT PRIMARY KEY,
	archived    INTEGER NOT NULL,
	archived_ts INTEGER NOT NULL,
	updated_ts  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS most_reminder (
	thread_key TEXT PRIMARY KEY,
	due_ts     INTEGER NOT NULL,
	notify     INTEGER NOT NULL,
	archive    INTEGER NOT NULL,
	created_ts INTEGER NOT NULL,
	fired_ts   INTEGER
);
CREATE INDEX IF NOT EXISTS most_reminder_due_idx ON most_reminder(due_ts) WHERE fired_ts IS NULL;

CREATE TABLE IF NOT EXISTS most_label (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	color      TEXT NOT NULL DEFAULT '',
	created_ts INTEGER NOT NULL,
	updated_ts INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS most_label_thread (
	label_id   INTEGER NOT NULL REFERENCES most_label(id) ON DELETE CASCADE,
	thread_key TEXT NOT NULL,
	added_ts   INTEGER NOT NULL,
	PRIMARY KEY (label_id, thread_key)
);
CREATE INDEX IF NOT EXISTS most_label_thread_key_idx ON most_label_thread(thread_key);

CREATE TABLE IF NOT EXISTS most_blast (
	id            INTEGER PRIMARY KEY,
	body_template TEXT NOT NULL,
	created_ts    INTEGER NOT NULL,
	confirmed_ts  INTEGER NOT NULL,
	status        TEXT NOT NULL DEFAULT 'sending'
);

CREATE TABLE IF NOT EXISTS most_blast_recipient (
	id              INTEGER PRIMARY KEY,
	blast_id        INTEGER NOT NULL REFERENCES most_blast(id) ON DELETE CASCADE,
	position        INTEGER NOT NULL,
	thread_key      TEXT NOT NULL DEFAULT '',
	person_id       INTEGER,
	conversation_id INTEGER NOT NULL,
	network         TEXT NOT NULL DEFAULT '',
	name            TEXT NOT NULL DEFAULT '',
	text            TEXT NOT NULL,
	status          TEXT NOT NULL DEFAULT 'queued',
	error           TEXT NOT NULL DEFAULT '',
	item_native_id  TEXT NOT NULL DEFAULT '',
	attempts        INTEGER NOT NULL DEFAULT 0,
	sent_ts         INTEGER,
	updated_ts      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS most_blast_recipient_blast_idx ON most_blast_recipient(blast_id, position);
CREATE INDEX IF NOT EXISTS most_blast_recipient_status_idx ON most_blast_recipient(status, network);
`

// MuxAIFollowupsSchema is the mux assistant's scheduled follow-ups table. muxfollowup.Schema must
// stay identical (TestStoreMigrationMatchesSchema). It is device-local: excluded from sync, the
// portable backup, data exports and restore.
const MuxAIFollowupsSchema = `
CREATE TABLE IF NOT EXISTS most_muxai_followup (
	id           TEXT PRIMARY KEY,
	profile      TEXT NOT NULL,
	instruction  TEXT NOT NULL,
	due_ts       INTEGER NOT NULL,
	zone         TEXT NOT NULL,
	local_time   TEXT NOT NULL,
	anchor       TEXT NOT NULL,
	recurrence   TEXT NOT NULL DEFAULT '',
	context      TEXT NOT NULL DEFAULT '',
	created_turn TEXT NOT NULL DEFAULT '',
	created_ts   INTEGER NOT NULL,
	updated_ts   INTEGER NOT NULL,
	last_run_ts  INTEGER NOT NULL DEFAULT 0,
	runs         INTEGER NOT NULL DEFAULT 0,
	state        TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS most_muxai_followup_due_idx ON most_muxai_followup(state, due_ts);
`
