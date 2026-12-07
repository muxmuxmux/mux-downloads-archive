package tracking

import (
	"context"
	"testing"
)

// TestBackfillNotDoneWithoutCursor: a backfill whose cursor cannot be saved does not count as done,
// so the next run reads the window again instead of leaving new items unread.
func TestBackfillNotDoneWithoutCursor(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.st.DB.ExecContext(ctx, `CREATE TRIGGER fail_cursor BEFORE INSERT ON most_source_state
		WHEN NEW.key = 'cursor' BEGIN SELECT RAISE(ABORT, 'cursor write failed'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.e.Backfill(ctx); err == nil {
		t.Fatal("backfill succeeded without saving its cursor")
	}
	if v, _ := f.st.SourceState(ctx, AccountID, "backfill"); v != "" {
		t.Fatalf("backfill marked done as %q without a cursor", v)
	}
	if _, err := f.st.DB.ExecContext(ctx, `DROP TRIGGER fail_cursor`); err != nil {
		t.Fatal(err)
	}
	f.live()
	if v, _ := f.st.SourceState(ctx, AccountID, "cursor"); v == "" {
		t.Fatal("cursor not saved after a successful backfill")
	}
	if v, _ := f.st.SourceState(ctx, AccountID, "backfill"); v != backfillVersion {
		t.Fatalf("backfill state %q", v)
	}
}
