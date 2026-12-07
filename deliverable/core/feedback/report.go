package feedback

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Address and Subject are where a feedback report goes (login-and-health.md "Feedback").
const (
	Address = "mux.feedback@smotana.com"
	Subject = "mux feedback"
)

// File is one file in the report: text (already redacted) or binary bytes such as the screenshot.
type File struct {
	Name  string
	Text  string
	Bytes []byte
}

// Content is the file's bytes as attached.
func (f File) Content() []byte {
	if f.Bytes != nil {
		return f.Bytes
	}
	return []byte(f.Text)
}

// Size is the attached size in bytes.
func (f File) Size() int { return len(f.Content()) }

// Choices are what the report includes. The app version is always included.
type Choices struct {
	Screenshot      bool
	Logs            bool
	Diagnostics     bool
	Device          bool
	Health          bool
	IncludePersonal bool
}

// DefaultChoices are the sheet's defaults: everything on, personal data masked.
func DefaultChoices() Choices {
	return Choices{Screenshot: true, Logs: true, Diagnostics: true, Device: true, Health: true}
}

// Build identifies the running version. VersionCode 0 is unknown and left out.
type Build struct {
	VersionName string
	VersionCode int64
	Commit      string
}

// Line is the one-line version, as the app writes it ("0.1.0 (build 7, 802c6d9)").
func (b Build) Line() string {
	var s strings.Builder
	if strings.TrimSpace(b.VersionName) == "" {
		s.WriteString("unknown version")
	} else {
		s.WriteString(b.VersionName)
	}
	var extra []string
	if b.VersionCode != 0 {
		extra = append(extra, "build "+strconv.FormatInt(b.VersionCode, 10))
	}
	if strings.TrimSpace(b.Commit) != "" {
		extra = append(extra, b.Commit)
	}
	if len(extra) > 0 {
		s.WriteString(" (" + strings.Join(extra, ", ") + ")")
	}
	return s.String()
}

// Account is what the health summary reads from one account: never its ID, name or address.
type Account struct {
	Network string
	State   string
	// NeedsAttention is set while the account needs the user; Reason is its reason code.
	NeedsAttention bool
	Reason         string
}

// Inputs are everything gathered for a report, before the choices and redaction apply.
type Inputs struct {
	Description string
	Build       Build
	BuildID     string
	Platform    string
	Device      map[string]string
	CoreLog     []string
	// AppLog is nil when the builder has no app log (Core); then no logs/app.log is written.
	AppLog []string
	// Diagnostics is the diagnostics snapshot JSON, or nil when unavailable.
	Diagnostics   json.RawMessage
	Accounts      []Account
	ScreenshotPNG []byte
	CreatedAt     string
	// Notes are extra lines for report.txt, such as a part that is unavailable.
	Notes []string
}

// Included lists the parts the report holds for choices, in the app's words.
func Included(in Inputs, c Choices) []string {
	out := []string{"app version"}
	if c.Device {
		out = append(out, "device and OS")
	}
	if c.Health {
		out = append(out, "network and account health")
	}
	if c.Logs {
		out = append(out, "recent logs")
	}
	if c.Diagnostics && in.Diagnostics != nil {
		out = append(out, "diagnostics snapshot")
	}
	if c.Screenshot && in.ScreenshotPNG != nil {
		out = append(out, "screenshot")
	}
	return out
}

type networkHealth struct {
	Network          string         `json:"network"`
	Accounts         int            `json:"accounts"`
	NeedingAttention int            `json:"needing_attention"`
	States           map[string]int `json:"states"`
	AttentionReasons map[string]int `json:"attention_reasons,omitempty"`
}

type healthSummary struct {
	Accounts         int             `json:"accounts"`
	NeedingAttention int             `json:"needing_attention"`
	Networks         []networkHealth `json:"networks"`
}

func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "unknown"
	}
	return s
}

// AccountHealthSummary is the per-network account health summary: counts and reason codes only,
// never account IDs, names or addresses.
func AccountHealthSummary(accounts []Account) any {
	out := healthSummary{Accounts: len(accounts), Networks: []networkHealth{}}
	byNetwork := map[string]*networkHealth{}
	for _, a := range accounts {
		if a.NeedsAttention {
			out.NeedingAttention++
		}
		n := orUnknown(a.Network)
		h := byNetwork[n]
		if h == nil {
			h = &networkHealth{Network: n, States: map[string]int{}}
			byNetwork[n] = h
		}
		h.Accounts++
		h.States[orUnknown(a.State)]++
		if a.NeedsAttention {
			h.NeedingAttention++
			if strings.TrimSpace(a.Reason) != "" {
				if h.AttentionReasons == nil {
					h.AttentionReasons = map[string]int{}
				}
				h.AttentionReasons[a.Reason]++
			}
		}
	}
	names := make([]string, 0, len(byNetwork))
	for n := range byNetwork {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		out.Networks = append(out.Networks, *byNetwork[n])
	}
	return out
}

