package api

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"most/core/logos"
	"most/core/logos/logostest"
	"most/core/store"
)

// TestSenderLogosEndToEnd (sender-logos.md): with fake DNS and HTTPS servers, the lookup poll
// fetches BIMI only for authenticated, not blocked domains; a VMC logo becomes the person's picture
// with the verified mark; the picker fetches a website icon on demand with website icons off, and
// pinning it applies it.
func TestSenderLogosEndToEnd(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	now := time.Now().UnixMilli()

	pki := logostest.NewPKI(t, "Test")
	svg := []byte(logostest.SVG)
	chain := pki.LeafPEM(t, logostest.Leaf{SANs: []string{"bank.example"}, MarkType: "Registered Mark",
		NotAfter: time.Now().Add(time.Hour), Logo: svg, EKU: true})
	icon := image.NewRGBA(image.Rect(0, 0, 48, 48))
	for i := range icon.Pix {
		icon.Pix[i] = 0x80
	}
	var iconPNG bytes.Buffer
	_ = png.Encode(&iconPNG, icon)
	var siteHits int
	mux := http.NewServeMux()
	mux.HandleFunc("/logo.svg", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(svg) })
	mux.HandleFunc("/vmc.pem", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(chain) })
	mux.HandleFunc("/apple-touch-icon.png", func(w http.ResponseWriter, _ *http.Request) { siteHits++; _, _ = w.Write(iconPNG.Bytes()) })
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	dns := &logostest.DNS{Records: map[string][]string{
		"default._bimi.bank.example":   {"v=BIMI1; l=" + srv.URL + "/logo.svg; a=" + srv.URL + "/vmc.pem"},
		"_dmarc.bank.example":          {"v=DMARC1; p=reject"},
		"default._bimi.failed.example": {"v=BIMI1; l=" + srv.URL + "/logo.svg; a=" + srv.URL + "/vmc.pem"},
	}}
	c.logos.fetcher = &logos.Fetcher{DNS: dns, HTTP: srv.Client(), Roots: pki.Pool, SiteURL: func(string) string { return srv.URL + "/" }}

	sender := func(addr string, result string) int64 {
		t.Helper()
		id, _, err := c.Store.EnsureIdentity(ctx, "gmail", addr, "")
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Store.AddIdentityKey(ctx, id, "email", addr); err != nil {
			t.Fatal(err)
		}
		if result != "" {
			d := logos.DomainOf(addr)
			if err = c.Store.RecordSenderAuth(ctx, addr, d, logos.OrgDomain(d), result, now); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	bank := sender("alerts@bank.example", "pass")
	shop := sender("orders@mail.shop.example", "pass")
	sender("someone@unauth.example", "")
	sender("billing@failed.example", "fail")
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	personOf := func(identity int64) int64 {
		t.Helper()
		var res struct {
			PersonID int64 `json:"person_id"`
		}
		_ = json.Unmarshal(call(t, c, "person.of_identity", map[string]int64{"identity_id": identity}), &res)
		return res.PersonID
	}
	type person struct {
		Avatar       string `json:"avatar"`
		LogoVerified bool   `json:"logo_verified"`
	}
	get := func(pid int64) person {
		t.Helper()
		var p person
		_ = json.Unmarshal(call(t, c, "person.get", map[string]int64{"person_id": pid}), &p)
		return p
	}

	// Website icons are on by default; this part covers the user's explicit off.
	call(t, c, "logos.set_settings", map[string]any{"favicon": false, "bimi": true})
	if more := c.logosPass(ctx); more {
		t.Fatal("more lookups left")
	}
	asked := dns.Asked()
	if !slices.Contains(asked, "default._bimi.bank.example") || !slices.Contains(asked, "default._bimi.shop.example") {
		t.Fatalf("asked %v", asked)
	}
	for _, n := range asked {
		if strings.Contains(n, "unauth.example") || strings.Contains(n, "failed.example") {
			t.Fatalf("looked up %s, which is not an authenticated domain", n)
		}
	}
	if siteHits != 0 {
		t.Fatal("a website icon was fetched with website icons off")
	}
	bp := get(personOf(bank))
	if !strings.HasPrefix(bp.Avatar, "mxc://") || !bp.LogoVerified {
		t.Fatalf("bank = %+v", bp)
	}
	// A second pass the same day looks nothing up again.
	n := len(dns.Asked())
	c.logosPass(ctx)
	if len(dns.Asked()) != n {
		t.Fatal("looked up again within a day")
	}

	// The picker: the shop's website icon is fetched on demand, though website icons are off.
	sp := personOf(shop)
	if a := get(sp).Avatar; a != "" {
		t.Fatalf("shop before = %q", a)
	}
	var opts struct {
		BIMI          *logoOption `json:"bimi"`
		Favicon       *logoOption `json:"favicon"`
		FaviconStatus string      `json:"favicon_status"`
	}
	_ = json.Unmarshal(call(t, c, "person.logos", map[string]any{"person_id": sp, "fetch": true}), &opts)
	if opts.Favicon == nil || opts.Favicon.Domain != "shop.example" || opts.Favicon.Status != "ok" || opts.BIMI != nil || siteHits != 1 {
		t.Fatalf("shop options = %+v %+v, hits %d", opts.Favicon, opts.BIMI, siteHits)
	}
	if a := get(sp).Avatar; a != "" {
		t.Fatalf("an unpinned icon shown with website icons off: %q", a)
	}
	call(t, c, "person.set_photo", map[string]any{"person_id": sp, "logo": "favicon"})
	if a := get(sp).Avatar; a != opts.Favicon.Avatar {
		t.Fatalf("pinned icon = %q, want %q", a, opts.Favicon.Avatar)
	}
	// The bank's options offer its verified BIMI logo; turning BIMI off removes it.
	_ = json.Unmarshal(call(t, c, "person.logos", map[string]any{"person_id": personOf(bank)}), &opts)
	if opts.BIMI == nil || !opts.BIMI.Verified {
		t.Fatalf("bank options = %+v", opts.BIMI)
	}
	call(t, c, "logos.set_settings", map[string]any{"bimi": false})
	if a := get(personOf(bank)).Avatar; a != "" {
		t.Fatalf("bimi off: bank = %q", a)
	}
}

func TestSenderFaviconArrivalPoll(t *testing.T) {
	var clock atomic.Int64
	clock.Store(time.Now().UnixMilli())
	c, events := newBareCoreWith(t, func() time.Time { return time.UnixMilli(clock.Load()) }, nil)
	ctx := c.ctx
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 96, 96))); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/icon.png" {
			_, _ = w.Write(pngData.Bytes())
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<link rel="icon" sizes="96x96" href="/icon.png">`))
	}))
	defer srv.Close()
	var mu sync.Mutex
	var attempts []string
	c.logos.mu.Lock()
	c.logos.fetcher = &logos.Fetcher{HTTP: srv.Client(), SiteURL: func(domain string) string {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasPrefix(domain, "www.") {
			attempts = append(attempts, domain)
		}
		return srv.URL + "/"
	}}
	c.logos.mu.Unlock()
	if next := c.nextLogosDue(); next <= 0 {
		t.Fatal("no regular logo poll")
	}
	// Website icons are on by default; this part covers the user's explicit off.
	call(t, c, "logos.set_settings", map[string]any{"favicon": false, "bimi": true})
	c.logos.mu.Lock()
	c.logos.arrivals = nil
	c.logos.mu.Unlock()
	c.queueSenderFavicon("shop.example")
	c.logos.mu.Lock()
	offPending := len(c.logos.arrivals)
	c.logos.mu.Unlock()
	if offPending != 0 {
		t.Fatal("mail queued when website icons were disabled")
	}
	call(t, c, "logos.set_settings", map[string]any{"favicon": true})
	regular := c.now().Add(time.Hour)
	c.logos.mu.Lock()
	c.logos.next = regular
	c.logos.mu.Unlock()
	add := func(domain, verdict string) int64 {
		t.Helper()
		addr := "alerts@" + domain
		identity, _, err := c.Store.EnsureIdentity(ctx, "gmail", addr, "")
		if err != nil {
			t.Fatal(err)
		}
		if verdict != "" {
			if err := c.Store.RecordSenderAuth(ctx, addr, domain, domain, verdict, clock.Load()); err != nil {
				t.Fatal(err)
			}
		}
		return identity
	}
	fresh := add("shop.example", "pass")
	add("historical.example", "pass")
	add("blocked.example", "fail")
	add("unknown.example", "")
	add("cached.example", "pass")
	if err := c.Store.SetSenderLogo(ctx, &store.SenderLogo{
		OrgDomain: "cached.example", Kind: store.LogoFavicon, Status: store.LogoNone, CheckedTS: clock.Load(),
	}); err != nil {
		t.Fatal(err)
	}
	for _, domain := range []string{"shop.example", "shop.example", "blocked.example", "unknown.example", "cached.example"} {
		c.queueSenderFavicon(domain)
	}
	due := c.nextLogosDue()
	if due != c.now().Add(logosOnDelay).UnixMilli() {
		t.Fatalf("arrival poll due in %v", time.UnixMilli(due).Sub(c.now()))
	}
	c.runLogos()
	clock.Store(due)
	c.runLogos()
	waitUntil(t, func() bool {
		c.logos.mu.Lock()
		defer c.logos.mu.Unlock()
		return !c.logos.running && len(c.logos.arrivals) == 0
	})
	mu.Lock()
	gotAttempts := slices.Clone(attempts)
	mu.Unlock()
	if !slices.Equal(gotAttempts, []string{"shop.example"}) {
		t.Fatalf("attempts = %v", gotAttempts)
	}
	if next := c.nextLogosDue(); next != regular.UnixMilli() {
		t.Fatalf("arrival pass changed the hourly due to %d", next)
	}
	if avatar, err := c.Store.PersonAvatarOfIdentity(ctx, fresh); err != nil || !strings.HasPrefix(avatar, "mxc://") {
		t.Fatalf("person's arrival favicon = %q, %v", avatar, err)
	}
	if !slices.ContainsFunc(events(), func(event map[string]any) bool { return event["type"] == "person.avatars_changed" }) {
		t.Fatal("arrival icon did not publish an avatar update")
	}
}

func TestSenderLogoImagesRecheckedOnce(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	kinds := []string{store.LogoBIMI, store.LogoFavicon}
	set := func() {
		t.Helper()
		for _, kind := range kinds {
			if err := c.Store.SetSenderLogo(ctx, &store.SenderLogo{OrgDomain: "shop.example", Kind: kind,
				Status: store.LogoOK, Blob: "mxc://x/icon", CheckedTS: time.Now().UnixMilli()}); err != nil {
				t.Fatal(err)
			}
		}
	}
	set()
	c.recheckLogoImages(ctx)
	for _, kind := range kinds {
		if !c.logoDue(ctx, "shop.example", kind) {
			t.Fatalf("cached %s logo not due after the renderer changed", kind)
		}
		if l, _ := c.Store.SenderLogo(ctx, "shop.example", kind); !l.Usable() {
			t.Fatalf("cached %s logo lost: %+v", kind, l)
		}
	}
	set()
	c.recheckLogoImages(ctx)
	for _, kind := range kinds {
		if c.logoDue(ctx, "shop.example", kind) {
			t.Fatalf("%s logo re-checked twice", kind)
		}
	}
}

// TestLogosTurnedOnSoon(sender-logos.md "Lookups and caching"): turning website icons on schedules
// a pass within seconds; while a pass runs, another is asked for right after it.
func TestLogosTurnedOnSoon(t *testing.T) {
	c, _ := newBareCore(t)
	c.logos.mu.Lock()
	c.logos.next = c.now().Add(time.Hour)
	c.logos.mu.Unlock()
	call(t, c, "logos.set_settings", map[string]any{"favicon": true})
	c.logos.mu.Lock()
	next := c.logos.next
	c.logos.running, c.logos.next = true, c.now().Add(time.Hour)
	c.logos.mu.Unlock()
	if d := next.Sub(c.now()); d > logosOnDelay {
		t.Fatalf("next pass in %v", d)
	}
	call(t, c, "logos.set_settings", map[string]any{"bimi": true})
	c.logos.mu.Lock()
	again := c.logos.again
	c.logos.running = false
	c.logos.mu.Unlock()
	if !again {
		t.Fatal("no pass asked for after the running one")
	}
}

func TestWebsiteIconRefreshPreservesOnlyReadableArtWhenLookupIsBlocked(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 96, 96))); err != nil {
		t.Fatal(err)
	}
	hash, err := c.blobs.Put(pngData.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	valid := string(c.blobs.URI(hash))
	corruptHash, err := c.blobs.Put([]byte("fixture unreadable artwork"))
	if err != nil {
		t.Fatal(err)
	}
	var status atomic.Int32
	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()
	c.logos.mu.Lock()
	c.logos.fetcher = &logos.Fetcher{HTTP: srv.Client(), SiteURL: func(string) string { return srv.URL + "/" }}
	c.logos.mu.Unlock()
	for _, tc := range []struct {
		name         string
		httpStatus   int32
		previous     string
		resultStatus string
		retained     bool
	}{
		{"blocked valid art", http.StatusForbidden, valid, store.LogoOK, true},
		{"blocked corrupt art", http.StatusForbidden, string(c.blobs.URI(corruptHash)), store.LogoInvalid, false},
		{"blocked missing art", http.StatusForbidden, string(c.blobs.URI(strings.Repeat("a", 64))), store.LogoInvalid, false},
		{"no published icon", http.StatusNotFound, valid, store.LogoNone, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const domain = "brand.example"
			status.Store(tc.httpStatus)
			stale := &store.SenderLogo{OrgDomain: domain, Kind: store.LogoFavicon, Status: store.LogoOK,
				Blob: tc.previous, CheckedTS: 1}
			if err := c.Store.SetSenderLogo(ctx, stale); err != nil {
				t.Fatal(err)
			}
			if changed := c.lookUpLogo(ctx, domain, store.LogoFavicon); changed == tc.retained {
				t.Fatal("incorrect picture-change evidence")
			}
			got, err := c.Store.SenderLogo(ctx, domain, store.LogoFavicon)
			if err != nil || got == nil || got.Status != tc.resultStatus || got.CheckedTS <= stale.CheckedTS ||
				(tc.retained && got.Blob != valid) || (!tc.retained && got.Blob != "") {
				t.Fatalf("incorrect cached result: %v, %v", got, err)
			}
			before := requests.Load()
			if changed := c.lookUpLogo(ctx, domain, store.LogoFavicon); changed || requests.Load() != before {
				t.Fatal("the refresh did not count against the daily lookup limit")
			}
		})
	}
}
