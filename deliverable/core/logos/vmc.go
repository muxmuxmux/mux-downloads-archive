package logos

import (
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	_ "embed"
	"encoding/asn1"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"hash"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Mark certificate validation (sender-logos.md "BIMI", step 4).

//go:embed roots/mvarcs.pem
var mvarcsPEM []byte

var (
	rootsOnce sync.Once
	roots     *x509.CertPool
)

// Roots is the bundled set of mark-certificate roots the Mark Verifying Authorities publish
// (MVARCS, deliverable/deps.lock).
func Roots() *x509.CertPool {
	rootsOnce.Do(func() {
		roots = x509.NewCertPool()
		roots.AppendCertsFromPEM(mvarcsPEM)
	})
	return roots
}

var (
	// ErrNoCertificate means the evidence holds no certificate.
	ErrNoCertificate = errors.New("no certificate in the evidence")
	// ErrUntrusted means the chain does not reach a recognised mark-certificate root.
	ErrUntrusted = errors.New("certificate not issued by a recognised mark verifying authority")
	// ErrExpired means the certificate (or one in its chain) is expired or not yet valid.
	ErrExpired = errors.New("certificate expired or not yet valid")
	// ErrNotMarkCert means the certificate lacks the BIMI extended key usage.
	ErrNotMarkCert = errors.New("not a mark certificate")
	// ErrWrongDomain means the certificate's names do not cover the domain.
	ErrWrongDomain = errors.New("certificate does not cover the domain")
	// ErrLogoMismatch means the certificate's logo hash does not match the fetched SVG.
	ErrLogoMismatch = errors.New("certificate logo does not match the published SVG")
)

var (
	oidBIMIEKU      = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 3, 31}
	oidLogotype     = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 12}
	oidMarkType     = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 53087, 1, 13}
	oidSHA1         = asn1.ObjectIdentifier{1, 3, 14, 3, 2, 26}
	oidSHA256       = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	oidSHA384       = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 2}
	oidSHA512       = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 3}
	verifiedMarkTyp = map[string]bool{"registered mark": true, "government mark": true}
)

// Evidence is what a valid mark certificate says.
type Evidence struct {
	// Verified is true for a Verified Mark Certificate (a registered or government mark); false for
	// a Common Mark Certificate.
	Verified bool
	// MarkType is the subject's mark type as written, when present.
	MarkType string
}

// ValidateEvidence checks a BIMI a= PEM chain for domain against roots at now, and that its
// logotype hash covers svg, the logo fetched from l=.
func ValidateEvidence(pemData, svg []byte, domain string, roots *x509.CertPool, now time.Time) (*Evidence, error) {
	var certs []*x509.Certificate
	for rest := pemData; ; {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, ErrNoCertificate
		}
		certs = append(certs, c)
	}
	if len(certs) == 0 {
		return nil, ErrNoCertificate
	}
	// The file starts with the mark certificate; a CA first is out of order.
	leaf := certs[0]
	if leaf.IsCA {
		return nil, ErrNoCertificate
	}
	if now.After(leaf.NotAfter) || now.Before(leaf.NotBefore) {
		return nil, ErrExpired
	}
	inter := x509.NewCertPool()
	for _, c := range certs[1:] {
		inter.AddCert(c)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, CurrentTime: now,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		var inv x509.CertificateInvalidError
		if errors.As(err, &inv) && inv.Reason == x509.Expired {
			return nil, ErrExpired
		}
		return nil, ErrUntrusted
	}
	bimi := false
	for _, o := range leaf.UnknownExtKeyUsage {
		if o.Equal(oidBIMIEKU) {
			bimi = true
		}
	}
	if !bimi {
		return nil, ErrNotMarkCert
	}
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	covered := false
	for _, n := range leaf.DNSNames {
		n = strings.ToLower(strings.TrimSuffix(n, "."))
		if n == domain || n == "default._bimi."+domain {
			covered = true
		}
	}
	if !covered {
		return nil, ErrWrongDomain
	}
	var ext []byte
	for _, e := range leaf.Extensions {
		if e.Id.Equal(oidLogotype) {
			ext = e.Value
		}
	}
	if ext == nil || !logoMatches(ext, svg) {
		return nil, ErrLogoMismatch
	}
	ev := &Evidence{}
	for _, n := range leaf.Subject.Names {
		if n.Type.Equal(oidMarkType) {
			if s, ok := n.Value.(string); ok {
				ev.MarkType = s
				ev.Verified = verifiedMarkTyp[strings.ToLower(strings.TrimSpace(s))]
			}
		}
	}
	return ev, nil
}

