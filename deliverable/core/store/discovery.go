package store

import (
	"context"
	"time"
)

const (
	PhoneHistoryNetwork = "androidcalllog"
	PhoneHistoryAccount = PhoneHistoryNetwork + ":device"
	CallDiscoveryFull   = "discovery_full"
	// One weekly full sync, with a day for the device to catch up.
	callDiscoveryMaxAge = 8 * 24 * time.Hour
)

// DiscoveryCandidates returns the current non-reciprocal callers, before Graph's stars are
// applied. The returned identity anchors allow the caller to apply that protection in bulk.
func (s *Store) DiscoveryCandidates(ctx context.Context, now time.Time) (map[int64][]string, error) {
	rows, err := s.DB.QueryContext(ctx, `
		WITH ready AS MATERIALIZED (
			SELECT a.id FROM most_account a JOIN most_source_state ss ON ss.account_id = a.id
			WHERE a.id = ? AND a.state = 'CONNECTED' AND ss.key = ?
				AND CAST(ss.value AS INTEGER) BETWEEN ? AND ?
		),
		phones AS MATERIALIZED (
			SELECT i.id AS identity_id, i.native_id AS number, pi.person_id, c.id AS call_conv
			FROM ready a JOIN most_conversation c ON c.account_id = a.id
			JOIN most_conversation_identity ci ON ci.conversation_id = c.id
			JOIN most_identity i ON i.id = ci.identity_id AND i.network = ?
			JOIN most_person_identity pi ON pi.identity_id = i.id
			JOIN most_person p ON p.id = pi.person_id AND p.is_self = 0
		),
		calls AS (
			SELECT ph.person_id,
				ph.number LIKE '+%' AND EXISTS (
					SELECT 1 FROM most_identity_key k WHERE k.identity_id = ph.identity_id AND k.type = 'phone' AND k.value = ph.number
				) AS identified,
				json_extract(it.payload, '$."most.call_android_type"') AS call_type,
				json_extract(it.payload, '$."most.call_android_presentation"') AS presentation,
				json_extract(it.payload, '$."most.call_android_duration"') AS seconds,
				json_extract(it.payload, '$."most.call_android_group"') AS is_group
			FROM phones ph JOIN most_item it ON it.conversation_id = ph.call_conv
			WHERE it.kind = 'call' AND it.relation_type = ''
		),
		weak AS MATERIALIZED (
			SELECT person_id FROM calls GROUP BY person_id
			HAVING SUM(CASE WHEN identified AND presentation = 1 AND is_group = 0 AND
				(call_type IN (3, 5, 6) OR (call_type = 1 AND seconds BETWEEN 1 AND 14))
				THEN 0 ELSE 1 END) = 0
				AND SUM(CASE WHEN call_type = 1 THEN 1 ELSE 0 END) <= 1
		),
		members AS MATERIALIZED (
			SELECT w.person_id, pi.identity_id, pi.source, i.network, i.native_id
			FROM weak w JOIN most_person_identity pi ON pi.person_id = w.person_id
			JOIN most_identity i ON i.id = pi.identity_id
		),
		direct AS MATERIALIZED (
			SELECT DISTINCT m.person_id, c.id, c.account_id
			FROM members m JOIN most_conversation_identity ci ON ci.identity_id = m.identity_id
			JOIN most_conversation c ON c.id = ci.conversation_id AND c.kind = 'dm'
			WHERE c.account_id <> ?
			UNION
			SELECT w.person_id, c.id, c.account_id
			FROM weak w JOIN most_conversation c ON c.thread_person_id = w.person_id AND c.kind = 'dm'
			WHERE c.account_id <> ?
		),
		mail AS MATERIALIZED (
			SELECT m.person_id, it.account_id, it.from_me, ii.role
			FROM members m JOIN most_item_identity ii ON ii.identity_id = m.identity_id
			JOIN most_item it ON it.id = ii.item_id AND it.kind = 'email' AND it.relation_type = ''
		),
		protected AS MATERIALIZED (
			SELECT m.person_id FROM members m WHERE m.source = 'manual'
			UNION
			-- A pre-existing contact link without matching keys is uncertain. Leave the
			-- combined person visible, independently of the caller's cached name.
			SELECT m.person_id FROM members m WHERE m.source = 'contacts'
			UNION
			SELECT ph.person_id FROM phones ph JOIN most_discovery_always_show pin ON pin.number = ph.number
			UNION
			SELECT m.person_id
			FROM members m JOIN most_identity_key card ON card.identity_id = m.identity_id AND card.type IN ('phone', 'email')
			JOIN most_identity_key match ON match.type = card.type AND match.value = card.value
			JOIN members other ON other.person_id = m.person_id AND other.identity_id = match.identity_id
			WHERE m.network IN ('androidcontacts', 'maccontacts', 'qrcontacts')
				AND other.network NOT IN ('androidcontacts', 'maccontacts', 'qrcontacts')
			UNION
			SELECT d.person_id FROM direct d LEFT JOIN most_account a ON a.id = d.account_id
			WHERE COALESCE(a.state, '') <> 'CONNECTED' OR EXISTS (
				SELECT 1 FROM most_item it WHERE it.conversation_id = d.id AND it.relation_type = ''
					AND (it.from_me AND it.kind IN ('message', 'call') OR it.kind = 'call' AND
						(COALESCE(json_extract(it.payload, '$."most.call_state"'), '') NOT IN ('missed', 'rejected', 'blocked')
						 OR COALESCE(json_extract(it.payload, '$."most.call_direction"'), '') = 'outgoing'))
			)
			UNION
			SELECT m.person_id FROM mail m LEFT JOIN most_account a ON a.id = m.account_id
			WHERE COALESCE(a.state, '') <> 'CONNECTED' OR (m.from_me AND m.role IN ('to', 'cc', 'bcc'))
			UNION
			SELECT m.person_id FROM members m
			JOIN most_item_identity ii ON ii.identity_id = m.identity_id AND ii.role = 'from'
			JOIN most_item origin ON origin.id = ii.item_id AND origin.from_me = 0 AND origin.kind = 'message'
			JOIN most_conversation c ON c.id = origin.conversation_id AND c.kind = 'group'
			WHERE EXISTS (
				SELECT 1 FROM most_item sent WHERE sent.conversation_id = c.id AND sent.kind = 'message'
					AND sent.from_me AND sent.relation_type = '' AND sent.ts >= origin.ts
					AND json_extract(sent.payload, '$."m.relates_to"."m.in_reply_to".event_id') = origin.native_id
					AND COALESCE(json_extract(sent.payload, '$."m.relates_to".is_falling_back'), 0) = 0
			)
		)
		SELECT person_id, network, native_id FROM members m
		WHERE m.person_id NOT IN (SELECT person_id FROM protected)`,
		PhoneHistoryAccount, CallDiscoveryFull, now.Add(-callDiscoveryMaxAge).UnixMilli(), now.UnixMilli(),
		PhoneHistoryNetwork, PhoneHistoryAccount, PhoneHistoryAccount)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]string{}
	for rows.Next() {
		var person int64
		var network, native string
		if err := rows.Scan(&person, &network, &native); err != nil {
			return nil, err
		}
		out[person] = append(out[person], network+"/"+native)
	}
	return out, rows.Err()
}

