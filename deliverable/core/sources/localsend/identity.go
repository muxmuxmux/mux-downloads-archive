// Package localsend is a peer of the LocalSend protocol v2 (localsend.md): multicast and HTTP
// discovery, an HTTPS server that receives files after the user's Accept, and a client that sends
// files to a device the user picked. It is written from the protocol document
// (https://github.com/localsend/protocol); nothing is copied from the LocalSend app.
package localsend

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"time"
)

// Identity is the device's self-signed certificate and its key, in PEM. Its fingerprint identifies
// the device to every LocalSend peer.
type Identity struct {
	CertPEM string `json:"cert"`
	KeyPEM  string `json:"key"`
}

// NewIdentity creates an RSA-2048 self-signed certificate, as LocalSend devices use.
func NewIdentity() (*Identity, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	// The name carries nothing: peers identify each other by the fingerprint alone. The long
	// validity means the certificate never has to be replaced for time reasons.
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "LocalSend User"},
		NotBefore:             time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(4096, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return &Identity{
		CertPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		KeyPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
	}, nil
}

// TLS returns the certificate for the server and the client.
func (id *Identity) TLS() (tls.Certificate, error) {
	if id == nil {
		return tls.Certificate{}, errors.New("no LocalSend identity")
	}
	return tls.X509KeyPair([]byte(id.CertPEM), []byte(id.KeyPEM))
}

// Fingerprint is the SHA-256 of the certificate in DER form, as uppercase hex.
func (id *Identity) Fingerprint() string {
	block, _ := pem.Decode([]byte(id.CertPEM))
	if block == nil {
		return ""
	}
	return CertFingerprint(block.Bytes)
}

// CertFingerprint is the LocalSend fingerprint of a DER certificate.
func CertFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// SameFingerprint compares two fingerprints the way LocalSend does, ignoring case.
func SameFingerprint(a, b string) bool {
	return a != "" && strings.EqualFold(a, b)
}
