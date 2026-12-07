package store

import (
	"context"
	"strings"
	"testing"
)

const (
	exchangeIcons    = "appearance.network_icons"
	exchangeCalendar = "calendar.view"
)

func exchangePref(t *testing.T, s *Store, key, value string) {
	t.Helper()
	if err := s.SetPref(context.Background(), "", key, value); err != nil {
		t.Fatal(err)
	}
}

func exportExchange(t *testing.T, s *Store) SettingsExchangeFile {
	t.Helper()
	file, err := s.ExportSettingsExchange(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func importExchange(t *testing.T, s *Store, file SettingsExchangeFile, status string, count int) {
	t.Helper()
	if result, err := s.ImportSettingsExchange(context.Background(), file); err != nil ||
		result.Status != status || result.Changed != count {
		t.Fatalf("import = %+v, %v; want %s with %d changes", result, err, status, count)
	}
}

func TestSettingsExchangeIndependentEditsAndNoEcho(t *testing.T) {
	a, b, c := openTest(t), openTest(t), openTest(t)
	exchangePref(t, a, "active_profile", "provider:example")
	exchangePref(t, a, "bundle.credentials", "dummy")
	if file := exportExchange(t, a); file != (SettingsExchangeFile{}) {
		t.Fatal("private preferences produced a file")
	}

	exchangePref(t, a, exchangeIcons, "mono")
	exchangePref(t, a, "hub.rail_labels", "1")
	exchangePref(t, b, exchangeCalendar, "week")
	exchangePref(t, b, "graph.me", "1")
	aFile, bFile := exportExchange(t, a), exportExchange(t, b)
	if aFile.FileName == "" || bFile.FileName == "" || exportExchange(t, a) != aFile {
		t.Fatal("local publication is not stable")
	}
	importExchange(t, a, aFile, "own_device", 0)
	importExchange(t, a, bFile, "applied", 2)
	importExchange(t, b, aFile, "applied", 2)
	importExchange(t, b, aFile, "unchanged", 0)
	importExchange(t, c, bFile, "applied", 2)
	importExchange(t, c, aFile, "applied", 2)
	if exportExchange(t, a) != aFile || exportExchange(t, b) != bFile || exportExchange(t, c) != (SettingsExchangeFile{}) {
		t.Fatal("an import changed what its receiver publishes")
	}
	for _, s := range []*Store{a, b, c} {
		prefs, err := s.Prefs(context.Background(), "")
		if err != nil || prefs[exchangeIcons] != "mono" || prefs[exchangeCalendar] != "week" ||
			prefs["hub.rail_labels"] != "1" || prefs["graph.me"] != "1" {
			t.Fatalf("unexpected portable preferences: %+v, %v", prefs, err)
		}
	}
}

func TestSettingsExchangeResetAndConflict(t *testing.T) {
	a, b, c := openTest(t), openTest(t), openTest(t)
	exchangePref(t, a, exchangeCalendar, "week")
	exchangePref(t, b, exchangeCalendar, "month")
	aFile, bFile := exportExchange(t, a), exportExchange(t, b)
	aRecord, err := parseSettingsExchange(aFile)
	if err != nil {
		t.Fatal(err)
	}
	bRecord, err := parseSettingsExchange(bFile)
	if err != nil {
		t.Fatal(err)
	}
	winner, loser, prior := a, b, bFile
	if aRecord.Origin < bRecord.Origin {
		winner, loser, prior = b, a, aFile
	}
	importExchange(t, winner, prior, "unchanged", 0)
	importExchange(t, loser, exportExchange(t, winner), "applied", 1)
	if exportExchange(t, loser) != (SettingsExchangeFile{}) {
		t.Fatal("the losing value remained in the published record")
	}

	exchangePref(t, loser, exchangeCalendar, "")
	reset := exportExchange(t, loser)
	importExchange(t, winner, reset, "applied", 1)
	importExchange(t, c, reset, "unchanged", 0)
	importExchange(t, c, aFile, "unchanged", 0)
	importExchange(t, c, bFile, "unchanged", 0)
	if prefs, _ := winner.Prefs(context.Background(), ""); prefs[exchangeCalendar] != "schedule" {
		t.Fatal("default reset did not travel")
	}
}

func TestSettingsExchangeRejectsMalformedOrUnlistedPayloadWithoutMutation(t *testing.T) {
	a, b := openTest(t), openTest(t)
	exchangePref(t, a, exchangeCalendar, "week")
	exchangePref(t, a, exchangeIcons, "mono")
	valid := exportExchange(t, a)
	for _, payload := range []string{
		valid.Contents[:len(valid.Contents)-1],
		strings.Replace(valid.Contents, `"edits":{`, `"other":"secret","edits":{`, 1),
		strings.Replace(valid.Contents, `"calendar.view":`, `"account.key":`, 1),
		strings.Replace(valid.Contents, `"week"`, `"profile:a"`, 1),
		strings.Replace(valid.Contents, `"version":1`, `"version":2`, 1),
		strings.Replace(valid.Contents, `"version":1`, `"version":1,"version":1`, 1),
		strings.Repeat(" ", maxSettingsExchangeSize+1),
	} {
		file := SettingsExchangeFile{FileName: settingsFileName([]byte(payload)), Contents: payload}
		if _, err := b.ImportSettingsExchange(context.Background(), file); err == nil {
			t.Fatal("malformed document accepted")
		}
	}
	if _, err := b.ImportSettingsExchange(context.Background(), SettingsExchangeFile{"other.json", valid.Contents}); err == nil {
		t.Fatal("bytes did not match their file name")
	}
	prefs, err := b.Prefs(context.Background(), "")
	if err != nil || len(prefs) != 0 {
		t.Fatalf("invalid file left preferences: %+v, %v", prefs, err)
	}
	if state, err := b.Meta(context.Background(), settingsExchangeKey); err != nil || state != "" {
		t.Fatal("invalid file advanced exchange state")
	}

	// A storage failure after validation rolls back previously applied preferences and watermarks.
	if _, err = b.DB.Exec(`CREATE TRIGGER reject_settings_exchange BEFORE INSERT ON most_meta
		WHEN NEW.key = 'settings_exchange.v1' BEGIN SELECT RAISE(ABORT, 'synthetic failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = b.ImportSettingsExchange(context.Background(), valid); err == nil {
		t.Fatal("storage failure should fail the import")
	}
	prefs, err = b.Prefs(context.Background(), "")
	if err != nil || len(prefs) != 0 {
		t.Fatalf("failed transaction left preferences: %+v, %v", prefs, err)
	}
}
