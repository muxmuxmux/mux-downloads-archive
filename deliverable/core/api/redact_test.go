package api

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

func TestRedactWriter(t *testing.T) {
	var out bytes.Buffer
	log := zerolog.New(redactWriter{&out}).With().Timestamp().Str("network", "messenger").Logger()

	log.Info().Str("password", "hunter2").Str("api_hash", "0123456789abcdef0123").
		Any("cookies", map[string]string{"xs": "SECRETXS", "c_user": "100001"}).
		Str("body", "hello there, secret plan").Int("status_code", 200).Msg("Login step")
	log.Debug().Str("url", "https://example.com/api?access_token=TOKEN123&x=1").
		Str("header", "x").Str("note", "Cookie: c_user=100001; xs=SECRETXS2; datr=DATR").
		Any("event", map[string]any{"content": map[string]any{"body": "message text"}, "sender": "@a"}).
		Msg("Request")
	log.Warn().Str("auth", "Bearer abcdefghijklmnopqrstuvwxyz").Str("bot", "123456789:AAEhBP0av28eVtXfSXZbHuxR2Q4Lh_0123").Msg("x")
	log.Info().Str("empty_token", "").Msg("keeps empty values")

	s := out.String()
	for _, secret := range []string{"hunter2", "0123456789abcdef0123", "SECRETXS", "100001", "secret plan",
		"TOKEN123", "SECRETXS2", "DATR", "message text", "abcdefghijklmnopqrstuvwxyz", "AAEhBP0av28eVtXfSXZbHuxR2Q4Lh_0123"} {
		if strings.Contains(s, secret) {
			t.Errorf("log still contains %q:\n%s", secret, s)
		}
	}
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) != 4 {
		t.Fatalf("want 4 lines, got %d:\n%s", len(lines), s)
	}
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("line is not JSON: %s", l)
		}
		if m["network"] != "messenger" || m["level"] == nil || m["time"] == nil {
			t.Errorf("lost fields: %s", l)
		}
	}
	// Non-secret fields survive, in order.
	if !strings.Contains(lines[0], `"status_code":200`) || !strings.Contains(lines[0], `"message":"Login step"`) {
		t.Errorf("first line lost fields: %s", lines[0])
	}
	if !strings.HasPrefix(lines[0], `{"level":"info","network":"messenger"`) {
		t.Errorf("field order changed: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"sender":"@a"`) || !strings.Contains(lines[1], "x=1") {
		t.Errorf("second line lost fields: %s", lines[1])
	}
	if !strings.Contains(lines[3], `"empty_token":""`) {
		t.Errorf("empty value should stay empty: %s", lines[3])
	}
}

func TestRedactWriterNonJSON(t *testing.T) {
	var out bytes.Buffer
	_, _ = redactWriter{&out}.Write([]byte("plain line xs=SECRET; c_user=1\n"))
	if strings.Contains(out.String(), "SECRET") {
		t.Errorf("non-JSON line not masked: %s", out.String())
	}
}

// Every bridge network's session cookies and tokens are masked inside free text (networks.md).
func TestRedactNetworkSecrets(t *testing.T) {
	for _, s := range []string{
		"li_at=AQEDAexample; JSESSIONID=ajax:123456",
		"auth_token=0123456789abcdef; ct0=abcdef0123456789",
		"d=xoxd-example0123456789; token xoxc-0123456789-example",
		"reddit_session=example0123; token_v2=eyJexample",
		"ghp_0123456789abcdefghijABCDEFGHIJ",
	} {
		out := redactString(s)
		for _, secret := range []string{"AQEDAexample", "ajax:123456", "0123456789abcdef", "abcdef0123456789", "xoxd-example", "xoxc-0123", "example0123", "eyJexample", "ghp_0123"} {
			if strings.Contains(out, secret) {
				t.Errorf("%q kept %q: %q", s, secret, out)
			}
		}
	}
	if got := redactString("chat id=42 ok"); got != "chat id=42 ok" {
		t.Errorf("an ordinary id was redacted: %q", got)
	}
}
