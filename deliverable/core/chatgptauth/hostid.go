package chatgptauth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"

	"most/core/secrets"
)

// HostSecretKey holds the per-install Ed25519 key whose JWK thumbprint is ext_agent_host_id.
const HostSecretKey = "muxai/chatgpt/host"

const thumbprintURN = "urn:ietf:params:oauth:jwk-thumbprint:sha-256:"

var hostMu sync.Mutex

type hostKey struct {
	Seed string `json:"seed"`
	ID   string `json:"id"`
}

// HostID returns the install's ext_agent_host_id, creating its key on first use. It is the RFC
// 9278 thumbprint URI of an Ed25519 public key, computed per RFC 7638 for an OKP key.
func HostID(store secrets.Store) (string, error) {
	hostMu.Lock()
	defer hostMu.Unlock()
	v, err := store.Get(HostSecretKey)
	if err == nil {
		var h hostKey
		if json.Unmarshal([]byte(v), &h) == nil && h.ID != "" {
			return h.ID, nil
		}
	} else if !errors.Is(err, secrets.ErrNotFound) {
		return "", err
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return "", err
	}
	id := thumbprintID(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey))
	data, _ := json.Marshal(hostKey{Seed: base64.RawURLEncoding.EncodeToString(seed), ID: id})
	if err := store.Put(HostSecretKey, string(data)); err != nil {
		return "", err
	}
	return id, nil
}

func thumbprintID(pub ed25519.PublicKey) string {
	// RFC 7638: the required members in lexicographic order, no whitespace.
	jwk := `{"crv":"Ed25519","kty":"OKP","x":"` + base64.RawURLEncoding.EncodeToString(pub) + `"}`
	sum := sha256.Sum256([]byte(jwk))
	return thumbprintURN + base64.RawURLEncoding.EncodeToString(sum[:])
}
