package gphotos

import (
	"context"
	"testing"

	"most/core/people"
)

// Fictional sidecars with people entries that carry no name: one with nothing else, one with a
// made-up group identifier, and keys the parser does not know.
const (
	unnamedBare = `{"title":"IMG_0901.jpg","photoTakenTime":{"timestamp":"1786000000"},"people":[{"name":"Alice Ford"},{"name":""},{}]}`
	unnamedID   = `{"title":"IMG_0902.jpg","photoTakenTime":{"timestamp":"1786000100"},"newField":{"x":1},` +
		`"people":[{"name":"","faceGroupId":"fake-group-7"},{"name":"Bob Roe"}]}`
	unnamedID2 = `{"title":"IMG_0903.jpg","photoTakenTime":{"timestamp":"1786000200"},"people":[{"faceGroupId":"fake-group-7"}]}`
)

func TestParseUnnamed(t *testing.T) {
	s, ok := ParseSidecar("a/IMG_0901.jpg.json", []byte(unnamedBare))
	if !ok || len(s.People) != 1 || s.Unnamed != 2 || len(s.UnnamedIDs) != 0 || len(s.UnknownKeys) != 0 {
		t.Fatalf("bare: %+v", s)
	}
	s, _ = ParseSidecar("a/IMG_0902.jpg.json", []byte(unnamedID))
	if s.Unnamed != 1 || len(s.UnnamedIDs) != 1 || !IsUnnamed(s.UnnamedIDs[0]) {
		t.Fatalf("with an identifier: %+v", s)
	}
	if len(s.UnknownKeys) != 2 || s.UnknownKeys[0] != "newField" || s.UnknownKeys[1] != "people.faceGroupId" {
		t.Errorf("unknown keys %v", s.UnknownKeys)
	}
	// The same identifier is the same unnamed person in another photo.
	s2, _ := ParseSidecar("a/IMG_0903.jpg.json", []byte(unnamedID2))
	if len(s2.UnnamedIDs) != 1 || s2.UnnamedIDs[0] != s.UnnamedIDs[0] {
		t.Errorf("ids %v %v", s.UnnamedIDs, s2.UnnamedIDs)
	}
}

// TestImportUnnamed: unnamed entries are counted; one with an identifier becomes "Unnamed person
// #1" with its photos, is never suggested, and importing again keeps it as it was.
func TestImportUnnamed(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	dir := "Takeout/Google Photos/Photos from 2026/"
	data := tgz(t, []entry{
		{dir + "IMG_0901.jpg.json", []byte(unnamedBare)},
		{dir + "IMG_0902.jpg.json", []byte(unnamedID)},
		{dir + "IMG_0903.jpg.json", []byte(unnamedID2)},
	})
	_, c := importBytes(t, st, "takeout-u-001.tgz", data)
	if c.Unnamed != 4 || c.UnnamedIDs != 1 || c.People != 2 || c.UnknownKeys["newField"] != 1 || c.UnknownKeys["people.faceGroupId"] != 2 {
		t.Fatalf("counts %+v", c)
	}
	var name string
	if err := st.DB.QueryRow(`SELECT display_name FROM most_identity WHERE network = 'gphotos' AND native_id LIKE 'unnamed/%'`).Scan(&name); err != nil || name != "Unnamed person #1" {
		t.Fatalf("%q %v", name, err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM most_gphotos_tag WHERE name_key LIKE 'unnamed/%'`); n != 2 {
		t.Errorf("%d unnamed tags", n)
	}
	_, c = importBytes(t, st, "takeout-u-001.tgz", data)
	if c.UnnamedIDs != 0 || count(t, st, `SELECT COUNT(*) FROM most_identity WHERE network = 'gphotos' AND native_id LIKE 'unnamed/%'`) != 1 {
		t.Errorf("again: %+v", c)
	}
	// Never in a suggestion, whatever else is named alike.
	e := people.NewEngine(st)
	if _, err := e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	var pid int64
	_ = st.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
		WHERE i.native_id LIKE 'unnamed/%'`).Scan(&pid)
	for _, s := range e.Suggestions() {
		if s.PersonIDs[0] == pid || s.PersonIDs[1] == pid {
			t.Errorf("unnamed person suggested: %+v", s)
		}
	}
}
