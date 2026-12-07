package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// Live locations (location-sharing.md): a location message that keeps moving. The start is the
// bridged m.location item; each later position replaces one relation row (RelationLive) of that
// item, so only the newest point is stored.

// RelationLive marks the row that holds a live location's newest point.
const RelationLive = "live"

// LiveLocation is a live location's state as the app draws it.
type LiveLocation struct {
	Lat       float64 `json:"lat"`
	Lng       float64 `json:"lng"`
	UpdatedTS int64   `json:"updated_ts"`
	// UntilTS is when it ends, 0 when the network does not say.
	UntilTS int64 `json:"until_ts,omitempty"`
	Stopped bool  `json:"stopped,omitempty"`
	// Follows is whether most receives its updates; false where the connector bridges only the
	// start (WhatsApp, Messenger), and the card says where to follow it.
	Follows bool `json:"follows"`
}

// LiveMarker is the content key of a live location most sent itself.
const LiveMarker = "io.most.live"

// Markers the connectors put on the start of a live location (location-sharing.md "What each
// connector does").
const (
	telegramLiveNote = "Live Location"
	whatsAppLiveNote = "Live updates are only visible in the WhatsApp app."
	metaLiveNote     = "Live location sharing started"
)

// LiveOf reads a location item's payload as the start of a live location, or nil when it is a
// plain location. ts is the item's time, the start's last update.
func LiveOf(payload []byte, ts int64) *LiveLocation {
	if len(payload) == 0 || !bytes.Contains(payload, []byte("m.location")) {
		return nil
	}
	var c struct {
		MsgType string `json:"msgtype"`
		Body    string `json:"body"`
		GeoURI  string `json:"geo_uri"`
		MSC3488 *struct {
			Description string `json:"description"`
		} `json:"org.matrix.msc3488.location"`
		Most *LiveLocation `json:"io.most.live"`
	}
	if json.Unmarshal(payload, &c) != nil || c.MsgType != "m.location" {
		return nil
	}
	lat, lng, ok := ParseGeoURI(c.GeoURI)
	if !ok {
		return nil
	}
	l := &LiveLocation{Lat: lat, Lng: lng, UpdatedTS: ts}
	switch {
	case c.Most != nil:
		l.UntilTS, l.Follows = c.Most.UntilTS, true
	case c.MSC3488 != nil && strings.HasPrefix(c.MSC3488.Description, telegramLiveNote):
		l.Follows = true
	case strings.Contains(c.Body, whatsAppLiveNote), strings.HasPrefix(c.Body, metaLiveNote):
	default:
		return nil
	}
	return l
}

// ParseGeoURI reads "geo:48.1,17.1;u=35" (RFC 5870).
func ParseGeoURI(uri string) (lat, lng float64, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(uri), "geo:")
	if !found {
		return 0, 0, false
	}
	if i := strings.IndexAny(rest, ";?"); i >= 0 {
		rest = rest[:i]
	}
	parts := strings.Split(rest, ",")
	if len(parts) < 2 {
		return 0, 0, false
	}
	if err := json.Unmarshal([]byte(parts[0]), &lat); err != nil {
		return 0, 0, false
	}
	if err := json.Unmarshal([]byte(parts[1]), &lng); err != nil {
		return 0, 0, false
	}
	return lat, lng, lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180
}

// mergeLive applies a stored update to a live location.
func (l *LiveLocation) mergeLive(u *LiveLocation) {
	if u.UpdatedTS < l.UpdatedTS {
		return
	}
	if u.Lat != 0 || u.Lng != 0 {
		l.Lat, l.Lng = u.Lat, u.Lng
	}
	l.UpdatedTS = u.UpdatedTS
	if u.UntilTS != 0 {
		l.UntilTS = u.UntilTS
	}
	l.Stopped = l.Stopped || u.Stopped
	l.Follows = true
}

// ErrNotLive is returned for an update whose message is not a live location stored here.
var ErrNotLive = errors.New("not a live location")

// SetLiveLocation stores a live location's newest point for the item with native ID target,
// replacing the one before, and returns the item. A zero point keeps the last one (an update that
// only stops it or sets its end).
func (s *Store) SetLiveLocation(ctx context.Context, target string, u LiveLocation) (*Item, error) {
	it, err := s.ItemByNativeID(ctx, target)
	if err != nil {
		return nil, err
	} else if it == nil || it.RelationType != "" || LiveOf(it.Payload, it.TS) == nil {
		return nil, ErrNotLive
	}
	fields := map[string]any{"updated_ts": u.UpdatedTS, "follows": true}
	if u.Lat != 0 || u.Lng != 0 {
		fields["lat"], fields["lng"] = u.Lat, u.Lng
	}
	if u.UntilTS != 0 {
		fields["until_ts"] = u.UntilTS
	}
	if u.Stopped {
		fields["stopped"] = true
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO most_item (account_id, conversation_id, kind, native_id, event_type, from_me, ts,
			summary, payload, relates_to, relation_type)
		SELECT ?, ?, 'message', ?, 'm.room.message', ?, ?, '', ?, ?, ?
		WHERE NOT EXISTS (SELECT 1 FROM most_item d WHERE d.relates_to = ? AND d.conversation_id = ? AND `+confirmedRedaction+`)
		ON CONFLICT (native_id) DO UPDATE SET ts = excluded.ts,
			payload = json_patch(CAST(most_item.payload AS TEXT), excluded.payload)
		WHERE excluded.ts >= most_item.ts`,
		it.AccountID, it.ConversationID, "most.live:"+target, it.FromMe, u.UpdatedTS, string(payload), target, RelationLive, target, it.ConversationID)
	if err != nil {
		return nil, err
	}
	return it, nil
}

// LiveLocationStarts lists the live locations most follows that had a position since sinceTS,
// each with its newest point, for the Map.
func (s *Store) LiveLocationStarts(ctx context.Context, sinceTS int64) ([]*Item, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+itemCols+itemFrom+`
		WHERE it.relation_type = '' AND it.native_id IN (
			SELECT l.relates_to FROM most_item l WHERE l.relation_type = ? AND l.ts >= ?)
		ORDER BY it.ts DESC LIMIT 200`, RelationLive, sinceTS)
	if err != nil {
		return nil, err
	}
	items := []*Item{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		if it.Live != nil {
			items = append(items, it)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(items) == 0 {
		return items, err
	}
	return items, s.foldRelations(ctx, items)
}

// LatestLiveStartFrom is the newest live location start one identity sent in an account since
// sinceTS, or nil.
func (s *Store) LatestLiveStartFrom(ctx context.Context, accountID string, identityID, sinceTS int64) (*Item, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+itemCols+itemFrom+`
		WHERE it.account_id = ? AND it.sender_identity_id = ? AND it.relation_type = '' AND it.ts >= ?
			AND CAST(it.payload AS TEXT) LIKE '%m.location%'
		ORDER BY it.ts DESC LIMIT 20`, accountID, identityID, sinceTS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		if it.Live != nil {
			return it, nil
		}
	}
	return nil, rows.Err()
}

// PersonOfIdentity is the person an identity belongs to, with their name and picture; 0 when none.
func (s *Store) PersonOfIdentity(ctx context.Context, identityID int64) (id int64, name, avatar string, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT p.id, p.display_name, p.avatar FROM most_person_identity pi
		JOIN most_person p ON p.id = pi.person_id WHERE pi.identity_id = ? LIMIT 1`, identityID).Scan(&id, &name, &avatar)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", "", nil
	}
	return id, name, avatar, err
}
