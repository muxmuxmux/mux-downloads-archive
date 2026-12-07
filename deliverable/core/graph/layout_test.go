package graph

import (
	"encoding/base64"
	"fmt"
	"testing"
)

func TestGraphLayoutSurvivesRestartAndFollowsGraphState(t *testing.T) {
	f := newFixture(t)
	f.on()
	positions := base64.StdEncoding.EncodeToString([]byte{0, 0, 128, 63, 0, 0, 0, 64})
	key := func(i int) string { return fmt.Sprintf("%064x", i) }
	for i := 0; i <= layoutEntries; i++ {
		if err := f.g.SaveLayout(f.ctx, key(i), positions); err != nil {
			t.Fatal(err)
		}
	}
	f.g.Close()
	reopened, err := New(f.dir, f.st.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	check := func(i int, want string) {
		t.Helper()
		if value, err := reopened.Layout(f.ctx, key(i)); err != nil || value != want {
			t.Fatalf("layout %d = %q, %v; want %q", i, value, err, want)
		}
	}
	check(0, "") // the oldest snapshot was evicted
	check(layoutEntries, positions)
	if err = reopened.SetState(f.ctx, StatePaused); err != nil {
		t.Fatal(err)
	}
	check(layoutEntries, "")
	if err = reopened.SetState(f.ctx, StateOn); err != nil {
		t.Fatal(err)
	}
	check(layoutEntries, positions)
	if err = reopened.SetState(f.ctx, StateOff); err != nil {
		t.Fatal(err)
	}
	if err = reopened.SetState(f.ctx, StateOn); err != nil {
		t.Fatal(err)
	}
	check(layoutEntries, "")
}

func TestGraphLayoutIgnoresMalformedPreference(t *testing.T) {
	f := newFixture(t)
	f.on()
	db, err := f.g.conn(true)
	if err != nil {
		t.Fatal(err)
	}
	if err = metaSet(f.ctx, db, layoutPreference, "obsolete-value"); err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("%064x", 1)
	if value, err := f.g.Layout(f.ctx, key); value != "" || err != nil {
		t.Fatalf("malformed snapshot = %q, %v", value, err)
	}
	if err := f.g.SaveLayout(f.ctx, key, "malformed"); err == nil {
		t.Fatal("invalid coordinate payload accepted")
	}
	value := base64.StdEncoding.EncodeToString(make([]byte, 8))
	if err := f.g.SaveLayout(f.ctx, key, value); err != nil {
		t.Fatal(err)
	}
	if got, err := f.g.Layout(f.ctx, key); got != value || err != nil {
		t.Fatalf("rewritten snapshot = %q, %v", got, err)
	}
}
