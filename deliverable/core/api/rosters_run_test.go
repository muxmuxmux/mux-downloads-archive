package api

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/directory"
	"most/core/store"
)

// A queued roster run lists every page, then reads one group per step, skips a group whose read
// fails, stops at a rate limit and resumes at the same group, and at the end of a full list marks a
// group it no longer lists as left.
func TestQueuedRosterRun(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3-fk-wal", filepath.Join(t.TempDir(), "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := store.New(db)
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	alice, _, err := s.EnsureIdentity(ctx, "slack", "T1-U2", "")
	if err != nil {
		t.Fatal(err)
	}
	c := &Core{Store: s, ctx: ctx, log: zerolog.Nop()}
	// An earlier run saw C0, which the account has since left.
	if err = s.ApplyRoster(ctx, store.RosterRead{AccountID: "slack:1", Now: 1, Groups: []store.RosterGroup{{NativeID: "C0", Size: 3, Complete: true, Members: []int64{alice}}}}); err != nil {
		t.Fatal(err)
	}
	pages := map[string]rosterListPage{
		"":   {Read: []rosterPending{{ID: "C1"}, {ID: "C2"}}, Groups: []store.RosterGroup{{NativeID: "C9", Size: 900}}, Next: "p2"},
		"p2": {Read: []rosterPending{{ID: "C3"}}, Done: true},
	}
	limited := true
	var reads []string
	q := &queuedRoster{c: c, accountID: "slack:1", job: "slack.channels", full: true, batch: 1,
		now:  func() time.Time { return time.UnixMilli(5000) },
		list: func(_ context.Context, cursor string) (rosterListPage, error) { return pages[cursor], nil },
		read: func(_ context.Context, gs []rosterPending) ([]store.RosterGroup, error) {
			id := gs[0].ID
			reads = append(reads, id)
			switch {
			case id == "C2":
				return nil, errors.New("channel_not_found")
			case id == "C3" && limited:
				limited = false
				return nil, &directory.RateLimitError{Wait: time.Minute}
			}
			return []store.RosterGroup{{NativeID: id, Size: 2, Complete: true, Members: []int64{alice}}}, nil
		}}
	cursor := ""
	steps := 0
	for {
		steps++
		if steps > 10 {
			t.Fatal("run did not end")
		}
		st, err := q.step(ctx, cursor)
		if err != nil {
			if !errors.Is(err, directory.ErrRateLimited) {
				t.Fatal(err)
			}
			continue // the scheduler retries the same cursor after the backoff
		}
		if st.Done {
			break
		}
		cursor = st.Next
	}
	if len(reads) != 4 || reads[0] != "C1" || reads[1] != "C2" || reads[2] != "C3" || reads[3] != "C3" {
		t.Fatalf("reads %v", reads)
	}
	ms, err := s.RosterMemberships(ctx, alice)
	if err != nil {
		t.Fatal(err)
	}
	left := map[string]int64{}
	for _, m := range ms {
		left[m.NativeID] = m.Left
	}
	if len(ms) != 3 || left["C0"] != 5000 || left["C1"] != 0 || left["C3"] != 0 {
		t.Fatalf("memberships %+v", ms)
	}
	var big int
	if err = db.QueryRow(`SELECT size FROM most_roster_group WHERE native_id = 'C9'`).Scan(&big); err != nil || big != 900 {
		t.Fatalf("large group %d %v", big, err)
	}
}
