package store

import (
	"context"
	"encoding/json"
	"strconv"
)

// blastCheckScope keeps the readiness-check backoff of reviewed recipients across restarts
// (outbound.md "Sending, status and retry").
const blastCheckScope = "blast_check_retry"

// BlastCheck is the transient readiness-check state of one reviewed recipient.
type BlastCheck struct {
	Failures int   `json:"failures"`
	FirstTS  int64 `json:"first_ts"`
	NextTS   int64 `json:"next_ts"`
}

// BlastChecks returns the saved readiness-check state by recipient ID.
func (s *Store) BlastChecks(ctx context.Context) (map[int64]BlastCheck, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT key, value FROM most_pref WHERE scope = ?`, blastCheckScope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]BlastCheck{}
	for rows.Next() {
		var key, raw string
		if err = rows.Scan(&key, &raw); err != nil {
			return nil, err
		}
		id, err := strconv.ParseInt(key, 10, 64)
		var c BlastCheck
		if err == nil && json.Unmarshal([]byte(raw), &c) == nil && c.Failures > 0 {
			out[id] = c
		}
	}
	return out, rows.Err()
}

// SetBlastCheck saves a recipient's readiness-check state.
func (s *Store) SetBlastCheck(ctx context.Context, recipientID int64, c BlastCheck) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return setPref(ctx, s.DB, blastCheckScope, strconv.FormatInt(recipientID, 10), string(raw))
}

// ClearBlastCheck forgets a recipient's readiness-check state.
func (s *Store) ClearBlastCheck(ctx context.Context, recipientID int64) error {
	return setPref(ctx, s.DB, blastCheckScope, strconv.FormatInt(recipientID, 10), "")
}