// logotypeDetails is RFC 3709's LogotypeDetails: the image's media type, its hashes and URIs.
type logotypeDetails struct {
	hashes []hashValue
	uris   []string
}

type hashValue struct {
	alg asn1.ObjectIdentifier
	sum []byte
}

// logoMatches reports whether a logotype extension vouches for svg: a hash of the SVG itself, or a
// hash of an embedded data: copy that is byte for byte the SVG (once ungzipped).
func logoMatches(ext, svg []byte) bool {
	var found []logotypeDetails
	walkDetails(ext, 0, &found)
	for _, d := range found {
		for _, h := range d.hashes {
			if digestEqual(h, svg) {
				return true
			}
		}
		for _, u := range d.uris {
			raw, ok := dataURI(u)
			if !ok {
				continue
			}
			plain := raw
			if len(raw) > 2 && raw[0] == 0x1f && raw[1] == 0x8b {
				if zr, err := gzip.NewReader(bytes.NewReader(raw)); err == nil {
					if b, err := io.ReadAll(io.LimitReader(zr, 1<<20)); err == nil {
						plain = b
					}
				}
			}
			if !bytes.Equal(plain, svg) {
				continue
			}
			for _, h := range d.hashes {
				if digestEqual(h, raw) || digestEqual(h, plain) {
					return true
				}
			}
		}
	}
	return false
}

func digestEqual(h hashValue, data []byte) bool {
	var f func() hash.Hash
	switch {
	case h.alg.Equal(oidSHA256):
		f = sha256.New
	case h.alg.Equal(oidSHA384):
		f = sha512.New384
	case h.alg.Equal(oidSHA512):
		f = sha512.New
	case h.alg.Equal(oidSHA1):
		f = sha1.New
	default:
		return false
	}
	w := f()
	w.Write(data)
	return bytes.Equal(w.Sum(nil), h.sum) && len(h.sum) > 0
}

// dataURI decodes a data: URI's payload.
func dataURI(u string) ([]byte, bool) {
	rest, ok := strings.CutPrefix(u, "data:")
	if !ok {
		return nil, false
	}
	meta, payload, ok := strings.Cut(rest, ",")
	if !ok {
		return nil, false
	}
	if strings.HasSuffix(strings.ToLower(meta), ";base64") {
		b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(payload), ""))
		return b, err == nil
	}
	s, err := url.PathUnescape(payload)
	return []byte(s), err == nil
}

// walkDetails finds every LogotypeDetails in DER, whatever wraps it: SEQUENCE { IA5String,
// SEQUENCE OF HashAlgAndValue, SEQUENCE OF IA5String }.
func walkDetails(der []byte, depth int, out *[]logotypeDetails) {
	if depth > 12 {
		return
	}
	for len(der) > 0 {
		var v asn1.RawValue
		rest, err := asn1.Unmarshal(der, &v)
		if err != nil {
			return
		}
		der = rest
		if !v.IsCompound {
			continue
		}
		if d, ok := asDetails(v); ok {
			*out = append(*out, d)
			continue
		}
		walkDetails(v.Bytes, depth+1, out)
	}
}

func asDetails(v asn1.RawValue) (logotypeDetails, bool) {
	var d logotypeDetails
	if v.Class != asn1.ClassUniversal || v.Tag != asn1.TagSequence {
		return d, false
	}
	var media, hashes, uris asn1.RawValue
	rest, err := asn1.Unmarshal(v.Bytes, &media)
	if err != nil || media.Class != asn1.ClassUniversal || media.Tag != asn1.TagIA5String {
		return d, false
	}
	if rest, err = asn1.Unmarshal(rest, &hashes); err != nil || hashes.Tag != asn1.TagSequence {
		return d, false
	}
	if _, err = asn1.Unmarshal(rest, &uris); err != nil || uris.Tag != asn1.TagSequence {
		return d, false
	}
	for hb := hashes.Bytes; len(hb) > 0; {
		var hv struct {
			Alg struct {
				Algorithm  asn1.ObjectIdentifier
				Parameters asn1.RawValue `asn1:"optional"`
			}
			Value []byte
		}
		if hb, err = asn1.Unmarshal(hb, &hv); err != nil {
			return d, false
		}
		d.hashes = append(d.hashes, hashValue{hv.Alg.Algorithm, hv.Value})
	}
	for ub := uris.Bytes; len(ub) > 0; {
		var s string
		if ub, err = asn1.UnmarshalWithParams(ub, &s, "ia5"); err != nil {
			return d, false
		}
		d.uris = append(d.uris, s)
	}
	return d, len(d.hashes) > 0
}
