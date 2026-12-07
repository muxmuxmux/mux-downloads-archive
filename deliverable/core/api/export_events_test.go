package api

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

func TestExportEventsLogOnlyWhitelistedEnumFields(t *testing.T) {
	var out bytes.Buffer
	c := &Core{log: zerolog.New(&out)}
	c.logExportEvent(exportEvent{Network: "messenger", Event: "browser_destination_rejected", Fields: map[string]string{
		"class": "HttpsOrigin", "origin": "MetaFbsbx", "gesture": "true",
		"url": "https://example.com/private", "title_marker": "has a space", "status": "200",
	}})
	line := out.String()
	for _, want := range []string{`"stage":"android_browser_destination_rejected"`, `"class":"HttpsOrigin"`, `"origin":"MetaFbsbx"`, `"status":"200"`} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %s in %s", want, line)
		}
	}
	for _, leak := range []string{"example.com", "has a space", `"url"`} {
		if strings.Contains(line, leak) {
			t.Errorf("leaked %s in %s", leak, line)
		}
	}
	out.Reset()
	c.logExportEvent(exportEvent{Network: "email", Event: "transfer_body"})
	c.logExportEvent(exportEvent{Network: "instagram", Event: "free text event"})
	if out.Len() != 0 {
		t.Fatalf("unlisted network or event logged: %s", out.String())
	}
}
