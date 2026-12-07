package exports

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type deliveryTransport func(*http.Request) (*http.Response, error)

func (f deliveryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type deliveryBody struct {
	io.Reader
	read int
}

func (b *deliveryBody) Read(p []byte) (int, error) {
	n, e := b.Reader.Read(p)
	b.read += n
	return n, e
}
func (b *deliveryBody) Close() error { return nil }
func deliveryZIP(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, e := z.CreateHeader(&zip.FileHeader{Name: "followers_1.json", Method: zip.Store})
	if e != nil {
		t.Fatal(e)
	}
	f.Write(bytes.Repeat([]byte{' '}, 3<<20))
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}

func TestDeliveryWholeResponseOneRequestAndPrivateCleanup(t *testing.T) {
	data := deliveryZIP(t)
	dir := t.TempDir()
	requests := 0
	client := &http.Client{Transport: deliveryTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Header.Get("Range") == "" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Fatal("missing bounds")
		}
		return &http.Response{StatusCode: 200, ContentLength: int64(len(data)), Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}
	r, e := OpenZipDelivery(t.Context(), client, "https://bigzipfiles.instagram.com/fixture", http.Header{}, dir)
	if e != nil {
		t.Fatal(e)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatal("named spool remains")
	}
	z, e := zip.NewReader(r, r.size)
	if e != nil || len(z.File) != 1 {
		t.Fatal("not a ZIP")
	}
	f, e := z.File[0].Open()
	if e != nil {
		t.Fatal(e)
	}
	_, e = io.Copy(io.Discard, f)
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	if requests != 1 || r.bytes != int64(len(data)) {
		t.Fatal("re-GET or wrong bytes")
	}
	r.Close()
	if _, e = r.ReadAt(make([]byte, 1), 0); e == nil {
		t.Fatal("spool not closed")
	}
}

func TestDeliveryUnsafeResponsesRemainRejected(t *testing.T) {
	data := deliveryZIP(t)
	for _, tc := range []struct {
		name        string
		status      int
		length      int64
		header      http.Header
		body        []byte
		reason      string
		mustNotRead bool
	}{
		{"unknown-nonzip", 200, -1, nil, bytes.Repeat([]byte{'x'}, 32), "zip", false},
		{"unknown-gzip", 200, -1, http.Header{"Content-Encoding": {"gzip"}}, data, "encoding", true},
		{"unknown-range", 200, -1, http.Header{"Content-Range": {"bytes 0-1/2"}}, data, "content_range", true},
		{"unknown-truncated-zip", 200, -1, nil, data[:len(data)/2], "zip", false},
		{"exact-budget-eligible", 200, zipReadBudget, nil, data, "body", false},
		{"oversize", 200, zipReadBudget + 1, nil, data, "full_oversize", true},
		{"encoded", 200, int64(len(data)), http.Header{"Content-Encoding": {"gzip"}}, data, "encoding", true},
		{"bad200range", 200, int64(len(data)), http.Header{"Content-Range": {"bytes 0-1/2"}}, data, "content_range", true},
		{"bad206", 206, int64(len(data)), http.Header{"Content-Range": {"bytes 1-3/999"}}, data, "interval", true},
		{"missing206", 206, int64(len(data)), nil, data, "content_range", true},
		{"short", 200, int64(len(data)) + 1, nil, data, "body", false},
		{"long", 200, int64(len(data)) - 1, nil, data, "body", false},
		{"nonzip", 200, 32, nil, bytes.Repeat([]byte{'x'}, 32), "zip", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &deliveryBody{Reader: bytes.NewReader(tc.body)}
			dir := t.TempDir()
			requests := 0
			client := &http.Client{Transport: deliveryTransport(func(*http.Request) (*http.Response, error) {
				requests++
				return &http.Response{StatusCode: tc.status, ContentLength: tc.length, Header: tc.header, Body: b}, nil
			})}
			r, e := OpenZipDelivery(t.Context(), client, "https://bigzipfiles.instagram.com/fixture", http.Header{}, dir)
			if r != nil || e == nil || RangeFailureReason(e) != tc.reason {
				t.Fatalf("reason=%s", RangeFailureReason(e))
			}
			if requests != 1 || (tc.mustNotRead && b.read != 0) {
				t.Fatal("unsafe read or retry")
			}
			if files, _ := os.ReadDir(dir); len(files) != 0 {
				t.Fatal("leaked spool")
			}
		})
	}
}

