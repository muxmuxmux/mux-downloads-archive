package gmail

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestParseListUnsubscribe (email.md "Detection"): combined, folded and malformed headers.
func TestParseListUnsubscribe(t *testing.T) {
	cases := []struct {
		name, list, post string
		want             Unsubscribe
		method           string
	}{
		{"both with one-click", "<mailto:leave@lists.example.com?subject=unsubscribe>, <https://news.example.com/u/tok123>",
			"List-Unsubscribe=One-Click",
			Unsubscribe{HTTPS: "https://news.example.com/u/tok123", Mailto: "mailto:leave@lists.example.com?subject=unsubscribe", OneClick: true}, UnsubOneClick},
		{"both without one-click prefer mailto", "<https://news.example.com/u/tok123>,<mailto:leave@lists.example.com>", "",
			Unsubscribe{HTTPS: "https://news.example.com/u/tok123", Mailto: "mailto:leave@lists.example.com"}, UnsubMailto},
		{"https only", "<https://news.example.com/u/tok123>", "", Unsubscribe{HTTPS: "https://news.example.com/u/tok123"}, UnsubBrowser},
		{"one-click without https", "<mailto:leave@lists.example.com>", "List-Unsubscribe=One-Click",
			Unsubscribe{Mailto: "mailto:leave@lists.example.com"}, UnsubMailto},
		{"http is ignored", "<http://news.example.com/u/tok123>", "List-Unsubscribe=One-Click", Unsubscribe{}, ""},
		{"unbracketed text", "https://news.example.com/u/tok123, mailto:leave@lists.example.com", "", Unsubscribe{}, ""},
		{"unclosed bracket", "<mailto:leave@lists.example.com>, <https://news.example.com/u/tok", "List-Unsubscribe=One-Click",
			Unsubscribe{Mailto: "mailto:leave@lists.example.com"}, UnsubMailto},
		{"mailto without address", "<mailto:?subject=bye>, <https://news.example.com/u/1>", "", Unsubscribe{HTTPS: "https://news.example.com/u/1"}, UnsubBrowser},
		{"first of each kind", "<https://a.example.com/1>, <https://b.example.com/2>, <mailto:x@example.com>, <mailto:y@example.com>",
			" list-unsubscribe = one-click ", Unsubscribe{HTTPS: "https://a.example.com/1", Mailto: "mailto:x@example.com", OneClick: true}, UnsubOneClick},
		{"other post value", "<https://a.example.com/1>", "List-Unsubscribe=Something", Unsubscribe{HTTPS: "https://a.example.com/1"}, UnsubBrowser},
		{"credentials in the uri", "<https://user:pw@a.example.com/1>", "List-Unsubscribe=One-Click", Unsubscribe{}, ""},
		{"empty", "", "", Unsubscribe{}, ""},
	}
	for _, c := range cases {
		got := ParseListUnsubscribe(c.list, c.post)
		if got != c.want || got.Method() != c.method {
			t.Errorf("%s: got %+v (%q), want %+v (%q)", c.name, got, got.Method(), c.want, c.method)
		}
	}
}

// TestUnsubscribeOfRaw reads folded headers from a raw message; the first header of each kind counts.
func TestUnsubscribeOfRaw(t *testing.T) {
	raw := "From: News <news@example.com>\r\nList-Unsubscribe: <mailto:leave@example.com>,\r\n <https://news.example.com/u/\r\n tok123>\r\n" +
		"List-Unsubscribe-Post: List-Unsubscribe=One-Click\r\nList-Unsubscribe: <https://other.example.com/x>\r\nSubject: Hi\r\n\r\n" +
		"List-Unsubscribe: <https://body.example.com/not-a-header>\r\n"
	u := UnsubscribeOf([]byte(raw))
	if u.HTTPS != "https://news.example.com/u/tok123" || u.Mailto != "mailto:leave@example.com" || !u.OneClick {
		t.Fatalf("got %+v", u)
	}
	if u := UnsubscribeOf([]byte("From: a@example.com\r\n\r\nList-Unsubscribe: <https://x.example.com/1>\r\n")); u.Method() != "" {
		t.Fatalf("a header in the body counted: %+v", u)
	}
}

