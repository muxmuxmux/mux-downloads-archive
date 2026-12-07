package localsend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// Two in-process peers over loopback (localsend.md "Tests"). The multicast group is a MemoryBus;
// HTTPS runs on real loopback sockets.

type recorder struct {
	mu      sync.Mutex
	offers  []Offer
	ended   map[string]string
	files   map[string][]byte
	texts   []string
	decide  func(o Offer) *bool // nil leaves the offer waiting
	respond func(id string, accept bool)
	changed int
}

func newRecorder() *recorder {
	return &recorder{ended: map[string]string{}, files: map[string][]byte{}}
}

func (r *recorder) DevicesChanged() {
	r.mu.Lock()
	r.changed++
	r.mu.Unlock()
}

func (r *recorder) Offer(o Offer) {
	r.mu.Lock()
	r.offers = append(r.offers, o)
	decide, respond := r.decide, r.respond
	r.mu.Unlock()
	if decide != nil {
		if d := decide(o); d != nil {
			go respond(o.ID, *d)
		}
	}
}

func (r *recorder) OfferEnded(id, reason string) {
	r.mu.Lock()
	r.ended[id] = reason
	r.mu.Unlock()
}

func (r *recorder) FileReceived(_ Offer, f FileMeta, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	os.Remove(path)
	r.mu.Lock()
	r.files[f.FileName] = data
	r.mu.Unlock()
	return nil
}

func (r *recorder) TextReceived(_ Offer, _ FileMeta, text string) error {
	r.mu.Lock()
	r.texts = append(r.texts, text)
	r.mu.Unlock()
	return nil
}

func (r *recorder) has(f func() bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return f()
}

