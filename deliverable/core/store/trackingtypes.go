package store

import (
	"context"

	trk "most/core/tracking"
)

// TrackingTypesByConversation maps each tracking chat to its type (tracking.TypeOf of its kind, or
// "trips" for a trip chat), for the rail's Deliveries and Travel groups (views.md "Channel rail").
func (s *Store) TrackingTypesByConversation(ctx context.Context) (map[int64]string, error) {
	out := map[int64]string{}
	rows, err := s.DB.QueryContext(ctx, `SELECT conversation_id, kind, status FROM most_tracking`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var kind, status string
		if err = rows.Scan(&id, &kind, &status); err != nil {
			rows.Close()
			return nil, err
		}
		out[id] = trk.TypeOfStatus(kind, status)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// Facebook Marketplace chats are Shopping's Marketplace with Kijiji's and Craigslist's listings.
	mrows, err := s.DB.QueryContext(ctx, `SELECT id FROM most_conversation WHERE thread_kind = 'marketplace'`)
	if err != nil {
		return nil, err
	}
	for mrows.Next() {
		var id int64
		if mrows.Scan(&id) == nil {
			out[id] = trk.TypeMarketplace
		}
	}
	mrows.Close()
	rows, err = s.DB.QueryContext(ctx, `SELECT DISTINCT trip_conversation_id FROM most_tracking_trip`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = trk.TypeTrips
	}
	return out, rows.Err()
}
