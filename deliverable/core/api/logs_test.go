package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestLog(t *testing.T, dir, name string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logs", name), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func messages(entries []LogEntry) string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Message)
	}
	return strings.Join(out, ",")
}

// TestLogsTailFilters checks the Logs screen's filters: one bridge, the core alone, warnings and up,
// and the limit (login-and-health.md "Diagnostic log").
func TestLogsTailFilters(t *testing.T) {
	dir := t.TempDir()
	writeTestLog(t, dir, "most.log.1",
		`{"level":"info","time":"2026-11-22T10:00:00Z","message":"old"}`,
	)
	writeTestLog(t, dir, "most.log",
		`cut-off partial line from a tail read"}`,
		`{"level":"info","time":"2026-11-22T10:00:01Z","message":"core-info"}`,
		`{"level":"debug","network":"whatsapp","time":"2026-11-22T10:00:02Z","message":"wa-debug"}`,
		`{"level":"warn","network":"whatsapp","time":"2026-11-22T10:00:03Z","message":"wa-warn"}`,
		`{"level":"error","network":"telegram","time":"2026-11-22T10:00:04Z","message":"tg-error","error":"boom"}`,
		`{"level":"error","time":"2026-11-22T10:00:05Z","message":"core-error"}`,
	)
	c := &Core{cfg: Config{DataDir: dir}}

	cases := []struct {
		q    logsQuery
		want string
	}{
		{logsQuery{}, "old,core-info,wa-debug,wa-warn,tg-error,core-error"},
		{logsQuery{Network: "core"}, "old,core-info,core-error"},
		{logsQuery{Network: "whatsapp"}, "wa-debug,wa-warn"},
		{logsQuery{Network: "messenger"}, ""},
		{logsQuery{MinLevel: "warn"}, "wa-warn,tg-error,core-error"},
		{logsQuery{Network: "whatsapp", MinLevel: "warn"}, "wa-warn"},
		{logsQuery{Network: "core", MinLevel: "error"}, "core-error"},
		{logsQuery{Limit: 2}, "tg-error,core-error"},
		{logsQuery{MinLevel: "nonsense"}, "old,core-info,wa-debug,wa-warn,tg-error,core-error"},
	}
	for _, tc := range cases {
		got, err := c.logsTail(tc.q)
		if err != nil {
			t.Fatal(err)
		}
		if m := messages(got); m != tc.want {
			t.Errorf("logsTail(%+v) = %q, want %q", tc.q, m, tc.want)
		}
	}

	got, _ := c.logsTail(logsQuery{Network: "telegram"})
	if len(got) != 1 || got[0].Error != "boom" || got[0].Level != "error" || got[0].Time != "2026-11-22T10:00:04Z" ||
		!strings.Contains(string(got[0].Raw), `"network":"telegram"`) {
		t.Errorf("telegram entry fields: %+v", got)
	}
}

func TestLogsTailMissingFile(t *testing.T) {
	c := &Core{cfg: Config{DataDir: t.TempDir()}}
	got, err := c.logsTail(logsQuery{})
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestClosedDiagnosticLogsCanBeEvictedWhileWriting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "most.log")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	writer := &closedSafeFile{f: file, path: path, rotationBytes: 12}
	defer writer.Close()
	for _, line := range []string{"older\n", "recent\n"} {
		if _, err := writer.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if content, err := readTail(path, 32); err != nil || string(content) != "older\nrecent\n" {
		t.Fatalf("read rotated tail = %q, %v", content, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	removed := 0
	for _, file := range files {
		if closedLogName("most.log", file.Name()) {
			if err = os.Remove(filepath.Join(dir, file.Name())); err != nil {
				t.Fatal(err)
			}
			removed++
		}
	}
	if removed != 1 {
		t.Fatalf("removed %d closed segments", removed)
	}
	if _, err = writer.Write([]byte("continued\n")); err != nil {
		t.Fatal(err)
	}
	if content, err := readTail(path, 32); err != nil || string(content) != "recent\ncontinued\n" {
		t.Fatalf("active logger did not survive: %q, %v", content, err)
	}
}

func TestDiagnosticEntryCannotOutgrowTheActiveSegment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "most.log")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := &closedSafeFile{f: file, path: path, rotationBytes: 128}
	defer writer.Close()
	long := []byte(strings.Repeat("x", 1024))
	if n, err := writer.Write(long); err != nil || n != len(long) {
		t.Fatalf("write oversized line = %d, %v", n, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > 128 {
		t.Fatal("oversized line outgrew the active log budget")
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "Oversized diagnostic entry omitted") {
		t.Fatalf("oversized entry was not replaced with a diagnostic: %v", err)
	}
}
