package api

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
)

// The diagnostic log never contains passwords, cookies, tokens or message text
// (login-and-health.md). Bridges log through zerolog, one JSON object per Write, so the core's
// writer rewrites each line: values under a sensitive key are replaced, and secret-looking
// fragments inside other strings (cookie headers, bearer tokens, URL query tokens) are masked.

const redacted = "[redacted]"

// sensitiveKeys are matched case-insensitively against the whole key.
var sensitiveKeys = map[string]bool{
	// credentials
	"password": true, "passwd": true, "pass": true, "2fa_code": true, "code": true, "otp": true,
	"token": true, "access_token": true, "refresh_token": true, "id_token": true, "auth_token": true,
	"bot_token": true, "session": true, "session_key": true, "session_data": true, "api_hash": true,
	"secret": true, "client_secret": true, "authorization": true, "auth": true, "credentials": true,
	"cookie": true, "cookies": true, "set-cookie": true, "headers": true, "header": true,
	"login_input": true, "input": true, "fields": true, "qr": true, "qr_code": true, "pairing_code": true,
	"secrets_key": true, "private_key": true, "noise_key": true, "identity_key": true, "adv_secret": true, "pickle": true,
	"recovery_key": true, "pickle_key": true, "passphrase": true,
	// Google session cookies by name, as keys of a logged cookie map (chat-networks.md "Google Chat")
	"sid": true, "hsid": true, "ssid": true, "osid": true, "apisid": true, "sapisid": true, "lsid": true,
	"sidcc": true, "compass": true,
	// a one-time code's source view (views.md "One-time codes")
	"match": true, "display": true,
	// message content
	"body": true, "text": true, "content": true, "caption": true, "message_text": true, "formatted_body": true,
	"html": true, "snippet": true, "preview": true, "summary": true, "payload": true, "raw_message": true,
	"data": true, "req_body": true, "resp_body": true, "request_body": true, "response_body": true,
}

func isSensitiveKey(k string) bool {
	k = strings.ToLower(k)
	if sensitiveKeys[k] {
		return true
	}
	for _, suffix := range []string{"_token", "_password", "_secret", "_cookie", "_cookies", "_body", "_text"} {
		if strings.HasSuffix(k, suffix) {
			return true
		}
	}
	return false
}

var secretPatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	// Cookie header strings and single name=value pairs of known session cookies.
	{regexp.MustCompile(`(?i)\b(c_user|xs|datr|fr|sb|lsd|sessionid|ds_user_id|csrftoken|SAPISID|__Secure-[\w-]+|__Host-[\w-]+|SID|HSID|SSID|APISID|OSID|LSID|SIDCC|COMPASS|li_at|JSESSIONID|li_rm|auth_token|ct0|kdt|twid|d|reddit_session|token_v2|loid)=[^;\s"&]+`), "$1=" + redacted},
	// Slack tokens (xoxc-, xoxd-, xoxp-…) and GitHub tokens (ghp_, gho_, github_pat_…).
	{regexp.MustCompile(`\bxox[a-z]-[A-Za-z0-9%-]{8,}`), redacted},
	{regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`), redacted},
	{regexp.MustCompile(`(?i)\b(bearer|oauth)\s+[A-Za-z0-9._~+/=-]{8,}`), "$1 " + redacted},
	{regexp.MustCompile(`(?i)([?&](?:access_token|token|key|fb_dtsg|jazoest|sig|signature|code|auth)=)[^&\s"]+`), "$1" + redacted},
	// Telegram bot tokens.
	{regexp.MustCompile(`\b\d{6,12}:[A-Za-z0-9_-]{30,}\b`), redacted},
}

func redactString(s string) string {
	for _, p := range secretPatterns {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

// redactWriter rewrites each zerolog JSON line before it reaches the log file.
type redactWriter struct{ w io.Writer }

func (r redactWriter) Write(p []byte) (int, error) {
	out, err := redactLine(p)
	if err != nil {
		// Not a JSON line: mask what can be masked and keep it.
		out = []byte(redactString(string(p)))
	}
	if _, err := r.w.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

func redactLine(p []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(p))
	dec.UseNumber()
	var buf bytes.Buffer
	buf.Grow(len(p))
	if err := redactValue(dec, &buf); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

func writeJSONString(buf *bytes.Buffer, s string) {
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	buf.Truncate(buf.Len() - 1) // Encode appends a newline
}

func redactValue(dec *json.Decoder, buf *bytes.Buffer) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			buf.WriteByte('{')
			first := true
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return err
				}
				key, _ := kt.(string)
				if !first {
					buf.WriteByte(',')
				}
				first = false
				writeJSONString(buf, key)
				buf.WriteByte(':')
				if isSensitiveKey(key) {
					var skip json.RawMessage
					if err := dec.Decode(&skip); err != nil {
						return err
					}
					if string(skip) == "null" || string(skip) == `""` {
						buf.Write(skip)
					} else {
						writeJSONString(buf, redacted)
					}
					continue
				}
				if err := redactValue(dec, buf); err != nil {
					return err
				}
			}
			if _, err := dec.Token(); err != nil {
				return err
			}
			buf.WriteByte('}')
		case '[':
			buf.WriteByte('[')
			first := true
			for dec.More() {
				if !first {
					buf.WriteByte(',')
				}
				first = false
				if err := redactValue(dec, buf); err != nil {
					return err
				}
			}
			if _, err := dec.Token(); err != nil {
				return err
			}
			buf.WriteByte(']')
		}
	case string:
		writeJSONString(buf, redactString(v))
	case json.Number:
		buf.WriteString(v.String())
	case bool:
		if v {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case nil:
		buf.WriteString("null")
	}
	return nil
}
