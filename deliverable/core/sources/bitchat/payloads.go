package bitchat

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"unicode/utf8"
)

// ---- announcement (type 0x01) ----

// Announcement is a peer's signed presence: its nickname and public keys.
type Announcement struct {
	Nickname     string
	NoiseKey     []byte // Curve25519 static public key
	SigningKey   []byte // Ed25519 public key
	Neighbors    []PeerID
	Capabilities []byte // raw capability bitfield, kept as received
}

const (
	annNickname     = 0x01
	annNoiseKey     = 0x02
	annSigningKey   = 0x03
	annNeighbors    = 0x04
	annCapabilities = 0x05
)

// Encode returns the announcement's TLVs (type, 1-byte length, value).
func (a *Announcement) Encode() ([]byte, error) {
	if len(a.Nickname) > 255 || len(a.NoiseKey) > 255 || len(a.SigningKey) > 255 {
		return nil, errors.New("bitchat: announcement field too long")
	}
	var out []byte
	tlv := func(t byte, v []byte) { out = append(append(out, t, byte(len(v))), v...) }
	tlv(annNickname, []byte(a.Nickname))
	tlv(annNoiseKey, a.NoiseKey)
	tlv(annSigningKey, a.SigningKey)
	if len(a.Neighbors) > 0 {
		var nb []byte
		for i, n := range a.Neighbors {
			if i == 10 {
				break
			}
			nb = append(nb, n[:]...)
		}
		tlv(annNeighbors, nb)
	}
	if len(a.Capabilities) > 0 && len(a.Capabilities) <= 255 {
		tlv(annCapabilities, a.Capabilities)
	}
	return out, nil
}

// DecodeAnnouncement parses announcement TLVs; unknown types are skipped.
func DecodeAnnouncement(data []byte) (*Announcement, error) {
	a := &Announcement{}
	var hasNick, hasNoise, hasSign bool
	for off := 0; off+2 <= len(data); {
		t, n := data[off], int(data[off+1])
		off += 2
		if off+n > len(data) {
			return nil, errMalformed
		}
		v := data[off : off+n]
		off += n
		switch t {
		case annNickname:
			a.Nickname, hasNick = string(v), true
		case annNoiseKey:
			a.NoiseKey, hasNoise = append([]byte(nil), v...), true
		case annSigningKey:
			a.SigningKey, hasSign = append([]byte(nil), v...), true
		case annNeighbors:
			if n > 0 && n%IDSize == 0 {
				a.Neighbors = nil
				for i := 0; i < n; i += IDSize {
					var id PeerID
					copy(id[:], v[i:i+IDSize])
					a.Neighbors = append(a.Neighbors, id)
				}
			}
		case annCapabilities:
			a.Capabilities = append([]byte(nil), v...)
		}
	}
	if !hasNick || !hasNoise || !hasSign {
		return nil, errMalformed
	}
	return a, nil
}

// ---- Noise payloads (inside type 0x11) ----

// Private payload types, the first byte of a decrypted noiseEncrypted payload.
const (
	NoisePrivateMessage uint8 = 0x01
	NoiseReadReceipt    uint8 = 0x02
	NoiseDelivered      uint8 = 0x03
)

// PrivateMessage is the TLV body of a private message.
type PrivateMessage struct {
	MessageID string
	Content   string
}

// MaxPrivateContent is the most UTF-8 bytes one private message carries.
const MaxPrivateContent = 255

// Encode returns the message's TLVs: 0x00 message ID, 0x01 content, each with a 1-byte length.
func (m *PrivateMessage) Encode() ([]byte, error) {
	if len(m.MessageID) > 255 || len(m.Content) > MaxPrivateContent {
		return nil, errors.New("bitchat: private message field too long")
	}
	out := []byte{0x00, byte(len(m.MessageID))}
	out = append(out, m.MessageID...)
	out = append(out, 0x01, byte(len(m.Content)))
	return append(out, m.Content...), nil
}

// DecodePrivateMessage parses private-message TLVs; an unknown type is an error, as in the reference.
func DecodePrivateMessage(data []byte) (*PrivateMessage, error) {
	m := &PrivateMessage{}
	var hasID, hasContent bool
	for off := 0; off+2 <= len(data); {
		t, n := data[off], int(data[off+1])
		off += 2
		if off+n > len(data) {
			return nil, errMalformed
		}
		v := string(data[off : off+n])
		off += n
		switch t {
		case 0x00:
			m.MessageID, hasID = v, true
		case 0x01:
			m.Content, hasContent = v, true
		default:
			return nil, errMalformed
		}
	}
	if !hasID || !hasContent {
		return nil, errMalformed
	}
	return m, nil
}

// SplitPrivate splits text into pieces of at most MaxPrivateContent UTF-8 bytes, on rune boundaries.
func SplitPrivate(text string) []string {
	var out []string
	for len(text) > MaxPrivateContent {
		cut := MaxPrivateContent
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		out = append(out, text[:cut])
		text = text[cut:]
	}
	if text != "" {
		out = append(out, text)
	}
	return out
}

