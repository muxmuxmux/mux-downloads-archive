package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/metaid"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"most/core/localmx"
	"most/core/networks"
	"most/core/store"
)

type deliveryFixtureLogin struct{ bridgev2.NetworkAPI }

func (deliveryFixtureLogin) IsLoggedIn() bool { return true }
func (deliveryFixtureLogin) Disconnect()      {}

func TestVerifiedInstagramWholeDeliveryAndRejectedPartReceipts(t *testing.T) {
	for _, framing := range []string{"known", "chunked", "http2"} {
		t.Run(framing, func(t *testing.T) { testVerifiedInstagramDelivery(t, framing) })
	}
}
func testVerifiedInstagramDelivery(t *testing.T, framing string) {
	t.Setenv("HOME", os.Getenv("HOME"))
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	c, _ := newBareCore(t)
	var browserCookie string
	c.cfg.InstagramArchiveCookies = func(location, profile string) (string, bool) {
		if location != "https://bigzipfiles.instagram.com/fixture" ||
			profile != metaExportProfileDigest("instagram", "75310002") {
			t.Fatal("unexpected cookie lookup")
		}
		return browserCookie, true
	}
	net, e := networks.Get("instagram")
	if e != nil {
		t.Fatal(e)
	}
	c.mu.Lock()
	c.bridges["instagram"] = &bridgeHandle{net: net}
	c.mu.Unlock()
	if e = c.startBridge("instagram"); e != nil {
		t.Fatal(e)
	}
	h, e := c.bridge("instagram")
	if e != nil {
		t.Fatal(e)
	}
	user, e := h.br.GetUserByMXID(c.ctx, localmx.OwnerMXID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = user.NewLogin(c.ctx, &database.UserLogin{ID: "96320002", Metadata: &metaid.UserLoginMetadata{IGID: "75310002"}}, &bridgev2.NewLoginParams{LoadUserLogin: func(_ context.Context, l *bridgev2.UserLogin) error { l.Client = deliveryFixtureLogin{}; return nil }})
	if e != nil {
		t.Fatal(e)
	}
	const owner = "instagram:whole-delivery-fixture"
	if e = c.Store.UpsertAccount(c.ctx, &store.Account{ID: owner, Network: "instagram", BridgeID: "instagram", LoginID: "96320002", Kind: "chat"}); e != nil {
		t.Fatal(e)
	}
	if _, e = c.Store.AcceptFileExport(c.ctx, owner); e != nil {
		t.Fatal(e)
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, _ := z.Create("connections/followers_and_following/followers_1.json")
	f.Write([]byte(`[{"string_list_data":[{"href":"https://www.instagram.com/alice_fixture","value":"alice_fixture","timestamp":1704067200}]}]`))
	z.Close()
	data := b.Bytes()
	var service *httptest.Server
	if framing != "known" {
		service = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/zip")
			if r.URL.Path == "/gzip" {
				w.Header().Set("Content-Encoding", "gzip")
			}
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			body := data
			if r.URL.Path == "/nonzip" {
				body = bytes.Repeat([]byte{'x'}, 32)
			}
			if r.URL.Path == "/cookie-required" {
				body = []byte("<html><head><title>Export delivery</title></head></html>")
			}
			if r.URL.Path == "/html" {
				body = []byte("<html><head><title>Login</title></head></html>")
			}
			if r.URL.Path == "/truncated" {
				body = body[:len(body)/2]
			}
			w.Write(body)
		}))
		if framing == "http2" {
			service.EnableHTTP2 = true
			service.StartTLS()
		} else {
			service.Start()
		}
		defer service.Close()
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	requests := 0
	mode := "invalid206"
	http.DefaultTransport = archiveCollectionTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.Host != "bigzipfiles.instagram.com" || r.Header.Get("Cookie") != browserCookie || r.Header.Get("Referer") != "" || r.Header.Get("Range") == "" {
			t.Fatal("delivery scope/credentials changed")
		}
		if mode == "invalid206" {
			return &http.Response{StatusCode: 206, Header: http.Header{"Content-Range": {"bytes 1-2/100"}}, Body: unreadArchiveBody{t}}, nil
		}
		if framing != "known" {
			route := mode
			if mode == "valid" && r.Header.Get("Cookie") == "" {
				route = "cookie-required"
			}
			destination, _ := url.Parse(service.URL + "/" + route)
			forward := r.Clone(r.Context())
			forward.URL = destination
			forward.Host = destination.Host
			transport := old
			if framing == "http2" {
				transport = service.Client().Transport
			}
			response, err := transport.RoundTrip(forward)
			if err != nil {
				return nil, err
			}
			if response.ContentLength != -1 || (framing == "chunked" && (len(response.TransferEncoding) != 1 || response.TransferEncoding[0] != "chunked")) || (framing == "http2" && response.ProtoMajor != 2) {
				t.Fatal("fixture did not produce unknown-length framing")
			}
			return response, nil
		}
		body := data
		if mode == "nonzip" {
			body = bytes.Repeat([]byte{'x'}, 32)
		}
		if mode == "valid" && r.Header.Get("Cookie") == "" {
			body = []byte("<html><head><title>Export delivery</title></head></html>")
		}
		if mode == "html" {
			body = []byte("<html><head><title>Login</title></head></html>")
		}
		if mode == "truncated" {
			body = body[:len(body)/2]
		}
		header := http.Header{}
		if mode == "gzip" {
			header.Set("Content-Encoding", "gzip")
		}
		return &http.Response{StatusCode: 200, Header: header, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	key, manifest := strings.Repeat("c", 64), strings.Repeat("d", 64)
	var row store.FileArchiveHistory
	if e = json.Unmarshal(call(t, c, "directory.archive_collection", map[string]any{"account_id": owner, "archive_key": key, "manifest_digest": manifest, "part_count": 1}), &row); e != nil {
		t.Fatal(e)
	}
	p := providerArchiveRequest{AccountID: owner, CollectionKey: key, ManifestDigest: manifest, PartCount: 1, PartIndex: 1, URL: "https://bigzipfiles.instagram.com/fixture", InstagramDeliveryProfile: metaExportProfileDigest("instagram", "75310002")}
	for _, bad := range []string{"invalid206", "nonzip", "html", "truncated", "gzip"} {
		mode = bad
		before := requests
		result, e := c.importProviderArchive(p)
		wantIssue := "ranges"
		if bad == "html" {
			wantIssue = "instagram_archive_sign_in"
		}
		if e != nil || result["issue"] != wantIssue || requests != before+1 {
			t.Fatal("invalid delivery accepted or retried")
		}
		collection, e := c.Store.MetaArchiveCollection(c.ctx, owner, key, manifest, 1)
		if e != nil || collection.CompletedParts != 0 || collection.Parts[0].State != wantIssue {
			t.Fatal("invalid delivery created receipt")
		}
	}
	mode = "valid"
	rejected, e := c.importProviderArchive(p)
	if e != nil || rejected["issue"] != "instagram_archive_html" {
		t.Fatal("cookie-required endpoint should return generic HTML without cookies")
	}
	browserCookie = "fixture_session=synthetic-only"
	before := requests
	result, e := c.importProviderArchive(p)
	if e != nil || result["collection_state"] != "complete" || requests != before+1 {
		t.Fatalf("valid whole delivery result=%v error=%T", result, e)
	}
	status, e := c.Store.FileImportStatus(c.ctx, store.FileImportAccountID(owner))
	if e != nil || status.People != 1 {
		t.Fatal("valid archive not imported")
	}
	before = requests
	result, e = c.importProviderArchive(p)
	if e != nil || requests > before+1 {
		t.Fatal("duplicate delivery unsafe")
	}
	status, e = c.Store.FileImportStatus(c.ctx, store.FileImportAccountID(owner))
	if e != nil || status.People != 1 {
		t.Fatal("duplicate people")
	}
	if framing == "known" {
		file, err := os.CreateTemp(t.TempDir(), "browser-archive")
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		p.ArchiveFD = int(file.Fd())
		p.CollectionKey, p.ArchiveKey = strings.Repeat("e", 64), strings.Repeat("e", 64)
		call(t, c, "directory.archive_collection", map[string]any{
			"account_id": owner, "archive_key": p.CollectionKey, "manifest_digest": manifest, "part_count": 1,
		})
		before := requests
		if _, err := file.Write([]byte("<html><title>Not an archive</title></html>")); err != nil {
			t.Fatal(err)
		}
		result, err := c.importProviderArchive(p)
		if err != nil || result["issue"] != "archive_not_zip" || requests != before {
			t.Fatal("browser HTML was accepted or refetched")
		}
		if err := file.Truncate(0); err != nil {
			t.Fatal(err)
		}
		if _, err := file.WriteAt(data, 0); err != nil {
			t.Fatal(err)
		}
		result, err = c.importProviderArchive(p)
		if err != nil || result["collection_state"] != "complete" || requests != before {
			t.Fatal("browser ZIP was not imported locally")
		}
	}
	files, e := os.ReadDir(c.cfg.CacheDir)
	if e != nil {
		t.Fatal(e)
	}
	for _, f := range files {
		if strings.HasPrefix(f.Name(), "provider-zip-") {
			t.Fatal("spool leaked")
		}
	}
}
