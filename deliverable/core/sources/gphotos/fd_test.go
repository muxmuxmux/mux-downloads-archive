package gphotos

import (
	"context"
	"errors"
	"os"
	"testing"
)

// TestImportNonSeekable: a descriptor that cannot seek (a pipe, as some document providers give)
// is read as a stream, tgz and zip alike.
func TestImportNonSeekable(t *testing.T) {
	for name, data := range map[string][]byte{"takeout-p-001.tgz": tgz(t, library()), "takeout-p-002.zip": zipOf(t, library(), true)} {
		st := newStore(t)
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_, _ = w.Write(data)
			w.Close()
		}()
		p, c, err := ImportFile(context.Background(), st, r, name, OriginFile, nil, nil)
		if err != nil || p.State != StateDone || c.New != 4 {
			t.Errorf("%s: %+v %+v %v", name, p, c, err)
		}
	}
	// Something that is not an archive says so.
	st := newStore(t)
	r, w, _ := os.Pipe()
	go func() { _, _ = w.Write([]byte("<html>not an archive</html>")); w.Close() }()
	p, _, err := ImportFile(context.Background(), st, r, "takeout-p-003.zip", OriginFile, nil, nil)
	if !errors.Is(err, ErrNotArchive) || p.Error != "This file isn't a Takeout zip or tgz" {
		t.Errorf("%+v %v", p, err)
	}
}

// TestImportClosedFile: a file closed under the reader says it couldn't be read.
func TestImportClosedFile(t *testing.T) {
	st := newStore(t)
	f, err := os.CreateTemp(t.TempDir(), "takeout-c-*.tgz")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write(tgz(t, library()))
	f.Close()
	_, _, err = ImportFile(context.Background(), st, f, "takeout-c-001.tgz", OriginFile, nil, nil)
	if !errors.Is(err, ErrUnreadable) {
		t.Errorf("%v", err)
	}
}
