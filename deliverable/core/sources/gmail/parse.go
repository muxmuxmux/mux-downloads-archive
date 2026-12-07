package gmail

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Teamwork/mailstrip"
	_ "github.com/emersion/go-message/charset" // decodes non-UTF-8 charsets
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"most/core/autoreply"
)

// Address is one mailbox of a header.
type Address struct {
	Name string `json:"name,omitempty"`
	Addr string `json:"addr"`
}

// Attachment describes an exact original MIME part. A deferred part is available on demand.
type Attachment struct {
	Name string `json:"name,omitempty"`
	Type string `json:"type"`
	Size int64  `json:"size"`
	// Part is the IMAP part number the attachment is fetched by.
	Part      string `json:"part,omitempty"`
	ContentID string `json:"content_id,omitempty"`
	// WireSize is the server's transfer-encoded size when decoded size has not been measured.
	WireSize int64 `json:"wire_size,omitempty"`
	Deferred bool  `json:"deferred,omitempty"`
}

// Parsed is what most keeps of one email message.
type Parsed struct {
	MessageID  string
	InReplyTo  string
	References []string
	Subject    string
	Date       time.Time
	From       []Address
	ReplyTo    []Address
	To         []Address
	Cc         []Address

	// Auth is the topmost Authentication-Results header's verdict.
	Auth AuthResult
	// AutoReply marks an automatic reply (email.md "Auto-replies and out of office").
	AutoReply bool
	// Bulk marks mail excluded from people and Graph correspondence.
	Bulk bool

	PlainText    string
	HTML         string
	Calendars    [][]byte
	Attachments  []Attachment
	RemoteImages bool
	// Inline holds the images an HTML body references by cid:, keyed by Content-ID.
	Inline map[string]InlinePart
}

// InlinePart is an image an HTML body shows inline.
type InlinePart struct {
	Type string
	Data []byte
}

const maxInlineBytes = 8 << 20

const maxPartBytes = 4 << 20

// Parse reads a message. A message whose body was cut short (a partial fetch of a large message)
// still yields the parts that arrived whole.
func Parse(raw []byte) (*Parsed, error) {
	p, err := parseMIME(raw)
	if err != nil {
		return nil, err
	}
	for _, a := range ListAttachments(raw, p.HTML) {
		p.Attachments = append(p.Attachments, Attachment{Name: a.Name, Type: a.Type, Size: a.Size, Part: a.Part, ContentID: a.ContentID})
	}
	return p, nil
}

// StoredBCC extracts only the Bcc header from the cached copy of the user's own message.
func StoredBCC(raw io.Reader) []Address {
	reader, _ := mail.CreateReader(io.LimitReader(raw, maxHeaderBytes))
	if reader == nil {
		return nil
	}
	defer reader.Close()
	return addressList(reader.Header, "Bcc")
}

func parseMIME(raw []byte) (*Parsed, error) {
	mr, err := mail.CreateReader(bytes.NewReader(raw))
	if mr == nil {
		return nil, err
	}
	defer mr.Close()
	h := mr.Header
	p := &Parsed{Inline: map[string]InlinePart{}}
	inlineBytes := 0
	keepInline := func(h interface{ Get(string) string }, ct string, body []byte) bool {
		cid := strings.Trim(strings.TrimSpace(h.Get("Content-Id")), "<>")
		if cid == "" || !strings.HasPrefix(ct, "image/") || inlineBytes+len(body) > maxInlineBytes {
			return false
		}
		inlineBytes += len(body)
		p.Inline[cid] = InlinePart{Type: ct, Data: body}
		return true
	}
	p.MessageID, _ = h.MessageID()
	if ids, _ := h.MsgIDList("In-Reply-To"); len(ids) > 0 {
		p.InReplyTo = ids[0]
	}
	p.References, _ = h.MsgIDList("References")
	p.Subject, _ = h.Subject()
	// The topmost header is the receiving server's own; lower ones may be the sender's.
	p.Auth = ParseAuthResults(h.Get("Authentication-Results"))
	p.Date, _ = h.Date()
	p.From = addressList(h, "From")
	p.ReplyTo = addressList(h, "Reply-To")
	p.To = addressList(h, "To")
	p.Cc = addressList(h, "Cc")
	p.AutoReply = autoreply.IsAutoReply(&h, p.Subject, p.InReplyTo != "" || len(p.References) > 0)
	p.Bulk = IsBulkHeader(h)

	for {
		part, perr := mr.NextPart()
		if errors.Is(perr, io.EOF) {
			break
		} else if perr != nil {
			break // a truncated or malformed tail; keep what was read
		}
		switch ph := part.Header.(type) {
		case *mail.InlineHeader:
			ct, _, _ := ph.ContentType()
			body, _ := io.ReadAll(io.LimitReader(part.Body, maxPartBytes))
			switch strings.ToLower(ct) {
			case "text/plain", "":
				if p.PlainText == "" {
					p.PlainText = string(body)
				}
			case "text/html":
				if p.HTML == "" {
					p.HTML = string(body)
				}
			case "text/calendar", "application/ics":
				p.Calendars = append(p.Calendars, body)
			default:
				keepInline(ph, strings.ToLower(ct), body)
			}
		case *mail.AttachmentHeader:
			ct, _, _ := ph.ContentType()
			name, _ := ph.Filename()
			ct = strings.ToLower(ct)
			if ct == "text/calendar" || ct == "application/ics" || strings.HasSuffix(strings.ToLower(name), ".ics") {
				body, _ := io.ReadAll(io.LimitReader(part.Body, maxPartBytes))
				p.Calendars = append(p.Calendars, body)
				continue
			}
			if strings.HasPrefix(ct, "image/") && ph.Get("Content-Id") != "" {
				body, _ := io.ReadAll(io.LimitReader(part.Body, maxPartBytes))
				keepInline(ph, ct, body)
				continue
			}
			_, _ = io.Copy(io.Discard, part.Body)
		}
	}
	if p.HTML != "" {
		p.RemoteImages = remoteImageRe.MatchString(p.HTML)
	}
	return p, nil
}

