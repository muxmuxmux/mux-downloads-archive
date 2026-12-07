package bitchat

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"

	"github.com/flynn/noise"
	"golang.org/x/crypto/curve25519"
)

// Identity is this device's Bitchat identity: a Curve25519 static key for Noise and an Ed25519
// signing key. It lives only in the secret store (bitchat.md "Identity").
type Identity struct {
	NoisePrivate []byte
	NoisePublic  []byte
	Signing      ed25519.PrivateKey
}

// NewIdentity creates a fresh identity.
func NewIdentity(rnd io.Reader) (*Identity, error) {
	if rnd == nil {
		rnd = rand.Reader
	}
	kp, err := noise.DH25519.GenerateKeypair(rnd)
	if err != nil {
		return nil, err
	}
	_, sk, err := ed25519.GenerateKey(rnd)
	if err != nil {
		return nil, err
	}
	return &Identity{NoisePrivate: kp.Private, NoisePublic: kp.Public, Signing: sk}, nil
}

type identityJSON struct {
	Noise   []byte `json:"noise_private"`
	Signing []byte `json:"signing_seed"`
}

// MarshalJSON keeps only the private halves; the public keys are derived again on load.
func (id *Identity) MarshalJSON() ([]byte, error) {
	return json.Marshal(identityJSON{Noise: id.NoisePrivate, Signing: id.Signing.Seed()})
}

// UnmarshalJSON restores an identity saved by MarshalJSON.
func (id *Identity) UnmarshalJSON(b []byte) error {
	var j identityJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	if len(j.Noise) != 32 || len(j.Signing) != ed25519.SeedSize {
		return errors.New("bitchat: bad identity")
	}
	pub, err := curve25519.X25519(j.Noise, curve25519.Basepoint)
	if err != nil {
		return err
	}
	id.NoisePrivate, id.NoisePublic, id.Signing = j.Noise, pub, ed25519.NewKeyFromSeed(j.Signing)
	return nil
}

// SigningPublic is the Ed25519 public key.
func (id *Identity) SigningPublic() ed25519.PublicKey { return id.Signing.Public().(ed25519.PublicKey) }

// PeerID is the identity's mesh ID.
func (id *Identity) PeerID() PeerID { return PeerIDOf(id.NoisePublic) }

// Fingerprint is the hex SHA-256 of the Noise static public key, the stable identity.
func (id *Identity) Fingerprint() string { return Fingerprint(id.NoisePublic) }

// PeerIDOf derives a peer ID from a Noise static public key.
func PeerIDOf(noiseKey []byte) PeerID {
	sum := sha256.Sum256(noiseKey)
	var p PeerID
	copy(p[:], sum[:IDSize])
	return p
}

// Fingerprint is the hex SHA-256 of a Noise static public key.
func Fingerprint(noiseKey []byte) string {
	sum := sha256.Sum256(noiseKey)
	return hex.EncodeToString(sum[:])
}

// String is the peer ID in lowercase hex.
func (p PeerID) String() string { return hex.EncodeToString(p[:]) }

// ParsePeerID reads a 16-character hex peer ID.
func ParsePeerID(s string) (PeerID, error) {
	var p PeerID
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != IDSize {
		return p, errors.New("bitchat: bad peer ID")
	}
	copy(p[:], b)
	return p, nil
}

// Sign sets the packet's Ed25519 signature over its signing pre-image.
func (id *Identity) Sign(p *Packet) error {
	pre, err := p.SigningBytes()
	if err != nil {
		return err
	}
	p.Signature = ed25519.Sign(id.Signing, pre)
	return nil
}

// Verify checks a received packet's signature against an Ed25519 public key.
func Verify(p *Packet, key []byte) bool {
	if len(p.Signature) != SignatureSize || len(key) != ed25519.PublicKeySize {
		return false
	}
	for _, pre := range p.signingCandidates() {
		if ed25519.Verify(key, pre, p.Signature) {
			return true
		}
	}
	return false
}

// ---- Noise XX sessions ----

var cipherSuite = noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)

const replayWindowSize = 1024

var (
	errReplay         = errors.New("bitchat: replayed or too old nonce")
	errNotEstablished = errors.New("bitchat: no established session")
)

