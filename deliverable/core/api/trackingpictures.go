package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"maunium.net/go/mautrix/id"

	"most/core/logos"
	"most/core/sources/gmail"
	"most/core/store"
	trk "most/core/tracking"
)

// Product pictures of tracking chats (shopping.md "Chat pictures"): where they are stored, the
// store-logo fallback, and the remote fetch, which runs at the sender-logo poll and only for emails
// whose remote pictures the user allows.

// picturesPerPass bounds the remote pictures one poll reads.
const picturesPerPass = 40

// maxPictureBytes bounds one remote picture.
const maxPictureBytes = 2 << 20

func (c *Core) putPicture(data []byte) (string, error) {
	if c.blobs == nil {
		return "", errors.New("no blob store")
	}
	hash, err := c.blobs.Put(data)
	if err != nil {
		return "", err
	}
	return string(c.blobs.URI(hash)), nil
}

func (c *Core) readPicture(uri string) ([]byte, error) {
	if c.blobs == nil {
		return nil, errors.New("no blob store")
	}
	p, err := c.blobs.PathFor(id.ContentURIString(uri))
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

// storeLogo is a store domain's logo: its BIMI logo while BIMI is on, else its website icon while
// website icons are on (sender-logos.md); "" for none.
func (c *Core) storeLogo(ctx context.Context, domain string) string {
	set, err := c.Store.LogoSettings(ctx)
	if err != nil {
		return ""
	}
	org := logos.OrgDomain(domain)
	if set.BIMI {
		if l, _ := c.Store.SenderLogo(ctx, org, store.LogoBIMI); l.Usable() {
			return l.Blob
		}
	}
	if set.Favicon {
		if l, _ := c.Store.SenderLogo(ctx, org, store.LogoFavicon); l.Usable() {
			return l.Blob
		}
	}
	return ""
}

// picturesAllowed reports whether an email's remote product pictures may be fetched: the user
// turned on product pictures from shop emails, loaded this email's remote images once, or approved
// the sender's remote images.
func (c *Core) picturesAllowed(ctx context.Context, native string) bool {
	if c.tracking.Settings(ctx).ProductPictures {
		return true
	}
	if v, _ := c.Store.Meta(ctx, remoteImagesOnceKey(native)); v != "" {
		return true
	}
	it, err := c.Store.ItemByNativeID(ctx, native)
	if err != nil || it == nil || it.Kind != "email" {
		return false
	}
	payload, err := gmail.DecodePayload(it.Payload)
	if err != nil {
		return false
	}
	sender, err := c.remoteImageSender(it, payload)
	if err != nil {
		return false
	}
	ok, _ := c.remoteImagesApproved(it, sender)
	return ok
}

// fetchFailure is why a product picture could not be read, without its address's path: the
// HTTP status, the content type, the host a redirect led to, and whether the size cap cut it off.
type fetchFailure struct {
	Host         string
	Status       int
	ContentType  string
	RedirectHost string
	TooLarge     bool
	// Format is the sniffed format of a picture that could not be read (webp, avif, unknown).
	Format string
	Reason string
}

func (f *fetchFailure) Error() string { return f.Reason }

// pictureClient is the client product pictures are read with; tests swap its transport.
var pictureClient = &http.Client{Timeout: 15 * time.Second}

// getPicture is a plain GET of a product picture: https only, no cookies, a neutral client name, a
// few https redirects, an image type and a size cap. A failure is a *fetchFailure.
func getPicture(ctx context.Context, u string) ([]byte, error) {
	data, _, err := fetchPicture(ctx, u)
	return data, err
}

// fetchPicture is getPicture, with the response's content type.
func fetchPicture(ctx context.Context, u string) ([]byte, string, error) {
	pu, err := url.Parse(u)
	if err != nil || pu.Scheme != "https" || pu.Host == "" {
		return nil, "", &fetchFailure{Reason: "not https"}
	}
	fail := &fetchFailure{Host: pu.Hostname()}
	client := *pictureClient
	client.Jar = nil
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		fail.RedirectHost = req.URL.Hostname()
		if len(via) >= 3 || req.URL.Scheme != "https" {
			return errors.New("redirect refused")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		fail.Reason = "bad request"
		return nil, "", fail
	}
	req.Header.Set("User-Agent", "most-pictures/1")
	// The formats most reads, so a CDN that negotiates sends one of them rather than AVIF or HEIC.
	req.Header.Set("Accept", "image/png,image/jpeg,image/webp,image/gif;q=0.9,image/*;q=0.5")
	resp, err := client.Do(req)
	if err != nil {
		fail.Reason = "request failed"
		if fail.RedirectHost != "" {
			fail.Reason = "redirect refused"
		}
		return nil, "", fail
	}
	defer resp.Body.Close()
	fail.Status, fail.ContentType = resp.StatusCode, resp.Header.Get("Content-Type")
	if resp.StatusCode != http.StatusOK {
		fail.Reason = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return nil, "", fail
	}
	if ct := fail.ContentType; ct != "" && !strings.HasPrefix(ct, "image/") {
		fail.Reason = "not an image"
		return nil, "", fail
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxPictureBytes+1))
	if err != nil {
		fail.Reason = "read failed"
		return nil, "", fail
	}
	if len(b) > maxPictureBytes {
		fail.TooLarge, fail.Reason = true, "too large"
		return nil, "", fail
	}
	return b, fail.ContentType, nil
}

