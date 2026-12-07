package bitchat

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Bitchat's QR verification code (views.md "Connect"): the URL the Bitchat apps show and scan to
// verify a peer, bitchat://verify?v=1&noise=…&sign=…&nick=…&ts=…&nonce=…&sig=…. The signature is the
// Ed25519 signature, by the embedded signing key, over the length-prefixed canonical fields.

const verifyContext = "bitchat-verify-v1"

// VerifyMaxAge is how old a scanned verification code may be.
const VerifyMaxAge = 10 * time.Minute

// VerifyCode is a parsed verification code.
type VerifyCode struct {
	Version  int
	NoiseKey []byte
	SignKey  []byte
	Npub     string
	Nickname string
	TS       int64
	Nonce    string
	Sig      []byte
}

func (v *VerifyCode) canonical() []byte {
	var b []byte
	add := func(s string) {
		if len(s) > 255 {
			s = s[:255]
		}
		b = append(b, byte(len(s)))
		b = append(b, s...)
	}
	add(verifyContext)
	add(strconv.Itoa(v.Version))
	add(hex.EncodeToString(v.NoiseKey))
	add(hex.EncodeToString(v.SignKey))
	add(v.Npub)
	add(v.Nickname)
	add(strconv.FormatInt(v.TS, 10))
	add(v.Nonce)
	return b
}

// Fingerprint is the peer's fingerprint, the hex SHA-256 of its Noise key.
func (v *VerifyCode) Fingerprint() string { return Fingerprint(v.NoiseKey) }

// PeerID is the peer's mesh ID.
func (v *VerifyCode) PeerID() PeerID { return PeerIDOf(v.NoiseKey) }

// VerifyURL builds the signed verification code of this identity at now.
func (id *Identity) VerifyURL(nickname string, now time.Time, rnd io.Reader) (string, error) {
	if rnd == nil {
		rnd = rand.Reader
	}
	nonce := make([]byte, 16)
	if _, err := io.ReadFull(rnd, nonce); err != nil {
		return "", err
	}
	v := &VerifyCode{Version: 1, NoiseKey: id.NoisePublic, SignKey: id.SigningPublic(), Nickname: nickname,
		TS: now.Unix(), Nonce: base64.RawURLEncoding.EncodeToString(nonce)}
	v.Sig = ed25519.Sign(id.Signing, v.canonical())
	q := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	return "bitchat://verify?v=1&noise=" + hex.EncodeToString(v.NoiseKey) + "&sign=" + hex.EncodeToString(v.SignKey) +
		"&nick=" + q(v.Nickname) + "&ts=" + strconv.FormatInt(v.TS, 10) + "&nonce=" + v.Nonce +
		"&sig=" + hex.EncodeToString(v.Sig), nil
}

// ParseVerifyURL reads a verification code without checking it.
func ParseVerifyURL(s string) (*VerifyCode, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "bitchat" || u.Host != "verify" {
		return nil, errors.New("bitchat: not a verification code")
	}
	q := u.Query()
	v := &VerifyCode{Npub: q.Get("npub"), Nickname: q.Get("nick"), Nonce: q.Get("nonce")}
	if v.Version, err = strconv.Atoi(q.Get("v")); err != nil {
		return nil, errors.New("bitchat: bad version")
	}
	if v.TS, err = strconv.ParseInt(q.Get("ts"), 10, 64); err != nil {
		return nil, errors.New("bitchat: bad timestamp")
	}
	if v.NoiseKey, err = hex.DecodeString(q.Get("noise")); err != nil || len(v.NoiseKey) != 32 {
		return nil, errors.New("bitchat: bad noise key")
	}
	if v.SignKey, err = hex.DecodeString(q.Get("sign")); err != nil || len(v.SignKey) != ed25519.PublicKeySize {
		return nil, errors.New("bitchat: bad signing key")
	}
	if v.Sig, err = hex.DecodeString(q.Get("sig")); err != nil || len(v.Sig) != ed25519.SignatureSize {
		return nil, errors.New("bitchat: bad signature")
	}
	if v.Nonce == "" {
		return nil, errors.New("bitchat: no nonce")
	}
	return v, nil
}

// Valid reports whether the code's signature checks and it is no older (or newer) than maxAge.
func (v *VerifyCode) Valid(now time.Time, maxAge time.Duration) bool {
	d := now.Sub(time.Unix(v.TS, 0))
	if d > maxAge || d < -maxAge {
		return false
	}
	return ed25519.Verify(v.SignKey, v.canonical(), v.Sig)
}
