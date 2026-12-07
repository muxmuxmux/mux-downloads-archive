package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Email signatures (email.md "Signatures", data-model.md "Email signatures"): per sender address,
// the hashes of the lines that ended their emails, their signatures' fingerprints and the fields
// read from them. Never any email text.

// SigField is one field read from a sender's signatures.
type SigField struct {
	Address string  `json:"address"`
	Type    string  `json:"type"`
	Value   string  `json:"value"`
	Label   string  `json:"label,omitempty"`
	Hash    string  `json:"-"`
	Base    float64 `json:"base"`
	// Count is the number of the sender's emails whose signature held it.
	Count   int   `json:"count"`
	FirstTS int64 `json:"first_ts"`
	LastTS  int64 `json:"last_ts"`
	// Lines is how many of the sender's emails ended with the line it came from.
	Lines int `json:"lines"`
	// State is the user's decision: "", "accepted" or "rejected".
	State string `json:"state,omitempty"`
}

// SigSender is what is kept of one sender.
type SigSender struct {
	Address    string  `json:"address"`
	Name       string  `json:"name"`
	Messages   int     `json:"messages"`
	Signed     int     `json:"signed"`
	Confidence float64 `json:"confidence"`
	LastTS     int64   `json:"last_ts"`
	// Prints is the number of emails with the sender's most frequent signature.
	Prints int `json:"prints"`
}

