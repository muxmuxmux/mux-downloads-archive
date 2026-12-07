package fileimport

import (
	"archive/zip"
	"bytes"
	"testing"
)

func testInstagramZIP(t *testing.T, entries map[string]string) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	unrelated, err := z.CreateRaw(&zip.FileHeader{Name: "activity/messages/unused.json", Method: 99})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = unrelated.Write([]byte("unsupported method fails if read")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(buf.Bytes())
}

func TestInstagramImportReadsAllFollowerParts(t *testing.T) {
	const dir = "connections/followers_and_following/"
	archive := testInstagramZIP(t, map[string]string{
		dir + "followers_1.json": `[{"string_list_data":[{"value":"Alice.Example","timestamp":1704067200}]}]`,
		dir + "followers_2.json": `[{"string_list_data":[{"href":"https://www.instagram.com/_u/eve_example","timestamp":1704153600}]}]`,
		dir + "following.json": `{"relationships_following":[
			{"title":"alice.example","string_list_data":[{"href":"https://www.instagram.com/_u/alice.example/","timestamp":1704153600}]},
			{"string_list_data":[{"value":"bob_example","timestamp":1704067200}]}]}`,
		dir + "pending_follow_requests.json": `[`,
	})
	rows, err := Read(archive, Instagram)
	if err != nil || len(rows) != 3 {
		t.Fatalf("import: %+v %v", rows, err)
	}
	byHandle := map[string]Record{}
	for _, row := range rows {
		byHandle[row.Key] = row
	}
	if alice := byHandle["alice.example"]; alice.Relation != "mutual_follow" || alice.FollowedOn != "2024-01-01" ||
		alice.FollowingOn != "2024-01-02" || alice.URL != "https://www.instagram.com/alice.example/" {
		t.Errorf("mutual entry: %+v", alice)
	}
	if byHandle["eve_example"].Relation != "follower" || byHandle["bob_example"].Relation != "following" {
		t.Errorf("separate directions: %+v", byHandle)
	}
}

func TestInstagramImportRejectsBadRelationshipFiles(t *testing.T) {
	for name, entries := range map[string]map[string]string{
		"wrong archive":       {"friends.json": `{"friends":[]}`},
		"malformed part":      {"following.json": `{"relationships_following":[]}`, "followers_1.json": `[`},
		"duplicate directory": {"following.json": `[]`, "other/followers_and_following/followers_1.json": `[]`},
		"external profile":    {"followers_1.json": `[{"string_list_data":[{"href":"https://example.com/alice"}]}]`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Read(testInstagramZIP(t, entries), Instagram); err == nil {
				t.Fatal("accepted unusable archive")
			}
		})
	}
	if rows, err := Read(testInstagramZIP(t, map[string]string{"followers_1.json": " []\n"}), Instagram); err != nil || len(rows) != 0 {
		t.Fatalf("empty list: %v %v", rows, err)
	}
}

func TestInstagramImportReadsASingleUnwrappedFollower(t *testing.T) {
	const dir = "connections/followers_and_following/"
	archive := testInstagramZIP(t, map[string]string{
		dir + "followers_1.json": `{"title":"","media_list_data":[],"string_list_data":[{"value":"alice_example","timestamp":1704067200}]}`,
		dir + "following.json":   `{"relationships_following":[{"title":"bob_example","string_list_data":[{"timestamp":1704153600}]}]}`,
	})
	rows, err := Read(archive, Instagram)
	if err != nil || len(rows) != 2 {
		t.Fatalf("import: %+v %v", rows, err)
	}
	for _, row := range rows {
		if row.Key == "alice_example" && row.Relation == "follower" && row.FollowedOn == "2024-01-01" {
			return
		}
	}
	t.Fatalf("missing unwrapped follower: %+v", rows)
}