func waitUntil(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

var (
	idOnce sync.Once
	ids    []*Identity
)

// identity returns one of a few test certificates; RSA keys are slow to make.
func identity(t *testing.T, n int) *Identity {
	t.Helper()
	idOnce.Do(func() {
		for i := 0; i < 4; i++ {
			id, err := NewIdentity()
			if err != nil {
				panic(err)
			}
			ids = append(ids, id)
		}
	})
	return ids[n]
}

type testPeer struct {
	*Peer
	rec *recorder
}

func startPeer(t *testing.T, n int, alias string, bus *MemoryBus, mod func(*Options)) *testPeer {
	t.Helper()
	rec := newRecorder()
	dir := t.TempDir()
	opt := Options{Identity: identity(t, n), Alias: alias, DeviceModel: "Test", ListenAddr: "127.0.0.1:0",
		Multicast: bus.Join("127.0.0.1"), Events: rec, Log: zerolog.Nop(),
		TempFile: func() (*os.File, error) { return os.CreateTemp(dir, "up-*") }}
	if mod != nil {
		mod(&opt)
	}
	p, err := NewPeer(opt)
	if err != nil {
		t.Fatal(err)
	}
	rec.respond = func(id string, accept bool) { _ = p.Respond(id, accept) }
	if err = p.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	return &testPeer{Peer: p, rec: rec}
}

func (p *testPeer) self() Device {
	return Device{Fingerprint: p.Fingerprint(), IP: "127.0.0.1", Port: p.Port(), Protocol: "https"}
}

func accept(bool) func(Offer) *bool {
	return func(Offer) *bool { v := true; return &v }
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFingerprintIsUppercaseSHA256OfDER(t *testing.T) {
	id := identity(t, 0)
	fp := id.Fingerprint()
	if len(fp) != 64 || fp != normFP(fp) {
		t.Fatalf("fingerprint %q", fp)
	}
	cert, err := id.TLS()
	if err != nil {
		t.Fatal(err)
	}
	if CertFingerprint(cert.Certificate[0]) != fp {
		t.Fatal("fingerprint is not the hash of the DER certificate")
	}
}

func TestMulticastDiscoveryAndRegister(t *testing.T) {
	bus := NewMemoryBus()
	a := startPeer(t, 0, "Alice's phone", bus, nil)
	b := startPeer(t, 1, "Bob's laptop", bus, func(o *Options) { o.DeviceType = "desktop" })
	// B's start announced to A, which answered with register; A's own announcement came before B
	// listened, so B learns A from that register.
	waitUntil(t, "both devices to see each other", func() bool { return len(a.Devices()) == 1 && len(b.Devices()) == 1 })
	got := a.Devices()[0]
	if got.Fingerprint != b.Fingerprint() || got.Alias != "Bob's laptop" || got.Port != b.Port() || got.Type != "desktop" {
		t.Fatalf("A sees %+v", got)
	}
	if d := b.Devices()[0]; d.Fingerprint != a.Fingerprint() || d.Alias != "Alice's phone" || d.Port != a.Port() {
		t.Fatalf("B sees %+v", d)
	}
	// Its own announcements are not a device.
	a.Announce()
	time.Sleep(50 * time.Millisecond)
	if len(a.Devices()) != 1 {
		t.Fatalf("A lists itself: %+v", a.Devices())
	}
}

func TestHTTPFallbackDiscovery(t *testing.T) {
	b := startPeer(t, 1, "Bob", NewMemoryBus(), nil)
	a := startPeer(t, 0, "Alice", NewMemoryBus(), func(o *Options) {
		o.ScanHosts = func() []string { return []string{"127.0.0.1"} }
		o.ScanPort = b.Port()
		o.FallbackDelay = 10 * time.Millisecond
	})
	a.Refresh()
	waitUntil(t, "the fallback to find B", func() bool { return len(a.Devices()) == 1 })
	// The fingerprint comes from B's certificate, not from what it claims.
	if d := a.Devices()[0]; d.Fingerprint != b.Fingerprint() || d.Alias != "Bob" {
		t.Fatalf("fallback found %+v", d)
	}
	// B learned A from the register request, proven by A's client certificate.
	waitUntil(t, "B to know A", func() bool { return len(b.Devices()) == 1 && b.Devices()[0].Fingerprint == a.Fingerprint() })
}

func TestSendAccepted(t *testing.T) {
	bus := NewMemoryBus()
	a := startPeer(t, 0, "Alice", bus, nil)
	b := startPeer(t, 1, "Bob", bus, nil)
	b.rec.decide = accept(true)
	photo := writeFile(t, "photo.jpg", "not really a jpeg")
	doc := writeFile(t, "notes.pdf", "%PDF-1.4 hello")
	var progress []string
	res, err := a.Send(context.Background(), b.self(), []OutFile{
		{ID: "1", Name: "photo.jpg", Mime: "image/jpeg", Path: photo},
		{ID: "2", Name: "../notes.pdf", Mime: "application/pdf", Path: doc},
	}, "", func(id string) { progress = append(progress, id) })
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Accepted) != 2 || len(progress) != 2 {
		t.Fatalf("result %+v, progress %v", res, progress)
	}
	if !b.rec.has(func() bool {
		return string(b.rec.files["photo.jpg"]) == "not really a jpeg" && string(b.rec.files["notes.pdf"]) == "%PDF-1.4 hello"
	}) {
		t.Fatalf("received %v", b.rec.files)
	}
	o := b.rec.offers[0]
	if !o.Verified || o.Device.Fingerprint != a.Fingerprint() || o.Device.Alias != "Alice" || len(o.Files) != 2 || o.Text {
		t.Fatalf("offer %+v", o)
	}
	waitUntil(t, "the offer to end", func() bool { return b.rec.has(func() bool { return b.rec.ended[o.ID] == "done" }) })
	if _, waiting := b.Pending(); waiting {
		t.Fatal("an offer still waits")
	}
}

func TestSendDeclinedLeavesNothing(t *testing.T) {
	bus := NewMemoryBus()
	a := startPeer(t, 0, "Alice", bus, nil)
	b := startPeer(t, 1, "Bob", bus, nil)
	b.rec.decide = func(Offer) *bool { v := false; return &v }
	_, err := a.Send(context.Background(), b.self(), []OutFile{{ID: "1", Name: "a.txt", Path: writeFile(t, "a.txt", "x")}}, "", nil)
	if !errors.Is(err, ErrDeclined) {
		t.Fatalf("err %v", err)
	}
	if b.rec.has(func() bool { return len(b.rec.files) > 0 || b.rec.ended[b.rec.offers[0].ID] != "declined" }) {
		t.Fatalf("after decline: %v %v", b.rec.files, b.rec.ended)
	}
}

func TestOfferTimesOut(t *testing.T) {
	bus := NewMemoryBus()
	a := startPeer(t, 0, "Alice", bus, nil)
	b := startPeer(t, 1, "Bob", bus, func(o *Options) { o.OfferTimeout = 100 * time.Millisecond })
	_, err := a.Send(context.Background(), b.self(), []OutFile{{ID: "1", Name: "a.txt", Path: writeFile(t, "a.txt", "x")}}, "", nil)
	if !errors.Is(err, ErrDeclined) {
		t.Fatalf("err %v", err)
	}
	if !b.rec.has(func() bool { return b.rec.ended[b.rec.offers[0].ID] == "timeout" }) {
		t.Fatalf("ended %v", b.rec.ended)
	}
}

func TestTextMessage(t *testing.T) {
	bus := NewMemoryBus()
	a := startPeer(t, 0, "Alice", bus, nil)
	b := startPeer(t, 1, "Bob", bus, nil)
	b.rec.decide = accept(true)
	text := "See you at the station"
	res, err := a.Send(context.Background(), b.self(), []OutFile{{ID: "t", Name: "message.txt", Text: &text}}, "", nil)
	if err != nil || len(res.Accepted) != 1 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if !b.rec.has(func() bool { return len(b.rec.texts) == 1 && b.rec.texts[0] == text && b.rec.offers[0].Text }) {
		t.Fatalf("texts %v", b.rec.texts)
	}
}

func TestPIN(t *testing.T) {
	bus := NewMemoryBus()
	a := startPeer(t, 0, "Alice", bus, nil)
	b := startPeer(t, 1, "Bob", bus, func(o *Options) { o.PIN = "4711" })
	b.rec.decide = accept(true)
	files := []OutFile{{ID: "1", Name: "a.txt", Path: writeFile(t, "a.txt", "hello")}}
	if _, err := a.Send(context.Background(), b.self(), files, "", nil); !errors.Is(err, ErrPINRequired) {
		t.Fatalf("no PIN: %v", err)
	}
	if _, err := a.Send(context.Background(), b.self(), files, "0000", nil); !errors.Is(err, ErrPINRequired) {
		t.Fatalf("wrong PIN: %v", err)
	}
	if _, err := a.Send(context.Background(), b.self(), files, "4711", nil); err != nil {
		t.Fatalf("right PIN: %v", err)
	}
	for i := 0; i < maxPINTries; i++ {
		_, _ = a.Send(context.Background(), b.self(), files, "1111", nil)
	}
	if _, err := a.Send(context.Background(), b.self(), files, "4711", nil); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("after %d wrong PINs: %v", maxPINTries, err)
	}
}

