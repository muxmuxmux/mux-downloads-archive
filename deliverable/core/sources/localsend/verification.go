package localsend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const verificationTimeout = 4 * time.Second

var (
	ErrVerificationHTTPSRequired     = errors.New("LocalSend verification requires HTTPS")
	ErrVerificationFingerprintFormat = errors.New("invalid LocalSend verification fingerprint")
	ErrVerificationCertificateTime   = errors.New("LocalSend device certificate is outside its validity period")
	ErrVerificationResponse          = errors.New("invalid LocalSend verification information")
)

// VerificationIdentity contains only the alias and fingerprint proved by HTTPS.
type VerificationIdentity struct {
	Alias       string
	Fingerprint string
}

// VerificationIdentity reads the peer's own alias and certificate through fresh pinned HTTPS.
func (p *Peer) VerificationIdentity(ctx context.Context, d Device) (VerificationIdentity, error) {
	ctx, cancel := context.WithTimeout(ctx, verificationTimeout)
	defer cancel()
	if d.Protocol != "https" {
		return VerificationIdentity{}, ErrVerificationHTTPSRequired
	}
	fingerprint, err := hex.DecodeString(d.Fingerprint)
	if err != nil || len(fingerprint) != sha256.Size {
		return VerificationIdentity{}, ErrVerificationFingerprintFormat
	}
	client, _ := p.client(d)
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.baseURL()+"info", nil)
	if err != nil {
		return VerificationIdentity{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return VerificationIdentity{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return VerificationIdentity{}, &StatusError{Step: "verification info", Code: resp.StatusCode}
	}
	if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
		return VerificationIdentity{}, ErrVerificationResponse
	}
	cert := resp.TLS.PeerCertificates[0]
	now := time.Now()
	fp := CertFingerprint(cert.Raw)
	if !SameFingerprint(d.Fingerprint, fp) {
		return VerificationIdentity{}, ErrFingerprint
	}
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return VerificationIdentity{}, ErrVerificationCertificateTime
	}
	var info Info
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&info); err != nil {
		return VerificationIdentity{}, fmt.Errorf("%w: %w", ErrVerificationResponse, err)
	}
	alias := cleanAlias(info.Alias)
	if alias == "" {
		return VerificationIdentity{}, ErrVerificationResponse
	}
	return VerificationIdentity{Alias: alias, Fingerprint: fp}, nil
}