const discoveryNumbers = `SELECT i.native_id FROM most_person_identity pi
	JOIN most_identity i ON i.id = pi.identity_id AND i.network = ? AND i.native_id LIKE '+%'
	JOIN most_identity_key k ON k.identity_id = i.id AND k.type = 'phone' AND k.value = i.native_id
	JOIN most_person p ON p.id = pi.person_id AND p.is_self = 0
	WHERE pi.person_id = ?`

// DiscoveryPreference is only present for a person with an identifiable phone-history number.
type DiscoveryPreference struct {
	HasPhone   bool `json:"has_phone"`
	AlwaysShow bool `json:"always_show"`
}

func (s *Store) DiscoveryPreference(ctx context.Context, personID int64) (DiscoveryPreference, error) {
	var pref DiscoveryPreference
	err := s.DB.QueryRowContext(ctx, `WITH numbers AS (`+discoveryNumbers+`)
		SELECT EXISTS(SELECT 1 FROM numbers),
			EXISTS(SELECT 1 FROM numbers n JOIN most_discovery_always_show pin ON pin.number = n.native_id)`,
		PhoneHistoryNetwork, personID).Scan(&pref.HasPhone, &pref.AlwaysShow)
	return pref, err
}

// SetDiscoveryPreference anchors the user's choice to the phone identities, including after a
// merge or split. The current people and the preference change are read/written by one statement.
func (s *Store) SetDiscoveryPreference(ctx context.Context, personID int64, alwaysShow bool) error {
	q := `DELETE FROM most_discovery_always_show WHERE number IN (` + discoveryNumbers + `)`
	if alwaysShow {
		q = `INSERT OR IGNORE INTO most_discovery_always_show (number) ` + discoveryNumbers
	}
	_, err := s.DB.ExecContext(ctx, q, PhoneHistoryNetwork, personID)
	return err
}
