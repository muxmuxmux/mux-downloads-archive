package logos

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"most/core/logos/logostest"
)

// rectPNG is a one-colour PNG of w × h.
func rectPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0x90
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// fakeSite is an HTTPS site serving a home page and files, recording every request.
type fakeSite struct {
	srv   *httptest.Server
	mu    sync.Mutex
	reqs  []*http.Request
	files map[string][]byte
}

func newFakeSite(t *testing.T, home string, files map[string][]byte) *fakeSite {
	t.Helper()
	s := &fakeSite{files: files}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.reqs = append(s.reqs, r)
		s.mu.Unlock()
		if r.URL.Path == "/" && home != "" {
			http.SetCookie(w, &http.Cookie{Name: "visitor", Value: "1", Path: "/"})
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(home))
			return
		}
		if b, ok := s.files[r.URL.Path]; ok {
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *fakeSite) fetcher() *Fetcher {
	return &Fetcher{HTTP: s.srv.Client(), SiteURL: func(string) string { return s.srv.URL + "/" }}
}

func (s *fakeSite) requested(path string) *http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.reqs {
		if r.URL.Path == path {
			return r
		}
	}
	return nil
}

func pngSide(t *testing.T, b []byte) (int, int) {
	t.Helper()
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Width, cfg.Height
}

