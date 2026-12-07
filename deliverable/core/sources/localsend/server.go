package localsend

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// The receiving side (localsend.md "Receiving"): one incoming session at a time, held open while
// the user decides, then one upload per accepted file.

// sessionIdle ends an accepted session that sees no upload for this long.
const sessionIdle = 5 * time.Minute

// maxPINTries is how many wrong PINs a sender's address may give before it gets 429.
const maxPINTries = 3

type inSession struct {
	offer    Offer
	ip       string
	decide   chan bool
	answered bool
	expires  time.Time
	stop     chan struct{}
	stopOnce sync.Once

	// Set once accepted.
	id        string
	tokens    map[string]string
	files     map[string]FileMeta
	done      map[string]bool
	uploading map[string]bool
	idle      *time.Timer
}

func (s *inSession) end() { s.stopOnce.Do(func() { close(s.stop) }) }

func (p *Peer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+apiPrefix+"register", p.handleRegister)
	mux.HandleFunc("GET "+apiPrefix+"info", p.handleInfo)
	mux.HandleFunc("POST "+apiPrefix+"prepare-upload", p.handlePrepareUpload)
	mux.HandleFunc("POST "+apiPrefix+"upload", p.handleUpload)
	mux.HandleFunc("POST "+apiPrefix+"cancel", p.handleCancel)
	return mux
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// sender is who sent r: the client certificate's fingerprint when one was given, else the claim.
// ok is false when a certificate was given and the claim differs from it.
func sender(r *http.Request, claimed string) (fp string, verified, ok bool) {
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		cert := r.TLS.PeerCertificates[0]
		if now := time.Now(); !selfSignedOK(cert) || now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
			return "", false, false
		}
		fp = CertFingerprint(cert.Raw)
		return fp, true, claimed == "" || SameFingerprint(fp, claimed)
	}
	return claimed, false, true
}

// selfSignedOK reports whether a certificate's signature checks with its own key. Go's
// CheckSignatureFrom would also want CA flags, which LocalSend certificates may lack.
func selfSignedOK(cert *x509.Certificate) bool {
	return cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) == nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

func (p *Peer) deviceFrom(r *http.Request, in *Info, fp string) Device {
	port := in.Port
	if port <= 0 || port > 65535 {
		port = DefaultPort
	}
	protocol := in.Protocol
	if protocol != "http" {
		protocol = "https"
	}
	return Device{Fingerprint: fp, Alias: cleanAlias(in.Alias), Model: in.model(), Type: in.deviceType(),
		IP: remoteIP(r), Port: port, Protocol: protocol, Authenticated: r.TLS != nil && len(r.TLS.PeerCertificates) != 0}
}

func (p *Peer) handleRegister(w http.ResponseWriter, r *http.Request) {
	var in Info
	if err := json.NewDecoder(io.LimitReader(r.Body, maxJSONBody)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "Invalid body")
		return
	}
	fp, _, ok := sender(r, in.Fingerprint)
	if !ok {
		fail(w, http.StatusForbidden, "Fingerprint does not match the client certificate")
		return
	}
	if fp != "" && !SameFingerprint(fp, p.fingerprint) {
		p.saw(p.deviceFrom(r, &in, fp))
	}
	me := p.info(nil)
	me.Port, me.Protocol = 0, ""
	writeJSON(w, me)
}

func (p *Peer) handleInfo(w http.ResponseWriter, _ *http.Request) {
	me := p.info(nil)
	me.Port, me.Protocol = 0, ""
	writeJSON(w, me)
}

// checkPIN applies the receive PIN, when one is set; false means the answer was written.
func (p *Peer) checkPIN(w http.ResponseWriter, r *http.Request) bool {
	if p.opt.PIN == "" {
		return true
	}
	ip := remoteIP(r)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pins[ip] >= maxPINTries {
		fail(w, http.StatusTooManyRequests, "Too many requests")
		return false
	}
	pin := r.URL.Query().Get("pin")
	switch {
	case pin == "":
		fail(w, http.StatusUnauthorized, "PIN required")
		return false
	case pin != p.opt.PIN:
		p.pins[ip]++
		fail(w, http.StatusUnauthorized, "Invalid PIN")
		return false
	}
	delete(p.pins, ip)
	return true
}