func TestBusyReceiver(t *testing.T) {
	bus := NewMemoryBus()
	a := startPeer(t, 0, "Alice", bus, nil)
	c := startPeer(t, 2, "Carol", bus, nil)
	b := startPeer(t, 1, "Bob", bus, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := a.Send(ctx, b.self(), []OutFile{{ID: "1", Name: "a.txt", Path: writeFile(t, "a.txt", "x")}}, "", nil)
		done <- err
	}()
	waitUntil(t, "A's offer to wait", func() bool { _, ok := b.Pending(); return ok })
	if _, err := c.Send(context.Background(), b.self(), []OutFile{{ID: "1", Name: "c.txt", Path: writeFile(t, "c.txt", "y")}}, "", nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("second sender: %v", err)
	}
	// A cancels: B's prompt goes away.
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled send: %v", err)
	}
	offer := b.rec.offers[0]
	waitUntil(t, "B to drop the offer", func() bool {
		return b.rec.has(func() bool { return b.rec.ended[offer.ID] == "cancelled" })
	})
	if err := b.Respond(offer.ID, true); err == nil {
		t.Fatal("a cancelled offer took an answer")
	}
}

// rawOffer posts a hand-made prepare-upload from a's certificate, for answers the client never
// provokes.
func rawOffer(t *testing.T, a, b *testPeer, info Info, files map[string]FileMeta) (*http.Response, prepareUploadResponse) {
	t.Helper()
	body, _ := json.Marshal(prepareUploadRequest{Info: info, Files: files})
	client, _ := a.client(b.self())
	resp, err := client.Post(b.self().baseURL()+"prepare-upload", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var pr prepareUploadResponse
	_ = json.NewDecoder(resp.Body).Decode(&pr)
	resp.Body.Close()
	return resp, pr
}

func TestChecksumMismatchIsRefused(t *testing.T) {
	bus := NewMemoryBus()
	a := startPeer(t, 0, "Alice", bus, nil)
	b := startPeer(t, 1, "Bob", bus, nil)
	b.rec.decide = accept(true)
	sum := "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" // sha256("abc")
	resp, pr := rawOffer(t, a, b, a.info(nil), map[string]FileMeta{"f": {ID: "f", FileName: "x.bin", Size: 3, FileType: "application/octet-stream", SHA256: &sum}})
	if resp.StatusCode != http.StatusOK || pr.SessionID == "" {
		t.Fatalf("offer: %d", resp.StatusCode)
	}
	client, _ := a.client(b.self())
	u := fmt.Sprintf("%supload?sessionId=%s&fileId=f&token=%s", b.self().baseURL(), pr.SessionID, pr.Files["f"])
	up, err := client.Post(u, "application/octet-stream", bytes.NewReader([]byte("abd")))
	if err != nil {
		t.Fatal(err)
	}
	up.Body.Close()
	if up.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("mismatch answered %d", up.StatusCode)
	}
	// A wrong token is refused too; the right data then lands.
	bad, _ := client.Post(fmt.Sprintf("%supload?sessionId=%s&fileId=f&token=nope", b.self().baseURL(), pr.SessionID), "application/octet-stream", bytes.NewReader([]byte("abc")))
	bad.Body.Close()
	if bad.StatusCode != http.StatusForbidden {
		t.Fatalf("bad token answered %d", bad.StatusCode)
	}
	ok, _ := client.Post(u, "application/octet-stream", bytes.NewReader([]byte("abc")))
	ok.Body.Close()
	if ok.StatusCode != http.StatusOK || !b.rec.has(func() bool { return string(b.rec.files["x.bin"]) == "abc" }) {
		t.Fatalf("right data answered %d", ok.StatusCode)
	}
}

