package loginbundle

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

const (
	pass   = "correct horse battery"
	digest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	other  = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

var now = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

// Fictional secrets; each must never appear in the sealed bytes.
var secretValues = []string{"abcdwxyzefghstuv", "hunter2-imap-pass-example", "ghp_ExampleExampleExampleExample0000"}

func payload() Payload {
	return Payload{
		Entries: []Entry{
			{Kind: KindGmail, Network: "gmail", Account: "gmail:alice@example.com", Label: "alice@example.com",
				Values: map[string]Secret{"email": "alice@example.com", "app_password": Secret(secretValues[0])}},
			{Kind: KindIncomingMail, Network: "imap", Account: "imap:0011", Label: "bob@example.com",
				Values: map[string]Secret{"email": "bob@example.com", "server": "imap.example.com:993",
					"username": "bob", "password": Secret(secretValues[1])}},
			{Kind: KindGitHubToken, Network: "github", Account: "github:alice", Label: "alice",
				Values: map[string]Secret{"login": "alice", "token": Secret(secretValues[2])}},
		},
		Others: []Other{
			{Network: "telegram", Account: "telegram:1", Label: "Alice", Treatment: Link},
			{Network: "outlook", Account: "outlook:1", Label: "alice@example.com", Treatment: Reauth},
		},
	}
}

func seal(t *testing.T) []byte {
	t.Helper()
	data, _, err := Seal(payload(), Options{Passphrase: pass, ArchiveDigest: digest, Now: now, Fast: true})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRoundTrip(t *testing.T) {
	data := seal(t)
	h, p, err := Open(data, pass, digest, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if h.ExpiresMs-h.CreatedMs != DefaultTTL.Milliseconds() || h.ArchiveDigest != digest || len(h.ExportID) != 32 {
		t.Fatalf("header %+v", h)
	}
	if len(p.Entries) != 3 || p.Entries[2].Values["token"] != Secret(secretValues[2]) || len(p.Others) != 2 {
		t.Fatalf("payload did not round-trip")
	}
}

func TestDefaultKDFCost(t *testing.T) {
	data, h, err := Seal(payload(), Options{Passphrase: pass, ArchiveDigest: digest, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if h.KDF.Name != "argon2id" || h.KDF.Time != 3 || h.KDF.MemoryKiB != 64*1024 || h.KDF.Threads != 4 || len(h.KDF.Salt) != 16 {
		t.Fatalf("kdf %+v", h.KDF)
	}
	if _, _, err = Open(data, pass, digest, now); err != nil {
		t.Fatal(err)
	}
}

func TestNoPlaintextSecrets(t *testing.T) {
	data := seal(t)
	for _, s := range append(secretValues, "alice@example.com", "imap.example.com") {
		if bytes.Contains(data, []byte(s)) {
			t.Fatalf("sealed file contains %q in plaintext", s)
		}
	}
}

func TestPrintingRedacts(t *testing.T) {
	p := payload()
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		out := fmt.Sprintf(format, p)
		for _, s := range secretValues {
			if strings.Contains(out, s) {
				t.Fatalf("%s printed secret %q", format, s)
			}
		}
	}
}

func TestWrongPassphrase(t *testing.T) {
	if _, _, err := Open(seal(t), "correct horse battery!", digest, now); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("got %v", err)
	}
}

func TestTamperedHeaderAndBody(t *testing.T) {
	data := seal(t)
	// Flip the last ciphertext byte.
	body := bytes.Clone(data)
	body[len(body)-1] ^= 1
	if _, _, err := Open(body, pass, digest, now); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("body: %v", err)
	}
	// Extend the expiry inside the header: authenticated, so it fails to open.
	h, _, _, err := ReadHeader(data)
	if err != nil {
		t.Fatal(err)
	}
	old := fmt.Sprintf(`"expires_ms":%d`, h.ExpiresMs)
	forged := bytes.Replace(data, []byte(old), []byte(fmt.Sprintf(`"expires_ms":%d`, h.ExpiresMs+1)), 1)
	if bytes.Equal(forged, data) {
		t.Fatal("expiry not found in header")
	}
	if _, _, err = Open(forged, pass, digest, now); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("header: %v", err)
	}
}

func TestExpiry(t *testing.T) {
	data := seal(t)
	if _, _, err := Open(data, pass, digest, now.Add(DefaultTTL)); !errors.Is(err, ErrExpired) {
		t.Fatalf("at expiry: %v", err)
	}
	if _, _, err := Open(data, pass, digest, now.Add(-time.Hour)); !errors.Is(err, ErrExpired) {
		t.Fatalf("before creation: %v", err)
	}
}

func TestBoundToArchive(t *testing.T) {
	if _, _, err := Open(seal(t), pass, other, now); !errors.Is(err, ErrArchive) {
		t.Fatalf("got %v", err)
	}
}

func TestRejectsWeakPassphraseAndMissingDigest(t *testing.T) {
	if _, _, err := Seal(payload(), Options{Passphrase: "short", ArchiveDigest: digest, Now: now}); !errors.Is(err, ErrWeakPassphrase) {
		t.Fatalf("weak: %v", err)
	}
	if _, _, err := Seal(payload(), Options{Passphrase: pass, Now: now}); err == nil {
		t.Fatal("missing digest accepted")
	}
}

func TestMalformedFiles(t *testing.T) {
	data := seal(t)
	cases := map[string][]byte{
		"empty":     nil,
		"magic":     []byte("MUX-LOGINS/2\n"),
		"truncated": data[:len(Magic)+2],
		"huge len":  append([]byte(Magic), binary.BigEndian.AppendUint32(nil, 1<<30)...),
	}
	// A header asking for an unbounded KDF is refused before any work.
	h, _, _, _ := ReadHeader(data)
	greedy := bytes.Replace(data, []byte(fmt.Sprintf(`"memory_kib":%d`, h.KDF.MemoryKiB)), []byte(`"memory_kib":99999999`), 1)
	cases["greedy kdf"] = fixLen(greedy)
	for name, b := range cases {
		if _, _, err := Open(b, pass, digest, now); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// fixLen rewrites the header length after a header edit changed its size.
func fixLen(data []byte) []byte {
	rest := data[len(Magic)+4:]
	end := bytes.Index(rest, []byte("}")) // header JSON has nested objects; find the closing brace
	depth := 0
	for i, c := range rest {
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				end = i
				break
			}
		}
	}
	out := bytes.Clone(data)
	binary.BigEndian.PutUint32(out[len(Magic):], uint32(end+1))
	return out
}

func TestEveryTreatmentIsKnown(t *testing.T) {
	for network, tr := range Classified() {
		switch tr {
		case Copy, Link, Reauth, PhoneOnly, Never:
		default:
			t.Errorf("%s has treatment %q", network, tr)
		}
	}
	// Single-identity and rotating sign-ins must never be copied.
	for _, n := range []string{"telegram", "signal", "whatsapp", "messenger", "instagram", "googlechat", "matrix",
		"outlook", "muxai", "steam", "gmessages", "line", "kdeconnect", "localsend", "bitchat"} {
		if tr, _ := TreatmentOf(n); tr == Copy {
			t.Errorf("%s must not be copied", n)
		}
	}
	if tr, known := TreatmentOf("brand-new-network"); known || tr == Copy {
		t.Error("an unclassified network must not be copied")
	}
}
