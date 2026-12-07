package github

import (
	"context"
	"testing"
	"time"

	"most/core/sources/github/githubtest"
)

func TestStatusText(t *testing.T) {
	for _, c := range []struct {
		status *UserStatus
		want   string
	}{
		{nil, ""},
		{&UserStatus{Emoji: ":palm_tree:", EmojiHTML: `<div><g-emoji class="g-emoji" alias="palm_tree">🌴</g-emoji></div>`, Message: "On vacation"}, "🌴 On vacation"},
		{&UserStatus{Emoji: ":custom:", EmojiHTML: `<img src="https://example.com/custom.png" alt=":custom:">`, Message: "Focusing"}, ":custom: Focusing"},
		{&UserStatus{Message: "Travelling", IndicatesLimitedAvailability: true}, "Travelling · Busy"},
		{&UserStatus{IndicatesLimitedAvailability: true}, "Busy"},
		{&UserStatus{}, ""},
	} {
		if got := StatusText(c.status); got != c.want {
			t.Errorf("StatusText(%+v) = %q, want %q", c.status, got, c.want)
		}
	}
}

type aboutRow struct {
	body             string
	updated, expires int64
}

func (pf *peopleFixture) about(t *testing.T, login string) *aboutRow {
	t.Helper()
	var r aboutRow
	err := pf.s.DB.QueryRowContext(context.Background(), `SELECT b.body, b.updated_ts, b.expires_ts FROM most_profile_about b
		JOIN most_identity i ON i.id = b.identity_id WHERE b.account_id = ? AND i.network = 'github' AND i.native_id = ?`,
		pf.acc.ID(), login).Scan(&r.body, &r.updated, &r.expires)
	if err != nil {
		return nil
	}
	return &r
}

func (pf *peopleFixture) pronouns(t *testing.T, login string) string {
	t.Helper()
	var v string
	_ = pf.s.DB.QueryRowContext(context.Background(), `SELECT f.value FROM most_provider_fact f JOIN most_provider_stream p ON p.id = f.stream_id
		WHERE p.account_id = ? AND f.native_key = ? AND f.predicate = 'profile.pronouns'`, pf.acc.ID(), login).Scan(&v)
	return v
}

// github.md "Profiles and pictures": the people pass keeps each participant's status, with or
// without an expiry, as their GitHub status for the account, and pronouns as a fact; an empty
// status or pronouns clears them.
func TestPeoplePassStatusAndPronouns(t *testing.T) {
	ctx := context.Background()
	pf := newPeopleFixture(t)
	set := pf.now.Add(-2 * time.Hour).Truncate(time.Second)
	until := pf.now.Add(72 * time.Hour).Truncate(time.Second)
	profiles := pf.gh.People.Profiles
	profiles["bob"].Pronouns = "he/him"
	profiles["bob"].Status = &githubtest.Status{Emoji: ":palm_tree:", EmojiHTML: `<div><g-emoji class="g-emoji" alias="palm_tree">🌴</g-emoji></div>`,
		Message: "On vacation", ExpiresAt: until, UpdatedAt: set}
	profiles["carol"].Status = &githubtest.Status{Message: "Heads down", Busy: true, UpdatedAt: set}
	if err := pf.acc.PeoplePass(ctx); err != nil {
		t.Fatal(err)
	}
	bob := pf.about(t, "bob")
	if bob == nil || bob.body != "🌴 On vacation" || bob.updated != set.UnixMilli() || bob.expires != until.UnixMilli() {
		t.Fatalf("bob's status = %+v", bob)
	}
	carol := pf.about(t, "carol")
	if carol == nil || carol.body != "Heads down · Busy" || carol.expires != 0 {
		t.Fatalf("carol's status = %+v", carol)
	}
	// No status writes no row.
	if dave := pf.about(t, "dave"); dave != nil {
		t.Fatalf("dave without a status = %+v", dave)
	}
	if got := pf.pronouns(t, "bob"); got != "he/him" {
		t.Fatalf("bob's pronouns = %q", got)
	}
	if got := pf.pronouns(t, "carol"); got != "" {
		t.Fatalf("carol's pronouns = %q", got)
	}

	// The status shows as the contact's status detail while it lasts.
	res, err := pf.s.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Bob Example')`)
	if err != nil {
		t.Fatal(err)
	}
	person, _ := res.LastInsertId()
	if _, err = pf.s.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, pf.identity(t, "bob").ID); err != nil {
		t.Fatal(err)
	}
	fields, err := pf.s.ContactProviderFields(ctx, person, nil, true, pf.now)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, f := range fields {
		kinds[f.Kind] = f.Value
	}
	if kinds["profile.status"] != "🌴 On vacation" || kinds["profile.bio"] != "" || kinds["profile.pronouns"] != "he/him" {
		t.Fatalf("bob's provider fields = %v", kinds)
	}
	if fields, _ = pf.s.ContactProviderFields(ctx, person, nil, true, until.Add(time.Minute)); len(fields) != 1 || fields[0].Kind != "profile.pronouns" {
		t.Fatalf("after expiry: %+v", fields)
	}
	about, err := pf.s.ProfileAbout(ctx, person, 0, pf.now.UnixMilli())
	if err != nil || about.Text != "" {
		t.Fatalf("profile About = %+v %v", about, err)
	}

	// Cleared on GitHub: the next profile read clears both.
	profiles["bob"].Status, profiles["bob"].Pronouns = nil, ""
	pf.now = pf.now.Add(userEvery + time.Hour)
	if err := pf.acc.SyncPeopleNow(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pf.acc.PeoplePass(ctx); err != nil {
		t.Fatal(err)
	}
	if bob = pf.about(t, "bob"); bob == nil || bob.body != "" {
		t.Fatalf("bob's status after clearing = %+v", bob)
	}
	if got := pf.pronouns(t, "bob"); got != "" {
		t.Fatalf("bob's pronouns after clearing = %q", got)
	}
	if fields, _ = pf.s.ContactProviderFields(ctx, person, nil, true, pf.now); len(fields) != 0 {
		t.Fatalf("fields after clearing = %+v", fields)
	}
	// Carol's unchanged status keeps its GitHub update time.
	if carol = pf.about(t, "carol"); carol == nil || carol.body != "Heads down · Busy" || carol.updated != set.UnixMilli() {
		t.Fatalf("carol's status after a second read = %+v", carol)
	}
}
