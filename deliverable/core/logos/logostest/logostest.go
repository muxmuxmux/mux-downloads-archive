// Package logostest makes test mark certificates and a fake DNS for sender-logo tests: a test root
// and intermediate, and leaves with the BIMI EKU, SANs, a mark type and a logotype extension
// (sender-logos.md "BIMI"). Only tests import it.
package logostest

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// SVG is a small SVG Tiny PS logo: a green square with a white circle.
const SVG = `<svg xmlns="http://www.w3.org/2000/svg" version="1.2" baseProfile="tiny-ps" viewBox="0 0 100 100"><title>Bank</title><rect width="100" height="100" fill="#0a4"/><circle cx="50" cy="50" r="30" fill="#fff"/></svg>`

var (
	oidBIMIEKU  = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 3, 31}
	oidLogotype = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 12}
	oidMarkType = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 53087, 1, 13}
	oidSHA256   = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
)

func der(class, tag int, compound bool, children ...[]byte) []byte {
	b, err := asn1.Marshal(asn1.RawValue{Class: class, Tag: tag, IsCompound: compound, Bytes: bytes.Join(children, nil)})
	if err != nil {
		panic(err)
	}
	return b
}

func seq(children ...[]byte) []byte {
	return der(asn1.ClassUniversal, asn1.TagSequence, true, children...)
}

func ia5(s string) []byte { return der(asn1.ClassUniversal, asn1.TagIA5String, false, []byte(s)) }

// logotypeExt builds RFC 3709's extension with one subject logo: its sha256 hash and URI.
func logotypeExt(hash []byte, uri string) []byte {
	oid, _ := asn1.Marshal(oidSHA256)
	octets := der(asn1.ClassUniversal, asn1.TagOctetString, false, hash)
	details := seq(ia5("image/svg+xml"), seq(seq(seq(oid), octets)), seq(ia5(uri)))
	data := der(asn1.ClassContextSpecific, 0, true, seq(seq(details))) // direct [0] LogotypeData
	return seq(der(asn1.ClassContextSpecific, 2, true, data))          // subjectLogo [2]
}

// PKI is a test mark-certificate authority: a root and an intermediate.
type PKI struct {
	root, inter       *x509.Certificate
	rootKey, interKey *ecdsa.PrivateKey
	// Pool holds the root.
	Pool *x509.CertPool
}

var serial atomic.Int64

func newCert(t testing.TB, tmpl, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl.SerialNumber = big.NewInt(serial.Add(1))
	if parent == nil {
		parent, parentKey = tmpl, key
	}
	raw, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(raw)
	if err != nil {
		t.Fatal(err)
	}
	return c, key
}

// NewPKI makes a root and an intermediate valid for a day.
func NewPKI(t testing.TB, name string) *PKI {
	now := time.Now()
	p := &PKI{}
	p.root, p.rootKey = newCert(t, &x509.Certificate{Subject: pkix.Name{CommonName: name + " Test Mark Root"}, NotBefore: now.Add(-time.Hour),
		NotAfter: now.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, nil, nil)
	p.inter, p.interKey = newCert(t, &x509.Certificate{Subject: pkix.Name{CommonName: name + " Test Mark CA"}, NotBefore: now.Add(-time.Hour),
		NotAfter: now.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
		UnknownExtKeyUsage: []asn1.ObjectIdentifier{oidBIMIEKU}}, p.root, p.rootKey)
	p.Pool = x509.NewCertPool()
	p.Pool.AddCert(p.root)
	return p
}

// Leaf describes a mark certificate to issue.
type Leaf struct {
	SANs     []string
	MarkType string
	NotAfter time.Time
	// Logo is the SVG whose hash the logotype extension records.
	Logo []byte
	// EKU adds the BIMI extended key usage.
	EKU bool
	// EmbedOnly records the hash of the embedded (gzipped) copy instead of the SVG's own.
	EmbedOnly bool
}

// LeafPEM issues a mark certificate under the intermediate and returns the PEM chain (leaf first).
func (p *PKI) LeafPEM(t testing.TB, o Leaf) []byte {
	t.Helper()
	sum := sha256.Sum256(o.Logo)
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	_, _ = w.Write(o.Logo)
	_ = w.Close()
	uri := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(gz.Bytes())
	hash := sum[:]
	if o.EmbedOnly {
		s := sha256.Sum256(gz.Bytes())
		hash = s[:]
	}
	tmpl := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "Bank", Organization: []string{"Bank"}},
		NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: o.NotAfter, DNSNames: o.SANs,
		KeyUsage:        x509.KeyUsageDigitalSignature,
		ExtraExtensions: []pkix.Extension{{Id: oidLogotype, Value: logotypeExt(hash, uri)}},
	}
	if o.MarkType != "" {
		tmpl.Subject.ExtraNames = []pkix.AttributeTypeAndValue{{Type: oidMarkType, Value: o.MarkType}}
	}
	if o.EKU {
		tmpl.UnknownExtKeyUsage = []asn1.ObjectIdentifier{oidBIMIEKU}
	}
	leaf, _ := newCert(t, tmpl, p.inter, p.interKey)
	var out bytes.Buffer
	_ = pem.Encode(&out, &pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})
	_ = pem.Encode(&out, &pem.Block{Type: "CERTIFICATE", Bytes: p.inter.Raw})
	return out.Bytes()
}

// DNS answers TXT lookups from Records and remembers what was asked; a missing name is not found.
type DNS struct {
	mu      sync.Mutex
	Records map[string][]string
	asked   []string
}

// LookupTXT answers from Records.
func (f *DNS) LookupTXT(_ context.Context, name string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, name)
	if r, ok := f.Records[name]; ok {
		return r, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

// Asked returns the names looked up so far.
func (f *DNS) Asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}
