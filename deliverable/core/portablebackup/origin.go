package portablebackup

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
)

const MaxTransferBytes = maxUnifiedStream

type archiveOrigin struct {
	Version   int    `json:"version"`
	PublicKey string `json:"public_key"`
	Signature string `json:"signature"`
}

func originMessage(m manifest) ([]byte, error) {
	header := *m.Unified
	header.Origin = &archiveOrigin{Version: 1, PublicKey: header.Origin.PublicKey}
	m.Unified = &header
	return json.Marshal(m)
}

func signOrigin(m *manifest, key ed25519.PrivateKey) error {
	if len(key) != ed25519.PrivateKeySize || !m.Unified.Encrypted {
		return errInvalid
	}
	public := key.Public().(ed25519.PublicKey)
	m.Unified.Origin = &archiveOrigin{Version: 1, PublicKey: base64.RawURLEncoding.EncodeToString(public)}
	message, err := originMessage(*m)
	if err != nil {
		return err
	}
	m.Unified.Origin.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, message))
	return nil
}

func validOrigin(m manifest) bool {
	origin := m.Unified.Origin
	if origin == nil {
		return true
	}
	if origin.Version != 1 || !m.Unified.Encrypted {
		return false
	}
	public, err := base64.RawURLEncoding.Strict().DecodeString(origin.PublicKey)
	if err != nil || len(public) != ed25519.PublicKeySize {
		return false
	}
	signature, err := base64.RawURLEncoding.Strict().DecodeString(origin.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return false
	}
	message, err := originMessage(m)
	return err == nil && ed25519.Verify(public, message, signature)
}

func (m UnifiedManifest) OriginID() string {
	if m.Origin == nil {
		return ""
	}
	digest := sha256.Sum256([]byte(m.Origin.PublicKey))
	return hex.EncodeToString(digest[:])
}

func OriginID(key ed25519.PrivateKey) string {
	m := UnifiedManifest{Origin: &archiveOrigin{PublicKey: base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))}}
	return m.OriginID()
}
