package api

import (
	"archive/zip"
	"bytes"
	"os"
	"testing"

	"most/core/store"
)

// Facebook's ready export downloads from its bigzipfiles host or Meta's CDN, never only
// from the Accounts Center front hosts. The Android browser transfer hands Core the file.
func TestFacebookBrowserDeliveryAcceptsMetaArchiveHostsOnlyAsALocalFile(t *testing.T) {
	c, _ := newBareCore(t)
	const owner = "messenger:facebook-delivery-fixture"
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: owner, Network: "messenger", BridgeID: "messenger", LoginID: "100000000000001", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.AcceptFileExport(c.ctx, owner); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, _ := z.Create("connections/friends/your_friends.json")
	f.Write([]byte(`{"friends_v2":[{"name":"Alice Example","timestamp":1704067200}]}`))
	z.Close()
	file, err := os.CreateTemp(t.TempDir(), "browser-archive")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.Write(b.Bytes()); err != nil {
		t.Fatal(err)
	}
	profile := metaExportProfileDigest("messenger", "100000000000001")
	request := func(location string, fd int, profile string) map[string]string {
		result, err := c.importProviderArchive(providerArchiveRequest{AccountID: owner, URL: location, UserAgent: "Fixture",
			ArchiveFD: fd, InstagramDeliveryProfile: profile})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	for _, rejected := range []struct{ url, issue string }{
		{"https://bigzipfiles.facebook.com.example.com/p/dyi/fixture.zip", "link_origin"},
		{"https://cdn.example.com/fixture.zip", "link_origin"},
		{"https://bigzipfiles.instagram.com/fixture", "link_origin"},
		{"https://bigzipfiles.facebook.com/p/dyi/fixture.zip#part", "link_origin"},
	} {
		if result := request(rejected.url, int(file.Fd()), profile); result["issue"] != rejected.issue {
			t.Fatalf("%s accepted: %v", rejected.url, result)
		}
	}
	// Core never fetches a Facebook delivery itself.
	if result := request("https://bigzipfiles.facebook.com/p/dyi/fixture.zip", 0, profile); result["issue"] != "archive" {
		t.Fatalf("network delivery accepted: %v", result)
	}
	if result := request("https://bigzipfiles.facebook.com/p/dyi/fixture.zip", int(file.Fd()), metaExportProfileDigest("messenger", "100000000000002")); result["issue"] != "account" {
		t.Fatalf("other profile accepted: %v", result)
	}
	for _, location := range []string{"https://bigzipfiles.facebook.com/p/dyi/fixture.zip", "https://scontent.xx.fbcdn.net/v/fixture.zip"} {
		if _, err := file.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		if result := request(location, int(file.Fd()), profile); result["issue"] != "" {
			t.Fatalf("%s rejected: %v", location, result)
		}
	}
	status, err := c.Store.FileImportStatus(c.ctx, store.FileImportAccountID(owner))
	if err != nil || status.People != 1 {
		t.Fatalf("friend not imported once: %+v %v", status, err)
	}
}
