// Package bitchat is a native peer on the Bitchat Bluetooth LE mesh (bitchat.md). It holds the wire
// protocol (packets, padding, compression, fragments), the mesh node (relay, dedup, presence, Noise
// sessions, private messages, the outbox) and the glue that writes what the mesh hears into the
// store. The radio itself lives in the platform helper, which only carries frames.
//
// It is written from the Bitchat whitepaper v2.0 and the public-domain iOS implementation.
package bitchat

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"io"
)

// Message types on the outer packet.
const (
	TypeAnnounce        uint8 = 0x01
	TypeMessage         uint8 = 0x02
	TypeLeave           uint8 = 0x03
	TypeCourierEnvelope uint8 = 0x04
	TypeNoiseHandshake  uint8 = 0x10
	TypeNoiseEncrypted  uint8 = 0x11
	TypeFragment        uint8 = 0x20
	TypeRequestSync     uint8 = 0x21
	TypeFileTransfer    uint8 = 0x22
	TypeBoardPost       uint8 = 0x23
	TypePrekeyBundle    uint8 = 0x24
	TypeGroupMessage    uint8 = 0x25
	TypePing            uint8 = 0x26
	TypePong            uint8 = 0x27
	TypeNostrCarrier    uint8 = 0x28
	TypeVoiceFrame      uint8 = 0x29
	TypeAnnounceV2      uint8 = 0x2C
)

// Header flags (offset 11).
const (
	FlagHasRecipient uint8 = 0x01
	FlagHasSignature uint8 = 0x02
	FlagIsCompressed uint8 = 0x04
	FlagHasRoute     uint8 = 0x08
	FlagIsRSR        uint8 = 0x10
)

// Wire sizes.
const (
	V1HeaderSize  = 14
	V2HeaderSize  = 16
	IDSize        = 8
	SignatureSize = 64
	// DefaultTTL is the TTL a packet starts with.
	DefaultTTL uint8 = 7
)

// PeerID is the 8-byte mesh ID: the first 8 bytes of the SHA-256 of the Noise static public key.
type PeerID [IDSize]byte

// Packet is one decoded mesh packet.
type Packet struct {
	Version   uint8
	Type      uint8
	TTL       uint8
	Timestamp uint64 // milliseconds since the epoch
	Sender    PeerID
	Recipient *PeerID
	Route     []PeerID // v2 only
	Payload   []byte   // decoded (inflated) payload
	Signature []byte
	IsRSR     bool

	// wire holds the compressed payload exactly as received, so the signing pre-image of a received
	// compressed packet can be rebuilt byte for byte.
	wire []byte
}

var errMalformed = errors.New("bitchat: malformed packet")

func lengthFieldSize(version uint8) int {
	if version == 2 {
		return 4
	}
	return 2
}

func headerSize(version uint8) int {
	if version == 2 {
		return V2HeaderSize
	}
	return V1HeaderSize
}

// Encode returns the packet's wire bytes. pad applies the PKCS#7-style block padding; on air only
// Noise packets are padded (padsOnAir), while the signing pre-image always is.
func (p *Packet) Encode(pad bool) ([]byte, error) {
	return p.encode(pad, true)
}

