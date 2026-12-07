package kdeconnect

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// recorder keeps what a node reports.
type recorder struct {
	mu        sync.Mutex
	requests  []Device
	paired    []TrustedDevice
	unpaired  []string
	failed    []string
	pings     []string
	texts     []string
	urls      []string
	files     map[string][]byte
	notifs    []NotificationBody
	notices   []string
	changeCnt int
}

func newRecorder() *recorder { return &recorder{files: map[string][]byte{}} }

func (r *recorder) DevicesChanged() { r.mu.Lock(); r.changeCnt++; r.mu.Unlock() }
func (r *recorder) PairRequested(d Device) {
	r.mu.Lock()
	r.requests = append(r.requests, d)
	r.mu.Unlock()
}
func (r *recorder) Paired(t TrustedDevice) {
	r.mu.Lock()
	r.paired = append(r.paired, t)
	r.mu.Unlock()
}
func (r *recorder) Unpaired(d Device) {
	r.mu.Lock()
	r.unpaired = append(r.unpaired, d.ID)
	r.mu.Unlock()
}
func (r *recorder) PairFailed(d Device, reason string) {
	r.mu.Lock()
	r.failed = append(r.failed, reason)
	r.mu.Unlock()
}
func (r *recorder) Ping(d Device, m string) { r.mu.Lock(); r.pings = append(r.pings, m); r.mu.Unlock() }
func (r *recorder) Text(d Device, t string) { r.mu.Lock(); r.texts = append(r.texts, t); r.mu.Unlock() }
func (r *recorder) URL(d Device, u string)  { r.mu.Lock(); r.urls = append(r.urls, u); r.mu.Unlock() }
func (r *recorder) File(d Device, f IncomingFile, rd io.Reader) error {
	b, err := io.ReadAll(rd)
	r.mu.Lock()
	r.files[f.Name] = b
	r.mu.Unlock()
	return err
}
func (r *recorder) Notification(d Device, n NotificationBody) {
	r.mu.Lock()
	r.notifs = append(r.notifs, n)
	r.mu.Unlock()
}
func (r *recorder) Notice(d Device, t string) {
	r.mu.Lock()
	r.notices = append(r.notices, t)
	r.mu.Unlock()
}

