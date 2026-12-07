package gmail

import (
	"bytes"
	"encoding/base64"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Rendered is an email prepared for the app's web view (email.md, Rendering). The HTML is not yet
// sanitized: the app runs it through its sanitizer, then renders it under CSP.
type Rendered struct {
	// HTML is the body without its quoted history; Quoted is that history. Both are fragments with
	// cid: images inlined as data: URIs.
	HTML   string `json:"html"`
	Quoted string `json:"quoted,omitempty"`
	// Plain is set when the email has no HTML part; Text and QuotedText then hold its plain text.
	Plain      bool   `json:"plain,omitempty"`
	Text       string `json:"text,omitempty"`
	QuotedText string `json:"quoted_text,omitempty"`
	// CSP is the Content-Security-Policy to render under.
	CSP          string `json:"csp"`
	RemoteImages bool   `json:"remote_images"`
}

var cidRef = regexp.MustCompile(`(?i)cid:([^"'\s)>]+)`)

// CSP forbids scripts, frames, forms and plugins and, unless allowRemote, every remote load.
func CSP(allowRemote bool) string {
	img := "data:"
	if allowRemote {
		img = "data: https: http:"
	}
	return "default-src 'none'; img-src " + img + "; style-src 'unsafe-inline'; font-src data:; script-src 'none'; " +
		"frame-src 'none'; object-src 'none'; form-action 'none'; base-uri 'none'"
}

// Render prepares a raw message for display.
func Render(raw []byte, allowRemote bool) (*Rendered, error) {
	// Rendering needs the body and inline images, but the separate attachment listing rereads
	// the MIME and decodes attachments to size them.
	p, err := parseMIME(raw)
	if err != nil {
		return nil, err
	}
	out := &Rendered{CSP: CSP(allowRemote)}
	if p.HTML == "" {
		out.Plain = true
		out.Text, out.QuotedText = Strip(p.PlainText, "")
		return out, nil
	}
	body := cidRef.ReplaceAllStringFunc(p.HTML, func(m string) string {
		if part, ok := p.Inline[m[len("cid:"):]]; ok {
			return "data:" + part.Type + ";base64," + base64.StdEncoding.EncodeToString(part.Data)
		}
		return m
	})
	out.HTML, out.Quoted = SplitQuoted(body)
	out.HTML, out.Quoted = NeutralizeHeights(out.HTML), NeutralizeHeights(out.Quoted)
	out.RemoteImages = remoteImageRe.MatchString(out.HTML) || remoteImageRe.MatchString(out.Quoted) ||
		remoteCSSRe.MatchString(out.HTML)
	return out, nil
}

var remoteCSSRe = regexp.MustCompile(`(?i)(background\s*=\s*["']?https?:|url\(\s*["']?https?:)`)

// isQuoteMarker reports a node where a mail client starts the quoted history.
func isQuoteMarker(n *html.Node) (marker, withFollowing bool) {
	if n.Type != html.ElementNode {
		return false, false
	}
	attr := func(key string) string {
		for _, a := range n.Attr {
			if strings.EqualFold(a.Key, key) {
				return a.Val
			}
		}
		return ""
	}
	classes := strings.Fields(attr("class"))
	for _, c := range classes {
		switch c {
		case "gmail_quote", "gmail_quote_container", "yahoo_quoted", "moz-cite-prefix":
			return true, c == "moz-cite-prefix"
		}
	}
	if n.DataAtom == atom.Blockquote && strings.EqualFold(attr("type"), "cite") {
		return true, false
	}
	if strings.EqualFold(attr("id"), "divRplyFwdMsg") || strings.EqualFold(attr("id"), "appendonsend") {
		return true, true
	}
	return false, false
}

// SplitQuoted splits an HTML body at its quoted history (email.md, Rendering) and returns both as
// fragments. When nothing would remain above the quote (a bare forward), nothing is split off.
func SplitQuoted(src string) (main, quoted string) {
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return src, ""
	}
	body := findBody(doc)
	if body == nil {
		return src, ""
	}
	var removed []*html.Node
	var walk func(n *html.Node) bool
	walk = func(n *html.Node) bool {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if ok, following := isQuoteMarker(c); ok {
				for x := c; x != nil; {
					next := x.NextSibling
					removed = append(removed, x)
					if !following {
						break
					}
					x = next
				}
				return true
			}
			if walk(c) {
				return true
			}
		}
		return false
	}
	if !walk(body) {
		return renderChildren(body), ""
	}
	var q bytes.Buffer
	for _, n := range removed {
		_ = html.Render(&q, n)
	}
	for _, n := range removed {
		n.Parent.RemoveChild(n)
	}
	main = renderChildren(body)
	if strings.TrimSpace(textOf(body)) == "" {
		return src, ""
	}
	return main, q.String()
}

func findBody(n *html.Node) *html.Node {
	if n.Type == html.ElementNode && n.DataAtom == atom.Body {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if b := findBody(c); b != nil {
			return b
		}
	}
	return nil
}

func renderChildren(n *html.Node) string {
	var b bytes.Buffer
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		_ = html.Render(&b, c)
	}
	return b.String()
}

func textOf(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	if n.Type == html.ElementNode && n.DataAtom == atom.Img {
		return "[img]"
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(textOf(c))
	}
	return b.String()
}

var (
	styleAttrRe   = regexp.MustCompile(`(?i)(\sstyle\s*=\s*)("[^"]*"|'[^']*')`)
	percentHeight = regexp.MustCompile(`(?i)\s(height|min-height)\s*=\s*("\s*[\d.]+\s*%\s*"|'\s*[\d.]+\s*%\s*'|[\d.]+%)`)
)

// NeutralizeHeights removes the styles that tie a page's height to the view it renders in (email.md,
// Measuring): minimum heights, and vh or percentage heights in inline styles and height attributes.
// Without them a newsletter is as tall as its content, not as tall as the screen.
func NeutralizeHeights(src string) string {
	src = percentHeight.ReplaceAllString(src, "")
	return styleAttrRe.ReplaceAllStringFunc(src, func(m string) string {
		sub := styleAttrRe.FindStringSubmatch(m)
		quote := sub[2][:1]
		decls := strings.Split(sub[2][1:len(sub[2])-1], ";")
		kept := decls[:0]
		for _, d := range decls {
			name, value, ok := strings.Cut(d, ":")
			name = strings.ToLower(strings.TrimSpace(name))
			v := strings.ToLower(value)
			if ok && (name == "min-height" || ((name == "height" || name == "max-height") && (strings.Contains(v, "vh") || strings.Contains(v, "%")))) {
				continue
			}
			kept = append(kept, d)
		}
		return sub[1] + quote + strings.Join(kept, ";") + quote
	})
}