func addressList(h mail.Header, key string) []Address {
	list, err := h.AddressList(key)
	if err != nil || len(list) == 0 {
		// A header the strict parser rejects: fall back to the bare addresses in it.
		raw := h.Get(key)
		if raw == "" {
			return nil
		}
		var out []Address
		for _, m := range looseAddrRe.FindAllString(raw, -1) {
			out = append(out, Address{Addr: m})
		}
		return out
	}
	out := make([]Address, 0, len(list))
	for _, a := range list {
		if a.Address == "" {
			continue
		}
		out = append(out, Address{Name: strings.TrimSpace(a.Name), Addr: a.Address})
	}
	return out
}

var (
	looseAddrRe   = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	remoteImageRe = regexp.MustCompile(`(?i)<img[^>]+src\s*=\s*["']?\s*(https?:)?//`)
	subjectPrefix = regexp.MustCompile(`(?i)^\s*((re|fwd?|aw|wg|sv|vs|antw|odp|tr)\s*(\[\d+\])?\s*:\s*)+`)
	blankLines    = regexp.MustCompile(`\n{3,}`)
)

// BaseSubject drops reply and forward prefixes ("Re: Fwd: Plans" is "Plans").
func BaseSubject(s string) string {
	return strings.TrimSpace(subjectPrefix.ReplaceAllString(s, ""))
}

// Strip splits a message body into the new text and the quoted rest (email.md, Rendering): Gmail's
// div.gmail_quote (and blockquotes) in HTML, otherwise an email_reply_parser pass over the plain text,
// which also drops signatures.
func Strip(plain, htmlBody string) (text, quoted string) {
	if looksLikeHTML(plain) {
		// Some senders put HTML in the text/plain part.
		if htmlBody == "" {
			htmlBody = plain
		}
		plain = ""
	}
	if htmlBody != "" && (strings.Contains(htmlBody, "gmail_quote") || plain == "") {
		text, quoted = stripHTML(htmlBody)
		if strings.TrimSpace(quoted) != "" || plain == "" {
			text, quoted = tidy(text), tidy(quoted)
			if text == "" {
				return quoted, ""
			}
			// The plain-text pass also removes a signature the HTML did not mark.
			if t, _ := stripPlain(text); t != "" {
				text = t
			}
			return text, quoted
		}
	}
	text, quoted = stripPlain(plain)
	if text == "" {
		return tidy(plain), ""
	}
	return text, quoted
}

func stripPlain(plain string) (text, quoted string) {
	plain = strings.ReplaceAll(plain, "\r\n", "\n")
	email := mailstrip.Parse(plain)
	var hidden []string
	for _, f := range email {
		if f.Hidden() {
			hidden = append(hidden, f.String())
		}
	}
	return tidy(email.String()), tidy(strings.Join(hidden, "\n"))
}

func tidy(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = invisible.Replace(s)
	s = strings.ReplaceAll(s, " ", " ")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRightFunc(l, unicode.IsSpace)
	}
	s = blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")
	return strings.TrimSpace(s)
}

// stripHTML renders HTML as text, sending Gmail quotes, signatures' quoted history and blockquotes
// to quoted.
func stripHTML(src string) (text, quoted string) {
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return "", ""
	}
	var main, rest strings.Builder
	var walk func(n *html.Node, out *strings.Builder)
	walk = func(n *html.Node, out *strings.Builder) {
		switch n.Type {
		case html.TextNode:
			t := collapseSpace(n.Data)
			if t != "" {
				out.WriteString(t)
			}
			return
		case html.ElementNode:
			switch n.DataAtom {
			case atom.Script, atom.Style, atom.Head, atom.Title, atom.Img, atom.Noscript, atom.Svg, atom.Object, atom.Template:
				return
			case atom.Br:
				out.WriteString("\n")
				return
			}
			if isHidden(n) {
				// Preheaders and other text the email hides from readers.
				return
			}
			if marker, _ := isQuoteMarker(n); marker || hasClass(n, "gmail_quote") || n.DataAtom == atom.Blockquote {
				if out == &main {
					for c := n.FirstChild; c != nil; c = c.NextSibling {
						walk(c, &rest)
					}
					rest.WriteString("\n")
					return
				}
			}
		}
		block := n.Type == html.ElementNode && isBlock(n.DataAtom)
		if block {
			out.WriteString("\n")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, out)
		}
		if block {
			out.WriteString("\n")
		}
	}
	walk(doc, &main)
	return trimLines(main.String()), trimLines(rest.String())
}

