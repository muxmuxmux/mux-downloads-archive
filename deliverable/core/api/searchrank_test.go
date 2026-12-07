package api

import (
	"strings"
	"testing"
)

// TestNameMatch: exact > prefix > word prefix > typo > substring, and nothing for no match.
func TestNameMatch(t *testing.T) {
	for _, c := range []struct {
		name, q string
		want    float64
	}{
		{"nadja ford", "nadja ford", matchExact},
		{"nadja ford", "nad", matchPrefix},
		{"nadja ford", "for", matchWordPrefix},
		{"nadja ford", "ford nad", matchWordPrefix},
		{"nadja ford", "nadia", matchTypo},       // one substitution
		{"nadja ford", "ndaja", matchTypo},       // a transposition
		{"bartholomew", "bartholmew", matchTypo}, // one deletion
		{"bartholomew", "brtholmew", matchTypo},  // two edits from 8 letters
		{"nadja ford", "nadi", matchTypo},        // a typo while still typing
		{"nadja ford", "adj", matchSubstring},
		{"nadja ford", "nzx", 0},
		{"ana", "anx", 0}, // typos need 4 letters
		{"nadja ford", "nadia smith", 0},
	} {
		if got := nameMatch(c.name, c.q); got != c.want {
			t.Errorf("nameMatch(%q, %q) = %v, want %v", c.name, c.q, got, c.want)
		}
	}
}

// fixture is a ranked result built from the scoring inputs, for ordering tests.
type fixture struct {
	label         string
	kind          string
	match, field  float64
	close, recent float64
	conv          int64
}

func rankFixtures(fs []fixture) []string {
	var rs []*ranked
	for _, f := range fs {
		rs = append(rs, &ranked{res: &RankedResult{Kind: f.kind, Reason: f.label, Score: score(f.kind, f.match, f.field, f.close, f.recent)}, conv: f.conv})
	}
	var out []string
	for _, r := range rankAll(rs, maxHubResults) {
		out = append(out, r.Reason)
	}
	return out
}

// TestRankingFixtures: the documented weights order a realistic mix (views.md "Ranking").
func TestRankingFixtures(t *testing.T) {
	now := int64(1_800_000_000_000)
	day := int64(24 * 3600 * 1000)
	friend := closeness(closenessIn{tierRank: 0, messages: 800, lastTS: now - 2*day, starred: true}, now)
	contact := closeness(closenessIn{tierRank: 1, lastTS: now - 400*day}, now)
	stranger := closeness(closenessIn{tierRank: 4}, now)
	directory := closeness(closenessIn{tierRank: 3}, now)
	if !(friend > contact && contact > directory && directory > stranger) {
		t.Fatalf("closeness %v %v %v %v", friend, contact, directory, stranger)
	}
	got := rankFixtures([]fixture{
		{label: "message from a friend today", kind: "message", match: matchTextWord, field: fieldText, close: friend, recent: 1, conv: 1},
		{label: "stranger exact name", kind: "person", match: matchExact, field: fieldName, close: stranger},
		{label: "friend exact name", kind: "person", match: matchExact, field: fieldName, close: friend},
		{label: "directory word prefix", kind: "person", match: matchWordPrefix, field: fieldName, close: directory},
		{label: "contact typo", kind: "person", match: matchTypo, field: fieldName, close: contact},
		{label: "friend lives there", kind: "person", match: matchExact, field: fieldGraph, close: friend},
		{label: "old file from a contact", kind: "file", match: matchTextPrefix, field: fieldText, close: contact, recent: 0.01, conv: 2},
		{label: "stranger substring", kind: "person", match: matchSubstring, field: fieldName, close: stranger},
	})
	want := []string{
		"friend exact name",
		"friend lives there",
		"stranger exact name",
		"directory word prefix",
		"contact typo",
		"message from a friend today",
		"stranger substring",
		"old file from a contact",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("order:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestRankingDiversity: one long thread does not flood the list; a second thread's weaker match
// comes before the long thread's sixth.
func TestRankingDiversity(t *testing.T) {
	var fs []fixture
	for i := 0; i < 20; i++ {
		fs = append(fs, fixture{label: "big", kind: "message", match: matchTextWord, field: fieldText, close: 0.8, recent: 1, conv: 1})
	}
	fs = append(fs, fixture{label: "other", kind: "message", match: matchTextPrefix, field: fieldText, close: 0.3, recent: 0.5, conv: 2})
	got := rankFixtures(fs)
	big := 0
	for _, g := range got {
		if g == "big" {
			big++
		}
	}
	if big != maxPerConv {
		t.Fatalf("%d of the big thread kept: %v", big, got)
	}
	if got[1] != "other" {
		t.Fatalf("the other thread does not come second: %v", got)
	}
}

func TestSnippet(t *testing.T) {
	s := snippet("one two three four five six seven Šimon nine ten eleven twelve thirteen fourteen fifteen", "simon")
	if s != "…three four five six seven [Šimon] nine ten eleven twelve thirteen fourteen…" {
		t.Fatalf("snippet %q", s)
	}
}
