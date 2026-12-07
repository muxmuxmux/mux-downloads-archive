package fileimport

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func TestLinkedInArchiveHashesSupportedContents(t *testing.T) {
	const connections = "First Name,Last Name,URL,Connected On\nAlice,Example,https://www.linkedin.com/in/alice-example,10 Nov 2026\n"
	const invitations = "From,To,Sent At,Direction\nBob Example,Alice Example,2026-11-10,INCOMING\n"
	zipWith := func(files ...[2]string) *bytes.Reader {
		t.Helper()
		var buf bytes.Buffer
		out := zip.NewWriter(&buf)
		for _, file := range files {
			w, err := out.Create(file[0])
			if err != nil {
				t.Fatal(err)
			}
			if _, err = w.Write([]byte(file[1])); err != nil {
				t.Fatal(err)
			}
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
		return bytes.NewReader(buf.Bytes())
	}
	standalone, err := ReadLinkedInArchive(strings.NewReader(connections))
	if err != nil || standalone.ContentHash == "" {
		t.Fatalf("standalone receipt: %q %v", standalone.ContentHash, err)
	}
	connectionFile := [2]string{"Connections.csv", connections}
	invitationFile := [2]string{"Invitations.csv", invitations}
	same, err := ReadLinkedInArchive(zipWith(connectionFile, [2]string{"README", "unrelated"}))
	if err != nil || same.ContentHash != standalone.ContentHash {
		t.Fatalf("receipt with identical CSV contents: %q %v", same.ContentHash, err)
	}
	larger, err := ReadLinkedInArchive(zipWith(connectionFile, invitationFile))
	if err != nil || larger.ContentHash == standalone.ContentHash {
		t.Fatalf("new supported section receipt: %q %v", larger.ContentHash, err)
	}
	reordered, err := ReadLinkedInArchive(zipWith(invitationFile, connectionFile))
	if err != nil || reordered.ContentHash != larger.ContentHash {
		t.Fatalf("receipt after reordering the same sections: %q %v", reordered.ContentHash, err)
	}
}
