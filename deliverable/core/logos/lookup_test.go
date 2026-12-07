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
	"testing"
	"time"

	"most/core/logos/logostest"
)

func testPNG(side int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	for i := range img.Pix {
		img.Pix[i] = 0xc0
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

func TestFetcherBIMI(t *testing.T) {
	pki := logostest.NewPKI(t, "Trusted")
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" version="1.2" baseProfile="tiny-ps" viewBox="120 -80 40 20"><title>Bank</title><rect x="120" y="-80" width="40" height="20" fill="#0a4"/><circle cx="140" cy="-70" r="4" fill="#fff"/></svg>`)
	chain := pki.LeafPEM(t, logostest.Leaf{SANs: []string{"bank.example"}, MarkType: "Government Mark", NotAfter: time.Now().Add(time.Hour), Logo: svg, EKU: true})
	mux := http.NewServeMux()
	mux.HandleFunc("/logo.svg", func(w http.ResponseWriter, _ *http.Request) { w.Write(svg) })
	mux.HandleFunc("/vmc.pem", func(w http.ResponseWriter, _ *http.Request) { w.Write(chain) })
	mux.HandleFunc("/big.svg", func(w http.ResponseWriter, _ *http.Request) { w.Write(bytes.Repeat([]byte(" "), MaxSVGBytes+1)) })
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	dns := &logostest.DNS{Records: map[string][]string{
		"default._bimi.bank.example":  {"v=BIMI1; l=" + srv.URL + "/logo.svg; a=" + srv.URL + "/vmc.pem"},
		"_dmarc.bank.example":         {"v=DMARC1; p=reject"},
		"default._bimi.lax.example":   {"v=BIMI1; l=" + srv.URL + "/logo.svg; a=" + srv.URL + "/vmc.pem"},
		"_dmarc.lax.example":          {"v=DMARC1; p=none"},
		"default._bimi.big.example":   {"v=BIMI1; l=" + srv.URL + "/big.svg; a=" + srv.URL + "/vmc.pem"},
		"_dmarc.big.example":          {"v=DMARC1; p=quarantine"},
		"default._bimi.other.example": {"v=BIMI1; l=" + srv.URL + "/logo.svg; a=" + srv.URL + "/vmc.pem"},
		"_dmarc.other.example":        {"v=DMARC1; p=reject"},
	}}
	f := &Fetcher{DNS: dns, HTTP: srv.Client(), Roots: pki.Pool}
	ctx := context.Background()

	r := f.BIMI(ctx, "bank.example")
	if r.Status != "ok" || !r.Verified || len(r.PNG) == 0 {
		t.Fatalf("bank = %+v", r.Detail)
	}
	picture, err := png.Decode(bytes.NewReader(r.PNG))
	if err != nil {
		t.Fatal(err)
	}
	const center = LogoPixels / 2
	if rgb := color.NRGBAModel.Convert(picture.At(center, center)); rgb != (color.NRGBA{255, 255, 255, 255}) {
		t.Fatalf("non-zero viewBox origin misplaced the brand mark: %v", rgb)
	}
	if r = f.BIMI(ctx, "none.example"); r.Status != "none" {
		t.Fatalf("no record = %+v", r)
	}
	if r = f.BIMI(ctx, "lax.example"); r.Status != "invalid" || !strings.Contains(r.Detail, "DMARC") {
		t.Fatalf("p=none = %+v", r)
	}
	if r = f.BIMI(ctx, "big.example"); r.Status != "invalid" {
		t.Fatalf("oversized logo = %+v", r)
	}
	// The certificate names bank.example only.
	if r = f.BIMI(ctx, "other.example"); r.Status != "invalid" || r.Detail != ErrWrongDomain.Error() {
		t.Fatalf("other domain = %+v", r)
	}
	// Without the test root, the chain is untrusted.
	f.Roots = nil
	if r = f.BIMI(ctx, "bank.example"); r.Status != "invalid" || r.Detail != ErrUntrusted.Error() {
		t.Fatalf("bundled roots = %+v", r)
	}
}

func TestFetcherFavicon(t *testing.T) {
	icon := testPNG(64)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<html><head><link rel="icon" href="https://tracker.example/icon.png"><link rel="icon" sizes="64x64" href="/icons/i.png"></head><body></body></html>`))
	})
	mux.HandleFunc("/icons/i.png", func(w http.ResponseWriter, _ *http.Request) { w.Write(icon) })
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	f := &Fetcher{HTTP: srv.Client(), SiteURL: func(string) string { return srv.URL + "/" }}
	r := f.Favicon(context.Background(), "bank.example")
	if r.Status != "ok" || !strings.HasSuffix(r.Detail, "/icons/i.png") {
		t.Fatalf("favicon = %+v", r)
	}

	// A site with only /favicon.ico (a 32-bit bitmap entry).
	mux2 := http.NewServeMux()
	mux2.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) { w.Write(testICO(32)) })
	srv2 := httptest.NewTLSServer(mux2)
	defer srv2.Close()
	f = &Fetcher{HTTP: srv2.Client(), SiteURL: func(string) string { return srv2.URL + "/" }}
	if r = f.Favicon(context.Background(), "bank.example"); r.Status != "ok" || !strings.HasSuffix(r.Detail, "/favicon.ico") {
		t.Fatalf("ico = %+v", r)
	}
	out, _ := png.Decode(bytes.NewReader(r.PNG))
	if c := color.NRGBAModel.Convert(out.At(1, 1)).(color.NRGBA); c.R != 0x10 || c.G != 0x20 || c.B != 0x30 || c.A != 0xff {
		t.Fatalf("ico pixel = %v", c)
	}

	// Nothing usable.
	srv3 := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv3.Close()
	f = &Fetcher{HTTP: srv3.Client(), SiteURL: func(string) string { return srv3.URL + "/" }}
	if r = f.Favicon(context.Background(), "bank.example"); r.Status != "none" {
		t.Fatalf("no icon = %+v", r)
	}
}

// testICO is an ICO with one 32-bit BGRA bitmap entry of one colour.
func testICO(side int) []byte {
	var dib bytes.Buffer
	hdr := make([]byte, 40)
	binary.LittleEndian.PutUint32(hdr[0:], 40)
	binary.LittleEndian.PutUint32(hdr[4:], uint32(side))
	binary.LittleEndian.PutUint32(hdr[8:], uint32(side*2))
	binary.LittleEndian.PutUint16(hdr[12:], 1)
	binary.LittleEndian.PutUint16(hdr[14:], 32)
	dib.Write(hdr)
	for i := 0; i < side*side; i++ {
		dib.Write([]byte{0x30, 0x20, 0x10, 0xff})
	}
	dib.Write(make([]byte, side*side/8)) // AND mask
	var out bytes.Buffer
	head := make([]byte, 6+16)
	binary.LittleEndian.PutUint16(head[2:], 1)
	binary.LittleEndian.PutUint16(head[4:], 1)
	head[6], head[7] = byte(side), byte(side)
	binary.LittleEndian.PutUint32(head[6+8:], uint32(dib.Len()))
	binary.LittleEndian.PutUint32(head[6+12:], 22)
	out.Write(head)
	out.Write(dib.Bytes())
	return out.Bytes()
}

// TestIconLinksHTTPSOnly: icon links on any https host count (a site's CDN); plain http never does.
func TestIconLinksHTTPSOnly(t *testing.T) {
	page := []byte(`<link rel="apple-touch-icon" href="/apple.png"><link rel="shortcut icon" href="https://cdn.bank.example/f.ico"><link rel="icon" href="https://bank-example.example/x.png"><link rel="icon" href="http://bank.example/insecure.png">`)
	base, _ := url.Parse("https://www.bank.example/")
	got := IconLinks(page, base)
	if len(got) != 3 || got[0] != "https://www.bank.example/apple.png" || got[1] != "https://cdn.bank.example/f.ico" || got[2] != "https://bank-example.example/x.png" {
		t.Fatalf("links = %v", got)
	}
}
