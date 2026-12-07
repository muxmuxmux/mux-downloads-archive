package mcpserver

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"slices"
	"strings"
	"time"
)

// Secrets is the encrypted secret store (secrets.Store).
type Secrets interface {
	Get(key string) (string, error)
	Put(key, value string) error
	Delete(key string) error
}

const (
	secretCertKey  = "mcp.tls.key"
	secretCertPEM  = "mcp.tls.cert"
	certLifetime   = 397 * 24 * time.Hour
	certRenewAhead = 30 * 24 * time.Hour
)

// Certificate is the server's TLS identity.
type Certificate struct {
	TLS         tls.Certificate
	PEM         string
	Fingerprint string // SHA-256 of the DER, colon-separated upper-case hex
	IPs         []net.IP
	NotAfter    time.Time
}

// Fingerprint formats a SHA-256 certificate fingerprint.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, len(sum))
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.Join(parts, ":")
}

// loadOrCreateCert returns the stored self-signed certificate when it covers ips and is not near
// expiry, otherwise generates a new one. The private key stays in the secret store.
func loadOrCreateCert(sec Secrets, ips []net.IP, now time.Time) (*Certificate, error) {
	keyPEM, _ := sec.Get(secretCertKey)
	certPEM, _ := sec.Get(secretCertPEM)
	if keyPEM != "" && certPEM != "" {
		if c, err := parseCert(certPEM, keyPEM); err == nil && now.Add(certRenewAhead).Before(c.NotAfter) && coversIPs(c.IPs, ips) {
			return c, nil
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, err
	}
	all := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	for _, ip := range ips {
		if !slices.ContainsFunc(all, ip.Equal) {
			all = append(all, ip)
		}
	}
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Mux MCP server", Organization: []string{"mux"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(certLifetime),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true, // a self-signed leaf that clients add as a trust anchor
		DNSNames:              []string{"localhost"},
		IPAddresses:           all,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}))
	if err := sec.Put(secretCertKey, keyPEM); err != nil {
		return nil, err
	}
	if err := sec.Put(secretCertPEM, certPEM); err != nil {
		return nil, err
	}
	return parseCert(certPEM, keyPEM)
}

func parseCert(certPEM, keyPEM string) (*Certificate, error) {
	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, err
	}
	if len(pair.Certificate) == 0 {
		return nil, errors.New("empty certificate")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	pair.Leaf = leaf
	return &Certificate{TLS: pair, PEM: certPEM, Fingerprint: Fingerprint(leaf.Raw), IPs: leaf.IPAddresses, NotAfter: leaf.NotAfter}, nil
}

func coversIPs(have, want []net.IP) bool {
	for _, ip := range want {
		if !slices.ContainsFunc(have, ip.Equal) {
			return false
		}
	}
	return true
}
