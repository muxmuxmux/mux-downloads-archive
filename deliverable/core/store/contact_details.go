package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// ContactDetailValue is one typed value supplied by an address book or added in Most.
type ContactDetailValue struct {
	Kind       string `json:"kind"`
	Label      string `json:"label,omitempty"`
	Value      string `json:"value"`
	Normalized string `json:"normalized,omitempty"`
	// Replaces names the exact assertion corrected by a local edit.
	Replaces      string `json:"replaces,omitempty"`
	SourceAccount string `json:"source_account,omitempty"`
}

const DeviceContactDetailsField = "contact_details"
const contactDetailKey = "contact_detail:"

type LocalContactDetail struct {
	ContactDetailValue
	ID         string
	IdentityID int64
}

func (s *Store) LocalContactDetails(ctx context.Context, personID int64) ([]LocalContactDetail, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT p.key, p.value, i.id
		FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
		JOIN most_pref p ON p.scope = 'person:' || i.network || '/' || i.native_id
		WHERE pi.person_id = ? AND p.key GLOB 'contact_detail:*'
		AND (SELECT COUNT(*) FROM most_person_identity current WHERE current.identity_id = i.id) = 1
		ORDER BY p.updated_ts, p.key`, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LocalContactDetail
	for rows.Next() {
		var key, raw string
		var v LocalContactDetail
		if err := rows.Scan(&key, &raw, &v.IdentityID); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(raw), &v.ContactDetailValue) == nil && v.Value != "" {
			v.ID = key[len(contactDetailKey):]
			out = append(out, v)
		}
	}
	return out, rows.Err()
}

// SetLocalContactDetail addresses an exact detail on the identity it was saved with.
// The membership check and mutation use the same statement, including during regrouping.
func (s *Store) SetLocalContactDetail(ctx context.Context, personID, anchorID int64, detailID string,
	value *ContactDetailValue, create bool) error {
	const scope = `SELECT 'person:' || i.network || '/' || i.native_id AS detail_scope FROM most_identity i
		JOIN most_person_identity pi ON pi.identity_id = i.id WHERE i.id = ? AND pi.person_id = ?
		AND (SELECT COUNT(*) FROM most_person_identity current WHERE current.identity_id = i.id) = 1`
	key := contactDetailKey + detailID
	var res sql.Result
	var err error
	switch {
	case value == nil:
		res, err = s.DB.ExecContext(ctx, "DELETE FROM most_pref WHERE key = ? AND scope = ("+scope+")", key, anchorID, personID)
	default:
		raw, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			return marshalErr
		}
		if create {
			res, err = s.DB.ExecContext(ctx, `INSERT INTO most_pref(scope,key,value,updated_ts)
				SELECT detail_scope, ?, ?, ? FROM (`+scope+`) LIMIT 1`,
				key, string(raw), now(), anchorID, personID)
		} else {
			res, err = s.DB.ExecContext(ctx, "UPDATE most_pref SET value = ?, updated_ts = ? WHERE key = ? AND scope = ("+scope+")",
				string(raw), now(), key, anchorID, personID)
		}
	}
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("this detail or contact is no longer available")
	}
	return nil
}