func (r *recorder) has(f func() bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return f()
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

type peer struct {
	*Node
	rec *recorder
	id  *Identity
}

func newPeer(t *testing.T, name, typ string, trusted []TrustedDevice, id *Identity) *peer {
	t.Helper()
	if id == nil {
		var err error
		if id, err = NewIdentity(nil); err != nil {
			t.Fatal(err)
		}
	}
	rec := newRecorder()
	n, err := NewNode(Options{Identity: id, Name: name, DeviceType: typ, Events: rec, Log: zerolog.Nop(), Trusted: trusted,
		Loopback: true, PairTimeout: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err = n.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Stop)
	return &peer{Node: n, rec: rec, id: id}
}

// link has a announce to b, so b dials a, and waits until both see each other.
func linkPeers(t *testing.T, a, b *peer) {
	t.Helper()
	if err := a.AnnounceTo(b.UDPAddr()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the link", func() bool {
		da, ok1 := a.Device(b.ID())
		db, ok2 := b.Device(a.ID())
		return ok1 && ok2 && da.Reachable && db.Reachable
	})
}

func pairPeers(t *testing.T, phone, desk *peer) {
	t.Helper()
	if err := desk.RequestPair(phone.ID()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the pair request", func() bool { return phone.rec.has(func() bool { return len(phone.rec.requests) > 0 }) })
	request, _ := phone.Device(desk.ID())
	if err := phone.RespondPair(desk.ID(), request.RequestID, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both paired", func() bool {
		d1, _ := phone.Device(desk.ID())
		d2, _ := desk.Device(phone.ID())
		return d1.Paired && d2.Paired
	})
}

func TestIdentityCertificate(t *testing.T) {
	id, err := NewIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !ValidDeviceID(id.DeviceID) || len(id.DeviceID) != 32 {
		t.Fatalf("device ID %q", id.DeviceID)
	}
	c, err := x509.ParseCertificate(id.CertDER())
	if err != nil {
		t.Fatal(err)
	}
	if c.Subject.CommonName != id.DeviceID || c.Subject.Organization[0] != "KDE" || c.Subject.OrganizationalUnit[0] != "KDE Connect" {
		t.Fatalf("subject %v", c.Subject)
	}
	if c.SignatureAlgorithm != x509.ECDSAWithSHA512 || c.SerialNumber.BitLen() > 159 {
		t.Fatalf("signature %v serial bits %d", c.SignatureAlgorithm, c.SerialNumber.BitLen())
	}
	now := time.Now()
	if c.NotBefore.After(now.AddDate(0, -11, 0)) || c.NotAfter.Before(now.AddDate(9, 11, 0)) {
		t.Fatalf("validity %v – %v", c.NotBefore, c.NotAfter)
	}
	if len(c.DNSNames) != 0 {
		t.Fatal("a SAN would make KDE Connect match the name against it instead of the CN")
	}
}

func TestVerificationKey(t *testing.T) {
	a, _ := NewIdentity(nil)
	b, _ := NewIdentity(nil)
	ka, err := VerificationKey(a.CertDER(), b.CertDER(), 1700000000)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := VerificationKey(b.CertDER(), a.CertDER(), 1700000000)
	if ka != kb || len(ka) != 8 || strings.ToUpper(ka) != ka {
		t.Fatalf("keys %q %q", ka, kb)
	}
	// By hand: SHA-256 of the larger public key, the smaller one, then the timestamp in decimal.
	ca, _ := x509.ParseCertificate(a.CertDER())
	cb, _ := x509.ParseCertificate(b.CertDER())
	hi, lo := ca.RawSubjectPublicKeyInfo, cb.RawSubjectPublicKeyInfo
	if bytes.Compare(hi, lo) < 0 {
		hi, lo = lo, hi
	}
	sum := sha256.Sum256(append(append(append([]byte{}, hi...), lo...), []byte(strconv.Itoa(1700000000))...))
	if want := strings.ToUpper(hex.EncodeToString(sum[:])[:8]); ka != want {
		t.Fatalf("key %s, want %s", ka, want)
	}
	if other, _ := VerificationKey(a.CertDER(), b.CertDER(), 1700000001); other == ka {
		t.Fatal("the timestamp is not part of the key")
	}
}

func TestCleanNameAndDeviceID(t *testing.T) {
	if got := CleanName(` Alice's "laptop" (work). `); got != "Alices laptop work" {
		t.Fatalf("CleanName = %q", got)
	}
	if got := CleanName(strings.Repeat("x", 40)); len(got) != 32 {
		t.Fatalf("not cut to 32: %d", len(got))
	}
	for id, ok := range map[string]bool{
		"0123456789abcdef0123456789abcdef": true, "_0123456789abcdef0123456789abcde-": true,
		"short": false, "0123456789abcdef0123456789abcdef!": false, strings.Repeat("a", 39): false,
	} {
		if ValidDeviceID(id) != ok {
			t.Errorf("ValidDeviceID(%q) != %v", id, ok)
		}
	}
}

func TestPacketFraming(t *testing.T) {
	p := NewPacket(TypeShare, ShareBody{Text: "hi\nthere"})
	raw := p.Encode()
	if bytes.Count(raw, []byte("\n")) != 1 || raw[len(raw)-1] != '\n' {
		t.Fatalf("not one line: %q", raw)
	}
	q, err := ParsePacket(bytes.TrimSpace(raw))
	if err != nil {
		t.Fatal(err)
	}
	var b ShareBody
	if err = q.Decode(&b); err != nil || b.Text != "hi\nthere" || q.Type != TypeShare {
		t.Fatalf("decoded %+v %v", b, err)
	}
	lr := newLineReader(strings.NewReader("\n{\"id\":1,\"type\":\"a\",\"body\":{}}\n{\"id\":2,\"type\":\"b\",\"body\":{}}\n"))
	for _, want := range []string{"a", "b"} {
		line, err := lr.next(1024)
		if err != nil {
			t.Fatal(err)
		}
		if p, _ := ParsePacket(line); p.Type != want {
			t.Fatalf("got %s want %s", p.Type, want)
		}
	}
	if _, err := newLineReader(strings.NewReader(strings.Repeat("x", 100))).next(10); err == nil {
		t.Fatal("an oversized packet was accepted")
	}
}

func TestDiscoveryAndHandshake(t *testing.T) {
	phone := newPeer(t, "most", "phone", nil, nil)
	desk := newPeer(t, "Laptop", "laptop", nil, nil)
	linkPeers(t, phone, desk)
	d, _ := desk.Device(phone.ID())
	if d.Name != "most" || d.Type != "phone" || d.Paired || d.State != PairNone {
		t.Fatalf("the computer sees %+v", d)
	}
	if !d.Takes(TypeShare) || !d.Takes(TypeNotification) || d.Takes("kdeconnect.sms.request") {
		t.Fatal("capabilities not carried")
	}
	if d.Fingerprint != CertFingerprint(phone.id.CertDER()) {
		t.Fatal("the certificate seen is not the phone's")
	}
	// Nothing but pairing is taken from an unpaired device.
	if err := desk.SendText(phone.ID(), "hello"); err == nil {
		t.Fatal("sent to an unpaired device")
	}
}

func TestAnnouncementChecks(t *testing.T) {
	phone := newPeer(t, "most", "phone", nil, nil)
	desk := newPeer(t, "Laptop", "laptop", nil, nil)
	// An announcement with an older protocol, an invalid ID or most's own ID starts nothing.
	for _, body := range []IdentityBody{
		{DeviceID: desk.ID(), DeviceName: "Old", ProtocolVersion: 7, TCPPort: desk.TCPPort()},
		{DeviceID: "bad", DeviceName: "Bad", ProtocolVersion: 8, TCPPort: desk.TCPPort()},
		{DeviceID: phone.ID(), DeviceName: "Me", ProtocolVersion: 8, TCPPort: phone.TCPPort()},
	} {
		sendUDP(t, phone.UDPAddr(), NewPacket(TypeIdentity, body).Encode())
	}
	time.Sleep(150 * time.Millisecond)
	if len(phone.Devices()) != 0 || len(desk.Devices()) != 0 {
		t.Fatalf("devices after bad announcements: %d %d", len(phone.Devices()), len(desk.Devices()))
	}
}

func TestPairingKeysMatchAndRejection(t *testing.T) {
	phone := newPeer(t, "most", "phone", nil, nil)
	desk := newPeer(t, "Laptop", "laptop", nil, nil)
	linkPeers(t, desk, phone)
	if err := desk.RequestPair(phone.ID()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the request", func() bool { return phone.rec.has(func() bool { return len(phone.rec.requests) == 1 }) })
	phone.rec.mu.Lock()
	req := phone.rec.requests[0]
	phone.rec.mu.Unlock()
	mine, _ := desk.Device(phone.ID())
	if req.VerificationKey == "" || req.VerificationKey != mine.VerificationKey || req.State != PairRequestedByPeer {
		t.Fatalf("keys differ: phone %q, computer %q", req.VerificationKey, mine.VerificationKey)
	}
	if err := phone.RespondPair(desk.ID(), req.RequestID, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the rejection", func() bool { return desk.rec.has(func() bool { return len(desk.rec.failed) == 1 }) })
	if d, _ := desk.Device(phone.ID()); d.Paired || d.State != PairNone {
		t.Fatalf("after rejection %+v", d)
	}
	// A request nobody answers times out on both sides.
	if err := desk.RequestPair(phone.ID()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the replacement request", func() bool { return phone.rec.has(func() bool { return len(phone.rec.requests) == 2 }) })
	if err := phone.RespondPair(desk.ID(), req.RequestID, true); err == nil {
		t.Fatal("a retired token accepted a later request")
	}
	waitFor(t, "the timeout", func() bool {
		return desk.rec.has(func() bool { return len(desk.rec.failed) >= 2 && desk.rec.failed[1] == "Timed out" })
	})
	waitFor(t, "the phone's lapse", func() bool { d, _ := phone.Device(desk.ID()); return d.State == PairNone })
}

func TestClockSkewRefused(t *testing.T) {
	phone := newPeer(t, "most", "phone", nil, nil)
	desk := newPeer(t, "Laptop", "laptop", nil, nil)
	linkPeers(t, desk, phone)
	desk.mu.Lock()
	l := desk.devices[phone.ID()].link
	desk.mu.Unlock()
	ts := time.Now().Add(-2 * time.Hour).Unix()
	if err := l.send(NewPacket(TypePair, PairBody{Pair: true, Timestamp: &ts})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the refusal", func() bool {
		return phone.rec.has(func() bool {
			return len(phone.rec.failed) == 1 && phone.rec.failed[0] == "Device clocks are out of sync"
		})
	})
	if phone.rec.has(func() bool { return len(phone.rec.requests) != 0 }) {
		t.Fatal("a request with a skewed clock was shown")
	}
}

func TestPairedExchange(t *testing.T) {
	phone := newPeer(t, "most", "phone", nil, nil)
	desk := newPeer(t, "Laptop", "laptop", nil, nil)
	linkPeers(t, phone, desk)
	pairPeers(t, phone, desk)
	if !phone.rec.has(func() bool {
		return len(phone.rec.paired) == 1 && bytes.Equal(phone.rec.paired[0].Cert, desk.id.CertDER()) && phone.rec.paired[0].Name == "Laptop"
	}) {
		t.Fatal("paired record")
	}

	// Desk to phone: text, a URL, a ping, a file and a notification.
	dl := func() *link { desk.mu.Lock(); defer desk.mu.Unlock(); return desk.devices[phone.ID()].link }
	if err := desk.SendText(phone.ID(), "from the laptop"); err != nil {
		t.Fatal(err)
	}
	_ = dl().send(NewPacket(TypeShare, ShareBody{URL: "https://example.org/a"}))
	if err := desk.Ping(phone.ID(), ""); err != nil {
		t.Fatal(err)
	}
	_ = dl().send(NewPacket(TypeNotification, NotificationBody{ID: "7", AppName: "Mail", Title: "New mail", Text: "Hello"}))
	_ = dl().send(NewPacket(TypeNotification, NotificationBody{ID: "7", IsCancel: true}))
	data := bytes.Repeat([]byte("0123456789"), 50000)
	if delivered, err := desk.SendFileConfirmed(phone.ID(), "", "photo.jpg", int64(len(data)), time.Now(), bytes.NewReader(data)); err != nil || !delivered {
		t.Fatalf("file to the phone: delivered %v, err %v", delivered, err)
	}
	waitFor(t, "everything at the phone", func() bool {
		return phone.rec.has(func() bool {
			return len(phone.rec.texts) == 1 && len(phone.rec.urls) == 1 && len(phone.rec.pings) == 1 &&
				len(phone.rec.notifs) == 1 && bytes.Equal(phone.rec.files["photo.jpg"], data)
		})
	})
	if !phone.rec.has(func() bool {
		return phone.rec.texts[0] == "from the laptop" && phone.rec.urls[0] == "https://example.org/a" && phone.rec.notifs[0].AppName == "Mail"
	}) {
		t.Fatal("received the wrong packets")
	}

	// Phone to desk: text, ping with a message, a file.
	if err := phone.SendText(desk.ID(), "from most"); err != nil {
		t.Fatal(err)
	}
	if err := phone.Ping(desk.ID(), "hi"); err != nil {
		t.Fatal(err)
	}
	if err := phone.SendFile(desk.ID(), "notes.txt", 5, time.Now(), strings.NewReader("notes")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "everything at the computer", func() bool {
		return desk.rec.has(func() bool {
			return len(desk.rec.texts) == 1 && len(desk.rec.pings) == 1 && string(desk.rec.files["notes.txt"]) == "notes"
		})
	})
	if !desk.rec.has(func() bool { return desk.rec.pings[0] == "hi" }) {
		t.Fatal("ping message lost")
	}
	// A file over the limit is refused with a notice.
	big := NewPacket(TypeShare, ShareBody{Filename: "huge.iso"})
	big.PayloadSize, big.PayloadTransferInfo = MaxFileSize+1, &TransferInfo{Port: 1}
	_ = dl().send(big)
	waitFor(t, "the refusal notice", func() bool { return phone.rec.has(func() bool { return len(phone.rec.notices) == 1 }) })

	// Unpairing tells the other side, and packets stop being taken.
	if err := phone.Unpair(desk.ID()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the computer's unpair", func() bool { d, _ := desk.Device(phone.ID()); return !d.Paired })
	waitFor(t, "unpaired events", func() bool {
		return phone.rec.has(func() bool { return len(phone.rec.unpaired) == 1 }) && desk.rec.has(func() bool { return len(desk.rec.unpaired) == 1 })
	})
	if err := desk.SendText(phone.ID(), "after"); err == nil {
		t.Fatal("sent after unpairing")
	}
}

func TestPinnedCertificate(t *testing.T) {
	desk := newPeer(t, "Laptop", "laptop", nil, nil)
	phone := newPeer(t, "most", "phone", nil, nil)
	linkPeers(t, phone, desk)
	pairPeers(t, phone, desk)
	phone.rec.mu.Lock()
	trusted := append([]TrustedDevice(nil), phone.rec.paired...)
	phone.rec.mu.Unlock()
	phone.Stop()
	desk.Stop()

	// The phone restarts with its pairing and reconnects to the same computer.
	phone2 := newPeer(t, "most", "phone", trusted, phone.id)
	deskBack := newPeer(t, "Laptop", "laptop", []TrustedDevice{{ID: phone.ID(), Name: "most", Cert: phone.id.CertDER(), ProtocolVersion: 8}}, desk.id)
	linkPeers(t, deskBack, phone2)
	if d, _ := phone2.Device(desk.ID()); !d.Paired || !d.Reachable {
		t.Fatalf("not paired after restart: %+v", d)
	}
	if err := deskBack.SendText(phone2.ID(), "still here"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "text after restart", func() bool { return phone2.rec.has(func() bool { return len(phone2.rec.texts) == 1 }) })

	// Another device claiming the computer's ID with another certificate is refused.
	impostorID := forgeIdentity(t, desk.ID())
	impostor := newPeer(t, "Laptop", "laptop", nil, impostorID)
	phone3 := newPeer(t, "most", "phone", trusted, phone.id)
	if err := impostor.AnnounceTo(phone3.UDPAddr()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if d, _ := phone3.Device(desk.ID()); d.Reachable {
		t.Fatal("a changed certificate was accepted for a paired device")
	}
}

// forgeIdentity makes a new key and certificate that claim an existing device ID.
func forgeIdentity(t *testing.T, deviceID string) *Identity {
	t.Helper()
	id, err := NewIdentity(&fixedID{id: deviceID})
	if err != nil {
		t.Fatal(err)
	}
	if id.DeviceID != deviceID {
		t.Fatalf("forged ID %s", id.DeviceID)
	}
	return id
}

// fixedID returns the bytes of a hex device ID first, then random bytes.
type fixedID struct {
	id   string
	used bool
}

func (f *fixedID) Read(p []byte) (int, error) {
	if !f.used && len(p) == 16 {
		f.used = true
		b, _ := hex.DecodeString(f.id)
		return copy(p, b), nil
	}
	return rand.Read(p)
}

func sendUDP(t *testing.T, addr string, msg []byte) {
	t.Helper()
	c, err := net.Dial("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.Write(msg); err != nil {
		t.Fatal(err)
	}
}
