package exports

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// HTMLDeliveryClasses contains only fixed categories from a rejected ZIP response.
type HTMLDeliveryClasses struct {
	Host, Redirects, SetCookie, Title, Refresh string
}

func (c HTMLDeliveryClasses) RequiresSignIn() bool {
	return c.Title == "login" || c.Title == "checkpoint" ||
		c.Refresh == "login" || c.Refresh == "checkpoint"
}

func ZIPHTMLDeliveryClasses(err error) HTMLDeliveryClasses {
	var detail *zipRangeFailure
	if errors.As(err, &detail) && detail.html.Host != "" {
		return detail.html
	}
	return HTMLDeliveryClasses{"not_checked", "not_checked", "not_checked", "not_checked", "not_checked"}
}

func hasHTMLPrefix(prefix string) bool {
	tokens := html.NewTokenizer(strings.NewReader(prefix))
	for {
		switch tokens.Next() {
		case html.CommentToken:
			continue
		case html.TextToken:
			if strings.TrimSpace(string(tokens.Text())) != "" {
				return false
			}
		case html.DoctypeToken:
			return strings.HasPrefix(strings.ToLower(string(tokens.Text())), "html")
		case html.StartTagToken, html.SelfClosingTagToken:
			tag, _ := tokens.TagName()
			switch string(tag) {
			case "html", "head", "body", "form", "title", "meta":
				return true
			default:
				return false
			}
		default:
			return false
		}
	}
}

func classifyHTMLDelivery(response *http.Response, sample []byte) HTMLDeliveryClasses {
	result := HTMLDeliveryClasses{"other", "zero", "absent", "none", "none"}
	if request := response.Request; request != nil {
		if request.URL != nil {
			host := strings.ToLower(request.URL.Hostname())
			switch {
			case host == "bigzipfiles.instagram.com":
				result.Host = "bigzipfiles"
			case host == "instagram.com" || strings.HasSuffix(host, ".instagram.com"):
				result.Host = "instagram"
			case host == "fbcdn.net" || strings.HasSuffix(host, ".fbcdn.net"):
				result.Host = "fbcdn"
			case strings.HasSuffix(host, ".cdninstagram.com"):
				result.Host = "cdninstagram"
			}
		}
		if previous := request.Response; previous != nil {
			result.Redirects = "one"
			if previous.Request != nil && previous.Request.Response != nil {
				result.Redirects = "multiple"
			}
		}
	}
	if len(response.Header.Values("Set-Cookie")) != 0 {
		result.SetCookie = "present"
	}

	tokens := html.NewTokenizer(bytes.NewReader(sample))
	for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		token := tokens.Token()
		switch token.Data {
		case "title":
			if kind == html.StartTagToken && tokens.Next() == html.TextToken {
				title := string(tokens.Text())
				if tokens.Next() == html.EndTagToken {
					tag, _ := tokens.TagName()
					if string(tag) == "title" && result.Title == "none" {
						result.Title = htmlDeliveryMarker(title)
					}
				}
			}
		case "meta":
			if result.Refresh == "none" {
				result.Refresh = metaRefreshMarker(token.Attr)
			}
		}
	}
	return result
}

func metaRefreshMarker(attrs []html.Attribute) string {
	var equiv, content string
	for _, attr := range attrs {
		switch attr.Key {
		case "http-equiv":
			equiv = strings.TrimSpace(attr.Val)
		case "content":
			content = attr.Val
		}
	}
	if strings.EqualFold(equiv, "refresh") {
		_, target, _ := strings.Cut(content, ";")
		key, value, found := strings.Cut(target, "=")
		if found && strings.EqualFold(strings.TrimSpace(key), "url") {
			location, err := url.Parse(strings.Trim(strings.TrimSpace(value), "'\""))
			if err == nil {
				return htmlDeliveryMarker(location.Path)
			}
		}
	}
	return "none"
}

func htmlDeliveryMarker(value string) string {
	words := strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	text := " " + strings.Join(words, " ") + " "
	switch {
	case strings.Contains(text, " checkpoint "), strings.Contains(text, " challenge "):
		return "checkpoint"
	case strings.Contains(text, " consent "):
		return "consent"
	case strings.Contains(text, " login "), strings.Contains(text, " log in "),
		strings.Contains(text, " signin "), strings.Contains(text, " sign in "):
		return "login"
	case strings.Contains(text, " error "), strings.Contains(text, " unavailable "):
		return "error"
	default:
		return "none"
	}
}