func TestParseMailto(t *testing.T) {
	m, ok := ParseMailto("mailto:leave%2Btok@lists.example.com?subject=Remove%20me&body=please")
	if !ok || m.To != "leave+tok@lists.example.com" || m.Subject != "Remove me" || m.Body != "please" {
		t.Fatalf("got %+v %v", m, ok)
	}
	m, ok = ParseMailto("mailto:leave@lists.example.com")
	if !ok || m.Subject != "unsubscribe" || m.Body != "unsubscribe" {
		t.Fatalf("defaults: %+v %v", m, ok)
	}
	for _, bad := range []string{"mailto:", "mailto:not-an-address", "https://example.com", "mailto:?subject=x"} {
		if _, ok := ParseMailto(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

// TestOneClickUnsubscribe (email.md "The ways, in order"): an RFC 8058 POST with no cookies, a
// neutral User-Agent, https redirects only, and errors that never carry the URI's token.
func TestOneClickUnsubscribe(t *testing.T) {
	var got struct {
		method, body, ctype, ua, cookie, auth string
		hits                                  int
	}
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("an http redirect was followed") }))
	defer plain.Close()
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/u/tok123":
			got.hits++
			b, _ := io.ReadAll(r.Body)
			got.method, got.body, got.ctype, got.ua = r.Method, string(b), r.Header.Get("Content-Type"), r.Header.Get("User-Agent")
			got.cookie, got.auth = r.Header.Get("Cookie"), r.Header.Get("Authorization")
			http.SetCookie(w, &http.Cookie{Name: "track", Value: "1", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/redirect/tok456":
			http.Redirect(w, r, srv.URL+"/u/tok123", http.StatusTemporaryRedirect)
		case "/insecure/tok789":
			http.Redirect(w, r, plain.URL+"/u/tok789", http.StatusTemporaryRedirect)
		case "/found/tokdef":
			http.Redirect(w, r, srv.URL+"/u/tok123", http.StatusFound)
		case "/gone/tokabc":
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	client := NewUnsubscribeClient()
	client.Transport = srv.Client().Transport
	if client.Jar != nil {
		t.Fatal("the client keeps cookies")
	}
	ctx := context.Background()
	if err := OneClickUnsubscribe(ctx, client, srv.URL+"/u/tok123"); err != nil {
		t.Fatal(err)
	}
	if got.method != http.MethodPost || got.body != "List-Unsubscribe=One-Click" || got.ctype != "application/x-www-form-urlencoded" ||
		got.ua != UnsubscribeUserAgent || got.cookie != "" || got.auth != "" {
		t.Fatalf("request: %+v", got)
	}
	// A second request sends no cookie the first answer set, even through a redirect.
	if err := OneClickUnsubscribe(ctx, client, srv.URL+"/redirect/tok456"); err != nil {
		t.Fatal(err)
	}
	if got.hits != 2 || got.cookie != "" || got.method != http.MethodPost {
		t.Fatalf("redirected request: %+v", got)
	}
	for _, path := range []string{"/insecure/tok789", "/found/tokdef", "/gone/tokabc"} {
		err := OneClickUnsubscribe(ctx, client, srv.URL+path)
		if err == nil {
			t.Fatalf("%s succeeded", path)
		}
		if strings.Contains(err.Error(), "tok") || strings.Contains(err.Error(), "/u/") {
			t.Fatalf("the error carries the URI: %v", err)
		}
	}
	if err := OneClickUnsubscribe(ctx, client, "http://news.example.com/u/tok"); err == nil || strings.Contains(err.Error(), "tok") {
		t.Fatalf("an http URI: %v", err)
	}
}
