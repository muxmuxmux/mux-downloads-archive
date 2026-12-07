package api

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPublishVerifiedArchiveNeverOverwritesDestination(t *testing.T) {
	dir := t.TempDir()
	staged := filepath.Join(dir, "stage.mux")
	destination := filepath.Join(dir, "destination.mux")
	if err := os.WriteFile(staged, []byte("verified draft"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("existing archive"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishVerifiedArchive(staged, destination); !errors.Is(err, os.ErrExist) {
		t.Fatalf("collision returned %v", err)
	}
	for path, expected := range map[string]string{staged: "verified draft", destination: "existing archive"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != expected {
			t.Fatalf("collision failed to preserve %s: %v", filepath.Base(path), err)
		}
	}
	if err := os.Remove(destination); err != nil {
		t.Fatal(err)
	}
	if err := publishVerifiedArchive(staged, destination); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "verified draft" {
		t.Fatalf("destination does not contain the verified draft: %v", err)
	}
}
