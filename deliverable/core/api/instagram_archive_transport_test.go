package api

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"most/core/sources/exports"
)

func TestInstagramArchiveRedirectResolvesCookiesPerHop(t *testing.T) {
	const first = "https://bigzipfiles.instagram.com/first?fixture=1"
	const second = "https://some.fbcdn.net/signed/second?fixture=2"
	const third = "https://files.cdninstagram.com/third"
	for _, target := range []string{third, "https://files.cdninstagram.com.example.test/third", "https://www.instagram.com/accounts/login/"} {
		t.Run(target, func(t *testing.T) {
			var lookups, requests []string
			client := &http.Client{Transport: instagramArchiveTransport{
				profile: "fixture-profile",
				cookies: func(location, profile string) (string, bool) {
					if profile != "fixture-profile" {
						t.Fatal("missing verified profile")
					}
					lookups = append(lookups, location)
					switch location {
					case first:
						return "first=synthetic", true
					case second:
						return "second=synthetic", true
					default:
						return "", true
					}
				},
				base: archiveCollectionTransport(func(request *http.Request) (*http.Response, error) {
					location := request.URL.String()
					requests = append(requests, location)
					if request.Header.Get("Referer") != "" || request.Header.Get("Range") != "bytes=0-9" {
						t.Fatal("redirect did not preserve range or remove referrer")
					}
					response := &http.Response{StatusCode: 302, Header: make(http.Header), Body: http.NoBody, Request: request}
					switch location {
					case first:
						if request.Header.Get("Cookie") != "first=synthetic" {
							t.Fatal("first cookie scope")
						}
						response.Header.Set("Location", second)
					case second:
						if request.Header.Get("Cookie") != "second=synthetic" {
							t.Fatal("second cookie scope")
						}
						response.Header.Set("Location", target)
					case third:
						if request.Header.Get("Cookie") != "" {
							t.Fatal("cookies leaked to empty jar scope")
						}
						response.StatusCode = 200
					default:
						t.Fatal("unapproved host or login received a request")
					}
					return response, nil
				}),
			}}
			request, _ := http.NewRequest("GET", first, nil)
			request.Header.Set("Cookie", "inherited=synthetic")
			request.Header.Set("Range", "bytes=0-9")
			request.Header.Set("Referer", "https://example.com/private")
			response, err := client.Do(request)
			want := []string{first, second}
			if target == third {
				if err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
				want = append(want, third)
			} else if target == "https://www.instagram.com/accounts/login/" {
				if !errors.Is(err, exports.ErrSignIn) {
					t.Fatalf("unexpected error class %T", err)
				}
			} else if !errors.Is(err, exports.ErrUntrustedURL) {
				t.Fatalf("unexpected error class %T", err)
			}
			if !reflect.DeepEqual(lookups, want) || !reflect.DeepEqual(requests, want) {
				t.Fatal("unexpected scope lookup or request")
			}
		})
	}
}

func TestInstagramArchiveCookiePresenceSurvivesLogRedaction(t *testing.T) {
	line := []byte("{\"set_cookie_presence\":\"present\",\"cookie\":\"fixture-sensitive\",\"set_cookie\":\"fixture-sensitive\"}")
	result, err := redactLine(line)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(result), "fixture-sensitive") ||
		!strings.Contains(string(result), "\"set_cookie_presence\":\"present\"") {
		t.Fatal("cookie redaction or presence class changed")
	}
}
