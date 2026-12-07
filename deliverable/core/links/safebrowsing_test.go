package links

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Examples from Safe Browsing's "URLs and Hashing".
func TestCanonicalize(t *testing.T) {
	cases := map[string]string{
		"http://host/%25%32%35":                     "host/%25",
		"http://www.GOOgle.com/":                    "www.google.com/",
		"http://3279880203/blah":                    "195.127.0.11/blah",
		"http://www.google.com/blah/..":             "www.google.com/",
		"http://www.evil.com/blah#frag":             "www.evil.com/blah",
		"http://www.google.com/foo\tbar\rbaz\n2":    "www.google.com/foobarbaz2",
		"http://host.com//twoslashes?more//slashes": "host.com/twoslashes?more//slashes",
		"http://www.google.com.../":                 "www.google.com/",
		"http://user:pass@example.com:8080/a":       "example.com/a",
		"example.com":                               "example.com/",
	}
	for in, want := range cases {
		h, p, q, err := Canonicalize(in)
		if err != nil || h+p+q != want {
			t.Errorf("%q: %q (%v), want %q", in, h+p+q, err, want)
		}
	}
}

func TestExpressions(t *testing.T) {
	got, err := Expressions("http://a.b.example.com/1/2.html?param=1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"a.b.example.com/1/2.html?param=1", "a.b.example.com/1/2.html", "a.b.example.com/", "a.b.example.com/1/",
		"example.com/1/2.html?param=1", "example.com/1/2.html", "example.com/", "example.com/1/",
		"b.example.com/1/2.html?param=1", "b.example.com/1/2.html", "b.example.com/", "b.example.com/1/",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	got, _ = Expressions("http://192.0.2.4/1/")
	if !reflect.DeepEqual(got, []string{"192.0.2.4/1/", "192.0.2.4/"}) {
		t.Fatalf("ip: %q", got)
	}
	got, _ = Expressions("http://a.b.c.d.e.f.example.com/")
	if len(got) != 5 {
		t.Fatalf("at most five hosts: %q", got)
	}
}

func TestLookupSendsOnlyPrefixes(t *testing.T) {
	bad := sha256.Sum256([]byte("evil.example/"))
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		q := r.URL.Query()
		if q.Get("key") != "test-key" {
			t.Errorf("key %q", q.Get("key"))
		}
		if strings.Contains(r.URL.RawQuery, "evil") {
			t.Errorf("the address leaked: %s", r.URL.RawQuery)
		}
		found := false
		for _, p := range q["hashPrefixes"] {
			raw, err := base64.StdEncoding.DecodeString(p)
			if err != nil || len(raw) != 4 {
				t.Errorf("prefix %q is not 4 bytes", p)
			}
			if string(raw) == string(bad[:4]) {
				found = true
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if !found {
			fmt.Fprint(w, `{"cacheDuration":"300s"}`)
			return
		}
		fmt.Fprintf(w, `{"fullHashes":[{"fullHash":%q,"fullHashDetails":[{"threatType":"SOCIAL_ENGINEERING"}]},
			{"fullHash":%q,"fullHashDetails":[{"threatType":"MALWARE","attributes":["CANARY"]}]}],"cacheDuration":"300s"}`,
			base64.StdEncoding.EncodeToString(bad[:]), base64.StdEncoding.EncodeToString(make([]byte, 32)))
	}))
	defer srv.Close()
	now := time.Unix(1_800_000_000, 0)
	sb := &SafeBrowsing{Client: srv.Client(), Endpoint: srv.URL, Now: func() time.Time { return now }}
	ctx := context.Background()

	threats, err := sb.Lookup(ctx, "test-key", "https://evil.example/login?x=1")
	if err != nil || !reflect.DeepEqual(threats, []string{"SOCIAL_ENGINEERING"}) {
		t.Fatalf("threats %v, %v", threats, err)
	}
	threats, err = sb.Lookup(ctx, "test-key", "https://www.shop.example/")
	if err != nil || len(threats) != 0 {
		t.Fatalf("clean site: %v, %v", threats, err)
	}
	n := calls.Load()
	// Cached: asking again sends nothing.
	if threats, _ = sb.Lookup(ctx, "test-key", "https://evil.example/login?x=1"); len(threats) != 1 || calls.Load() != n {
		t.Fatalf("not cached: %v, %d calls", threats, calls.Load())
	}
	// After the cache duration it asks again.
	now = now.Add(301 * time.Second)
	sb.Lookup(ctx, "test-key", "https://evil.example/login?x=1")
	if calls.Load() == n {
		t.Fatal("expired cache was used")
	}
	if _, err := sb.Lookup(ctx, "", "https://evil.example/"); err == nil {
		t.Fatal("no key must fail")
	}
}

func TestParseIPv4Loose(t *testing.T) {
	for in, want := range map[string]string{"3279880203": "195.127.0.11", "0xc0.0.2.7": "192.0.2.7", "0300.0250.0.1": "192.168.0.1", "192.0.2.1": "192.0.2.1", "example.com": "", "1.2.3.4.5": ""} {
		if got := parseIPv4Loose(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