// encode builds the frame; compress allows compressing a payload that has no wire form yet.
func (p *Packet) encode(pad, compress bool) ([]byte, error) {
	version := p.Version
	if version == 0 {
		version = 1
	}
	if version != 1 && version != 2 {
		return nil, errors.New("bitchat: unsupported version")
	}
	payload := p.Payload
	compressed := false
	origSize := 0
	if p.wire != nil {
		payload, compressed, origSize = p.wire, true, len(p.Payload)
	} else if compress && shouldCompress(p.Payload) {
		if c := deflate(p.Payload); c != nil {
			payload, compressed, origSize = c, true, len(p.Payload)
		}
	}
	lf := lengthFieldSize(version)
	route := p.Route
	if version < 2 {
		route = nil
	}
	if len(route) > 255 {
		return nil, errors.New("bitchat: route too long")
	}
	dataSize := len(payload)
	if compressed {
		dataSize += lf
	}
	if version == 1 && (dataSize > 0xFFFF || origSize > 0xFFFF) {
		return nil, errors.New("bitchat: payload too large for a v1 frame")
	}
	var b bytes.Buffer
	b.WriteByte(version)
	b.WriteByte(p.Type)
	b.WriteByte(p.TTL)
	_ = binary.Write(&b, binary.BigEndian, p.Timestamp)
	var flags uint8
	if p.Recipient != nil {
		flags |= FlagHasRecipient
	}
	if p.Signature != nil {
		flags |= FlagHasSignature
	}
	if compressed {
		flags |= FlagIsCompressed
	}
	if len(route) > 0 {
		flags |= FlagHasRoute
	}
	if p.IsRSR {
		flags |= FlagIsRSR
	}
	b.WriteByte(flags)
	if version == 2 {
		_ = binary.Write(&b, binary.BigEndian, uint32(dataSize))
	} else {
		_ = binary.Write(&b, binary.BigEndian, uint16(dataSize))
	}
	b.Write(p.Sender[:])
	if p.Recipient != nil {
		b.Write(p.Recipient[:])
	}
	if len(route) > 0 {
		b.WriteByte(uint8(len(route)))
		for _, hop := range route {
			b.Write(hop[:])
		}
	}
	if compressed {
		if version == 2 {
			_ = binary.Write(&b, binary.BigEndian, uint32(origSize))
		} else {
			_ = binary.Write(&b, binary.BigEndian, uint16(origSize))
		}
	}
	b.Write(payload)
	if p.Signature != nil {
		sig := p.Signature
		if len(sig) > SignatureSize {
			sig = sig[:SignatureSize]
		}
		b.Write(sig)
	}
	out := b.Bytes()
	if pad {
		out = Pad(out, blockSize(len(out)))
	}
	return out, nil
}

// signingCopy is the packet as signed: TTL 0, no signature, the RSR flag clear.
func (p *Packet) signingCopy() *Packet {
	c := *p
	c.TTL, c.Signature, c.IsRSR = 0, nil, false
	return &c
}

// SigningBytes is the signature pre-image: the packet re-encoded with TTL 0, no signature and the
// RSR flag clear, then padded. A received compressed payload keeps its wire bytes.
func (p *Packet) SigningBytes() ([]byte, error) {
	return p.signingCopy().Encode(true)
}

// signingCandidates are the pre-images a received signature may cover: the sender's own encoding
// (the wire bytes), and the payload recompressed or left plain, since a sender's compressor may
// differ from ours.
func (p *Packet) signingCandidates() [][]byte {
	var out [][]byte
	add := func(b []byte, err error) {
		if err != nil {
			return
		}
		for _, o := range out {
			if bytes.Equal(o, b) {
				return
			}
		}
		out = append(out, b)
	}
	c := p.signingCopy()
	add(c.encode(true, true))
	c.wire = nil
	add(c.encode(true, true))
	add(c.encode(true, false))
	return out
}

// Decode parses a frame, padded or not.
func Decode(data []byte) (*Packet, error) {
	if p, err := decodeCore(data); err == nil {
		return p, nil
	}
	un := Unpad(data)
	if len(un) == len(data) {
		return nil, errMalformed
	}
	return decodeCore(un)
}

