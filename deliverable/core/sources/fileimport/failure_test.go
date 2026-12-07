package fileimport

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"most/core/store"
)

const testMessagesHeader = "CONVERSATION ID,FROM,SENDER PROFILE URL,TO,RECIPIENT PROFILE URLS,DATE,CONTENT\n"

func TestLinkedInArchiveSkipsBadRowsAndKeepsOtherSections(t *testing.T) {
	archive, err := ReadLinkedInArchive(testInstagramZIP(t, map[string]string{
		"Connections.csv": "First Name,Last Name,URL,Connected On\nAlice,Example,https://www.linkedin.com/in/alice-example,01 Jan 2024\n" +
			"Bob,\"Example,https://www.linkedin.com/in/bob-example,02 Jan 2024\n",
		"messages.csv": testMessagesHeader +
			"c-1,Alice Example,,Bob Example,,2024-01-01 00:00:00 UTC,Hi Bob\n" +
			"c-1,Alice Example,,Bob Example,,sometime last spring,Hi again\n",
		"Invitations.csv": "From,To,Sent At,Message,Direction\nAlice Example,Bob Example,\"11/15/2024, 9:12 AM\",Hello,OUTGOING\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.Connections) != 1 || len(archive.History[store.LinkedInArchiveMessage]) != 1 ||
		len(archive.History[store.LinkedInArchiveInvitation]) != 1 {
		t.Fatalf("connections=%d history=%v", len(archive.Connections), archive.History)
	}
	if archive.SkippedRows != 2 || len(archive.SkippedSections) != 0 {
		t.Fatalf("skipped rows=%d sections=%v", archive.SkippedRows, archive.SkippedSections)
	}
}

func TestLinkedInUnreadableSectionDoesNotSinkConnections(t *testing.T) {
	archive, err := ReadLinkedInArchive(testInstagramZIP(t, map[string]string{
		"Connections.csv": "First Name,Last Name,URL,Connected On\nAlice,Example,https://www.linkedin.com/in/alice-example,01 Jan 2024\n",
		"messages.csv":    "Thread,Sender,When\nc-1,Alice,yesterday\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.Connections) != 1 || !slices.Equal(archive.SkippedSections, []string{FileMessages}) {
		t.Fatalf("connections=%d skipped=%v", len(archive.Connections), archive.SkippedSections)
	}
	if _, ok := archive.History[store.LinkedInArchiveMessage]; ok {
		t.Fatal("an unreadable section must keep its earlier import, not replace it")
	}
}

func TestLinkedInFailuresAreClassified(t *testing.T) {
	cases := map[string]struct {
		files       map[string]string
		file, class string
	}{
		"no supported file": {map[string]string{"Profile.csv": "x\n"}, FileConnections, ClassNoSupported},
		"only bad rows": {map[string]string{"messages.csv": testMessagesHeader + "c-1,A,,B,,whenever,Hi\n"},
			FileMessages, ClassNoReadableRows},
		"only bad header": {map[string]string{"Connections.csv": "Name\nAlice\n"}, FileConnections, ClassHeader},
	}
	for name, tc := range cases {
		_, err := ReadLinkedInArchive(testInstagramZIP(t, tc.files))
		if _, file, class := Classify(err); file != tc.file || class != tc.class {
			t.Errorf("%s: file=%q class=%q err=%v", name, file, class, err)
		}
	}
	_, err := ReadLinkedInArchive(strings.NewReader("PK\x03\x04 truncated"))
	if _, _, class := Classify(err); class != ClassNotZip {
		t.Errorf("truncated ZIP class=%q", class)
	}
}

func TestFacebookFriendsLayouts(t *testing.T) {
	records, err := Read(testInstagramZIP(t, map[string]string{
		"connections/friends/your_friends_1.json":  `{"friends_v2":[{"name":"Alice Example","timestamp":1704067200}]}`,
		"connections/friends/your_friends_2.json":  `[{"name":"Bob Example","timestamp":1704153600}]`,
		"connections/friends/removed_friends.json": `{"deleted_friends_v2":[{"name":"Eve Example"}]}`,
	}), Facebook)
	if err != nil || len(records) != 2 || records[0].Name != "Alice Example" || records[1].Name != "Bob Example" {
		t.Fatalf("records=%+v err=%v", records, err)
	}
}

func TestMetaHTMLExportIsReported(t *testing.T) {
	html := map[string]string{
		"index.html":                            "<html></html>",
		"connections/friends/your_friends.html": "<html></html>",
		"media/photo.jpg":                       "x",
	}
	for _, kind := range []string{Facebook, Instagram} {
		_, err := Read(testInstagramZIP(t, html), kind)
		if _, _, class := Classify(err); class != ClassHTMLExport || errors.Is(err, ErrNoSupportedEntries) {
			t.Errorf("%s: class=%q err=%v", kind, class, err)
		}
	}
	_, err := Read(strings.NewReader("<!DOCTYPE html><html></html>"), Facebook)
	if _, _, class := Classify(err); class != ClassHTMLExport {
		t.Errorf("picked HTML friends file class=%q", class)
	}
	_, err = Read(testInstagramZIP(t, map[string]string{"index.html": "<html></html>", "your_activity/posts.json": "{}"}), Facebook)
	if _, file, class := Classify(err); class != ClassNoSupported || file != FileFacebookFriends {
		t.Errorf("JSON export without friends: file=%q class=%q", file, class)
	}
	if !strings.Contains(err.Error(), "Friends") {
		t.Errorf("message %q does not say what to request", err)
	}
}

// failingReaderAt serves the ZIP signature and directory, but every entry body fails like a cancelled transfer.
type failingReaderAt struct {
	data []byte
	pos  *int64
}

func (f failingReaderAt) Read(p []byte) (int, error) {
	n, err := f.ReadAt(p, *f.pos)
	*f.pos += int64(n)
	return n, err
}

func (f failingReaderAt) Seek(offset int64, whence int) (int64, error) {
	if whence == io.SeekEnd {
		offset += int64(len(f.data))
	}
	*f.pos = offset
	return offset, nil
}

func (f failingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= 4 && off < int64(len(f.data))-1024 {
		return 0, io.ErrUnexpectedEOF
	}
	return bytes.NewReader(f.data).ReadAt(p, off)
}

func TestLinkedInTransferFailureFailsInsteadOfSkipping(t *testing.T) {
	var rows string
	for i := range 2000 {
		rows += fmt.Sprintf("Alice%d,Example%d,https://www.linkedin.com/in/alice-%x,01 Jan 2024\n", i, i*7919, i*104729)
	}
	zipped := testInstagramZIP(t, map[string]string{
		"Connections.csv": "First Name,Last Name,URL,Connected On\n" + rows,
	})
	data, _ := io.ReadAll(zipped)
	_, err := ReadLinkedInArchive(failingReaderAt{data, new(int64)})
	if _, _, class := Classify(err); class != ClassRead {
		t.Fatalf("class=%q err=%v", class, err)
	}
}

func TestReadStatsCountFilesRowsAndSkippedRows(t *testing.T) {
	_, stats, err := ReadStats(testInstagramZIP(t, map[string]string{
		"connections/followers_and_following/followers_1.json": `[{"string_list_data":[{"value":"alice.example","timestamp":1704067200}]},` +
			`{"string_list_data":[{"value":"not a handle!"}]}]`,
		"connections/followers_and_following/following.json": `{"relationships_following":[{"title":"bob.example","string_list_data":[{"timestamp":1704067200}]}]}`,
	}), Instagram)
	if err != nil || stats != (Stats{Files: 2, Rows: 3, Skipped: 1}) {
		t.Fatalf("stats=%+v err=%v", stats, err)
	}
	_, stats, err = ReadStats(testInstagramZIP(t, map[string]string{
		"connections/friends/your_friends_1.json": `{"friends_v2":[{"name":"Alice Example"}]}`,
		"connections/friends/your_friends_2.json": `[{"name":"Bob Example"},{"name":"Eve Example"}]`,
	}), Facebook)
	if err != nil || stats != (Stats{Files: 2, Rows: 3}) {
		t.Fatalf("facebook stats=%+v err=%v", stats, err)
	}
}
