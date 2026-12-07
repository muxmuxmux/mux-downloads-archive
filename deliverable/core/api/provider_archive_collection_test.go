package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"most/core/store"
)

type archiveCollectionTransport func(*http.Request) (*http.Response, error)

func (f archiveCollectionTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type unreadArchiveBody struct{ t *testing.T }

func (b unreadArchiveBody) Read([]byte) (int, error) {
	b.t.Error("read an unsupported bulk response")
	return 0, errors.New("bulk read forbidden")
}
func (unreadArchiveBody) Close() error { return nil }

func collectionTestZIP(t *testing.T, name string, friends bool) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	if friends {
		w, e := z.Create("connections/friends.json")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write([]byte(`{"friends_v2":[{"name":"Alice Example","timestamp":1704067200}]}`)); e != nil {
			t.Fatal(e)
		}
	}
	media, e := z.CreateHeader(&zip.FileHeader{Name: "media/" + name, Method: zip.Store})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = media.Write(bytes.Repeat([]byte{'x'}, 2<<20)); e != nil {
		t.Fatal(e)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}

func TestProviderArchiveCollectionBoundedPartsAndNoBulkFallback(t *testing.T) {
	t.Setenv("HOME", os.Getenv("HOME"))
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	c, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	const owner = "messenger:collection-fixture"
	if err = c.Store.UpsertAccount(c.ctx, &store.Account{ID: owner, Network: "messenger", LoginID: "75310001", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.AcceptFileExport(c.ctx, owner); err != nil {
		t.Fatal(err)
	}
	archives := map[string][]byte{"/fixture1": collectionTestZIP(t, "one.bin", true), "/fixture2": collectionTestZIP(t, "two.bin", false)}
	transferred := 0
	requests := 0
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = archiveCollectionTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "accountscenter.facebook.com" || r.Method != "GET" {
			return nil, errors.New("unexpected fixture request")
		}
		if r.Header.Get("Cookie") != "c_user=75310001" {
			return nil, errors.New("fixture account not preserved")
		}
		if r.URL.Path == "/http500" {
			return &http.Response{StatusCode: 500, Header: http.Header{"Content-Type": {"application/x-unknown-content-type"}}, Body: unreadArchiveBody{t}}, nil
		}
		if r.URL.Path == "/no-ranges" {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: unreadArchiveBody{t}}, nil
		}
		data, ok := archives[r.URL.Path]
		if !ok {
			return nil, errors.New("unknown fixture part")
		}
		var start, end int
		if _, e := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); e != nil {
			return nil, errors.New("missing bounded range")
		}
		if end-start+1 > 256<<10 {
			return nil, errors.New("unbounded fixture range")
		}
		if start < 0 || start >= len(data) {
			return nil, errors.New("invalid fixture range")
		}
		end = min(end, len(data)-1)
		requests++
		transferred += end - start + 1
		return &http.Response{StatusCode: 206, Header: http.Header{"Content-Range": {fmt.Sprintf("bytes %d-%d/%d", start, end, len(data))}, "Etag": {"\"stable-fixture\""}}, Body: io.NopCloser(bytes.NewReader(data[start : end+1]))}, nil
	})
	key, manifest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	var row store.FileArchiveHistory
	err = json.Unmarshal(call(t, c, "directory.archive_collection", map[string]any{"account_id": owner, "archive_key": key, "manifest_digest": manifest, "part_count": 2}), &row)
	if err != nil || row.CompletedParts != 0 {
		t.Fatal(row, err)
	}
	p := providerArchiveRequest{AccountID: owner, CollectionKey: key, ManifestDigest: manifest, PartCount: 2, PartIndex: 1, URL: "https://accountscenter.facebook.com/fixture1", Cookie: "c_user=75310001"}
	first, err := c.importProviderArchive(p)
	if err != nil || first["collection_state"] != "partial" || first["completed_parts"] != "1" {
		t.Fatalf("first: %+v %v", first, err)
	}
	p.PartIndex = 2
	duplicate, err := c.importProviderArchive(p)
	if err != nil || duplicate["issue"] != "collection" {
		t.Fatalf("same ZIP assigned to another file: %+v %v", duplicate, err)
	}
	p.PartIndex = 2
	p.URL = "https://accountscenter.facebook.com/fixture2"
	second, err := c.importProviderArchive(p)
	if err != nil || second["collection_state"] != "complete" || second["part_state"] != "checked" || second["completed_parts"] != "2" {
		t.Fatalf("second: %+v %v", second, err)
	}
	status, err := c.Store.FileImportStatus(c.ctx, store.FileImportAccountID(owner))
	if err != nil || status.People != 1 {
		t.Fatalf("empty part removed data: %+v %v", status, err)
	}
	if requests < 4 || transferred >= len(archives["/fixture1"])+len(archives["/fixture2"]) {
		t.Fatalf("unbounded ZIP reads: requests=%d bytes=%d", requests, transferred)
	}
	p.CollectionKey = strings.Repeat("c", 64)
	p.PartCount = 1
	p.PartIndex = 1
	p.URL = "https://accountscenter.facebook.com/no-ranges"
	failed, err := c.importProviderArchive(p)
	if err != nil || failed["issue"] != "ranges" {
		t.Fatalf("unsupported ranges: %+v %v", failed, err)
	}
	row, err = c.Store.MetaArchiveCollection(c.ctx, owner, p.CollectionKey, manifest, 1)
	if err != nil || row.CompletedParts != 0 || row.ImportedAt != 0 || row.Parts[0].State != "ranges" {
		t.Fatalf("bulk failure recorded a receipt: %+v %v", row, err)
	}
	p.URL = "https://accountscenter.facebook.com/http500"
	failed, err = c.importProviderArchive(p)
	if err != nil || failed["issue"] != "download" {
		t.Fatalf("provider HTTP500: %+v %v", failed, err)
	}
	row, err = c.Store.MetaArchiveCollection(c.ctx, owner, p.CollectionKey, manifest, 1)
	if err != nil || row.CompletedParts != 0 || row.Parts[0].State != "download" {
		t.Fatalf("provider failure lost: %+v %v", row, err)
	}
	if _, err = strconv.Atoi(second["part_count"]); err != nil {
		t.Fatal("part count not compatible with native string reply")
	}
}