// remoteImagesOnceKey is the meta key of an email whose remote images the user loaded once
// ("Load once", email.md "Rendering"), so its product pictures may be fetched.
func remoteImagesOnceKey(native string) string { return "remote_images_once:" + native }

// kickTrackingPictures runs a picture pass now, off the caller's goroutine, after the user allowed
// remote images: the chats of those emails get their pictures without waiting for the poll. One
// pass at a time; a kick during a pass runs one more after it.
func (c *Core) kickTrackingPictures() {
	if c.tracking == nil {
		return
	}
	if !c.trk.pictures.CompareAndSwap(false, true) {
		c.trk.picturesAgain.Store(true)
		return
	}
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		for {
			c.trk.picturesAgain.Store(false)
			c.fetchTrackingPictures(c.ctx)
			if c.ctx.Err() != nil {
				c.trk.pictures.Store(false)
				return
			}
			if c.trk.picturesAgain.Load() {
				continue
			}
			c.trk.pictures.Store(false)
			// A kick between the check and the release found the pass still running and only set
			// again: take the pass back for it, unless another run already has.
			if !c.trk.picturesAgain.Load() || !c.trk.pictures.CompareAndSwap(false, true) {
				return
			}
		}
	}()
}

// fetchTrackingPictures reads the allowed remote product pictures, at the sender-logo poll.
func (c *Core) fetchTrackingPictures(ctx context.Context) {
	if c.tracking == nil {
		return
	}
	fetch := func(ctx context.Context, u string) ([]byte, string, error) {
		if c.pictureGet != nil {
			d, err := c.pictureGet(ctx, u)
			return d, "", err
		}
		return fetchPicture(ctx, u)
	}
	type tally struct{ fetched, failed int }
	perHost := map[string]*tally{}
	get := func(ctx context.Context, u string) ([]byte, error) {
		host := ""
		if pu, _ := url.Parse(u); pu != nil {
			host = pu.Hostname()
		}
		if perHost[host] == nil {
			perHost[host] = &tally{}
		}
		data, ct, err := fetch(ctx, u)
		if err == nil {
			if _, perr := trk.Picture([][]byte{data}); perr != nil && !trk.PlatformOnly(data) {
				format := trk.SniffImage(data)
				if format == "" {
					format = "unknown"
				}
				err = &fetchFailure{Host: host, Status: http.StatusOK, ContentType: ct, Format: format, Reason: "unreadable picture"}
			}
		}
		if err != nil {
			perHost[host].failed++
			c.logPictureFailure(err)
		} else {
			perHost[host].fetched++
		}
		return data, err
	}
	n := c.tracking.FetchPictures(ctx, func(native, _ string) bool { return c.picturesAllowed(ctx, native) }, get, picturesPerPass)
	for host, t := range perHost {
		// Hosts only, never an address's path or query.
		c.log.Info().Str("host", host).Int("fetched", t.fetched).Int("failed", t.failed).Msg("Tracking chat pictures fetched")
	}
	if n > 0 {
		c.log.Info().Int("pictures", n).Msg("Tracking chat pictures updated")
		c.publish(map[string]any{"type": "hub.changed"})
	}
}

// logPictureFailure logs why a product picture could not be read: the host, never the path or the
// query, the status, the content type, the redirect's host and the size cap.
func (c *Core) logPictureFailure(err error) {
	var f *fetchFailure
	if !errors.As(err, &f) {
		c.log.Info().Str("reason", "error").Msg("Tracking chat picture not read")
		return
	}
	c.log.Info().Str("host", f.Host).Str("reason", f.Reason).Int("status", f.Status).Str("content_type", f.ContentType).
		Str("redirect_host", f.RedirectHost).Bool("too_large", f.TooLarge).Str("format", f.Format).Msg("Tracking chat picture not read")
}
