// Package kdeconnect is most's own KDE Connect device on the local network (kdeconnect.md): UDP
// discovery, TLS links with pinned certificates, pairing by verification key, and the share, ping
// and notification packets. It is written from the protocol (version 8); no KDE Connect code is
// copied.
package kdeconnect

import (
	"bytes"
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
	"io"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ProtocolVersion is the KDE Connect protocol version most speaks.
const ProtocolVersion = 8

var deviceIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{32,38}$`)

// ValidDeviceID reports whether id is a device ID KDE Connect accepts.
func ValidDeviceID(id string) bool { return deviceIDPattern.MatchString(id) }

// nameStrip holds the characters KDE Connect removes from device names.
const nameStrip = "\"',;:.!?()[]<>"

// MaxNameLength is the longest device name KDE Connect keeps.
const MaxNameLength = 32

// CleanName applies KDE Connect's device-name filter: the stripped characters go, and the name is
// cut to 32 characters.
func CleanName(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if strings.ContainsRune(nameStrip, r) || r < 0x20 {
			continue
		}
		if n == MaxNameLength {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// Identity is most's KDE Connect device: its ID, private key and self-signed certificate (PEM).
type Identity struct {
	DeviceID string `json:"device_id"`
	KeyPEM   string `json:"key_pem"`
	CertPEM  string `json:"cert_pem"`

	cert *tls.Certificate
}

// NewIdentity creates a device ID and a certificate the way KDE Connect does: subject
// CN=<device ID>, O=KDE, OU=KDE Connect, valid from a year ago to ten years ahead, SHA-512.
func NewIdentity(random io.Reader) (*Identity, error) {
	if random == nil {
		random = rand.Reader
	}
	idBytes := make([]byte, 16)
	if _, err := io.ReadFull(random, idBytes); err != nil {
		return nil, err
	}
	deviceID := hex.EncodeToString(idBytes)
	key, err := ecdsa.GenerateKey(elliptic.P256(), random)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(random, new(big.Int).Lsh(big.NewInt(1), 159))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	name := pkix.Name{CommonName: deviceID, Organization: []string{"KDE"}, OrganizationalUnit: []string{"KDE Connect"}}
	tmpl := &x509.Certificate{
		SerialNumber:       serial,
		Subject:            name,
		Issuer:             name,
		NotBefore:          now.AddDate(-1, 0, 0),
		NotAfter:           now.AddDate(10, 0, 0),
		SignatureAlgorithm: x509.ECDSAWithSHA512,
	}
	der, err := x509.CreateCertificate(random, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return &Identity{
		DeviceID: deviceID,
		KeyPEM:   string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
		CertPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
	}, nil
}

// Certificate is the identity as a TLS certificate.
func (id *Identity) Certificate() (*tls.Certificate, error) {
	if id.cert != nil {
		return id.cert, nil
	}
	c, err := tls.X509KeyPair([]byte(id.CertPEM), []byte(id.KeyPEM))
	if err != nil {
		return nil, err
	}
	if len(c.Certificate) == 0 {
		return nil, errors.New("kdeconnect: identity without certificate")
	}
	c.Leaf, err = x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		return nil, err
	}
	if c.Leaf.Subject.CommonName != id.DeviceID {
		return nil, errors.New("kdeconnect: certificate does not name the device ID")
	}
	id.cert = &c
	return id.cert, nil
}

// CertDER is the identity's certificate in DER.
func (id *Identity) CertDER() []byte {
	c, err := id.Certificate()
	if err != nil {
		return nil
	}
	return c.Certificate[0]
}

// CertFingerprint is the SHA-256 of a DER certificate, in lowercase hex: a device identity's key.
func CertFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// VerificationKey is the key both screens show while pairing (kdeconnect.md "Protocol"): the
// SHA-256 of the two public keys (DER SubjectPublicKeyInfo), the larger first in unsigned byte
// order, then the request's timestamp in decimal; its first 8 hex digits, upper case.
func VerificationKey(certA, certB []byte, timestamp int64) (string, error) {
	a, err := publicKeyDER(certA)
	if err != nil {
		return "", err
	}
	b, err := publicKeyDER(certB)
	if err != nil {
		return "", err
	}
	if bytes.Compare(a, b) < 0 {
		a, b = b, a
	}
	h := sha256.New()
	h.Write(a)
	h.Write(b)
	h.Write([]byte(strconv.FormatInt(timestamp, 10)))
	return strings.ToUpper(hex.EncodeToString(h.Sum(nil))[:8]), nil
}

func publicKeyDER(certDER []byte) ([]byte, error) {
	c, err := x509.ParseCertificate(certDER)
	if err != nil {
		return nil, err
	}
	return c.RawSubjectPublicKeyInfo, nil
}
