package graph

import (
	"context"
	"database/sql"
	"strconv"
)

// upgrades are graph.db's own schema versions (data-model.md "Graph database"). They are separate
// from the main store's: most.db has no Graph table.
var upgrades = []string{
	// v1: the knowledge model, the user's ops and card states.
	`
CREATE TABLE IF NOT EXISTS g_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE g_entity (
	id    INTEGER PRIMARY KEY,
	type  TEXT NOT NULL,
	key   TEXT NOT NULL,
	label TEXT NOT NULL DEFAULT '',
	attrs TEXT NOT NULL DEFAULT '{}',
	UNIQUE (type, key)
);

CREATE TABLE g_observation (
	id                INTEGER PRIMARY KEY,
	source            TEXT NOT NULL,
	account_id        TEXT NOT NULL DEFAULT '',
	source_ref        TEXT NOT NULL,
	pointer_url       TEXT NOT NULL DEFAULT '',
	handling          TEXT NOT NULL DEFAULT 'ingest',
	observed_ts       INTEGER NOT NULL,
	extractor         TEXT NOT NULL,
	extractor_version INTEGER NOT NULL,
	raw               TEXT NOT NULL DEFAULT '{}',
	raw_hash          TEXT NOT NULL,
	UNIQUE (source, source_ref, extractor, raw_hash)
);
CREATE INDEX g_observation_ref_idx ON g_observation(source, source_ref);

CREATE TABLE g_claim (
	id         INTEGER PRIMARY KEY,
	subject    INTEGER NOT NULL REFERENCES g_entity(id) ON DELETE CASCADE,
	predicate  TEXT NOT NULL,
	object     INTEGER REFERENCES g_entity(id) ON DELETE SET NULL,
	value      TEXT NOT NULL DEFAULT '{}',
	qualifiers TEXT NOT NULL DEFAULT '{}',
	valid_from INTEGER,
	valid_to   INTEGER,
	method     TEXT NOT NULL,
	confidence REAL NOT NULL DEFAULT 1,
	status     TEXT NOT NULL DEFAULT 'active',
	created_ts INTEGER NOT NULL
);
CREATE INDEX g_claim_subject_idx ON g_claim(subject, predicate);
CREATE INDEX g_claim_predicate_idx ON g_claim(predicate, status);

CREATE TABLE g_claim_evidence (
	claim_id       INTEGER NOT NULL REFERENCES g_claim(id) ON DELETE CASCADE,
	observation_id INTEGER NOT NULL REFERENCES g_observation(id) ON DELETE CASCADE,
	role           TEXT NOT NULL DEFAULT 'supports',
	PRIMARY KEY (claim_id, observation_id)
);
CREATE INDEX g_claim_evidence_obs_idx ON g_claim_evidence(observation_id);

CREATE TABLE g_claim_link (
	from_claim INTEGER NOT NULL REFERENCES g_claim(id) ON DELETE CASCADE,
	to_claim   INTEGER NOT NULL REFERENCES g_claim(id) ON DELETE CASCADE,
	kind       TEXT NOT NULL,
	PRIMARY KEY (from_claim, to_claim, kind)
);

CREATE TABLE g_user_op (
	op_id INTEGER PRIMARY KEY,
	ts    INTEGER NOT NULL,
	kind  TEXT NOT NULL,
	args  TEXT NOT NULL DEFAULT '{}'
);

CREATE TABLE g_signal (
	key        TEXT PRIMARY KEY,
	kind       TEXT NOT NULL,
	subject    TEXT NOT NULL DEFAULT '',
	state      TEXT NOT NULL,
	until_ts   INTEGER NOT NULL DEFAULT 0,
	ref_ts     INTEGER NOT NULL DEFAULT 0,
	updated_ts INTEGER NOT NULL
);
`,
	// v2: exact addresses (graph.md "Exact addresses"): one lookup result per distinct address,
	// keyed by the SHA-256 of its normalised text.
	`
CREATE TABLE g_geocode (
	key   TEXT PRIMARY KEY,
	found INTEGER NOT NULL,
	lat   REAL NOT NULL DEFAULT 0,
	lon   REAL NOT NULL DEFAULT 0,
	ts    INTEGER NOT NULL
);
`,
	// v3: viewed locally, by provider story key and original expiry.
	`
CREATE TABLE g_story_viewed (
	key        TEXT PRIMARY KEY,
	expires_ts INTEGER NOT NULL
);
`,
}

func upgrade(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS g_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return err
	}
	cur, err := metaGet(ctx, db, "version")
	if err != nil {
		return err
	}
	version, _ := strconv.Atoi(cur)
	for v := version; v < len(upgrades); v++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, upgrades[v]); err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO g_meta (key, value) VALUES ('version', ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, strconv.Itoa(v+1)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