// session is one Noise_XX_25519_ChaChaPoly_SHA256 session with a peer. Transport messages carry
// an explicit 4-byte big-endian nonce, checked against a sliding replay window.
type session struct {
	hs           *noise.HandshakeState
	initiator    bool
	send, recv   noise.Cipher
	sendNonce    uint64
	highest      uint64
	window       [replayWindowSize / 64]uint64
	seenAny      bool
	remoteStatic []byte
	startedMS    int64
}

func newSession(id *Identity, initiator bool, rnd io.Reader) (*session, error) {
	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite: cipherSuite, Random: rnd, Pattern: noise.HandshakeXX, Initiator: initiator,
		StaticKeypair: noise.DHKey{Private: id.NoisePrivate, Public: id.NoisePublic},
	})
	if err != nil {
		return nil, err
	}
	return &session{hs: hs, initiator: initiator}, nil
}

func (s *session) established() bool { return s.send != nil }

// write produces the next handshake message.
func (s *session) write() ([]byte, error) {
	msg, cs0, cs1, err := s.hs.WriteMessage(nil, nil)
	if err != nil {
		return nil, err
	}
	s.finish(cs0, cs1)
	return msg, nil
}

// read consumes a handshake message.
func (s *session) read(msg []byte) error {
	_, cs0, cs1, err := s.hs.ReadMessage(nil, msg)
	if err != nil {
		return err
	}
	s.finish(cs0, cs1)
	return nil
}

func (s *session) finish(cs0, cs1 *noise.CipherState) {
	if cs0 == nil || cs1 == nil {
		return
	}
	// The initiator sends with the first cipher state, the responder with the second.
	if s.initiator {
		s.send, s.recv = cs0.Cipher(), cs1.Cipher()
	} else {
		s.send, s.recv = cs1.Cipher(), cs0.Cipher()
	}
	s.remoteStatic = s.hs.PeerStatic()
	s.hs = nil
}

// encrypt seals plaintext as nonce(4, big-endian) || ciphertext || tag.
func (s *session) encrypt(plaintext []byte) ([]byte, error) {
	if !s.established() {
		return nil, errNotEstablished
	}
	if s.sendNonce >= 0xFFFFFFFF {
		return nil, errors.New("bitchat: nonce exhausted")
	}
	n := s.sendNonce
	s.sendNonce++
	out := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(plaintext)+16), uint32(n))
	return s.send.Encrypt(out, n, nil, plaintext), nil
}

// decrypt opens a transport message, rejecting replayed and too-old nonces.
func (s *session) decrypt(msg []byte) ([]byte, error) {
	if !s.established() {
		return nil, errNotEstablished
	}
	if len(msg) < 4+16 {
		return nil, errMalformed
	}
	n := uint64(binary.BigEndian.Uint32(msg[:4]))
	if !s.nonceFresh(n) {
		return nil, errReplay
	}
	pt, err := s.recv.Decrypt(nil, n, nil, msg[4:])
	if err != nil {
		return nil, err
	}
	s.markNonce(n)
	return pt, nil
}

func (s *session) nonceFresh(n uint64) bool {
	if !s.seenAny || n > s.highest {
		return true
	}
	off := s.highest - n
	if off >= replayWindowSize {
		return false
	}
	return s.window[off/64]&(1<<(off%64)) == 0
}

func (s *session) markNonce(n uint64) {
	if !s.seenAny || n > s.highest {
		shift := uint64(0)
		if s.seenAny {
			shift = n - s.highest
		}
		s.shiftWindow(shift)
		s.highest, s.seenAny = n, true
		s.window[0] |= 1
		return
	}
	off := s.highest - n
	s.window[off/64] |= 1 << (off % 64)
}

// shiftWindow ages the window by k positions (bit i means highest − i was seen).
func (s *session) shiftWindow(k uint64) {
	if k == 0 {
		return
	}
	if k >= replayWindowSize {
		s.window = [replayWindowSize / 64]uint64{}
		return
	}
	words, bits := int(k/64), k%64
	var nw [replayWindowSize / 64]uint64
	for i := len(nw) - 1; i >= 0; i-- {
		src := i - words
		if src < 0 {
			continue
		}
		v := s.window[src] << bits
		if bits > 0 && src > 0 {
			v |= s.window[src-1] >> (64 - bits)
		}
		nw[i] = v
	}
	s.window = nw
}
