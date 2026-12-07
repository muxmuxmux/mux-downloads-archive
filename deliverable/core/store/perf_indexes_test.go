package store

import (
	"context"
	"strings"
	"testing"
)

// v55's indexes serve the queries that scanned a whole table (diagnostics.md, plan in
// mux-accountability/perf): the wake policy's per-account mute check, the hub's unread mentions,
// and recent stickers and type-only search.
func TestPerfIndexesServeTheirQueries(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	plan := func(query string, args ...any) string {
		t.Helper()
		rows, err := s.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var b strings.Builder
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			b.WriteString(detail + "\n")
		}
		return b.String()
	}
	for _, c := range []struct{ query, index string }{
		{`SELECT COUNT(*), COALESCE(SUM(CASE WHEN muted = 0 THEN 1 ELSE 0 END), 0) FROM most_conversation WHERE account_id = 'telegram:1'`,
			"most_conversation_account_idx"},
		{`SELECT c.id, c.unread_count, c.last_activity_ts FROM most_conversation c WHERE c.unread_count > 0`,
			"most_conversation_unread_idx"},
		{`SELECT it.id FROM most_item it WHERE it.relation_type = '' AND it.kind IN ('message','email') ORDER BY it.ts DESC, it.id DESC LIMIT 20`,
			"most_item_ts_idx"},
		{`SELECT MAX(x.id) FROM most_item x WHERE x.blob_ref <> '' AND x.relation_type = '' AND x.ts >= 5 GROUP BY x.blob_ref`,
			"most_item_ts_idx"},
	} {
		if p := plan(c.query); !strings.Contains(p, c.index) {
			t.Errorf("%s\nplan:\n%s", c.query, p)
		}
	}
	// The migration repeats safely.
	if err := s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
}
