package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGPhotosImportFD: the app hands a document's descriptor and closes its own right after the
// call, as Android's document providers need (reopening /proc/self/fd/<n> is refused there); a
// closed descriptor says the file couldn't be read.
func TestGPhotosImportFD(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "x")
	if err != nil {
		t.Fatal(err)
	}
	fd := int(f.Fd())
	got, err := openImport(fd, "", "takeout-fd-001.tgz")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err = got.Stat(); err != nil {
		t.Errorf("the duplicate died with the app's descriptor: %v", err)
	}
	got.Close()
	if _, err = openImport(fd, "", "takeout-fd-002.tgz"); err == nil || !strings.Contains(err.Error(), "couldn't be read") {
		t.Errorf("closed descriptor: %v", err)
	}
	if _, err = openImport(0, filepath.Join(t.TempDir(), "missing.tgz"), ""); err == nil || !strings.Contains(err.Error(), "couldn't be read") {
		t.Errorf("missing path: %v", err)
	}
}
