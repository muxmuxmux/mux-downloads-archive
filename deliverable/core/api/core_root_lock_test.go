package api

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"most/core/localmx"
)

const rootLockFixtureDir = "MUX_TEST_CORE_ROOT_LOCK_DIR"
const rootLockCrashHash = "MUX_TEST_CORE_ROOT_CRASH_HASH"

func TestCoreRootLockAcrossProcesses(t *testing.T) {
	t.Setenv("TMPDIR", os.TempDir())
	dir := t.TempDir()
	core, err := New(Config{DataDir: dir, Networks: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	cmd := rootLockFixture(t, dir, "")
	err = cmd.Run()
	core.Shutdown()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 14 {
		t.Fatalf("the second process did not report a contended lock: %v", err)
	}
	if err := rootLockFixture(t, dir, "").Run(); err != nil {
		t.Fatalf("shutdown did not release Core's lock: %v", err)
	}
}

func TestExpiredStatusMediaResumesAfterProcessExit(t *testing.T) {
	dir := t.TempDir()
	blobs, err := localmx.NewBlobs(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	candidates := make(map[string]os.FileInfo)
	var first string
	for _, content := range []string{"synthetic first blob", "synthetic second blob"} {
		hash, err := blobs.Put([]byte(content))
		if err != nil {
			t.Fatal(err)
		}
		if first == "" {
			first = hash
		}
		path, err := blobs.PathFor(blobs.URI(hash))
		if err != nil {
			t.Fatal(err)
		}
		candidates[hash], err = os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	err = rootLockFixture(t, dir, first).Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 15 {
		t.Fatalf("fixture did not exit after the first unlink: %v", err)
	}
	lock, err := lockCoreRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	count, _, err := removeExpiredStatusMedia(t.Context(), dir, candidates)
	if err != nil || count != 1 {
		t.Fatalf("resumed sweep removed %d files: %v", count, err)
	}
}

func rootLockFixture(t *testing.T, dir, crashHash string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCoreRootLockChild$")
	cmd.Env = append(os.Environ(), rootLockFixtureDir+"="+dir, rootLockCrashHash+"="+crashHash)
	return cmd
}

func TestCoreRootLockChild(t *testing.T) {
	dir := os.Getenv(rootLockFixtureDir)
	if dir == "" {
		return
	}
	lock, err := lockCoreRoot(dir)
	if err != nil {
		if err.Error() == "Core is already using this data root" {
			os.Exit(14)
		}
		t.Fatal(err)
	}
	defer lock.Close()
	if hash := os.Getenv(rootLockCrashHash); hash != "" {
		info, err := os.Stat(filepath.Join(dir, "blobs", hash[:2], hash))
		if err != nil {
			t.Fatal(err)
		}
		count, _, err := removeExpiredStatusMedia(context.Background(), dir, map[string]os.FileInfo{hash: info})
		if err != nil || count != 1 {
			t.Fatalf("child removed %d files: %v", count, err)
		}
		// Exit without releasing the lock or completing the remaining sweep.
		os.Exit(15)
	}
}