// prettyJSON writes v with a 4-space indent, like the app's pretty printer, without HTML escapes.
func prettyJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "    ")
	if err := enc.Encode(v); err != nil {
		return "{}"
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

type appInfo struct {
	Platform      string `json:"platform"`
	Version       string `json:"version"`
	Build         int64  `json:"build,omitempty"`
	WhatsNewBuild string `json:"whats_new_build,omitempty"`
	Commit        string `json:"commit,omitempty"`
}

// Files are the files the report holds for choices, each text file passed through the redactor.
func Files(in Inputs, c Choices) []File {
	red := func(s string) string { return Redact(s, c.IncludePersonal) }
	var report strings.Builder
	report.WriteString("mux feedback\n")
	report.WriteString("Created: " + in.CreatedAt + "\n")
	report.WriteString("Version: " + in.Build.Line())
	if in.BuildID != "" {
		report.WriteString(", build ID " + in.BuildID)
	}
	report.WriteString("\n")
	personal := "masked"
	if c.IncludePersonal {
		personal = "included"
	}
	report.WriteString("Personal data: " + personal + "\n")
	report.WriteString("Includes: " + strings.Join(Included(in, c), ", ") + "\n")
	for _, n := range in.Notes {
		report.WriteString(n + "\n")
	}
	report.WriteString("\n")
	desc := strings.TrimSpace(in.Description)
	if desc == "" {
		desc = "(no description)"
	}
	report.WriteString(desc + "\n")

	out := []File{
		{Name: "report.txt", Text: red(report.String())},
		{Name: "app.json", Text: red(prettyJSON(appInfo{Platform: in.Platform, Version: in.Build.VersionName,
			Build: in.Build.VersionCode, WhatsNewBuild: in.BuildID, Commit: in.Build.Commit}))},
	}
	if c.Device {
		device := in.Device
		if device == nil {
			device = map[string]string{}
		}
		out = append(out, File{Name: "device.json", Text: red(prettyJSON(device))})
	}
	if c.Health {
		out = append(out, File{Name: "health.json", Text: red(prettyJSON(AccountHealthSummary(in.Accounts)))})
	}
	if c.Diagnostics && in.Diagnostics != nil {
		var buf bytes.Buffer
		text := string(in.Diagnostics)
		if json.Indent(&buf, in.Diagnostics, "", "    ") == nil {
			text = buf.String()
		}
		out = append(out, File{Name: "diagnostics.json", Text: red(text)})
	}
	if c.Logs {
		out = append(out, File{Name: "logs/core.log", Text: red(strings.Join(in.CoreLog, "\n") + "\n")})
		if in.AppLog != nil {
			out = append(out, File{Name: "logs/app.log", Text: red(strings.Join(in.AppLog, "\n") + "\n")})
		}
	}
	if c.Screenshot && in.ScreenshotPNG != nil {
		out = append(out, File{Name: "screenshot.png", Bytes: in.ScreenshotPNG})
	}
	return out
}

// EmailBody is a short email body: the user's text is in the attachment, so the body only points
// to it.
func EmailBody(b Build) string {
	return "Feedback report for mux " + b.Line() + " is attached as a ZIP.\n\nWhat happened:\n\n"
}

// ZipName is the ZIP's file name, from the report's creation time
// ("2026-12-02T09:27:24Z" → mux-feedback-20261202-092724.zip).
func ZipName(createdAt string) string {
	var digits strings.Builder
	for _, r := range createdAt {
		if r >= '0' && r <= '9' && digits.Len() < 14 {
			digits.WriteRune(r)
		}
	}
	d := digits.String() + strings.Repeat("0", 14-digits.Len())
	return "mux-feedback-" + d[:8] + "-" + d[8:] + ".zip"
}

// SizeLabel is a human size ("84 KB").
func SizeLabel(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%d KB", (n+512)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(int(float64(n)/1024/1024*10))/10)
}
