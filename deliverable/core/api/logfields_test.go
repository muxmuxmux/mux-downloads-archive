package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

// A field named "level" replaces zerolog's own level in the JSON line, so the Logs screen's level
// filter and colour read a value such as "balanced" (login-and-health.md "Diagnostic log").
func TestNoLogFieldShadowsTheLevel(t *testing.T) {
	shadow := regexp.MustCompile(`\.(Str|Int|Stringer|Interface|Any)\("level",`)
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if shadow.MatchString(line) {
				t.Errorf("%s:%d logs a field named level", path, i+1)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCallPanicLogsMethodAndStack(t *testing.T) {
	var buf bytes.Buffer
	logCallPanic(zerolog.New(&buf), "people.list", errors.New("boom"), []byte("goroutine 1 [running]:\nmost/core/api.(*Core).handle(...)\n"))
	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if entry["method"] != "people.list" || entry["message"] != "Panic in API call" {
		t.Fatalf("entry = %v", entry)
	}
	if !strings.Contains(entry["stack"].(string), "(*Core).handle") {
		t.Fatalf("stack missing: %v", entry["stack"])
	}
}