func randomID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (p *Peer) handlePrepareUpload(w http.ResponseWriter, r *http.Request) {
	if !p.checkPIN(w, r) {
		return
	}
	var req prepareUploadRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxJSONBody)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "Invalid body")
		return
	}
	if len(req.Files) == 0 {
		fail(w, http.StatusBadRequest, "No files provided")
		return
	}
	if len(req.Files) > MaxOfferFiles {
		fail(w, http.StatusForbidden, "Too many files")
		return
	}
	fp, verified, ok := sender(r, req.Info.Fingerprint)
	if !ok {
		fail(w, http.StatusForbidden, "Fingerprint does not match the client certificate")
		return
	}
	if fp == "" {
		fail(w, http.StatusBadRequest, "No fingerprint")
		return
	}
	if !verified && p.opt.RequireCertificate != nil {
		required, err := p.opt.RequireCertificate(r.Context(), fp)
		if err != nil {
			fail(w, http.StatusServiceUnavailable, "Could not check sender certificate")
			return
		}
		if required {
			fail(w, http.StatusForbidden, "A matching client certificate is required")
			return
		}
	}
	var files []FileMeta
	var total int64
	text := true
	for id, f := range req.Files {
		if f.ID == "" {
			f.ID = id
		}
		if f.ID != id || f.Size < 0 {
			fail(w, http.StatusBadRequest, "Invalid body")
			return
		}
		f.FileName = cleanName(f.FileName)
		total += f.Size
		text = text && f.IsText()
		files = append(files, f)
	}
	if total > MaxOfferBytes {
		fail(w, http.StatusForbidden, "Too large")
		return
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].FileName != files[j].FileName {
			return files[i].FileName < files[j].FileName
		}
		return files[i].ID < files[j].ID
	})
	dev := p.deviceFrom(r, &req.Info, fp)
	s := &inSession{offer: Offer{ID: randomID(), Device: dev, Files: files, Verified: verified, Text: text, Size: total},
		ip: remoteIP(r), decide: make(chan bool, 1), expires: time.Now().Add(p.opt.OfferTimeout), stop: make(chan struct{})}
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		fail(w, http.StatusInternalServerError, "Stopped")
		return
	}
	if p.in != nil {
		p.mu.Unlock()
		fail(w, http.StatusConflict, "Blocked by another session")
		return
	}
	p.in = s
	p.mu.Unlock()
	p.saw(dev)
	p.log.Info().Str("device", short(fp)).Int("files", len(files)).Bool("verified", verified).Msg("LocalSend offer")
	p.opt.Events.Offer(s.offer)

	timer := time.NewTimer(time.Until(s.expires))
	defer timer.Stop()
	var accept bool
	reason := ""
	select {
	case accept = <-s.decide:
		if !accept {
			reason = "declined"
		}
	case <-timer.C:
		reason = "timeout"
	case <-r.Context().Done():
		reason = "cancelled"
	case <-s.stop:
		reason = "cancelled"
	}
	if reason != "" {
		p.clearSession(s, reason)
		if reason == "cancelled" {
			fail(w, http.StatusForbidden, "Cancelled")
		} else {
			fail(w, http.StatusForbidden, "Rejected")
		}
		return
	}

	if text {
		for _, f := range files {
			if err := p.opt.Events.TextReceived(s.offer, f, *f.Preview); err != nil {
				p.log.Warn().Err(err).Msg("LocalSend: a text message was not stored")
			}
		}
		p.clearSession(s, "done")
		// Only the user's tap reaches here (localsend.md "Acknowledgement").
		w.Header().Set(AcknowledgedHeader, acknowledgedByUser)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	resp := prepareUploadResponse{SessionID: randomID(), Files: map[string]string{}}
	p.mu.Lock()
	if p.in != s {
		p.mu.Unlock()
		fail(w, http.StatusForbidden, "Cancelled")
		return
	}
	s.id = resp.SessionID
	s.tokens, s.files, s.done, s.uploading = map[string]string{}, map[string]FileMeta{}, map[string]bool{}, map[string]bool{}
	for _, f := range files {
		tok := randomID()
		s.tokens[f.ID], s.files[f.ID] = tok, f
		resp.Files[f.ID] = tok
	}
	s.idle = time.AfterFunc(sessionIdle, func() { p.clearSession(s, "failed") })
	p.mu.Unlock()
	w.Header().Set(AcknowledgedHeader, acknowledgedByUser)
	writeJSON(w, resp)
}

// clearSession ends s, if it is still the current session, and reports why.
func (p *Peer) clearSession(s *inSession, reason string) {
	p.mu.Lock()
	current := p.in == s
	if current {
		p.in = nil
	}
	if s.idle != nil {
		s.idle.Stop()
	}
	p.mu.Unlock()
	s.end()
	if current {
		p.log.Info().Str("reason", reason).Msg("LocalSend offer ended")
		p.opt.Events.OfferEnded(s.offer.ID, reason)
	}
}