func TestDeliveryLaterWholeResponseCannotReplaceRange(t *testing.T) {
	data := deliveryZIP(t)
	requests := 0
	client := &http.Client{Transport: deliveryTransport(func(*http.Request) (*http.Response, error) {
		requests++
		if requests == 1 {
			return &http.Response{StatusCode: 206, Header: http.Header{"Content-Range": {fmt.Sprintf("bytes 0-%d/%d", zipReadBlock-1, len(data))}}, Body: io.NopCloser(bytes.NewReader(data[:zipReadBlock]))}, nil
		}
		return &http.Response{StatusCode: 200, ContentLength: int64(len(data)), Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}
	r, e := OpenZipDelivery(t.Context(), client, "https://bigzipfiles.instagram.com/fixture", http.Header{}, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	_, e = r.ReadAt(make([]byte, 1), zipReadBlock)
	if !errors.Is(e, ErrNoRanges) || RangeFailureReason(e) != "full_response" {
		t.Fatal("object replaced")
	}
}

func TestDeliveryCancelledSpoolRemoved(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	data := deliveryZIP(t)
	dir := t.TempDir()
	client := &http.Client{Transport: deliveryTransport(func(*http.Request) (*http.Response, error) {
		cancel()
		return &http.Response{StatusCode: 200, ContentLength: int64(len(data)), Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}
	r, e := OpenZipDelivery(ctx, client, "https://bigzipfiles.instagram.com/fixture", http.Header{}, dir)
	if r != nil || RangeFailureReason(e) != "cancelled" {
		t.Fatal("cancellation ignored")
	}
	if f, _ := os.ReadDir(dir); len(f) != 0 {
		t.Fatal("leaked spool")
	}
}

func TestDeliveryStorageFailureDoesNotConsumeBody(t *testing.T) {
	data := deliveryZIP(t)
	body := &deliveryBody{Reader: bytes.NewReader(data)}
	client := &http.Client{Transport: deliveryTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: int64(len(data)), Header: http.Header{}, Body: body}, nil
	})}
	_, e := OpenZipDelivery(t.Context(), client, "https://bigzipfiles.instagram.com/fixture", http.Header{}, t.TempDir()+"/missing")
	if RangeFailureReason(e) != "storage" || body.read != 0 {
		t.Fatal("storage failure read body")
	}
}
func TestRangeReasonNeverIncludesProviderValues(t *testing.T) {
	e := rangeFailure("content_range", ErrNoRanges)
	if RangeFailureReason(e) != "content_range" || !errors.Is(e, ErrNoRanges) || RangeFailureReason(errors.New("https://example.com/private?secret=fictional")) != "other" {
		t.Fatal("unsafe reason")
	}
}

type repeatedByteReader struct{}

func (repeatedByteReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

type brokenEOFReader struct{}

func (brokenEOFReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func TestUnknownWholeStreamUsesEOFAndExistingBudget(t *testing.T) {
	data := deliveryZIP(t)
	for _, tc := range []struct {
		name   string
		body   io.Reader
		reason string
	}{
		{"valid", bytes.NewReader(data), ""},
		{"over-budget", io.MultiReader(strings.NewReader("PK\x03\x04"), repeatedByteReader{}), "full_overflow"},
		{"broken-framing", io.MultiReader(strings.NewReader("PK\x03\x04"), brokenEOFReader{}), "full_truncated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			body := &deliveryBody{Reader: tc.body}
			calls := 0
			client := &http.Client{Transport: deliveryTransport(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: 200, ContentLength: -1, Header: http.Header{}, Body: body}, nil
			})}
			r, e := OpenZipDelivery(t.Context(), client, "https://bigzipfiles.instagram.com/fixture", http.Header{}, dir)
			if tc.reason != "" {
				if r != nil || RangeFailureReason(e) != tc.reason {
					t.Fatalf("reason=%s", RangeFailureReason(e))
				}
			} else {
				if e != nil || r.size != int64(len(data)) || r.TransferMode() != "whole_stream" {
					t.Fatal("valid stream rejected")
				}
				r.Close()
			}
			if calls != 1 || int64(body.read) > zipReadBudget+1 {
				t.Fatal("unbounded transfer or retry")
			}
			if tc.name == "over-budget" && int64(body.read) != zipReadBudget+1 {
				t.Fatal("overflow not detected at budget")
			}
			if files, _ := os.ReadDir(dir); len(files) > 0 {
				t.Fatal("spool leaked")
			}
		})
	}
}

func TestUnknownDeliveryCancellationClosesPrivateSpool(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	data := deliveryZIP(t)
	dir := t.TempDir()
	client := &http.Client{Transport: deliveryTransport(func(*http.Request) (*http.Response, error) {
		cancel()
		return &http.Response{StatusCode: 200, ContentLength: -1, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}
	r, e := OpenZipDelivery(ctx, client, "https://bigzipfiles.instagram.com/fixture", http.Header{}, dir)
	if r != nil || RangeFailureReason(e) != "cancelled" {
		t.Fatal("unknown stream cancellation ignored")
	}
	if f, _ := os.ReadDir(dir); len(f) != 0 {
		t.Fatal("cancelled spool leaked")
	}
}