func TestFingerprintClaimMustMatchCertificate(t *testing.T) {
	bus := NewMemoryBus()
	a := startPeer(t, 0, "Alice", bus, nil)
	b := startPeer(t, 1, "Bob", bus, nil)
	b.rec.decide = accept(true)
	info := a.info(nil)
	info.Fingerprint = identity(t, 3).Fingerprint()
	resp, _ := rawOffer(t, a, b, info, map[string]FileMeta{"f": {ID: "f", FileName: "x", Size: 1}})
	if resp.StatusCode != http.StatusForbidden || b.rec.has(func() bool { return len(b.rec.offers) > 0 }) {
		t.Fatalf("spoofed claim answered %d", resp.StatusCode)
	}
}

func TestServerCertificateIsPinned(t *testing.T) {
	bus := NewMemoryBus()
	a := startPeer(t, 0, "Alice", bus, nil)
	b := startPeer(t, 1, "Bob", bus, nil)
	b.rec.decide = accept(true)
	wrong := b.self()
	wrong.Fingerprint = identity(t, 3).Fingerprint()
	_, err := a.Send(context.Background(), wrong, []OutFile{{ID: "1", Name: "a.txt", Path: writeFile(t, "a.txt", "x")}}, "", nil)
	if !errors.Is(err, ErrFingerprint) {
		t.Fatalf("err %v", err)
	}
	if b.rec.has(func() bool { return len(b.rec.offers) > 0 }) {
		t.Fatal("the offer reached a device with another certificate")
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{"../../etc/passwd": "passwd", "a\\b\\c.txt": "c.txt", "": "file", "..": "file", "x\ny": "xy"} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSendRefusedConnectionIsUnreachable(t *testing.T) {
	a := startPeer(t, 0, "Alice", NewMemoryBus(), nil)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := l.Addr().(*net.TCPAddr).Port
	l.Close()
	gone := Device{Fingerprint: "AB", IP: "127.0.0.1", Port: closed, Protocol: "https"}
	_, err = a.Send(context.Background(), gone, []OutFile{{ID: "1", Name: "a.txt", Path: writeFile(t, "a.txt", "x")}}, "", nil)
	// Nothing reached the device, so the failure is definite and safe to retry.
	if !errors.Is(err, ErrDeviceUnreachable) {
		t.Fatalf("err %v", err)
	}
}