func TestInstagramDeliveryRejectsUnboundOrUnverifiedRequestsBeforeTransport(t *testing.T) {
	t.Setenv("HOME", os.Getenv("HOME"))
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	c, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	const owner = "instagram:delivery-fixture"
	if err = c.Store.UpsertAccount(c.ctx, &store.Account{ID: owner, Network: "instagram", LoginID: "96320002", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.AcceptFileExport(c.ctx, owner); err != nil {
		t.Fatal(err)
	}
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	http.DefaultTransport = archiveCollectionTransport(func(_ *http.Request) (*http.Response, error) {
		t.Error("unverified fixture attempted a network request")
		return nil, errors.New("transport forbidden")
	})

	const url = "https://bigzipfiles.instagram.com/fixture"
	profile := metaExportProfileDigest("instagram", "96320002")
	check := func(p providerArchiveRequest, want string) {
		t.Helper()
		result, err := c.importProviderArchive(p)
		if err != nil || result["issue"] != want {
			t.Fatalf("issue = %q, error class %T, want %q", result["issue"], err, want)
		}
	}
	request := providerArchiveRequest{AccountID: owner, URL: url, InstagramDeliveryProfile: profile}
	check(request, "account")
	request.CollectionKey = strings.Repeat("a", 64)
	request.ManifestDigest = strings.Repeat("b", 64)
	request.PartCount, request.PartIndex = 2, 1
	check(request, "account")
	for _, candidate := range []string{
		url + "#",
		"https://bigzipfiles.instagram.com.example.test/fixture",
		"https://bigzipfiles.instagram.com:444/fixture",
		"http://www.instagram.com/fixture",
	} {
		wrong := request
		wrong.URL = candidate
		check(wrong, "link_origin")
	}
	request.InstagramDeliveryProfile = ""
	check(request, "link_origin")
}
