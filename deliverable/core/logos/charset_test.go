package logos

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"most/core/logos/logostest"
)

// latin1SVG is a fictional logo declared ISO-8859-1, with "Café" in Latin-1 (0xE9) in its title.
var latin1SVG = []byte("<?xml version=\"1.0\" encoding=\"iso-8859-1\"?>\n" +
	"<svg xmlns=\"http://www.w3.org/2000/svg\" version=\"1.2\" baseProfile=\"tiny-ps\" viewBox=\"0 0 100 100\">" +
	"<title>Caf\xe9 Example</title><rect width=\"100\" height=\"100\" fill=\"#0a4\"/><circle cx=\"50\" cy=\"50\" r=\"30\" fill=\"#fff\"/></svg>")

// TestSVGCharsets (sender-logos.md "Rendering the SVG"): Latin-1 and windows-1252 logos are
// transcoded to UTF-8 before the strict check and drawn; another encoding is refused.
func TestSVGCharsets(t *testing.T) {
	if err := CheckSVG(latin1SVG); err != nil {
		t.Fatalf("Latin-1: %v", err)
	}
	if out, err := svgUTF8(latin1SVG); err != nil || !bytes.Contains(out, []byte("Café")) || !bytes.Contains(out, []byte(`encoding="UTF-8"`)) {
		t.Fatalf("transcoded = %q, %v", out, err)
	}
	if _, err := RasterizeSVG(latin1SVG); err != nil {
		t.Fatalf("drawing Latin-1: %v", err)
	}
	cp1252 := bytes.Replace(latin1SVG, []byte("iso-8859-1"), []byte("windows-1252"), 1)
	cp1252 = bytes.Replace(cp1252, []byte("Caf\xe9"), []byte("\x80 Caf\xe9"), 1) // the euro sign
	if err := CheckSVG(cp1252); err != nil {
		t.Fatalf("windows-1252: %v", err)
	}
	sjis := bytes.Replace(latin1SVG, []byte("iso-8859-1"), []byte("shift_jis"), 1)
	if err := CheckSVG(sjis); !errors.Is(err, ErrUnsafeSVG) {
		t.Fatalf("shift_jis: %v", err)
	}
	// Transcoding never lets a forbidden element through.
	bad := bytes.Replace(latin1SVG, []byte("<rect"), []byte("<script>x()</script><rect"), 1)
	if err := CheckSVG(bad); !errors.Is(err, ErrUnsafeSVG) {
		t.Fatalf("script in Latin-1: %v", err)
	}
}

// TestLatin1LogoHashOnFetchedBytes: the certificate's hash is checked against the Latin-1 bytes as
// fetched, not the transcoded text.
func TestLatin1LogoHashOnFetchedBytes(t *testing.T) {
	pki := logostest.NewPKI(t, "Trusted")
	leaf := func(logo []byte) []byte {
		return pki.LeafPEM(t, logostest.Leaf{SANs: []string{"cafe.example"}, MarkType: "Registered Mark",
			NotAfter: time.Now().Add(time.Hour), Logo: logo, EKU: true})
	}
	utf8Copy, _ := svgUTF8(latin1SVG)
	if _, err := ValidateEvidence(leaf(latin1SVG), latin1SVG, "cafe.example", pki.Pool, time.Now()); err != nil {
		t.Fatalf("hash of the fetched bytes: %v", err)
	}
	if _, err := ValidateEvidence(leaf(utf8Copy), latin1SVG, "cafe.example", pki.Pool, time.Now()); !errors.Is(err, ErrLogoMismatch) {
		t.Fatalf("hash of the transcoded text: %v", err)
	}

	chain := leaf(latin1SVG)
	mux := http.NewServeMux()
	mux.HandleFunc("/logo.svg", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(latin1SVG) })
	mux.HandleFunc("/vmc.pem", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(chain) })
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	dns := &logostest.DNS{Records: map[string][]string{
		"default._bimi.cafe.example": {"v=BIMI1; l=" + srv.URL + "/logo.svg; a=" + srv.URL + "/vmc.pem"},
		"_dmarc.cafe.example":        {"v=DMARC1; p=reject"},
	}}
	f := &Fetcher{DNS: dns, HTTP: srv.Client(), Roots: pki.Pool}
	if r := f.BIMI(context.Background(), "cafe.example"); r.Status != "ok" || !r.Verified || len(r.PNG) == 0 {
		t.Fatalf("Latin-1 logo lookup = %s %s", r.Status, r.Detail)
	}
}
