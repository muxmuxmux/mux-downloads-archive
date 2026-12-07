package exports

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadyZipRangesReadSelectedEntriesOnly(t *testing.T) {
	var contents bytes.Buffer
	writer := zip.NewWriter(&contents)
	for _, entry := range []struct {
		name  string
		value []byte
	}{
		{"Connections.csv", []byte("First Name,Last Name\nAlice,Example\n")},
		{"media.bin", make([]byte, 8<<20)},
	} {
		output, err := writer.CreateHeader(&zip.FileHeader{Name: entry.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = output.Write(entry.value); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	var requests, fullRequests atomic.Int32
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		if req.Header.Get("Range") == "" {
			fullRequests.Add(1)
		}
		w.Header().Set("ETag", `"synthetic-archive"`)
		http.ServeContent(w, req, "archive.zip", time.Time{}, bytes.NewReader(contents.Bytes()))
	}))
	defer service.Close()
	remote, err := OpenZipRanges(t.Context(), service.Client(), service.URL, make(http.Header))
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(remote, int64(contents.Len()))
	if err != nil {
		t.Fatal(err)
	}
	selected, err := archive.Open("Connections.csv")
	if err != nil {
		t.Fatal(err)
	}
	result, err := io.ReadAll(selected)
	selected.Close()
	if err != nil || !bytes.Contains(result, []byte("Alice")) {
		t.Fatal("selected entry missing")
	}
	if fullRequests.Load() != 0 || requests.Load() > 4 || remote.bytes >= int64(contents.Len()/4) {
		t.Fatal("read unrelated archive contents")
	}
}

func TestReadyZipRejectsFullResponseWithoutConsumingIt(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer service.Close()
	_, err := OpenZipRanges(t.Context(), service.Client(), service.URL, make(http.Header))
	if !errors.Is(err, ErrNoRanges) {
		t.Fatalf("second path requires explicit range failure: %v", err)
	}
}

func TestReadyZipKeepsFixedRedirectRejectionWithoutFollowingIt(t *testing.T) {
	var followed atomic.Bool
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/archive" {
			http.Redirect(w, req, "/blocked?synthetic=private", http.StatusFound)
		} else {
			followed.Store(true)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer service.Close()
	client := service.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return ErrUntrustedURL }
	_, err := OpenZipRanges(t.Context(), client, service.URL+"/archive?synthetic=signed", make(http.Header))
	if err != ErrUntrustedURL || followed.Load() {
		t.Fatalf("expected only the fixed redirect rejection, got type %T, followed=%v", err, followed.Load())
	}
}