// ---- fragments (type 0x20) ----

// Fragment is one piece of a larger frame.
type Fragment struct {
	ID           [8]byte
	Index, Total uint16
	OriginalType uint8
	Data         []byte
}

// Encode returns the fragment payload: ID(8) index(2) total(2) type(1) data.
func (f *Fragment) Encode() []byte {
	out := make([]byte, 0, 13+len(f.Data))
	out = append(out, f.ID[:]...)
	out = binary.BigEndian.AppendUint16(out, f.Index)
	out = binary.BigEndian.AppendUint16(out, f.Total)
	out = append(out, f.OriginalType)
	return append(out, f.Data...)
}

// DecodeFragment parses a fragment payload.
func DecodeFragment(data []byte) (*Fragment, error) {
	if len(data) < 13 {
		return nil, errMalformed
	}
	f := &Fragment{Index: binary.BigEndian.Uint16(data[8:10]), Total: binary.BigEndian.Uint16(data[10:12]),
		OriginalType: data[12], Data: append([]byte(nil), data[13:]...)}
	copy(f.ID[:], data[:8])
	if f.Total == 0 || f.Index >= f.Total {
		return nil, errMalformed
	}
	return f, nil
}

// ---- courier envelopes (type 0x04, relayed only in phase 1) ----

// CourierEnvelope is a sealed store-and-forward envelope. most relays them but does not carry or
// open them yet (bitchat.md "Phase 2"); the codec is here so it is checked against the vectors.
type CourierEnvelope struct {
	RecipientTag [16]byte
	ExpiryMillis uint64
	Ciphertext   []byte
	Copies       uint8
	PrekeyID     *uint32
}

// MaxCourierCopies caps an envelope's copy budget.
const MaxCourierCopies = 8

// ClampCopies clamps a copy budget into 1…MaxCourierCopies.
func ClampCopies(n int) uint8 {
	return uint8(min(max(n, 1), MaxCourierCopies))
}

// Encode returns the envelope TLVs: type(1) length(2, big-endian) value.
func (e *CourierEnvelope) Encode() []byte {
	var out []byte
	tlv := func(t byte, v []byte) {
		out = append(out, t)
		out = binary.BigEndian.AppendUint16(out, uint16(len(v)))
		out = append(out, v...)
	}
	tlv(0x01, e.RecipientTag[:])
	tlv(0x02, binary.BigEndian.AppendUint64(nil, e.ExpiryMillis))
	tlv(0x03, e.Ciphertext)
	tlv(0x04, []byte{ClampCopies(int(e.Copies))})
	if e.PrekeyID != nil {
		tlv(0x05, binary.BigEndian.AppendUint32(nil, *e.PrekeyID))
	}
	return out
}

// DecodeCourierEnvelope parses envelope TLVs; lengths are exact, unknown types are skipped.
func DecodeCourierEnvelope(data []byte) (*CourierEnvelope, error) {
	e := &CourierEnvelope{Copies: 1}
	var hasTag, hasExpiry, hasCT bool
	for off := 0; off < len(data); {
		if off+3 > len(data) {
			return nil, errMalformed
		}
		t, n := data[off], int(binary.BigEndian.Uint16(data[off+1:off+3]))
		off += 3
		if off+n > len(data) {
			return nil, errMalformed
		}
		v := data[off : off+n]
		off += n
		switch t {
		case 0x01:
			if n != 16 {
				return nil, errMalformed
			}
			copy(e.RecipientTag[:], v)
			hasTag = true
		case 0x02:
			if n != 8 {
				return nil, errMalformed
			}
			e.ExpiryMillis, hasExpiry = binary.BigEndian.Uint64(v), true
		case 0x03:
			e.Ciphertext, hasCT = append([]byte(nil), v...), true
		case 0x04:
			if n != 1 {
				return nil, errMalformed
			}
			e.Copies = ClampCopies(int(v[0]))
		case 0x05:
			if n != 4 {
				return nil, errMalformed
			}
			id := binary.BigEndian.Uint32(v)
			e.PrekeyID = &id
		}
	}
	if !hasTag || !hasExpiry || !hasCT {
		return nil, errMalformed
	}
	return e, nil
}

// CourierTag is the rotating recipient tag: HMAC-SHA256 keyed by the recipient's Noise static key
// over "bitchat-courier-tag-v1" and the big-endian epoch day, truncated to 16 bytes.
func CourierTag(noiseStaticKey []byte, epochDay uint32) [16]byte {
	m := hmac.New(sha256.New, noiseStaticKey)
	m.Write([]byte("bitchat-courier-tag-v1"))
	m.Write(binary.BigEndian.AppendUint32(nil, epochDay))
	var out [16]byte
	copy(out[:], m.Sum(nil))
	return out
}
