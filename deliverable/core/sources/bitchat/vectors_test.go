package bitchat

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/flynn/noise"
	"golang.org/x/crypto/curve25519"
)

// Golden vectors published by the Bitchat projects: the courier vectors from the iOS repository's
// docs/courier-test-vectors.json and the wire, payload-limit and Noise vectors from the Android
// repository's contract tests. They are literal bytes, used here only as data.

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("bad hex %q: %v", s, err)
	}
	return b
}

func pid(t *testing.T, s string) PeerID {
	t.Helper()
	p, err := ParsePeerID(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// ---- courier-test-vectors.json ----

const (
	courierEnvelopeHex = "010010000102030405060708090a0b0c0d0e0f020008000001a3185c500003001e636f75726965722d766563746f722d636970686572746578742d303030310400010405000411223344"
	courierUnpaddedHex = "010407000001977420dc0001004a112233445566778899aabbccddeeff00" + courierEnvelopeHex
	courierPreimageHex = "010400000001977420dc0001004a112233445566778899aabbccddeeff00" + courierEnvelopeHex
)

func TestCourierEnvelopeVector(t *testing.T) {
	prekey := uint32(287454020)
	env := &CourierEnvelope{ExpiryMillis: 1800000000000, Ciphertext: []byte("courier-vector-ciphertext-0001"), Copies: 4, PrekeyID: &prekey}
	copy(env.RecipientTag[:], unhex(t, "000102030405060708090a0b0c0d0e0f"))
	got := env.Encode()
	if hex.EncodeToString(got) != courierEnvelopeHex || len(got) != 74 {
		t.Fatalf("envelope = %x (%d bytes)", got, len(got))
	}
	back, err := DecodeCourierEnvelope(got)
	if err != nil || back.ExpiryMillis != 1800000000000 || back.Copies != 4 || back.PrekeyID == nil || *back.PrekeyID != prekey ||
		string(back.Ciphertext) != "courier-vector-ciphertext-0001" {
		t.Fatalf("decoded %+v, %v", back, err)
	}
	for _, c := range []struct{ req, want int }{{0, 1}, {4, 4}, {200, 8}} {
		if got := ClampCopies(c.req); int(got) != c.want {
			t.Errorf("ClampCopies(%d) = %d, want %d", c.req, got, c.want)
		}
	}
}

func TestCourierTagVector(t *testing.T) {
	key := unhex(t, "a0a1a2a3a4a5a6a7a8a9aaabacadaeafb0b1b2b3b4b5b6b7b8b9babbbcbdbebf")
	tag := CourierTag(key, 20833)
	if hex.EncodeToString(tag[:]) != "ad8514c90ca1fa6bf44e38c8a6252482" {
		t.Fatalf("tag = %x", tag)
	}
}

func courierPacket(t *testing.T) *Packet {
	rid := pid(t, "99aabbccddeeff00")
	return &Packet{Version: 1, Type: TypeCourierEnvelope, TTL: 7, Timestamp: 1750000000000,
		Sender: pid(t, "1122334455667788"), Recipient: &rid, Payload: unhex(t, courierEnvelopeHex)}
}

func TestCourierSigningVector(t *testing.T) {
	p := courierPacket(t)
	unpadded, err := p.Encode(false)
	if err != nil || hex.EncodeToString(unpadded) != courierUnpaddedHex || len(unpadded) != 104 {
		t.Fatalf("unsigned unpadded = %x, %v", unpadded, err)
	}
	pre, err := p.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	want := unhex(t, courierPreimageHex+strings.Repeat("98", 152))
	if !bytes.Equal(pre, want) || len(pre) != 256 {
		t.Fatalf("pre-image = %x (%d bytes)", pre, len(pre))
	}
	if pre[11] != 0x01 {
		t.Fatalf("pre-image flags = %#x, want 0x01", pre[11])
	}

	// The signing seed gives the vector's public key; a signature over the pre-image verifies and
	// the finished wire packet sets the signature flag.
	sk := ed25519.NewKeyFromSeed(unhex(t, strings.Repeat("42", 32)))
	pub := sk.Public().(ed25519.PublicKey)
	if hex.EncodeToString(pub) != "2152f8d19b791d24453242e15f2eab6cb7cffa7b6a5ed30097960e069881db12" {
		t.Fatalf("public key = %x", pub)
	}
	p.Signature = ed25519.Sign(sk, pre)
	wire, err := p.Encode(false)
	if err != nil || len(wire) != 168 || wire[11] != 0x03 {
		t.Fatalf("signed wire = %d bytes, flags %#x, %v", len(wire), wire[11], err)
	}
	got, err := Decode(wire)
	if err != nil {
		t.Fatal(err)
	}
	got.TTL = 3 // a relay decrements TTL; the signature still holds
	if !Verify(got, pub) {
		t.Fatal("signature over the vector pre-image does not verify")
	}
	got.Payload[0] ^= 1
	if Verify(got, pub) {
		t.Fatal("a tampered payload verified")
	}
}

// ---- ClientRewriteWireContractTest ----

func TestWireV1Vector(t *testing.T) {
	p := &Packet{Version: 1, Type: TypeMessage, TTL: 7, Timestamp: 0x0102030405060708, Sender: pid(t, "1011121314151617"),
		Payload: unhex(t, "aabbcc")}
	got, err := p.Encode(false)
	if err != nil || hex.EncodeToString(got) != "01020701020304050607080000031011121314151617aabbcc" {
		t.Fatalf("v1 = %x, %v", got, err)
	}
	back, err := Decode(got)
	if err != nil || back.Type != TypeMessage || back.TTL != 7 || !bytes.Equal(back.Payload, p.Payload) || back.Recipient != nil {
		t.Fatalf("decoded %+v, %v", back, err)
	}
}

func TestWireV2RoutedVector(t *testing.T) {
	sig := bytes.Repeat([]byte{0x5a}, 64)
	rid := pid(t, "1112131415161718")
	p := &Packet{Version: 2, Type: TypeNoiseEncrypted, TTL: 5, Timestamp: 42, Sender: pid(t, "0102030405060708"),
		Recipient: &rid, Payload: unhex(t, "dead"), Signature: sig,
		Route: []PeerID{pid(t, "2122232425262728"), pid(t, "3132333435363738")}}
	got, err := p.Encode(false)
	want := "021105000000000000002a0b00000002" + "0102030405060708" + "1112131415161718" + "02" +
		"2122232425262728" + "3132333435363738" + "dead" + hex.EncodeToString(sig)
	if err != nil || hex.EncodeToString(got) != want {
		t.Fatalf("v2 = %x, %v", got, err)
	}
	back, err := Decode(got)
	if err != nil || len(back.Route) != 2 || back.Route[1] != p.Route[1] || *back.Recipient != rid || !bytes.Equal(back.Signature, sig) {
		t.Fatalf("decoded %+v, %v", back, err)
	}
}

func TestPrivateMessageVectors(t *testing.T) {
	pm := &PrivateMessage{MessageID: "m1", Content: "hi"}
	b, err := pm.Encode()
	if err != nil || hex.EncodeToString(b) != "00026d3101026869" {
		t.Fatalf("private message = %x, %v", b, err)
	}
	if typed := append([]byte{NoisePrivateMessage}, b...); hex.EncodeToString(typed) != "0100026d3101026869" {
		t.Fatalf("noise payload = %x", typed)
	}
	back, err := DecodePrivateMessage(b)
	if err != nil || back.MessageID != "m1" || back.Content != "hi" {
		t.Fatalf("decoded %+v, %v", back, err)
	}
	for _, bad := range []string{"00026d31", "00026d3101036869"} {
		if _, err := DecodePrivateMessage(unhex(t, bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestFragmentVector(t *testing.T) {
	f := &Fragment{Index: 1, Total: 3, OriginalType: TypeMessage, Data: unhex(t, "aabb")}
	copy(f.ID[:], unhex(t, "0001020304050607"))
	if got := hex.EncodeToString(f.Encode()); got != "00010203040506070001000302aabb" {
		t.Fatalf("fragment = %s", got)
	}
	back, err := DecodeFragment(unhex(t, "00010203040506070001000302aabb"))
	if err != nil || back.Index != 1 || back.Total != 3 || back.OriginalType != TypeMessage || !bytes.Equal(back.Data, f.Data) {
		t.Fatalf("decoded %+v, %v", back, err)
	}
	if _, err := DecodeFragment(make([]byte, 12)); err == nil {
		t.Fatal("accepted a 12-byte fragment")
	}
}

func TestAnnouncementVector(t *testing.T) {
	noiseKey, signKey := bytes.Repeat([]byte{0x11}, 32), bytes.Repeat([]byte{0x22}, 32)
	wire := unhex(t, "0103626f620220"+strings.Repeat("11", 32)+"0320"+strings.Repeat("22", 32)+"050200017f02cafe")
	a := &Announcement{Nickname: "bob", NoiseKey: noiseKey, SigningKey: signKey, Capabilities: []byte{0x00, 0x01}}
	got, err := a.Encode()
	// most writes no unknown TLVs; everything up to them matches byte for byte.
	if err != nil || !bytes.Equal(got, wire[:len(wire)-4]) {
		t.Fatalf("announcement = %x, %v", got, err)
	}
	back, err := DecodeAnnouncement(wire)
	if err != nil || back.Nickname != "bob" || !bytes.Equal(back.NoiseKey, noiseKey) || !bytes.Equal(back.SigningKey, signKey) ||
		!bytes.Equal(back.Capabilities, []byte{0, 1}) {
		t.Fatalf("decoded %+v, %v", back, err)
	}
	if _, err := DecodeAnnouncement(unhex(t, "0103626f62022011")); err == nil {
		t.Fatal("accepted a truncated announcement")
	}
}

// ---- PacketPayloadLimitsWireContractTest ----

func TestPayloadLimitVectors(t *testing.T) {
	const announce4096 = "0101070102030405060708040016101112131415161710" + "00edc1010d000000c2a0f74f6d0f0714000000f06e"
	const announce4097 = "0101070102030405060708040016101112131415161710" + "01edc1010d000000c2a0f74f6d0f0714000000706f"
	msg131072 := "020207010203040506070804000000931011121314151617" + "00020000" + "edc13101000000c2a0f54fed610da0" + strings.Repeat("00", 127) + "6e"
	msg131073 := "020207010203040506070804000000931011121314151617" + "00020001" + "edc13101000000c2a0f54fed630ca0" + strings.Repeat("00", 127) + "6e"
	file131073 := "022207010203040506070804000000931011121314151617" + "00020001" + "edc13101000000c2a0f54fed630ca0" + strings.Repeat("00", 127) + "6e"
	const ratio2065 = "022207010203040506070804000000061011121314151617" + "00000811" + "0300"

	if p, err := Decode(unhex(t, announce4096)); err != nil || p.Type != TypeAnnounce || !bytes.Equal(p.Payload, make([]byte, 4096)) {
		t.Fatalf("announce 4096: %v", err)
	}
	if _, err := Decode(unhex(t, announce4097)); err == nil {
		t.Fatal("announce 4097 accepted")
	}
	if p, err := Decode(unhex(t, msg131072)); err != nil || p.Type != TypeMessage || len(p.Payload) != 131072 {
		t.Fatalf("message 131072: %v", err)
	}
	if _, err := Decode(unhex(t, msg131073)); err == nil {
		t.Fatal("message 131073 accepted")
	}
	if p, err := Decode(unhex(t, file131073)); err != nil || p.Type != TypeFileTransfer || len(p.Payload) != 131073 {
		t.Fatalf("file 131073: %v", err)
	}
	if _, err := Decode(unhex(t, ratio2065)); err == nil {
		t.Fatal("a declared size past 1032:1 was accepted")
	}
}

// ---- NoiseExternalVectorTest (Cacophony / Noise-C, Noise_XX_25519_ChaChaPoly_SHA256) ----

func TestNoiseXXVector(t *testing.T) {
	msgs := []struct{ payload, ct string }{
		{"4c756477696720766f6e204d69736573", "ca35def5ae56cec33dc2036731ab14896bc4c75dbb07a61f879f8e3afa4c79444c756477696720766f6e204d69736573"},
		{"4d757272617920526f746862617264", "95ebc60d2b1fa672c1f46a8aa265ef51bfe38e7ccb39ec5be34069f14480884381cbad1f276e038c48378ffce2b65285e08d6b68aaa3629a5a8639392490e5b9bd5269c2f1e4f488ed8831161f19b7815528f8982ffe09be9b5c412f8a0db50f8814c7194e83f23dbd8d162c9326ad"},
		{"462e20412e20486179656b", "c7195ffacac1307ff99046f219750fc47693e23c3cb08b89c2af808b444850a80ae475b9df0f169ae80a89be0865b57f58c9fea0d4ec82a286427402f113e4b6ae769a1d95941d49b25030"},
		{"4361726c204d656e676572", "96763ed773f8e47bb3712f0e29b3060ffc956ffc146cee53d5e1df"},
		{"4a65616e2d426170746973746520536179", "3e40f15f6f3a46ae446b253bf8b1d9ffb6ed9b174d272328ff91a7e2e5c79c07f5"},
		{"457567656e2042f6686d20766f6e2042617765726b", "eb3f3515110702e047a6c9da4478b6ead94873c11c0f2d710ddb3f09fce024b3a58502ae3f"},
	}
	key := func(priv string) noise.DHKey {
		k := unhex(t, priv)
		pub, err := curve25519.X25519(k, curve25519.Basepoint)
		if err != nil {
			t.Fatal(err)
		}
		return noise.DHKey{Private: k, Public: pub}
	}
	mk := func(initiator bool, static, eph string) *noise.HandshakeState {
		hs, err := noise.NewHandshakeState(noise.Config{CipherSuite: cipherSuite, Pattern: noise.HandshakeXX, Initiator: initiator,
			// flynn/noise draws the ephemeral key from Random, so the vector's key is fed through it.
			Prologue: unhex(t, "4a6f686e2047616c74"), StaticKeypair: key(static), Random: bytes.NewReader(unhex(t, eph))})
		if err != nil {
			t.Fatal(err)
		}
		return hs
	}
	ini := mk(true, "e61ef9919cde45dd5f82166404bd08e38bceb5dfdfded0a34c8df7ed542214d1", "893e28b9dc6ca8d611ab664754b8ceb7bac5117349a4439a6b0569da977c464a")
	res := mk(false, "4a3acbfdb163dec651dfa3194dece676d437029c62a408b4c5ea9114246e4893", "bbdb4cdbd309f1a1f2e1456967fe288cadd6f712d65dc7b7793d5e63da6b375b")
	var iSend, iRecv, rSend, rRecv *noise.CipherState
	for i := 0; i < 3; i++ {
		w, r := ini, res
		if i == 1 {
			w, r = res, ini
		}
		out, c0, c1, err := w.WriteMessage(nil, unhex(t, msgs[i].payload))
		if err != nil || hex.EncodeToString(out) != msgs[i].ct {
			t.Fatalf("handshake message %d = %x, %v", i, out, err)
		}
		pt, d0, d1, err := r.ReadMessage(nil, out)
		if err != nil || hex.EncodeToString(pt) != msgs[i].payload {
			t.Fatalf("read handshake message %d: %v", i, err)
		}
		if i == 2 {
			iSend, iRecv, rRecv, rSend = c0, c1, d0, d1
		}
	}
	// Messages keep alternating, so the responder sends the first transport message. Bitchat's
	// explicit-nonce framing puts the 4-byte nonce before exactly these bytes.
	sess := []*session{{send: iSend.Cipher(), recv: iRecv.Cipher(), initiator: true}, {send: rSend.Cipher(), recv: rRecv.Cipher()}}
	for i := 3; i < 6; i++ {
		w, r := sess[1], sess[0]
		if i == 4 {
			w, r = sess[0], sess[1]
		}
		framed, err := w.encrypt(unhex(t, msgs[i].payload))
		if err != nil || hex.EncodeToString(framed[4:]) != msgs[i].ct {
			t.Fatalf("transport message %d = %x, %v", i, framed, err)
		}
		pt, err := r.decrypt(framed)
		if err != nil || hex.EncodeToString(pt) != msgs[i].payload {
			t.Fatalf("decrypt transport %d: %v", i, err)
		}
		if _, err := r.decrypt(framed); err != errReplay {
			t.Fatalf("replayed transport %d: %v", i, err)
		}
	}
}
