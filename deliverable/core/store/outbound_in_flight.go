package store

import "context"

// OutboundInFlight counts sends whose outcome a restart would make uncertain (apps.md "Direct
// Android updates"): own items this process is still sending or retrying (posted, or last attempted,
// at or after sinceMs, the process start), and Blast routes and scheduled sends being dispatched now.
// Queued, waiting, sent, failed and uncertain rows are settled or durable and do not count, so a long
// throttled Blast queue never holds an update back. An older pending item belongs to a process that
// is gone; startup recovery has already marked the ones it can as uncertain.
func (s *Store) OutboundInFlight(ctx context.Context, sinceMs int64) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM most_item i WHERE i.from_me = 1 AND i.send_status IN ('pending', 'retrying')
			AND (i.ts >= ?1 OR EXISTS (SELECT 1 FROM most_chat_send cs WHERE cs.item_id = i.id AND cs.attempt_ts >= ?1))) +
		(SELECT COUNT(*) FROM most_blast_recipient WHERE status = 'sending') +
		(SELECT COUNT(*) FROM most_scheduled_send WHERE status = 'sending')`, sinceMs).Scan(&n)
	return n, err
}