// SigLineCounts returns how many of a sender's emails ended with each line hash.
func (s *Store) SigLineCounts(ctx context.Context, address string) (map[string]int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT hash, count FROM most_signature_line WHERE address = ?`, address)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var h string
		var n int
		if err = rows.Scan(&h, &n); err != nil {
			return nil, err
		}
		out[h] = n
	}
	return out, rows.Err()
}

// maxSigLines bounds the line hashes kept per sender; the rarest and oldest go first.
const maxSigLines = 200

// SigMessage is what one read email adds to its sender.
type SigMessage struct {
	Address string
	Name    string
	TS      int64
	// Tail are the hashes of the email's last lines.
	Tail []string
	// Fingerprint and Confidence describe its signature; empty when it had none kept.
	Fingerprint string
	Confidence  float64
	Fields      []SigField
}

// RecordSigMessage adds one email's tail, signature and fields to its sender, in one transaction.
func (s *Store) RecordSigMessage(ctx context.Context, m *SigMessage) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	signed := 0
	if m.Fingerprint != "" {
		signed = 1
	}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO most_signature_sender (address, name, messages, signed, confidence, last_ts) VALUES (?, ?, 1, ?, ?, ?)
		ON CONFLICT (address) DO UPDATE SET messages = messages + 1, signed = signed + excluded.signed,
			name = CASE WHEN excluded.last_ts >= last_ts AND excluded.name <> '' THEN excluded.name ELSE name END,
			confidence = MAX(confidence, excluded.confidence), last_ts = MAX(last_ts, excluded.last_ts)`,
		m.Address, m.Name, signed, m.Confidence, m.TS); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, h := range m.Tail {
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		if _, err = tx.ExecContext(ctx, `
			INSERT INTO most_signature_line (address, hash, count, last_ts) VALUES (?, ?, 1, ?)
			ON CONFLICT (address, hash) DO UPDATE SET count = count + 1, last_ts = MAX(last_ts, excluded.last_ts)`,
			m.Address, h, m.TS); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `
		DELETE FROM most_signature_line WHERE address = ? AND hash IN (
			SELECT hash FROM most_signature_line WHERE address = ? ORDER BY count DESC, last_ts DESC LIMIT -1 OFFSET ?)`,
		m.Address, m.Address, maxSigLines); err != nil {
		return err
	}
	if m.Fingerprint != "" {
		if _, err = tx.ExecContext(ctx, `
			INSERT INTO most_signature_print (address, fingerprint, count, confidence, last_ts) VALUES (?, ?, 1, ?, ?)
			ON CONFLICT (address, fingerprint) DO UPDATE SET count = count + 1, confidence = MAX(confidence, excluded.confidence),
				last_ts = MAX(last_ts, excluded.last_ts)`, m.Address, m.Fingerprint, m.Confidence, m.TS); err != nil {
			return err
		}
	}
	done := map[string]bool{}
	for _, f := range m.Fields {
		k := f.Type + "\x00" + f.Value
		if done[k] {
			continue
		}
		done[k] = true
		if _, err = tx.ExecContext(ctx, `
			INSERT INTO most_signature_field (address, type, value, label, hash, base, count, first_ts, last_ts) VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT (address, type, value) DO UPDATE SET count = count + 1, base = MAX(base, excluded.base),
				label = CASE WHEN excluded.last_ts >= last_ts THEN excluded.label ELSE label END,
				hash = CASE WHEN excluded.last_ts >= last_ts THEN excluded.hash ELSE hash END,
				first_ts = MIN(first_ts, excluded.first_ts), last_ts = MAX(last_ts, excluded.last_ts)`,
			m.Address, f.Type, f.Value, f.Label, f.Hash, f.Base, m.TS, m.TS); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SigSenders returns the senders with a signature, or only the given addresses when any are named.
func (s *Store) SigSenders(ctx context.Context, addresses ...string) ([]*SigSender, error) {
	q := `SELECT s.address, s.name, s.messages, s.signed, s.confidence, s.last_ts,
		COALESCE((SELECT MAX(p.count) FROM most_signature_print p WHERE p.address = s.address), 0)
		FROM most_signature_sender s WHERE s.signed > 0`
	var args []any
	if len(addresses) > 0 {
		q += ` AND s.address IN (?` + strings.Repeat(",?", len(addresses)-1) + `)`
		for _, a := range addresses {
			args = append(args, a)
		}
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY s.address`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*SigSender
	for rows.Next() {
		var x SigSender
		if err = rows.Scan(&x.Address, &x.Name, &x.Messages, &x.Signed, &x.Confidence, &x.LastTS, &x.Prints); err != nil {
			return nil, err
		}
		out = append(out, &x)
	}
	return out, rows.Err()
}

// SigFields returns the fields of the given senders (every sender when none is named), with the
// line counts and the user's decisions.
func (s *Store) SigFields(ctx context.Context, addresses ...string) ([]*SigField, error) {
	q := `SELECT f.address, f.type, f.value, f.label, f.hash, f.base, f.count, f.first_ts, f.last_ts,
		COALESCE(l.count, 0), COALESCE(d.state, '')
		FROM most_signature_field f
		LEFT JOIN most_signature_line l ON l.address = f.address AND l.hash = f.hash
		LEFT JOIN most_signature_decision d ON d.address = f.address AND d.type = f.type AND d.value = f.value`
	var args []any
	if len(addresses) > 0 {
		q += ` WHERE f.address IN (?` + strings.Repeat(",?", len(addresses)-1) + `)`
		for _, a := range addresses {
			args = append(args, a)
		}
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY f.address, f.type, f.count DESC, f.last_ts DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*SigField
	for rows.Next() {
		var f SigField
		if err = rows.Scan(&f.Address, &f.Type, &f.Value, &f.Label, &f.Hash, &f.Base, &f.Count, &f.FirstTS, &f.LastTS, &f.Lines, &f.State); err != nil {
			return nil, err
		}
		out = append(out, &f)
	}
	return out, rows.Err()
}

// SetSigDecision records the user's decision on a sender's field: "accepted", "rejected", or ""
// to clear it. Decisions are user-curated state: they survive turning signatures off.
func (s *Store) SetSigDecision(ctx context.Context, address, typ, value, state string) error {
	if state == "" {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM most_signature_decision WHERE address = ? AND type = ? AND value = ?`, address, typ, value)
		return err
	}
	if state != "accepted" && state != "rejected" {
		return errors.New("unknown decision " + state)
	}
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_signature_decision (address, type, value, state, ts) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (address, type, value) DO UPDATE SET state = excluded.state, ts = excluded.ts`, address, typ, value, state, now())
	return err
}

// ClearSignatures deletes everything read from signatures; the user's decisions stay.
func (s *Store) ClearSignatures(ctx context.Context) error {
	for _, t := range []string{"most_signature_sender", "most_signature_print", "most_signature_line", "most_signature_field"} {
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM `+t); err != nil {
			return err
		}
	}
	return nil
}

// Corresponded reports whether the user ever sent an email to the address.
func (s *Store) Corresponded(ctx context.Context, address string) (bool, error) {
	var one int
	err := s.DB.QueryRowContext(ctx, `
		SELECT 1 FROM most_identity i JOIN most_item_identity ii ON ii.identity_id = i.id
		JOIN most_item it ON it.id = ii.item_id
		WHERE i.native_id = ? AND it.kind = 'email' AND it.from_me = 1 LIMIT 1`, address).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// SenderIsBulk reports whether the latest verdict-bearing email from the address was bulk mail.
func (s *Store) SenderIsBulk(ctx context.Context, address string) (bool, error) {
	var bulk bool
	err := s.DB.QueryRowContext(ctx, `SELECT bulk FROM most_sender_bulk WHERE address = ?`, strings.ToLower(address)).Scan(&bulk)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return bulk, err
}
