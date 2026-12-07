package calllog

import (
	"context"
	"fmt"
	"testing"
	"time"

	"most/core/people"
)

func TestDiscoveryCallEvidenceFromRetainedAndroidRows(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	now := time.UnixMilli(1_800_000_000_000)
	o := Options{Store: s, Region: "CA", Now: func() time.Time { return now }}
	e := people.NewEngine(s)

	type testCase struct {
		name  string
		calls []Call
		want  bool
	}
	cases := []testCase{
		{"unanswered", []Call{{Type: TypeMissed}, {Type: TypeRejected}, {Type: TypeBlocked}}, true},
		{"one short answer with missed", []Call{{Type: TypeIncoming, Duration: 14}, {Type: TypeMissed}}, true},
		{"answered at threshold", []Call{{Type: TypeIncoming, Duration: 15}}, false},
		{"repeated short answers", []Call{{Type: TypeIncoming, Duration: 1}, {Type: TypeIncoming, Duration: 4}}, false},
		{"callback without answer", []Call{{Type: TypeMissed}, {Type: TypeOutgoing}}, false},
		{"answered elsewhere", []Call{{Type: TypeExternal, Duration: 7}}, false},
		{"ambiguous duration", []Call{{Type: TypeIncoming}}, false},
		{"unknown type", []Call{{Type: 99, Duration: 6}}, false},
		{"group", []Call{{Type: TypeMissed, Features: 512}}, false},
	}
	var all []Call
	for i, tc := range cases {
		for _, call := range tc.calls {
			call.ID, call.Number, call.Presentation = int64(len(all)+1), fmt.Sprintf("+161355501%02d", i), 1
			call.Date, call.Name = now.Add(-time.Hour).UnixMilli(), "Caller"
			all = append(all, call)
		}
	}
	sync := func(rows []Call, full bool) {
		t.Helper()
		if _, err := Sync(ctx, o, rows, full); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Recompute(ctx); err != nil {
			t.Fatal(err)
		}
	}
	hidden := func(at time.Time) map[int64][]string {
		t.Helper()
		got, err := s.DiscoveryCandidates(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// A full sync from an older importer remains visible. The next annotated full sync changes
	// evidence only and can reuse the same row IDs.
	sync(all, true)
	if got := hidden(now); len(got) != 0 {
		t.Fatal("old call rows should remain visible")
	}
	o.EvidenceThrough = now.UnixMilli()
	sync(all, true)
	got := hidden(now)
	for i, tc := range cases {
		var id int64
		if err := s.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi
			JOIN most_identity i ON i.id = pi.identity_id WHERE i.network = ? AND i.native_id = ?`,
			Network, fmt.Sprintf("+161355501%02d", i)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if (len(got[id]) > 0) != tc.want {
			t.Errorf("%s: excluded = %v, want %v", tc.name, len(got[id]) > 0, tc.want)
		}
	}
	var p int64
	if err := s.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi
		JOIN most_identity i ON i.id = pi.identity_id WHERE i.network = ? AND i.native_id = ?`, Network, all[0].Number).Scan(&p); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDiscoveryPreference(ctx, p, true); err != nil {
		t.Fatal(err)
	}
	if pref, err := s.DiscoveryPreference(ctx, p); err != nil || !pref.HasPhone || !pref.AlwaysShow || len(hidden(now)[p]) != 0 {
		t.Fatalf("always show preference: %+v, %v", pref, err)
	}
	if err := s.SetDiscoveryPreference(ctx, p, false); err != nil || len(hidden(now)[p]) == 0 {
		t.Fatalf("automatic visibility: %v", err)
	}
	completed := all[0]
	completed.Type, completed.Duration = TypeIncoming, 15
	sync([]Call{completed}, false)
	if len(hidden(now)[p]) != 0 {
		t.Fatal("updated call evidence did not restore the person")
	}
	if len(hidden(now.Add(9*24*time.Hour))) != 0 {
		t.Fatal("stale coverage must fail open")
	}
	if err := SetState(ctx, s, "ACCESS_OFF", ""); err != nil || len(hidden(now)) != 0 {
		t.Fatalf("revoked access must fail open: %v", err)
	}
}
