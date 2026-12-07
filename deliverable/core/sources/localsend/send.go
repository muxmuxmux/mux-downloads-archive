package localsend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"sync"
	"time"
)

// The sending side (localsend.md "Sending"): an offer, then one upload per accepted file.

// OutFile is one file or text message to send.
type OutFile struct {
	ID   string
	Name string
	Mime string
	// Path is the file to send; empty for a text message.
	Path string
	// Text is the message, for a text message.
	Text *string
}

// SendResult says what the receiver took.
type SendResult struct {
	// Accepted lists the files the receiver took and that were uploaded.
	Accepted []string
	// Skipped lists the files the receiver did not take.
	Skipped []string
	// UploadStarted contains files whose bytes may have reached the receiver.
	UploadStarted map[string]bool
	// Seen says a person on the receiver acknowledged the send (localsend.md "Acknowledgement"):
	// a lone text message answered with 204, or an answer carrying AcknowledgedHeader.
	Seen bool
}

// AcknowledgedHeader is set by a receiver that is mux on an offer its user accepted by tapping.
// Stock LocalSend ignores it (localsend.md "Acknowledgement").
const (
	AcknowledgedHeader = "X-Mux-Acknowledged"
	acknowledgedByUser = "user"
)

// defaultOfferHeld is how long a device holds an offer before mux takes it as shown.
const defaultOfferHeld = 2 * time.Second

func (p *Peer) offerHeld() time.Duration {
	if p.opt.OfferHeld > 0 {
		return p.opt.OfferHeld
	}
	return defaultOfferHeld
}

// SendHooks reports a send's progress. Either may be nil.
type SendHooks struct {
	// Offered is called once the device has held the offer, and so any text in it, open for a
	// while without refusing it: it is on the device's screen.
	Offered func()
	// Uploaded is called for each file the device answered with 200.
	Uploaded func(fileID string)
}

// Send errors, from the receiver's answers.
var (
	ErrDeviceUnreachable = errors.New("device not reachable")
	ErrOfferNotSent      = errors.New("the offer was not sent")
	ErrPINRequired       = errors.New("the device asks for a PIN")
	ErrDeclined          = errors.New("declined on the device")
	ErrBusy              = errors.New("the device is busy with another transfer")
	ErrTooManyAttempts   = errors.New("too many wrong PINs")
)

// StatusError is any other answer the receiver gave.
type StatusError struct {
	Step string
	Code int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s: the device answered HTTP %d", e.Step, e.Code)
}

// Send offers files to a device and uploads those it accepts. It blocks while the device's user
// decides. pin is given when the device asked for one. progress, when set, is told each file
// uploaded. Cancelling ctx tells the device.
func (p *Peer) Send(ctx context.Context, d Device, files []OutFile, pin string, progress func(fileID string)) (*SendResult, error) {
	return p.SendWith(ctx, d, files, pin, SendHooks{Uploaded: progress})
}

