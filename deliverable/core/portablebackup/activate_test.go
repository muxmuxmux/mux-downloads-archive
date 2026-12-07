//go:build linux || darwin

package portablebackup

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicActivationRetryAndRollback(t *testing.T) {
	parent := t.TempDir()
	live := filepath.Join(parent, liveName)
	if err := os.Mkdir(live, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(live, "previous"), []byte("synthetic previous data"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage, err := os.MkdirTemp(parent, ".most-restore-")
	if err != nil {
		t.Fatal(err)
	}
	id := filepath.Base(stage)
	if err = os.WriteFile(filepath.Join(stage, generationMarker), []byte(id), 0o600); err != nil {
		t.Fatal(err)
	}
	r := preparedRestore{parent, id}
	check := func(previousParent string, active bool) {
		t.Helper()
		exists, err := hasGeneration(live, id)
		if err != nil || exists != active {
			t.Fatalf("active = %t, want %t, error %v", exists, active, err)
		}
		if bytes, err := os.ReadFile(filepath.Join(previousParent, "previous")); err != nil || string(bytes) != "synthetic previous data" {
			t.Fatalf("previous data unavailable: %v", err)
		}
	}
	check(live, false)
	for _, want := range []bool{true, true, false, false} {
		if err := r.setActive(want); err != nil {
			t.Fatal(err)
		}
		original := live
		if want {
			original = stage
		}
		check(original, want)
	}
}

func TestActivationRejectsNonDirectoryStage(t *testing.T) {
	parent := t.TempDir()
	live := filepath.Join(parent, liveName)
	if err := os.Mkdir(live, 0o700); err != nil {
		t.Fatal(err)
	}
	id := ".most-restore-123"
	if err := os.Symlink(live, filepath.Join(parent, id)); err != nil {
		t.Fatal(err)
	}
	if err := (preparedRestore{parent, id}).setActive(true); err == nil {
		t.Fatal("accepted symlink as a generation")
	}
}

func TestFreshActivationNeverReplacesExistingStore(t *testing.T) {
	parent := t.TempDir()
	live := filepath.Join(parent, liveName)
	stage, err := os.MkdirTemp(parent, ".most-restore-")
	if err != nil {
		t.Fatal(err)
	}
	token := filepath.Base(stage)
	if err = os.WriteFile(filepath.Join(stage, generationMarker), []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(live, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = ActivateFreshPhotoDocument(parent, token); err == nil {
		t.Fatal("replaced an existing store")
	}
	if _, err := os.Stat(filepath.Join(stage, generationMarker)); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(live); err != nil {
		t.Fatal(err)
	}
	if err = ActivateFreshPhotoDocument(parent, token); err != nil {
		t.Fatal(err)
	}
	if err = ActivateFreshPhotoDocument(parent, token); err != nil {
		t.Fatal(err)
	}
}