func decodeCore(raw []byte) (*Packet, error) {
	if len(raw) < V1HeaderSize+IDSize {
		return nil, errMalformed
	}
	r := reader{b: raw}
	version := r.u8()
	if version != 1 && version != 2 {
		return nil, errMalformed
	}
	if len(raw) < headerSize(version)+IDSize {
		return nil, errMalformed
	}
	p := &Packet{Version: version}
	p.Type = r.u8()
	p.TTL = r.u8()
	p.Timestamp = r.u64()
	flags := r.u8()
	hasRoute := version >= 2 && flags&FlagHasRoute != 0
	p.IsRSR = flags&FlagIsRSR != 0
	var payloadLen int
	if version == 2 {
		payloadLen = int(r.u32())
	} else {
		payloadLen = int(r.u16())
	}
	if payloadLen > MaxFramedFileBytes {
		return nil, errMalformed
	}
	copy(p.Sender[:], r.bytes(IDSize))
	if flags&FlagHasRecipient != 0 {
		var rid PeerID
		copy(rid[:], r.bytes(IDSize))
		p.Recipient = &rid
	}
	if hasRoute {
		n := int(r.u8())
		for i := 0; i < n; i++ {
			var hop PeerID
			copy(hop[:], r.bytes(IDSize))
			p.Route = append(p.Route, hop)
		}
	}
	limit := MaxPayloadBytes(p.Type)
	if flags&FlagIsCompressed != 0 {
		lf := lengthFieldSize(version)
		if payloadLen < lf {
			return nil, errMalformed
		}
		var orig int
		if version == 2 {
			orig = int(r.u32())
		} else {
			orig = int(r.u16())
		}
		if orig > limit {
			return nil, errMalformed
		}
		n := payloadLen - lf
		if n <= 0 {
			return nil, errMalformed
		}
		comp := r.bytes(n)
		if r.err {
			return nil, errMalformed
		}
		if orig > n*MaxDeflateRatio {
			return nil, errMalformed
		}
		out, err := inflate(comp, orig)
		if err != nil || len(out) != orig {
			return nil, errMalformed
		}
		p.Payload = out
		p.wire = append([]byte(nil), comp...)
	} else {
		if payloadLen > limit {
			return nil, errMalformed
		}
		p.Payload = append([]byte(nil), r.bytes(payloadLen)...)
	}
	if flags&FlagHasSignature != 0 {
		p.Signature = append([]byte(nil), r.bytes(SignatureSize)...)
	}
	if r.err {
		return nil, errMalformed
	}
	return p, nil
}

// reader reads big-endian fields and remembers running out of bytes.
type reader struct {
	b   []byte
	off int
	err bool
}

func (r *reader) bytes(n int) []byte {
	if r.err || n < 0 || r.off+n > len(r.b) {
		r.err = true
		return make([]byte, max(n, 0))
	}
	out := r.b[r.off : r.off+n]
	r.off += n
	return out
}

func (r *reader) u8() uint8   { return r.bytes(1)[0] }
func (r *reader) u16() uint16 { return binary.BigEndian.Uint16(r.bytes(2)) }
func (r *reader) u32() uint32 { return binary.BigEndian.Uint32(r.bytes(4)) }
func (r *reader) u64() uint64 { return binary.BigEndian.Uint64(r.bytes(8)) }

// ---- padding ----

var blockSizes = []int{256, 512, 1024, 2048}

// blockSize is the smallest block that fits size plus a 16-byte tag allowance, or size itself.
func blockSize(size int) int {
	for _, b := range blockSizes {
		if size+16 <= b {
			return b
		}
	}
	return size
}

// Pad appends PKCS#7-style padding up to target; a shortfall over 255 bytes leaves data unpadded.
func Pad(data []byte, target int) []byte {
	need := target - len(data)
	if need <= 0 || need > 255 {
		return data
	}
	out := make([]byte, len(data), target)
	copy(out, data)
	for i := 0; i < need; i++ {
		out = append(out, byte(need))
	}
	return out
}

// Unpad removes PKCS#7-style padding, or returns data unchanged when it has none.
func Unpad(data []byte) []byte {
	if len(data) == 0 {
		return data
	}
	n := int(data[len(data)-1])
	if n == 0 || n > len(data) {
		return data
	}
	for _, b := range data[len(data)-n:] {
		if int(b) != n {
			return data
		}
	}
	return data[:len(data)-n]
}