// SendWith is Send with every progress hook.
func (p *Peer) SendWith(ctx context.Context, d Device, files []OutFile, pin string, hooks SendHooks) (*SendResult, error) {
	progress := hooks.Uploaded
	if len(files) == 0 {
		return nil, errors.New("nothing to send")
	}
	if d.Protocol != "https" && p.opt.RequireCertificate != nil {
		required, err := p.opt.RequireCertificate(ctx, d.Fingerprint)
		if err != nil {
			return nil, err
		}
		if required {
			return nil, errors.New("the verified device needs to be nearby over HTTPS")
		}
	}
	metas := map[string]FileMeta{}
	for _, f := range files {
		m := FileMeta{ID: f.ID, FileName: cleanName(f.Name), FileType: f.Mime}
		if m.FileType == "" {
			m.FileType = "application/octet-stream"
		}
		if f.Text != nil {
			m.Size = int64(len(*f.Text))
			m.Preview = f.Text
			m.FileType = "text/plain"
			sum := sha256.Sum256([]byte(*f.Text))
			m.SHA256 = strp(hex.EncodeToString(sum[:]))
		} else {
			size, sum, err := hashFile(f.Path)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", ErrOfferNotSent, err)
			}
			m.Size, m.SHA256 = size, strp(sum)
			if st, err := os.Stat(f.Path); err == nil {
				m.Metadata = &FileMetadata{Modified: strp(st.ModTime().UTC().Format(time.RFC3339))}
			}
		}
		metas[f.ID] = m
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrOfferNotSent, err)
	}
	info := p.info(nil)
	body, _ := json.Marshal(prepareUploadRequest{Info: info, Files: metas})
	client, _ := p.client(d)
	defer client.CloseIdleConnections()

	q := url.Values{}
	if pin != "" {
		q.Set("pin", pin)
	}
	u := d.baseURL() + "prepare-upload"
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrOfferNotSent, err)
	}
	req.Header.Set("Content-Type", "application/json")
	// A receiver that refuses the offer (PIN, busy, certificate) answers at once; one still
	// holding it after offerHeld shows it to a person.
	var held struct {
		sync.Mutex
		timer *time.Timer
		done  bool
		fired chan struct{}
	}
	held.fired = make(chan struct{})
	if hooks.Offered != nil {
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
			WroteRequest: func(w httptrace.WroteRequestInfo) {
				held.Lock()
				defer held.Unlock()
				if w.Err == nil && !held.done && held.timer == nil {
					held.timer = time.AfterFunc(p.offerHeld(), func() {
						defer close(held.fired)
						hooks.Offered()
					})
				}
			},
		}))
	}
	resp, err := client.Do(req)
	held.Lock()
	held.done = true
	running := held.timer != nil && !held.timer.Stop()
	held.Unlock()
	if running {
		// The hook already started; let it finish before the answer is acted on.
		<-held.fired
	}
	if err != nil {
		if ctx.Err() != nil {
			// The device may still show the offer; tell it.
			p.postCancel(d, "")
			return nil, context.Canceled
		}
		if errors.Is(err, ErrFingerprint) {
			return nil, ErrFingerprint
		}
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return nil, fmt.Errorf("%w: %w", ErrDeviceUnreachable, err)
		}
		return nil, fmt.Errorf("the device is not reachable: %w", err)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody))
	resp.Body.Close()
	acknowledged := resp.Header.Get(AcknowledgedHeader) == acknowledgedByUser
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNoContent:
		// Nothing to upload: a text message, or the device took none of the files. LocalSend
		// answers a lone text message only after a person's tap.
		res := &SendResult{Seen: acknowledged || (len(files) == 1 && files[0].Text != nil)}
		for _, f := range files {
			if f.Text != nil {
				res.Accepted = append(res.Accepted, f.ID)
			} else {
				res.Skipped = append(res.Skipped, f.ID)
			}
		}
		return res, nil
	case http.StatusUnauthorized:
		return nil, ErrPINRequired
	case http.StatusForbidden:
		return nil, ErrDeclined
	case http.StatusConflict:
		return nil, ErrBusy
	case http.StatusTooManyRequests:
		return nil, ErrTooManyAttempts
	default:
		return nil, &StatusError{Step: "offer", Code: resp.StatusCode}
	}
	var pr prepareUploadResponse
	if err = json.Unmarshal(raw, &pr); err != nil || pr.SessionID == "" {
		return nil, errors.New("the device's answer was not understood")
	}
	res := &SendResult{UploadStarted: make(map[string]bool), Seen: acknowledged}
	for _, f := range files {
		token, ok := pr.Files[f.ID]
		if !ok {
			res.Skipped = append(res.Skipped, f.ID)
			continue
		}
		if f.Text != nil {
			// A text message the device wants uploaded after all.
			res.UploadStarted[f.ID] = true
			err = p.upload(ctx, client, d, pr.SessionID, f.ID, token, bytes.NewReader([]byte(*f.Text)), int64(len(*f.Text)))
		} else {
			var fh *os.File
			if fh, err = os.Open(f.Path); err == nil {
				res.UploadStarted[f.ID] = true
				err = p.upload(ctx, client, d, pr.SessionID, f.ID, token, fh, metas[f.ID].Size)
				fh.Close()
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				p.postCancel(d, pr.SessionID)
				return res, context.Canceled
			}
			p.postCancel(d, pr.SessionID)
			return res, err
		}
		res.Accepted = append(res.Accepted, f.ID)
		if progress != nil {
			progress(f.ID)
		}
	}
	return res, nil
}

func (p *Peer) upload(ctx context.Context, client *http.Client, d Device, session, fileID, token string, body io.Reader, size int64) error {
	q := url.Values{"sessionId": {session}, "fileId": {fileID}, "token": {token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.baseURL()+"upload?"+q.Encode(), body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("the upload stopped: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &StatusError{Step: "upload", Code: resp.StatusCode}
	}
	return nil
}

// postCancel tells a device the send is off; sessionID is empty while the offer still waits.
func (p *Peer) postCancel(d Device, sessionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, _ := p.client(d)
	defer client.CloseIdleConnections()
	u := d.baseURL() + "cancel"
	if sessionID != "" {
		u += "?" + url.Values{"sessionId": {sessionID}}.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return
	}
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
	}
}

func hashFile(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", fmt.Errorf("the file cannot be read: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}