func collapseSpace(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

func trimLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	return strings.Join(lines, "\n")
}

func hasClass(n *html.Node, class string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, c := range strings.Fields(a.Val) {
				if c == class {
					return true
				}
			}
		}
	}
	return false
}

func isBlock(a atom.Atom) bool {
	switch a {
	case atom.P, atom.Div, atom.Li, atom.Ul, atom.Ol, atom.Tr, atom.Table, atom.H1, atom.H2, atom.H3,
		atom.H4, atom.H5, atom.H6, atom.Pre, atom.Hr, atom.Section, atom.Article, atom.Header, atom.Footer:
		return true
	}
	return false
}

// invisible removes the zero-width and soft characters newsletters pad their preheaders with.
var invisible = strings.NewReplacer("\u200b", "", "\u200c", "", "\u200d", "", "\u2060", "", "\ufeff", "", "\u034f", "", "\u00ad", "")

var (
	// Only real HTML tags count: plain text legitimately holds <https://…> links and <name@host> addresses.
	tagRe = regexp.MustCompile(`(?is)<(script|style|head|title)\b.*?</(script|style|head|title)\s*>|<!--.*?-->|<!doctype[^>]*>|` +
		`</?(a|abbr|b|big|blockquote|body|br|center|code|col|colgroup|div|em|font|h[1-6]|head|hr|html|i|img|li|link|meta|ol|p|pre|` +
		`s|small|span|strike|strong|sub|sup|table|tbody|td|tfoot|th|thead|title|tr|u|ul|section|article|header|footer|nav|main|` +
		`style|script|o:p|v:[a-z]+|w:[a-z]+)\b[^>]*>`)
	// <https://…> and <name@host> in plain text: the brackets go, the link or address stays. A link cut
	// off by truncation has no closing bracket.
	bracketedRe = regexp.MustCompile(`<+((?:https?://|mailto:)[^\s<>]*|[^\s<>@]+@[^\s<>]+)>*`)
	htmlLikeRe  = regexp.MustCompile(`(?i)<(html|body|div|table|p|br|span|td|a)\b[^>]*>`)
	hiddenStyle = regexp.MustCompile(`(?i)(display\s*:\s*none|visibility\s*:\s*hidden|max-height\s*:\s*0|font-size\s*:\s*0|opacity\s*:\s*0|mso-hide\s*:\s*all)`)
	// zeroFontStyle is font-size:0, which hides text only where nothing inside sets a size again.
	zeroFontStyle = regexp.MustCompile(`(?i)font-size\s*:\s*0`)
	sizedStyle    = regexp.MustCompile(`(?i)font-size\s*:\s*0*\.?0*[1-9]`)
)

// looksLikeHTML reports text that is really HTML markup.
func looksLikeHTML(s string) bool {
	return len(htmlLikeRe.FindAllStringIndex(s, 3)) >= 2
}

func isHidden(n *html.Node) bool {
	for _, a := range n.Attr {
		switch strings.ToLower(a.Key) {
		case "hidden":
			return true
		case "style":
			if hiddenStyle.MatchString(a.Val) {
				// A zero font size on a row of inline-block columns only closes the gaps between
				// them: the columns set their own size and are shown.
				if hiddenStyle.MatchString(zeroFontStyle.ReplaceAllString(a.Val, "")) || !resized(n) {
					return true
				}
			}
		case "aria-hidden":
			if strings.EqualFold(a.Val, "true") {
				return true
			}
		}
	}
	return false
}

// resized reports whether an element inside n sets a non-zero font size again.
func resized(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		for _, a := range c.Attr {
			if strings.EqualFold(a.Key, "style") && sizedStyle.MatchString(a.Val) {
				return true
			}
		}
		if resized(c) {
			return true
		}
	}
	return false
}

// CleanText makes sure a text has no markup left: tags, comments, style and script blocks go,
// entities are decoded and invisible characters removed.
func CleanText(s string) string {
	if strings.ContainsAny(s, "<&") {
		s = html.UnescapeString(tagRe.ReplaceAllString(s, " "))
	}
	return invisible.Replace(s)
}

// EmailSummary is an email's one-line text for notifications, hub previews and search (email.md,
// Rendering): "Subject — first lines", plain text only.
func EmailSummary(subject, text string) string {
	subject = strings.Join(strings.Fields(CleanText(subject)), " ")
	body := Summary(bracketedRe.ReplaceAllString(CleanText(text), " $1 "), 280)
	switch {
	case subject == "":
		return body
	case body == "":
		return subject
	default:
		return Summary(subject+" — "+body, 320)
	}
}

// Summary is the one-line form of a body for list rows and search.
func Summary(text string, max int) string {
	s := strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max]) + "…"
}