// padsOnAir reports whether a packet type is padded when sent: only Noise packets are.
func padsOnAir(t uint8) bool { return t == TypeNoiseEncrypted || t == TypeNoiseHandshake }

// ---- compression ----

const compressionThreshold = 100

// shouldCompress mirrors the reference rule: at least 100 bytes and fewer than 90% distinct bytes.
func shouldCompress(data []byte) bool {
	if len(data) < compressionThreshold {
		return false
	}
	var seen [256]bool
	unique := 0
	for _, b := range data {
		if !seen[b] {
			seen[b] = true
			unique++
		}
	}
	sample := min(len(data), 256)
	return float64(unique)/float64(sample) < 0.9
}

// deflate returns raw DEFLATE of data, or nil when it does not shrink it.
func deflate(data []byte) []byte {
	var b bytes.Buffer
	w, err := flate.NewWriter(&b, flate.DefaultCompression)
	if err != nil {
		return nil
	}
	_, _ = w.Write(data)
	if w.Close() != nil || b.Len() == 0 || b.Len() >= len(data) {
		return nil
	}
	return b.Bytes()
}

// inflate decodes raw DEFLATE (what the reference clients send), or a zlib-wrapped stream, reading
// at most size bytes.
func inflate(comp []byte, size int) ([]byte, error) {
	out, err := inflateFrom(flate.NewReader(bytes.NewReader(comp)), size)
	if err != nil {
		if zr, zerr := zlib.NewReader(bytes.NewReader(comp)); zerr == nil {
			return inflateFrom(zr, size)
		}
	}
	return out, err
}

func inflateFrom(r io.ReadCloser, size int) ([]byte, error) {
	defer r.Close()
	out := make([]byte, 0, size)
	buf := bytes.NewBuffer(out)
	n, err := io.Copy(buf, io.LimitReader(r, int64(size)+1))
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	if int(n) != size {
		return nil, errMalformed
	}
	return buf.Bytes(), nil
}

// ---- per-type payload caps (receive side) ----

const (
	// MaxDeflateRatio is raw DEFLATE's hard expansion ceiling.
	MaxDeflateRatio = 1032
	// MaxFileBytes is the largest file payload.
	MaxFileBytes = 1 << 20
	// MaxFramedFileBytes is the largest framed file: the file, its name and MIME TLVs, and framing.
	MaxFramedFileBytes = MaxFileBytes + 18 + 0xFFFF*2 + V2HeaderSize + IDSize + IDSize + SignatureSize

	fragmentCap   = 1280
	controlCap    = 4 * 1024
	syncCap       = 8 * 1024
	envelopeCap   = 64 * 1024
	twiceV1Frame  = 128 * 1024
	frameOverhead = V2HeaderSize + IDSize + IDSize + 1 + 255*IDSize + 4 + SignatureSize + 255
)

// MaxPayloadBytes is the largest decoded payload accepted for a packet of type t.
func MaxPayloadBytes(t uint8) int {
	switch t {
	case TypeFileTransfer, TypeNoiseEncrypted:
		return MaxFramedFileBytes
	case TypeMessage, TypeGroupMessage:
		return twiceV1Frame
	case TypeCourierEnvelope, TypeNostrCarrier:
		return envelopeCap
	case TypeRequestSync:
		return syncCap
	case TypeFragment:
		return fragmentCap
	case TypeAnnounce, TypeAnnounceV2, TypeLeave, TypeBoardPost, TypePrekeyBundle, TypeVoiceFrame,
		TypeNoiseHandshake, TypePing, TypePong:
		return controlCap
	}
	return twiceV1Frame
}

// MaxFrameBytes is the largest encoded frame that can still decode as a packet of type t; fragment
// reassembly holds an assembly to it.
func MaxFrameBytes(t uint8) int { return MaxPayloadBytes(t) + frameOverhead }
