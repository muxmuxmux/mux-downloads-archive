//go:build !no_instagram

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/messagix/responses"

	"most/core/networks"
)

type instagramMediaTransport func(*http.Request) (*http.Response, error)

func (f instagramMediaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestInstagramStoryRenditionFallback(t *testing.T) {
	const jpeg = "\xff\xd8\xff"
	tests := []struct {
		name, item string
		requests   []string
		wantErr    error
	}{
		{
			name: "image skips blank, oversized and duplicate candidates",
			item: `{"media_type":1,"image_versions2":{"candidates":[
				{},{"url":"https://test.cdninstagram.com/large"},
				{"url":"https://test.cdninstagram.com/large"},{"url":"https://test.cdninstagram.com/image"}
			]}}`,
			requests: []string{"/large", "/image"},
		},
		{
			name: "video stops on rate limit",
			item: `{"media_type":2,"video_versions":[
				{"url":"https://test.fbcdn.net/limited"},{"url":"https://test.fbcdn.net/missing"}
			]}`,
			requests: []string{"/limited"}, wantErr: networks.ErrInstagramStoryRateLimit,
		},
		{
			name: "fallback preserves approved hosts and does not follow redirects",
			item: `{"media_type":1,"image_versions2":{"candidates":[
				{"url":"https://example.com/image"},{"url":"https://test.cdninstagram.com/redirect"},
				{"url":"https://test.cdninstagram.com/image"}
			]}}`,
			requests: []string{"/redirect", "/image"},
		},
		{
			name: "fallback stops after three candidates",
			item: `{"media_type":1,"image_versions2":{"candidates":[
				{"url":"https://test.cdninstagram.com/missing-a"},{"url":"https://test.cdninstagram.com/missing-b"},
				{"url":"https://test.cdninstagram.com/missing-c"},{"url":"https://test.cdninstagram.com/image"}
			]}}`,
			requests: []string{"/missing-a", "/missing-b", "/missing-c"}, wantErr: networks.ErrInstagramStoryResponse,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var item responses.ReelItem
			if err := json.Unmarshal([]byte(tc.item), &item); err != nil {
				t.Fatal(err)
			}
			var requests []string
			transport := instagramMediaTransport(func(r *http.Request) (*http.Response, error) {
				requests = append(requests, r.URL.Path)
				if !strings.HasSuffix(r.URL.Host, ".cdninstagram.com") && !strings.HasSuffix(r.URL.Host, ".fbcdn.net") {
					t.Fatalf("unexpected CDN host %s", r.URL.Host)
				}
				resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(strings.NewReader(jpeg))}
				switch r.URL.Path {
				case "/large":
					resp.StatusCode = http.StatusOK
					resp.ContentLength = (20 << 20) + 1
				case "/image":
					resp.StatusCode = http.StatusOK
				case "/limited":
					resp.StatusCode = http.StatusTooManyRequests
				case "/redirect":
					resp.StatusCode = http.StatusFound
					resp.Header.Set("Location", "https://test.cdninstagram.com/redirected")
				default:
					resp.StatusCode = http.StatusNotFound
				}
				return resp, nil
			})
			data, kind, mime, err := downloadInstagramStoryRendition(context.Background(), &item, transport)
			if !errors.Is(err, tc.wantErr) || !reflect.DeepEqual(requests, tc.requests) {
				t.Fatalf("got err %v, requests %v, want err %v, requests %v", err, requests, tc.wantErr, tc.requests)
			}
			if tc.wantErr == nil && (string(data) != jpeg || kind != "image" || mime != "image/jpeg") {
				t.Fatalf("unexpected rendition with kind %q, MIME %q and %d bytes", kind, mime, len(data))
			}
		})
	}
}
