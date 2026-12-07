package feedback

import (
	"strings"
	"testing"
)

// The cases of the app's FeedbackRedactionTest.kt, with the same vectors.

func r(s string, personal bool) string { return Redact(s, personal) }

func assertGone(t *testing.T, out string, leaks ...string) {
	t.Helper()
	for _, l := range leaks {
		if strings.Contains(out, l) {
			t.Errorf("leaked %q in:\n%s", l, out)
		}
	}
}

func assertHas(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
}

func TestMasksJSONSecretFields(t *testing.T) {
	line := `{"level":"info","access_token":"ya29.a0AfH6SMBx","password":"hunter2","session_key":"abc","pin_code":1234,"message":"Login"}`
	out := r(line, true)
	assertGone(t, out, "ya29", "hunter2", `"abc"`, "1234")
	assertHas(t, out, `"message":"Login"`)
	if !strings.HasPrefix(out, "{") || !strings.HasSuffix(out, "}") {
		t.Fatalf("not an object: %s", out)
	}
}

func TestMasksHeadersCookiesAndBearer(t *testing.T) {
	text := "Authorization: Bearer abcdefghijklmnop\n" +
		"Cookie: SID=xyz123; HSID=qqq\n" +
		"Set-Cookie: c_user=42; Path=/\n" +
		"X-Api-Key: k-998877\n" +
		"sent with token Bearer zzzzzzzzzzzzzzzz"
	assertGone(t, r(text, true), "abcdefghijklmnop", "xyz123", "HSID=qqq", "c_user=42", "k-998877", "zzzzzzzzzzzzzzzz")
}

func TestMasksKeyValueSecretsInPlainText(t *testing.T) {
	out := r(`GET /cb?code_verifier=v1v2v3&state=ok&api_key=AIza123 password=p@ss secret='s3' otp="9988"`, true)
	assertGone(t, out, "v1v2v3", "AIza123", "p@ss", "s3", "9988")
	assertHas(t, out, "state=ok")
}

func TestMasksSecretsEmbeddedInJSONMessages(t *testing.T) {
	out := r(`{"message":"refresh failed token=abcd1234 for client"}`, true)
	assertGone(t, out, "abcd1234")
	if !strings.HasSuffix(out, `for client"}`) {
		t.Fatalf("out = %s", out)
	}
}

func TestMasksJWTURLCredentialsAndOpaqueKeys(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJhbGljZSJ9.c2lnbmF0dXJlLXZhbHVl"
	key := "A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8S9t0UvWx"
	out := r("jwt "+jwt+" url https://user:pa55@imap.example.com/ key "+key, true)
	assertGone(t, out, jwt, "pa55", key)
	assertHas(t, out, "imap.example.com")
}

func TestSecretsAreMaskedEvenWhenPersonalDataIsIncluded(t *testing.T) {
	out := r(`{"cookie":"datr=1","body":"See you at 5","email":"alice@example.com"}`, true)
	assertGone(t, out, "datr=1")
	assertHas(t, out, "See you at 5", "alice@example.com")
}

func TestMasksEmailsAndPhonesByDefault(t *testing.T) {
	out := r("from alice@example.com to bob.smith+tag@mail.example.org, call +1 613 555 0123 or (613) 555-0199, tel:+16135550100", false)
	assertGone(t, out, "alice@example.com", "bob.smith", "555 0123", "555-0199", "6135550100")
	assertHas(t, out, Email, Phone)
}

func TestMasksNumbersInsideNetworkIdentifiers(t *testing.T) {
	out := r("ghost @whatsapp_16135550101:mux.local and 16135550102@s.whatsapp.net", false)
	assertGone(t, out, "6135550101", "6135550102")
}

func TestDropsMessageTextFieldsByDefault(t *testing.T) {
	out := r(`{"level":"debug","body":"Dinner at 8?","subject":"Hello \"there\"","message":"Message saved"}`, false)
	assertGone(t, out, "Dinner", "there")
	assertHas(t, out, `"message":"Message saved"`, `"body":"`+Text+`"`)
}

func TestLeavesOrdinaryDiagnosticsReadable(t *testing.T) {
	line := `{"level":"warn","network":"telegram","time":"2026-12-02T09:27:24-05:00","attempt":3,"message":"Reconnect in 30s","error":"context deadline exceeded"}`
	if got := r(line, false); got != line {
		t.Fatalf("changed:\n%s\n%s", line, got)
	}
	logcat := "12-02 09:27:24.123  4321  4400 W MuxSync: retry 2 after 1500 ms (version 0.1.0, build 1, 802c6d9)"
	if got := r(logcat, false); got != logcat {
		t.Fatalf("changed:\n%s\n%s", logcat, got)
	}
}

func TestMasksNamesAndIdentifiersInLogFieldsByDefault(t *testing.T) {
	line := `{"level":"warn","network":"whatsapp","ghost_id":"16135550123","expected_name":"Alice Example","portal_receiver":"login-1","user_ids":["a","b"],"message":"Ghost profile drifted"}`
	out := r(line, false)
	assertGone(t, out, "16135550123", "Alice Example", "login-1", `"a"`)
	assertHas(t, out, `"network":"whatsapp"`, `"message":"Ghost profile drifted"`)
	assertHas(t, r(line, true), "Alice Example", "16135550123")
}

// The lookarounds the Kotlin patterns use, re-expressed without them.
func TestLookaroundBoundaries(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		// (?<![A-Za-z0-9_-]) before a secret key: part of a longer word is not a key.
		{"xsid=1 sid=2", "xsid=1 sid=" + Secret},
		// A key inside a quoted value that a rejected match started is still found.
		{`xsid="a password=b"`, `xsid="a password=` + Secret + `"`},
		// (?!\d) after a phone: 16 digits is not a phone number.
		{"+1234567890123456", "+1234567890123456"},
		// (?<![\w+]) before a phone.
		{"v613 555 0123", "v613 555 0123"},
		{"call 613.555.0123.", "call " + Phone + "."},
		// (?<=[_@]) before identifier digits.
		{"x16135550101", "x16135550101"},
		{"user_16135550101", "user_" + Phone},
		// Opaque runs: not when starting with '/', nor letters only.
		{"/" + strings.Repeat("a1", 25), "/" + strings.Repeat("a1", 25)},
		{strings.Repeat("ab", 25), strings.Repeat("ab", 25)},
		{"k " + strings.Repeat("a1", 25) + " k", "k " + Secret + " k"},
	} {
		if got := r(c.in, false); got != c.want {
			t.Errorf("Redact(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
