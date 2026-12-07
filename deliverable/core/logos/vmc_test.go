package logos

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"testing"
	"time"

	"most/core/logos/logostest"
)

func TestValidateEvidence(t *testing.T) {
	pki := logostest.NewPKI(t, "Trusted")
	other := logostest.NewPKI(t, "Unknown")
	svg := []byte(logostest.SVG)
	now := time.Now()
	ok := logostest.Leaf{SANs: []string{"bank.example"}, MarkType: "Registered Mark", NotAfter: now.Add(12 * time.Hour), Logo: svg, EKU: true}

	ev, err := ValidateEvidence(pki.LeafPEM(t, ok), svg, "bank.example", pki.Pool, now)
	if err != nil || !ev.Verified {
		t.Fatalf("valid VMC: %+v, %v", ev, err)
	}
	cmc := ok
	cmc.MarkType = "Prior Use Mark"
	if ev, err = ValidateEvidence(pki.LeafPEM(t, cmc), svg, "bank.example", pki.Pool, now); err != nil || ev.Verified {
		t.Fatalf("valid CMC: %+v, %v", ev, err)
	}
	sel := ok
	sel.SANs = []string{"default._bimi.bank.example"}
	if _, err = ValidateEvidence(pki.LeafPEM(t, sel), svg, "bank.example", pki.Pool, now); err != nil {
		t.Fatalf("selector SAN: %v", err)
	}
	emb := ok
	emb.EmbedOnly = true
	if _, err = ValidateEvidence(pki.LeafPEM(t, emb), svg, "bank.example", pki.Pool, now); err != nil {
		t.Fatalf("hash of the embedded copy: %v", err)
	}

	cases := []struct {
		name string
		pem  []byte
		svg  []byte
		at   time.Time
		pool *x509.CertPool
		want error
	}{
		{"expired", pki.LeafPEM(t, logostest.Leaf{SANs: ok.SANs, NotAfter: now.Add(-time.Hour), Logo: svg, EKU: true}), svg, now, pki.Pool, ErrExpired},
		{"checked after expiry", pki.LeafPEM(t, ok), svg, now.Add(13 * time.Hour), pki.Pool, ErrExpired},
		{"wrong SAN", pki.LeafPEM(t, logostest.Leaf{SANs: []string{"bank-example.example", "sub.bank.example"}, NotAfter: ok.NotAfter, Logo: svg, EKU: true}), svg, now, pki.Pool, ErrWrongDomain},
		{"hash mismatch", pki.LeafPEM(t, ok), []byte(logostest.SVG + " "), now, pki.Pool, ErrLogoMismatch},
		{"embedded copy differs", pki.LeafPEM(t, emb), []byte(logostest.SVG + " "), now, pki.Pool, ErrLogoMismatch},
		{"untrusted root", other.LeafPEM(t, ok), svg, now, pki.Pool, ErrUntrusted},
		{"no BIMI EKU", pki.LeafPEM(t, logostest.Leaf{SANs: ok.SANs, NotAfter: ok.NotAfter, Logo: svg}), svg, now, pki.Pool, ErrNotMarkCert},
		{"no certificate", []byte("not a pem"), svg, now, pki.Pool, ErrNoCertificate},
		{"bundled roots only", pki.LeafPEM(t, ok), svg, now, Roots(), ErrUntrusted},
	}
	for _, c := range cases {
		if _, err := ValidateEvidence(c.pem, c.svg, "bank.example", c.pool, c.at); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

// TestBundledRoots: the bundled MVA roots parse.
func TestBundledRoots(t *testing.T) {
	n := 0
	for rest := mvarcsPEM; ; {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			break
		}
		if _, err := x509.ParseCertificate(b.Bytes); err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n < 4 {
		t.Fatalf("%d bundled roots", n)
	}
}