func TestWideWebsiteIconFitsARoundAvatar(t *testing.T) {
	const w, h = 240, 80
	icon := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 20; y < 60; y++ {
		for x := 8; x < 38; x++ {
			icon.SetNRGBA(x, y, color.NRGBA{R: 255, A: 255})
			icon.SetNRGBA(w-x-1, y, color.NRGBA{B: 255, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, icon); err != nil {
		t.Fatal(err)
	}
	site := newFakeSite(t, `<link rel="icon" href="/wide.png">`, map[string][]byte{"/wide.png": encoded.Bytes()})
	result := site.fetcher().Favicon(t.Context(), "brand.example")
	if result.Status != statusOK {
		t.Fatalf("website icon lookup failed: %s", result.Detail)
	}
	if width, height := pngSide(t, result.PNG); width != w || height != w {
		t.Fatalf("round avatar source is %d x %d, want %d x %d", width, height, w, w)
	}
	picture, err := png.Decode(bytes.NewReader(result.PNG))
	if err != nil {
		t.Fatal(err)
	}
	left := color.NRGBAModel.Convert(picture.At(w/10, w/2)).(color.NRGBA)
	right := color.NRGBAModel.Convert(picture.At(w-w/10, w/2)).(color.NRGBA)
	if left.R != 255 || left.A != 255 || right.B != 255 || right.A != 255 {
		t.Fatalf("side marks cropped or misplaced: left %v, right %v", left, right)
	}
}

// TestFaviconPicksSharpest (sender-logos.md "Website icons"): the largest square icon of at least
// 96 px wins over a small favicon; an apple-touch-icon wins at equal size; a safe SVG is rasterised
// sharp, an unsafe one skipped; og:image counts only when square.
func TestFaviconPicksSharpest(t *testing.T) {
	ctx := context.Background()
	unsafeSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><script>alert(1)</script><rect width="10" height="10"/></svg>`)
	files := map[string][]byte{
		"/small.png":   rectPNG(32, 32),
		"/apple.png":   rectPNG(180, 180),
		"/same.png":    rectPNG(180, 180),
		"/logo.svg":    []byte(logostest.SVG),
		"/bad.svg":     unsafeSVG,
		"/wide.png":    rectPNG(1200, 630),
		"/square.png":  rectPNG(400, 400),
		"/favicon.ico": testICO(32),
	}
	for name, c := range map[string]struct {
		head, want string
		side       int
	}{
		"apple over a small icon": {`<link rel="icon" sizes="32x32" href="/small.png"><link rel="apple-touch-icon" href="/apple.png">`, "/apple.png", 180},
		"apple at equal size":     {`<link rel="icon" sizes="180x180" href="/same.png"><link rel="apple-touch-icon" sizes="180x180" href="/apple.png">`, "/apple.png", 180},
		"safe svg is largest":     {`<link rel="apple-touch-icon" href="/apple.png"><link rel="icon" type="image/svg+xml" href="/logo.svg">`, "/logo.svg", LogoPixels},
		"unsafe svg skipped":      {`<link rel="apple-touch-icon" href="/apple.png"><link rel="icon" href="/bad.svg">`, "/apple.png", 180},
		"wide og:image ignored":   {`<meta property="og:image" content="/wide.png"><link rel="icon" sizes="32x32" href="/small.png">`, "/small.png", 32},
		"square og:image":         {`<meta property="og:image" content="/square.png"><link rel="icon" sizes="32x32" href="/small.png">`, "/square.png", LogoPixels},
		"square itemprop image":   {`<meta itemprop="image" content="/square.png">`, "/square.png", LogoPixels},
		"only favicon.ico":        {``, "/favicon.ico", 32},
	} {
		site := newFakeSite(t, "<html><head>"+c.head+"</head><body></body></html>", files)
		r := site.fetcher().Favicon(ctx, "brand.example")
		if r.Status != "ok" || !strings.HasSuffix(r.Detail, c.want) {
			t.Errorf("%s: %+v", name, r.Detail)
			continue
		}
		if w, h := pngSide(t, r.PNG); w != c.side || h != c.side {
			t.Errorf("%s: %d×%d, want %d", name, w, h, c.side)
		}
	}
}

// TestFaviconWWWAndPrivacy: with no icon links on https://<domain>/, the www home page is read;
// requests carry the neutral User-Agent, never a cookie the site set, and no tracking parameters.
func TestFaviconWWWAndPrivacy(t *testing.T) {
	bare := newFakeSite(t, "<html><head></head><body></body></html>", nil)
	www := newFakeSite(t, `<html><head><link rel="apple-touch-icon" sizes="192x192" href="/apple.png?v=3&utm_source=mail&fbclid=x#top"></head></html>`,
		map[string][]byte{"/apple.png": rectPNG(192, 192)})
	f := &Fetcher{HTTP: bare.srv.Client(), SiteURL: func(host string) string {
		if strings.HasPrefix(host, "www.") {
			return www.srv.URL + "/"
		}
		return bare.srv.URL + "/"
	}}
	// One client trusts both test servers' certificates.
	pool := bare.srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	pool.AddCert(www.srv.Certificate())
	r := f.Favicon(context.Background(), "brand.example")
	if r.Status != "ok" || !strings.Contains(r.Detail, "/apple.png") {
		t.Fatalf("favicon = %+v", r)
	}
	req := www.requested("/apple.png")
	if req == nil {
		t.Fatal("the www icon was not fetched")
	}
	if q := req.URL.Query(); q.Get("v") != "3" || q.Has("utm_source") || q.Has("fbclid") {
		t.Fatalf("icon query = %q", req.URL.RawQuery)
	}
	if req.Header.Get("Cookie") != "" || req.UserAgent() != "most-logos/1" {
		t.Fatalf("icon request headers = %v", req.Header)
	}
}

// TestFaviconFollowsHomeRedirect: a mail domain whose home page redirects to the brand's site gets
// the icons that site's page links, resolved against the page the redirect ended on.
func TestFaviconFollowsHomeRedirect(t *testing.T) {
	brand := newFakeSite(t, `<html><head><link rel="apple-touch-icon" href="/apple.png"></head></html>`,
		map[string][]byte{"/apple.png": rectPNG(180, 180)})
	mail := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, brand.srv.URL+"/", http.StatusMovedPermanently)
	}))
	defer mail.Close()
	mail.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs.AddCert(brand.srv.Certificate())
	f := &Fetcher{HTTP: mail.Client(), SiteURL: func(string) string { return mail.URL + "/" }}
	r := f.Favicon(context.Background(), "mail.example")
	if r.Status != "ok" || r.Detail != brand.srv.URL+"/apple.png" {
		t.Fatalf("favicon = %s %s", r.Status, r.Detail)
	}
}

// TestFaviconLargeHomePage: a home page larger than the read limit is read up to it; its head's
// icon links still count, and the well-known paths are tried on the site it redirected to.
func TestFaviconLargeHomePage(t *testing.T) {
	home := `<html><head><link rel="icon" sizes="32x32" href="/small.png"></head><body>` +
		strings.Repeat("<p>lorem ipsum</p>", 30000) + `</body></html>`
	site := newFakeSite(t, home, map[string][]byte{"/small.png": rectPNG(32, 32), "/apple-touch-icon.png": rectPNG(180, 180)})
	r := site.fetcher().Favicon(context.Background(), "brand.example")
	if r.Status != "ok" || !strings.HasSuffix(r.Detail, "/apple-touch-icon.png") {
		t.Fatalf("favicon = %s %s", r.Status, r.Detail)
	}
	if site.requested("/small.png") == nil {
		t.Fatal("the head's icon link was not read")
	}
}

func TestIconCandidatesOrder(t *testing.T) {
	page := []byte(`<link rel="icon" sizes="16x16 32x32" href="/a.png"><link rel="icon" sizes="200x100" href="/wide.png">` +
		`<link rel="mask-icon" href="/mask.svg" color="#000"><link rel="apple-touch-icon" sizes="256x256" href="/apple.png">` +
		`<meta property="og:image" content="https://cdn.other.example/og.png"><meta property="og:image" content="/og.png">`)
	base, _ := url.Parse("https://brand.example/")
	got := IconCandidates(page, base)
	var urls []string
	for _, c := range got {
		urls = append(urls, strings.TrimPrefix(c.URL, "https://brand.example"))
	}
	want := "/apple.png /mask.svg /a.png https://cdn.other.example/og.png /og.png"
	if strings.Join(urls, " ") != want {
		t.Fatalf("candidates = %v, want %s", urls, want)
	}
}

// palettedICO is a 48 px ICO with one 8-bit paletted entry: palette colour 1 everywhere, the top
// row transparent through the AND mask.
func palettedICO() []byte {
	const side = 48
	var dib bytes.Buffer
	hdr := make([]byte, 40)
	binary.LittleEndian.PutUint32(hdr[0:], 40)
	binary.LittleEndian.PutUint32(hdr[4:], side)
	binary.LittleEndian.PutUint32(hdr[8:], side*2)
	binary.LittleEndian.PutUint16(hdr[12:], 1)
	binary.LittleEndian.PutUint16(hdr[14:], 8)
	binary.LittleEndian.PutUint32(hdr[32:], 2)
	dib.Write(hdr)
	dib.Write([]byte{0, 0, 0, 0, 0x30, 0x20, 0xc0, 0}) // palette: black, then B G R of a red
	for i := 0; i < side*side; i++ {
		dib.WriteByte(1)
	}
	maskStride := (side + 31) / 32 * 4
	for y := 0; y < side; y++ { // bottom-up: the last mask row is the top image row
		row := make([]byte, maskStride)
		if y == side-1 {
			for i := range row {
				row[i] = 0xff
			}
		}
		dib.Write(row)
	}
	var out bytes.Buffer
	head := make([]byte, 6+16)
	binary.LittleEndian.PutUint16(head[2:], 1)
	binary.LittleEndian.PutUint16(head[4:], 1)
	head[6], head[7] = side, side
	binary.LittleEndian.PutUint32(head[6+8:], uint32(dib.Len()))
	binary.LittleEndian.PutUint32(head[6+12:], 22)
	out.Write(head)
	out.Write(dib.Bytes())
	return out.Bytes()
}

// TestPalettedICO: an ICO whose only entry is an 8-bit paletted bitmap decodes, with its AND mask's
// transparency.
func TestPalettedICO(t *testing.T) {
	d, err := DecodeAnyIcon(palettedICO())
	if err != nil || d.Width != 48 || d.Height != 48 {
		t.Fatalf("decode = %+v, %v", d, err)
	}
	img, err := png.Decode(bytes.NewReader(d.PNG))
	if err != nil {
		t.Fatal(err)
	}
	if c := color.NRGBAModel.Convert(img.At(10, 10)).(color.NRGBA); c.R != 0xc0 || c.G != 0x20 || c.B != 0x30 || c.A != 0xff {
		t.Fatalf("pixel = %v", c)
	}
	if c := color.NRGBAModel.Convert(img.At(10, 0)).(color.NRGBA); c.A != 0 {
		t.Fatalf("masked pixel = %v", c)
	}
}

func TestFaviconReservesConventionalIconAmongBrokenHeadLinks(t *testing.T) {
	var head strings.Builder
	for _, label := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		head.WriteString(`<link rel="icon" sizes="512x512" href="/missing-` + label + `.png">`)
	}
	site := newFakeSite(t, head.String(), map[string][]byte{"/favicon.ico": testICO(32)})
	result := site.fetcher().Favicon(t.Context(), "brand.example")
	if result.Status != statusOK || !strings.HasSuffix(result.Detail, "/favicon.ico") {
		t.Fatalf("reserved conventional icon was lost: %s", result.Status)
	}
	site.mu.Lock()
	defer site.mu.Unlock()
	if n := len(site.reqs) - 1; n != maxIconTries {
		t.Fatalf("icon requests = %d, want %d after the first home page", n, maxIconTries)
	}
}

func TestFaviconUsesConventionalPathAtBlockedRedirectDestination(t *testing.T) {
	brand := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Error(w, "website home blocked", http.StatusForbidden)
		case "/favicon.ico":
			_, _ = w.Write(testICO(32))
		default:
			http.NotFound(w, r)
		}
	}))
	defer brand.Close()
	mail := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, brand.URL, http.StatusMovedPermanently)
		} else {
			http.NotFound(w, r)
		}
	}))
	defer mail.Close()
	mail.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs.AddCert(brand.Certificate())
	f := &Fetcher{HTTP: mail.Client(), SiteURL: func(string) string { return mail.URL + "/" }}
	got := f.Favicon(t.Context(), "brand.example")
	if got.Status != statusOK || got.Detail != brand.URL+"/favicon.ico" || got.Unavailable {
		t.Fatalf("icon on the reached site was lost: %s", got.Status)
	}
}

type recordingTransport struct {
	base  http.RoundTripper
	mu    sync.Mutex
	hosts []string
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.hosts = append(r.hosts, req.URL.Host)
	r.mu.Unlock()
	return r.base.RoundTrip(req)
}

// TestFaviconContactsOnlyTheSendersSite: the resolver reads icons from the sender domain's own
// site and never asks a favicon service, which would learn who the user corresponds with.
func TestFaviconContactsOnlyTheSendersSite(t *testing.T) {
	site := newFakeSite(t, `<html><head><link rel="icon" sizes="128x128" href="/icon.png"></head></html>`,
		map[string][]byte{"/icon.png": rectPNG(128, 128), "/favicon.ico": rectPNG(16, 16)})
	client := site.srv.Client()
	rec := &recordingTransport{base: client.Transport}
	client.Transport = rec
	f := &Fetcher{HTTP: client, SiteURL: func(string) string { return site.srv.URL + "/" }}
	if r := f.Favicon(context.Background(), "shop.example"); r.Status != "ok" {
		t.Fatalf("favicon = %+v", r)
	}
	own := strings.TrimPrefix(site.srv.URL, "https://")
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.hosts) == 0 {
		t.Fatal("no request was made")
	}
	for _, host := range rec.hosts {
		if host != own {
			t.Fatalf("request to %q, want only the sender's own site %q", host, own)
		}
	}
	site.mu.Lock()
	defer site.mu.Unlock()
	for _, r := range site.reqs {
		if strings.Contains(r.URL.RawQuery, "shop.example") {
			t.Fatalf("the domain was passed as a lookup parameter: %s", r.URL)
		}
	}
}
