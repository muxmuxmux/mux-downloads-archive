package exports

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExportRedirectChecksEveryHop(t *testing.T) {
	p := Endpoints{Downloads: []string{"exports.example.com", "download.example.com"}, SignIn: []string{"account.example.com"}}
	for _, tc := range []struct {
		target string
		err    error
		calls  int
	}{
		{"https://download.example.com/archive", nil, 2},
		{"https://account.example.com/challenge", ErrSignIn, 1},
		{"https://download.example.com.evil.example/archive", ErrUntrustedURL, 1},
		{"https://download.example.com@other.example/archive", ErrUntrustedURL, 1},
		{"http://download.example.com/archive", ErrUntrustedURL, 1},
		{"https://download.example.com:8080/archive", ErrUntrustedURL, 1},
	} {
		calls := 0
		client := p.Client(nil, roundTrip(func(r *http.Request) (*http.Response, error) {
			calls++
			out := &http.Response{Header: http.Header{}, StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Request: r}
			if calls == 1 {
				out.StatusCode = http.StatusFound
				out.Header.Set("Location", tc.target)
			} else if r.Header.Get("Referer") != "" {
				t.Error("export token passed in the referrer")
			}
			return out, nil
		}), 0, ErrSignIn)
		resp, err := client.Get("https://exports.example.com/archive?token=example")
		if resp != nil {
			resp.Body.Close()
		}
		if !errors.Is(err, tc.err) || calls != tc.calls {
			t.Errorf("%s: requests %d, error %v", tc.target, calls, err)
		}
	}
}
