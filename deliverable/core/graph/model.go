package graph

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// Entity types (graph.md "Entities").
const (
	EntityIdentity = "identity"
	EntityOrg      = "org"
)

// Claim methods and statuses (graph.md "The knowledge model").
const (
	MethodStated   = "stated"
	MethodObserved = "observed"
	MethodInferred = "inferred"

	StatusActive     = "active"
	StatusSuperseded = "superseded"
	StatusRetracted  = "retracted"
	StatusRejected   = "rejected"
)

// execer is a *sql.DB or *sql.Tx.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// ensureEntity returns the entity of a type and key, creating it.
func ensureEntity(ctx context.Context, db execer, typ, key, label string) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `SELECT id FROM g_entity WHERE type = ? AND key = ?`, typ, key).Scan(&id)
	if err == nil {
		if label != "" {
			_, err = db.ExecContext(ctx, `UPDATE g_entity SET label = ? WHERE id = ? AND label <> ?`, label, id, label)
		}
		return id, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	res, err := db.ExecContext(ctx, `INSERT INTO g_entity (type, key, label) VALUES (?, ?, ?)`, typ, key, label)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Observation is one sighting by one source (graph.md "The knowledge model").
type Observation struct {
	Source           string
	AccountID        string
	SourceRef        string
	PointerURL       string
	Handling         string
	ObservedTS       int64
	Extractor        string
	ExtractorVersion int
	Raw              any
}

// addObservation stores an observation unless the same one exists; it returns its ID and whether
// it is new.
func addObservation(ctx context.Context, db execer, o *Observation) (int64, bool, error) {
	raw, err := json.Marshal(o.Raw)
	if err != nil {
		return 0, false, err
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:16])
	var id int64
	err = db.QueryRowContext(ctx, `SELECT id FROM g_observation WHERE source = ? AND source_ref = ? AND extractor = ? AND raw_hash = ?`,
		o.Source, o.SourceRef, o.Extractor, hash).Scan(&id)
	if err == nil {
		return id, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	handling := o.Handling
	if handling == "" {
		handling = "ingest"
	}
	res, err := db.ExecContext(ctx, `INSERT INTO g_observation (source, account_id, source_ref, pointer_url, handling,
		observed_ts, extractor, extractor_version, raw, raw_hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		o.Source, o.AccountID, o.SourceRef, o.PointerURL, handling, o.ObservedTS, o.Extractor, o.ExtractorVersion, string(raw), hash)
	if err != nil {
		return 0, false, err
	}
	id, err = res.LastInsertId()
	return id, true, err
}

// newClaim is a claim an extractor derives from one observation.
type newClaim struct {
	Predicate  string
	Object     int64 // 0 for none
	Value      map[string]any
	Qualifiers map[string]any
	Method     string
	Confidence float64
}

func (c *newClaim) valueJSON() string      { return jsonString(c.Value) }
func (c *newClaim) qualifiersJSON() string { return jsonString(c.Qualifiers) }

func jsonString(v map[string]any) string {
	if len(v) == 0 {
		return "{}"
	}
	b, _ := json.Marshal(v) // map keys are sorted, so equal values give equal text
	return string(b)
}

type claimRow struct {
	id         int64
	object     int64
	value      string
	qualifiers string
}

// reconcileClaims makes the active claims a source_ref supports for a subject match the claims
// derived from its newest observation (graph.md "Claims change, never overwrite"): an unchanged
// claim gains the observation as evidence, a changed single-valued one is superseded and linked,
// and a claim the source no longer makes is retracted.
func reconcileClaims(ctx context.Context, db execer, subject int64, source, sourceRef string, obsID int64, derived []newClaim, nowMS int64) (bool, error) {
	changed := false
	// The claims this source_ref currently supports, per predicate.
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT c.id, c.predicate, COALESCE(c.object, 0), c.value, c.qualifiers
		FROM g_claim c JOIN g_claim_evidence e ON e.claim_id = c.id JOIN g_observation o ON o.id = e.observation_id
		WHERE c.subject = ? AND c.status = ? AND o.source = ? AND o.source_ref = ?`, subject, StatusActive, source, sourceRef)
	if err != nil {
		return false, err
	}
	current := map[string][]claimRow{}
	for rows.Next() {
		var r claimRow
		var pred string
		if err = rows.Scan(&r.id, &pred, &r.object, &r.value, &r.qualifiers); err != nil {
			rows.Close()
			return false, err
		}
		current[pred] = append(current[pred], r)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, err
	}
	matched := map[int64]bool{}
	newByPred := map[string][]int64{}
	for i := range derived {
		d := &derived[i]
		var hit int64
		for _, r := range current[d.Predicate] {
			if !matched[r.id] && r.object == d.Object && r.value == d.valueJSON() && r.qualifiers == d.qualifiersJSON() {
				hit = r.id
				break
			}
		}
		if hit != 0 {
			matched[hit] = true
			if _, err = db.ExecContext(ctx, `INSERT OR IGNORE INTO g_claim_evidence (claim_id, observation_id, role) VALUES (?, ?, 'supports')`, hit, obsID); err != nil {
				return false, err
			}
			continue
		}
		var object any
		if d.Object != 0 {
			object = d.Object
		}
		conf := d.Confidence
		if conf == 0 {
			conf = 1
		}
		res, err := db.ExecContext(ctx, `INSERT INTO g_claim (subject, predicate, object, value, qualifiers, method, confidence, status, created_ts)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, subject, d.Predicate, object, d.valueJSON(), d.qualifiersJSON(), d.Method, conf, StatusActive, nowMS)
		if err != nil {
			return false, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return false, err
		}
		if _, err = db.ExecContext(ctx, `INSERT INTO g_claim_evidence (claim_id, observation_id, role) VALUES (?, ?, 'supports')`, id, obsID); err != nil {
			return false, err
		}
		newByPred[d.Predicate] = append(newByPred[d.Predicate], id)
		changed = true
	}
	for pred, list := range current {
		p := predicateByID(pred)
		for _, r := range list {
			if matched[r.id] {
				continue
			}
			status := StatusRetracted
			if succ := newByPred[pred]; len(succ) > 0 && (p == nil || !p.Many) {
				status = StatusSuperseded
				if _, err = db.ExecContext(ctx, `INSERT OR IGNORE INTO g_claim_link (from_claim, to_claim, kind) VALUES (?, ?, 'supersedes')`, succ[0], r.id); err != nil {
					return false, err
				}
			}
			if _, err = db.ExecContext(ctx, `UPDATE g_claim SET status = ?, valid_to = ? WHERE id = ?`, status, nowMS, r.id); err != nil {
				return false, err
			}
			changed = true
		}
	}
	return changed, nil
}

// deleteObservations deletes observations, then every claim left with no supporting observation
// (graph.md: no orphan knowledge).
func deleteObservations(ctx context.Context, db execer, where string, args ...any) (int64, error) {
	res, err := db.ExecContext(ctx, `DELETE FROM g_observation WHERE `+where, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return 0, nil
	}
	if _, err = db.ExecContext(ctx, `DELETE FROM g_claim WHERE NOT EXISTS (SELECT 1 FROM g_claim_evidence e WHERE e.claim_id = g_claim.id)`); err != nil {
		return n, err
	}
	// Entities nothing points to any more (an org no claim names).
	_, err = db.ExecContext(ctx, `DELETE FROM g_entity WHERE NOT EXISTS (SELECT 1 FROM g_claim c WHERE c.subject = g_entity.id OR c.object = g_entity.id)`)
	return n, err
}

// Forget deletes everything learned from a source (graph.md "Sources"): its observations, the
// claims they supported, and the states of its cards.
func (g *Graph) Forget(ctx context.Context, source string) error {
	src := sourceByID(source)
	if src == nil {
		return errUnknown("source", source)
	}
	db, err := g.conn(false)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = deleteObservations(ctx, tx, `source = ?`, source); err != nil {
		return err
	}
	for _, k := range SignalKinds {
		if k.Source == source {
			if _, err = tx.ExecContext(ctx, `DELETE FROM g_signal WHERE kind = ?`, k.ID); err != nil {
				return err
			}
		}
	}
	// A scanning source reads its items again from the start next time it runs.
	if _, err = tx.ExecContext(ctx, `DELETE FROM g_meta WHERE key = ? OR key LIKE ?`, "scan/"+source, "wish/"+source+"/%"); err != nil {
		return err
	}
	if source == SourceNearby {
		if _, err = tx.ExecContext(ctx, `DELETE FROM g_meta WHERE key = 'nearby/city'`); err != nil {
			return err
		}
	}
	if source == SourceGeocode {
		if err = clearGeocodes(ctx, tx); err != nil {
			return err
		}
	}
	if source == SourceHistory {
		if _, err = tx.ExecContext(ctx, `DELETE FROM g_meta WHERE key LIKE 'reconnect/%'`); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	g.dropRhythm()
	g.gen.Add(1)
	return nil
}

// dropStaleExtractions deletes observations made by an older version of an extractor, so the
// source's items are read again by the current one (graph.md "The knowledge model").
func (g *Graph) dropStaleExtractions(ctx context.Context) {
	if g.db == nil {
		return
	}
	_, _ = deleteObservations(ctx, g.db, `extractor = ? AND extractor_version < ?`, cardExtractor, cardExtractorVersion)
}
