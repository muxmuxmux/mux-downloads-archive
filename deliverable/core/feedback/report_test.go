package feedback

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

// The report cases of the app's FeedbackReportTest.kt, with the same inputs.

func testInputs() Inputs {
	return Inputs{
		Description: "Sending to bob@example.com failed with token=abc123secret",
		Build:       Build{VersionName: "0.1.0", VersionCode: 7, Commit: "802c6d9"},
		BuildID:     "2026-12-02.1",
		Platform:    "android",
		Device:      map[string]string{"model": "Pixel", "os": "Android 16"},
		CoreLog: []string{
			`{"level":"warn","network":"whatsapp","body":"Lunch?","message":"Send failed","error":"timeout"}`,
			`{"level":"info","message":"Connected","access_token":"ya29.secret"}`,
		},
		AppLog:      []string{"12-02 09:27:24.123  4321  4400 W MuxSync: call +1 613 555 0123 failed"},
		Diagnostics: json.RawMessage(`{"wakeups":12}`),
		Accounts: []Account{
			{Network: "telegram", State: "CONNECTED"},
			{Network: "telegram", State: "BAD_CREDENTIALS", NeedsAttention: true, Reason: "logged_out"},
			{Network: "gmail", State: "CONNECTED"},
		},
		ScreenshotPNG: []byte{1, 2, 3},
		CreatedAt:     "2026-12-02T14:05:09Z",
	}
}

func byName(files []File) map[string]File {
	out := map[string]File{}
	for _, f := range files {
		out[f.Name] = f
	}
	return out
}

func names(files []File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Name)
	}
	slices.Sort(out)
	return out
}

func allText(files []File) string {
	var parts []string
	for _, f := range files {
		if f.Bytes == nil {
			parts = append(parts, f.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func TestIncludesEverythingByDefaultWithPersonalDataMasked(t *testing.T) {
	files := Files(testInputs(), DefaultChoices())
	want := []string{"app.json", "device.json", "diagnostics.json", "health.json", "logs/app.log", "logs/core.log", "report.txt", "screenshot.png"}
	if got := names(files); !slices.Equal(got, want) {
		t.Fatalf("files = %v", got)
	}
	all := allText(files)
	assertGone(t, all, "bob@example.com", "abc123secret", "Lunch?", "ya29.secret", "555 0123")
	f := byName(files)
	assertHas(t, f["app.json"].Text, "2026-12-02.1")
	assertHas(t, f["report.txt"].Text, "802c6d9", "Personal data: masked")
}

func TestTogglesLeaveOutTheirFilesButAppVersionStays(t *testing.T) {
	files := Files(testInputs(), Choices{})
	if got := names(files); !slices.Equal(got, []string{"app.json", "report.txt"}) {
		t.Fatalf("files = %v", got)
	}
}

func TestIncludingPersonalDataKeepsTextButStillMasksSecrets(t *testing.T) {
	c := DefaultChoices()
	c.IncludePersonal = true
	all := allText(Files(testInputs(), c))
	assertHas(t, all, "bob@example.com", "Lunch?")
	assertGone(t, all, "abc123secret", "ya29.secret")
}

func TestHealthSummaryHasCountsAndReasonsOnly(t *testing.T) {
	text := byName(Files(testInputs(), DefaultChoices()))["health.json"].Text
	assertHas(t, text, `"logged_out": 1`, `"needing_attention": 1`, `"accounts": 3`)
	assertGone(t, text, "acct-", "Alice")
}

func TestMissingDiagnosticsAndAppLogLeaveNoFile(t *testing.T) {
	in := testInputs()
	in.Diagnostics, in.AppLog, in.ScreenshotPNG = nil, nil, nil
	in.Notes = []string{"App log: not included; mux Core has no app log."}
	files := byName(Files(in, DefaultChoices()))
	for _, n := range []string{"diagnostics.json", "logs/app.log", "screenshot.png"} {
		if _, ok := files[n]; ok {
			t.Errorf("%s present", n)
		}
	}
	assertHas(t, files["report.txt"].Text, "App log: not included", "Includes: app version, device and OS, network and account health, recent logs\n")
}

func TestZipNameSizeLabelAndZip(t *testing.T) {
	if got := ZipName("2026-12-02T14:05:09Z"); got != "mux-feedback-20261202-140509.zip" {
		t.Fatal(got)
	}
	for n, want := range map[int]string{512: "512 B", 86000: "84 KB", 1572864: "1.5 MB", 1048576: "1.0 MB"} {
		if got := SizeLabel(n); got != want {
			t.Errorf("SizeLabel(%d) = %q, want %q", n, got, want)
		}
	}
	files := Files(testInputs(), DefaultChoices())
	at := time.Date(2026, 12, 2, 14, 5, 9, 0, time.UTC)
	a, err := Zip(files, at)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Zip(files, at)
	if !bytes.Equal(a, b) {
		t.Fatal("zip is not deterministic")
	}
	zr, err := zip.NewReader(bytes.NewReader(a), int64(len(a)))
	if err != nil {
		t.Fatal(err)
	}
	for _, zf := range zr.File {
		if !strings.HasPrefix(zf.Name, Folder) {
			t.Fatalf("entry %s outside %s", zf.Name, Folder)
		}
		if zf.Name == Folder+"report.txt" {
			rc, _ := zf.Open()
			body, _ := io.ReadAll(rc)
			_ = rc.Close()
			assertHas(t, string(body), "mux feedback")
		}
	}
	if len(zr.File) != len(files) {
		t.Fatalf("%d entries", len(zr.File))
	}
}