// Respond answers a waiting offer with the user's Accept or Decline.
func (p *Peer) Respond(offerID string, accept bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.in
	if s == nil || s.offer.ID != offerID || !time.Now().Before(s.expires) {
		return errors.New("this transfer is no longer waiting")
	}
	if s.answered {
		return errors.New("this transfer was already answered")
	}
	s.answered = true
	s.decide <- accept
	return nil
}

// Pending is the offer waiting for the user, if any.
func (p *Peer) Pending() (Offer, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.in == nil || p.in.answered || !time.Now().Before(p.in.expires) {
		return Offer{}, false
	}
	return p.in.offer, true
}

func (p *Peer) handleUpload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sessionID, fileID, token := q.Get("sessionId"), q.Get("fileId"), q.Get("token")
	if sessionID == "" || fileID == "" || token == "" {
		fail(w, http.StatusBadRequest, "Missing parameters")
		return
	}
	p.mu.Lock()
	s := p.in
	if s == nil || s.id == "" || s.id != sessionID {
		p.mu.Unlock()
		fail(w, http.StatusConflict, "Blocked by another session")
		return
	}
	f, known := s.files[fileID]
	if !known || s.tokens[fileID] != token || s.ip != remoteIP(r) {
		p.mu.Unlock()
		fail(w, http.StatusForbidden, "Invalid token or IP address")
		return
	}
	if s.done[fileID] || s.uploading[fileID] {
		p.mu.Unlock()
		fail(w, http.StatusConflict, "Already received")
		return
	}
	s.uploading[fileID] = true
	s.idle.Reset(sessionIdle)
	p.mu.Unlock()

	path, err := p.receive(r.Body, f, s.stop)
	p.mu.Lock()
	delete(s.uploading, fileID)
	if p.in == s {
		s.idle.Reset(sessionIdle)
	}
	p.mu.Unlock()
	switch {
	case errors.Is(err, errChecksum):
		fail(w, http.StatusUnprocessableEntity, "Checksum mismatch (sha256)")
		return
	case errors.Is(err, errSize):
		fail(w, http.StatusBadRequest, "Size does not match")
		return
	case err != nil:
		fail(w, http.StatusInternalServerError, "Unknown error by receiver")
		return
	}
	if err = p.opt.Events.FileReceived(s.offer, f, path); err != nil {
		os.Remove(path)
		p.log.Warn().Err(err).Msg("LocalSend: a received file was not stored")
		fail(w, http.StatusInternalServerError, "Unknown error by receiver")
		return
	}
	w.WriteHeader(http.StatusOK)
	p.mu.Lock()
	s.done[fileID] = true
	all := p.in == s && len(s.done) == len(s.files)
	p.mu.Unlock()
	if all {
		p.clearSession(s, "done")
	}
}

var (
	errChecksum = errors.New("checksum mismatch")
	errSize     = errors.New("size mismatch")
)

// receive writes one upload to a temp file, at most its declared size, and checks its SHA-256.
func (p *Peer) receive(body io.Reader, f FileMeta, stop <-chan struct{}) (string, error) {
	tmp, err := p.opt.TempFile()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), &stopReader{r: io.LimitReader(body, f.Size+1), stop: stop})
	cerr := tmp.Close()
	if err == nil {
		err = cerr
	}
	if err == nil && n != f.Size {
		err = errSize
	}
	if err == nil && f.SHA256 != nil && *f.SHA256 != "" && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), *f.SHA256) {
		err = errChecksum
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// stopReader ends a copy when the session is cancelled.
type stopReader struct {
	r    io.Reader
	stop <-chan struct{}
}

func (s *stopReader) Read(b []byte) (int, error) {
	select {
	case <-s.stop:
		return 0, errors.New("cancelled")
	default:
	}
	return s.r.Read(b)
}

func (p *Peer) handleCancel(w http.ResponseWriter, r *http.Request) {
	sessionID := r.URL.Query().Get("sessionId")
	p.mu.Lock()
	s := p.in
	match := s != nil && s.ip == remoteIP(r) && (sessionID == "" && s.id == "" || sessionID != "" && s.id == sessionID)
	p.mu.Unlock()
	if match {
		p.clearSession(s, "cancelled")
	}
	w.WriteHeader(http.StatusOK)
}

func short(fp string) string {
	if len(fp) > 8 {
		return fp[:8]
	}
	return fp
}
