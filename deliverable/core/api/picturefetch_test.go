package api

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestPictureFetchFailuresSayWhy (shopping.md "Chat pictures"): a failed product-picture fetch
// records its status, content type, redirect host and the size cap, and never sends cookies.
func TestPictureFetchFailuresSayWhy(t *testing.T) {
	var pic bytes.Buffer
	_ = png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 64, 64)))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("User-Agent") != "most-pictures/1" ||
			!strings.HasPrefix(r.Header.Get("Accept"), "image/png,image/jpeg,image/webp") || strings.Contains(r.Header.Get("Accept"), "avif") {
			http.Error(w, "unexpected request", http.StatusTeapot)
			return
		}
		switch r.URL.Path {
		case "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pic.Bytes())
		case "/forbidden.png":
			http.Error(w, "no", http.StatusForbidden)
		case "/page.png":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html></html>"))
		case "/huge.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(make([]byte, maxPictureBytes+10))
		case "/moved.png":
			http.Redirect(w, r, "http://images.example.com/ok.png", http.StatusFound)
		}
	}))
	defer srv.Close()
	old := pictureClient
	pictureClient = srv.Client()
	defer func() { pictureClient = old }()
	ctx := context.Background()
	if data, ct, err := fetchPicture(ctx, srv.URL+"/ok.png"); err != nil || ct != "image/png" || len(data) == 0 {
		t.Fatalf("ok: %v", err)
	}
	host := strings.TrimPrefix(strings.Split(srv.URL, ":")[1], "//")
	for path, want := range map[string]fetchFailure{
		"/forbidden.png": {Host: host, Status: 403, ContentType: "text/plain", Reason: "HTTP 403"},
		"/page.png":      {Host: host, Status: 200, ContentType: "text/html", Reason: "not an image"},
		"/huge.png":      {Host: host, Status: 200, ContentType: "image/png", TooLarge: true, Reason: "too large"},
		"/moved.png":     {Host: host, RedirectHost: "images.example.com", Reason: "redirect refused"},
	} {
		_, _, err := fetchPicture(ctx, srv.URL+path)
		var f *fetchFailure
		if !errors.As(err, &f) {
			t.Fatalf("%s: %v", path, err)
		}
		f.ContentType = strings.SplitN(f.ContentType, ";", 2)[0]
		if *f != want {
			t.Errorf("%s: %+v want %+v", path, *f, want)
		}
	}
}
