package bitchat

import (
	"strings"
	"testing"
	"time"
)

func TestVerifyURLRoundTrip(t *testing.T) {
	id, err := NewIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	s, err := id.VerifyURL("Matus F", now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, "bitchat://verify?v=1&noise=") || !strings.Contains(s, "&nick=Matus%20F&") || strings.Contains(s, "+") {
		t.Fatalf("code: %s", s)
	}
	v, err := ParseVerifyURL(s)
	if err != nil {
		t.Fatal(err)
	}
	if v.Nickname != "Matus F" || v.Fingerprint() != id.Fingerprint() || v.PeerID() != id.PeerID() {
		t.Fatalf("parsed: %+v", v)
	}
	if !v.Valid(now.Add(time.Minute), VerifyMaxAge) {
		t.Fatal("a fresh code is not valid")
	}
	if v.Valid(now.Add(VerifyMaxAge+time.Minute), VerifyMaxAge) {
		t.Fatal("a stale code is valid")
	}
	// Any change to a signed field breaks the signature.
	v.Nickname = "Mallory"
	if v.Valid(now, VerifyMaxAge) {
		t.Fatal("a code with a changed nickname is valid")
	}
}

func TestParseVerifyURLRejects(t *testing.T) {
	for _, s := range []string{
		"https://example.com",
		"bitchat://verify?v=1&noise=00",
		"bitchat://other?v=1",
	} {
		if _, err := ParseVerifyURL(s); err == nil {
			t.Errorf("%s parsed", s)
		}
	}
}
