package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"most/core/sources/fileimport"
	"most/core/store"
)

func TestProgressWatchCancelsOnlyWithoutProgress(t *testing.T) {
	const idle = 80 * time.Millisecond
	ctx, watch, cancel := watchProgress(context.Background(), idle, time.Minute)
	defer cancel()
	for range 8 {
		time.Sleep(idle / 4)
		watch.touch()
	}
	if ctx.Err() != nil || watch.Stalled(ctx) {
		t.Fatal("an import that keeps making progress was cancelled")
	}
	release := watch.hold()
	time.Sleep(2 * idle)
	if ctx.Err() != nil {
		t.Fatal("held local work was cancelled")
	}
	release()
	select {
	case <-ctx.Done():
	case <-time.After(5 * idle):
		t.Fatal("a stalled import was not cancelled")
	}
	if !watch.Stalled(ctx) {
		t.Fatal("stall not reported")
	}
}

func TestProgressWatchOverallLimit(t *testing.T) {
	ctx, watch, cancel := watchProgress(context.Background(), time.Minute, 30*time.Millisecond)
	defer cancel()
	<-ctx.Done()
	if !watch.Stalled(ctx) {
		t.Fatal("overall limit not reported as stalled")
	}
}

func TestLinkedInImportReportsSkippedRowsAndSections(t *testing.T) {
	t.Setenv("HOME", os.Getenv("HOME"))
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	c, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	const owner = "linkedin:ACoAAexample-owner"
	if err = c.Store.UpsertAccount(c.ctx, &store.Account{ID: owner, Network: "linkedin", LoginID: "ACoAAexample-owner", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	path := linkedInTestZip(t, map[string]string{
		"Connections.csv": "First Name,Last Name,URL,Connected On\nAlice,Example,https://www.linkedin.com/in/alice-example,01 Jan 2024\n",
		"messages.csv": "CONVERSATION ID,FROM,TO,DATE,CONTENT\n" +
			"c-1,Alice Example,Bob Example,2024-01-01 00:00:00 UTC,Hi Bob\n" +
			"c-1,Alice Example,Bob Example,not a date,Hi again\n",
		"Invitations.csv": "Who,When\nBob,today\n",
	})
	var status store.FileImportStatus
	if err := json.Unmarshal(call(t, c, "directory.import", map[string]any{"account_id": owner, "path": path}), &status); err != nil {
		t.Fatal(err)
	}
	if status.People != 1 || status.Messages != 1 || status.SkippedRows != 1 || status.SkippedSections != "invitations.csv" {
		t.Fatalf("status = %+v", status)
	}
	clean := linkedInTestZip(t, map[string]string{
		"Connections.csv": "First Name,Last Name,URL,Connected On\nAlice,Example,https://www.linkedin.com/in/alice-example,02 Jan 2024\n",
	})
	status = store.FileImportStatus{}
	if err := json.Unmarshal(call(t, c, "directory.import", map[string]any{"account_id": owner, "path": clean}), &status); err != nil {
		t.Fatal(err)
	}
	if status.SkippedRows != 0 || status.SkippedSections != "" || status.Messages != 1 {
		t.Fatalf("a clean import kept stale skip counts or dropped history: %+v", status)
	}
}

func TestProviderArchiveParseIssues(t *testing.T) {
	for issue, files := range map[string]map[string]string{
		"archive_no_data": {"Profile.csv": "x\n"},
		"archive_format":  {"Connections.csv": "Name\nAlice\n"},
	} {
		path := linkedInTestZip(t, files)
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		_, readErr := fileimport.ReadLinkedInArchive(file)
		file.Close()
		if got := providerArchiveParseIssue(readErr); got != issue {
			t.Errorf("%v: issue %q, want %q", files, got, issue)
		}
	}
	if got := providerArchiveParseIssue(errors.New("plain")); !strings.HasPrefix(got, "archive") {
		t.Errorf("unclassified issue %q", got)
	}
}
