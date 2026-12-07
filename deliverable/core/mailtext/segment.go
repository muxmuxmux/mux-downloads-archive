// Package mailtext reads the text of an email the way a person does (email.md "Message
// segmentation", "Signatures"): it splits a message into the author's new content, quoted replies
// and forwarded messages, finds the signature in the new content, and extracts contact details
// from it. It is pure: no store, no network.
package mailtext

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Regions of a line.
const (
	// RegionNew is the author's own new text.
	RegionNew = ""
	// RegionQuote is quoted history: an earlier message the author replies to.
	RegionQuote = "quote"
	// RegionForward is a forwarded message.
	RegionForward = "forward"
	// RegionSignature is new text inside a mail client's signature container.
	RegionSignature = "sig"
	// RegionMobile is new text inside a mail client's mobile signature ("Sent from my iPhone").
	RegionMobile = "mobile"
)

// Clients whose markers are recognised.
const (
	ClientGmail       = "gmail"
	ClientOutlook     = "outlook"
	ClientApple       = "apple"
	ClientThunderbird = "thunderbird"
	ClientYahoo       = "yahoo"
	ClientPlain       = "plain"
)

// Line is one line of a message's text with where it belongs.
type Line struct {
	Text string
	// Region is RegionNew, RegionQuote, RegionForward, RegionSignature or RegionMobile.
	Region string
	// Depth is the quote depth: 0 for new text, 1 for a quote, 2 for a quote inside it.
	Depth int
	// Client is the mail client whose marker set the region, "" when none did.
	Client string
}

// IsNew reports a line that the author wrote in this message (their text and signature).
func (l Line) IsNew() bool {
	return l.Region == RegionNew || l.Region == RegionSignature || l.Region == RegionMobile
}

// Block is one quoted or forwarded part of a message.
type Block struct {
	// Kind is RegionQuote or RegionForward.
	Kind   string
	Client string
	Depth  int
	// Attribution is the line that introduces it ("On 2 May, Bob wrote:"), when there is one.
	Attribution string
	Text        string
}

// Message is what segmentation reads of an email.
type Message struct {
	Subject    string
	InReplyTo  string
	References []string
	Plain      string
	HTML       string
}

// Segmented is a message split into its parts.
type Segmented struct {
	// Lines are every line, in order, each with its region.
	Lines []Line
	// Blocks are the quoted and forwarded parts, in order.
	Blocks []Block
	// Client is the first mail client whose marker was found, ClientPlain for '>' quoting, "" for none.
	Client string
	// Reply is true when the message answers another: it quotes one, refers to one, or its
	// subject says so.
	Reply bool
	// Forward is true when it forwards a message.
	Forward bool
}

// Kind is "forward", "reply" or "first" (a first email in its thread).
func (s *Segmented) Kind() string {
	switch {
	case s.Forward:
		return "forward"
	case s.Reply:
		return "reply"
	}
	return "first"
}

// New returns the author's lines (new text and signature), in order.
func (s *Segmented) New() []Line {
	var out []Line
	for _, l := range s.Lines {
		if l.IsNew() {
			out = append(out, l)
		}
	}
	return out
}

// NewText is the author's new text, signature included.
func (s *Segmented) NewText() string {
	var b strings.Builder
	for _, l := range s.New() {
		b.WriteString(l.Text)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

var (
	replySubject   = regexp.MustCompile(`(?i)^\s*(re|aw|sv|vs|odp|antw|r|rif|ref)\s*(\[\d+\])?\s*:`)
	forwardSubject = regexp.MustCompile(`(?i)^\s*(fwd?|wg|tr|pd|fw|enc|rv|i|vs|doorst|prov|pr|přep|presl)\s*(\[\d+\])?\s*:`)
	looksHTML      = regexp.MustCompile(`(?i)<(html|body|div|table|p|br|span|td|a)\b[^>]*>`)
)

// Segment splits a message into new content, quoted replies and forwarded messages. The HTML body
// is read when there is one, since mail clients mark their quotes and signatures in it; otherwise
// the plain text.
func Segment(m Message) *Segmented {
	src := m.HTML
	plain := m.Plain
	if src == "" && len(looksHTML.FindAllStringIndex(plain, 3)) >= 2 {
		src, plain = plain, ""
	}
	var lines []Line
	if strings.TrimSpace(src) != "" {
		lines = htmlLines(src)
	}
	if len(nonEmpty(lines)) == 0 {
		lines = plainLines(plain)
	}
	forwardSubj := forwardSubject.MatchString(m.Subject)
	lines = textRules(lines, forwardSubj)
	s := &Segmented{Lines: lines}
	s.Blocks = blocks(lines)
	for _, l := range lines {
		if l.Client != "" && s.Client == "" {
			s.Client = l.Client
		}
	}
	for _, b := range s.Blocks {
		switch b.Kind {
		case RegionForward:
			s.Forward = true
		case RegionQuote:
			s.Reply = true
		}
	}
	if forwardSubj {
		s.Forward = true
	}
	if m.InReplyTo != "" || len(m.References) > 0 || replySubject.MatchString(m.Subject) {
		s.Reply = true
	}
	return s
}

func nonEmpty(lines []Line) []Line {
	var out []Line
	for _, l := range lines {
		if strings.TrimSpace(l.Text) != "" {
			out = append(out, l)
		}
	}
	return out
}

func plainLines(s string) []Line {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	var out []Line
	for _, t := range strings.Split(s, "\n") {
		out = append(out, Line{Text: strings.TrimRightFunc(clean(t), unicode.IsSpace)})
	}
	return out
}

// clean drops the invisible characters mail clients pad text with and turns no-break spaces into
// spaces.
func clean(s string) string {
	return invisible.Replace(s)
}

var invisible = strings.NewReplacer("\u200b", "", "\u200c", "", "\u200d", "", "\u2060", "", "\ufeff", "", "\u034f", "",
	"\u00ad", "", "\u00a0", " ", "\u202f", " ", "\u2007", " ")

// htmlCtx is where the walk is: the region and client of the innermost marker, and the depth.
type htmlCtx struct {
	region string
	client string
	depth  int
}

// htmlLines renders an HTML body as lines, each carrying the region its marker gave it.
func htmlLines(src string) []Line {
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return nil
	}
	var out []Line
	var cur strings.Builder
	var curCtx htmlCtx
	curSet := false
	// after is set by a marker whose following siblings are quoted too (Outlook's divRplyFwdMsg,
	// Thunderbird's moz-cite-prefix): everything later in the document is that region.
	var after *htmlCtx
	flush := func() {
		t := strings.TrimSpace(collapse(cur.String()))
		out = append(out, Line{Text: t, Region: curCtx.region, Depth: curCtx.depth, Client: curCtx.client})
		cur.Reset()
		curSet = false
	}
	newline := func() {
		if cur.Len() > 0 || len(out) == 0 || out[len(out)-1].Text != "" {
			flush()
		}
	}
	var walk func(n *html.Node, ctx htmlCtx)
	walk = func(n *html.Node, ctx htmlCtx) {
		if after != nil && ctx.region != RegionQuote && ctx.region != RegionForward {
			ctx = *after
		}
		switch n.Type {
		case html.TextNode:
			t := clean(n.Data)
			if strings.TrimSpace(t) == "" {
				if cur.Len() > 0 {
					cur.WriteByte(' ')
				}
				return
			}
			if !curSet {
				curCtx, curSet = ctx, true
			}
			cur.WriteString(t)
			return
		case html.ElementNode:
			switch n.DataAtom {
			case atom.Script, atom.Style, atom.Head, atom.Title, atom.Img, atom.Noscript, atom.Svg, atom.Object, atom.Template:
				return
			case atom.Br:
				flush()
				return
			}
			if hiddenNode(n) {
				return
			}
			next, following := markerCtx(n, ctx)
			if following {
				a := next
				defer func() { after = &a }()
			}
			ctx = next
		}
		block := n.Type == html.ElementNode && blockAtom(n.DataAtom)
		if block {
			newline()
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, ctx)
		}
		if block {
			newline()
		}
	}
	walk(doc, htmlCtx{})
	if cur.Len() > 0 {
		flush()
	}
	return out
}

func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

var (
	forwardText  = regexp.MustCompile(`(?i)(-{3,}\s*(forwarded message|original message|weitergeleitete nachricht|preposlan[áa] spr[áa]va|přeposlan[áa] zpr[áa]va|message transf[ée]r[ée]|mensaje reenviado|messaggio inoltrato|doorgestuurd bericht|wiadomo[śs][ćc] przekazana)|begin forwarded message|anfang der weitergeleiteten nachricht|za[čc][áa]tek p[řr]eposlan[ée] zpr[áa]vy|za[čc]iatok preposlanej spr[áa]vy)`)
	hiddenStyle  = regexp.MustCompile(`(?i)(display\s*:\s*none|visibility\s*:\s*hidden|mso-hide\s*:\s*all)`)
	outlookStyle = regexp.MustCompile(`(?i)border-top\s*:\s*solid`)
)

func hiddenNode(n *html.Node) bool {
	if _, ok := attrOK(n, "hidden"); ok {
		return true
	}
	return hiddenStyle.MatchString(attr(n, "style")) || strings.EqualFold(attr(n, "aria-hidden"), "true")
}

func attrOK(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val, true
		}
	}
	return "", false
}

// markerCtx is the context inside n: a quote, forward or signature container of a known mail
// client starts its region. following is true when the container's later siblings belong to it.
func markerCtx(n *html.Node, ctx htmlCtx) (htmlCtx, bool) {
	if ctx.region == RegionQuote || ctx.region == RegionForward {
		// Inside history only the depth changes.
		if n.DataAtom == atom.Blockquote {
			ctx.depth++
		}
		return ctx, false
	}
	id := strings.ToLower(attr(n, "id"))
	quote := func(client string, following bool) (htmlCtx, bool) {
		kind := RegionQuote
		if forwardText.MatchString(head(n, 400)) {
			kind = RegionForward
		}
		return htmlCtx{region: kind, client: client, depth: ctx.depth + 1}, following
	}
	switch {
	case hasClass(n, "gmail_quote") || hasClass(n, "gmail_quote_container"):
		return quote(ClientGmail, false)
	case hasClass(n, "moz-cite-prefix"):
		return quote(ClientThunderbird, true)
	case hasClass(n, "moz-forward-container"):
		return htmlCtx{region: RegionForward, client: ClientThunderbird, depth: ctx.depth + 1}, false
	case hasClass(n, "yahoo_quoted") || strings.HasPrefix(id, "yahoo_quoted"):
		return quote(ClientYahoo, false)
	case id == "divrplyfwdmsg" || id == "appendonsend":
		return quote(ClientOutlook, true)
	case n.DataAtom == atom.Div && outlookStyle.MatchString(attr(n, "style")) && outlookHeader.MatchString(head(n, 40)):
		// Outlook desktop's reply header: a top-bordered div holding From:, Sent:, To:, Subject:.
		return quote(ClientOutlook, true)
	case n.DataAtom == atom.Blockquote && strings.EqualFold(attr(n, "type"), "cite"):
		client := ClientApple
		if ctx.client == ClientThunderbird {
			client = ClientThunderbird
		}
		return quote(client, false)
	case n.DataAtom == atom.Blockquote:
		return quote(ctx.client, false)
	case hasClass(n, "gmail_signature") || attr(n, "data-smartmail") == "gmail_signature":
		return htmlCtx{region: RegionSignature, client: ClientGmail}, false
	case hasClass(n, "moz-signature"):
		return htmlCtx{region: RegionSignature, client: ClientThunderbird}, false
	case id == "signature" || id == "applemailsignature":
		client := ClientOutlook
		if id == "applemailsignature" {
			client = ClientApple
		}
		return htmlCtx{region: RegionSignature, client: client}, false
	case id == "ms-outlook-mobile-signature" || strings.Contains(id, "ymail_android_signature") || hasClass(n, "ymail_android_signature") ||
		id == "ios_signature" || id == "android_signature":
		client := ClientOutlook
		if strings.Contains(id, "ymail") || hasClass(n, "ymail_android_signature") {
			client = ClientYahoo
		}
		return htmlCtx{region: RegionMobile, client: client}, false
	}
	return ctx, false
}

// head is the start of a node's visible text, up to max bytes.
func head(n *html.Node, max int) string {
	var b strings.Builder
	var walk func(*html.Node) bool
	walk = func(n *html.Node) bool {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteByte(' ')
			return b.Len() >= max
		}
		if n.Type == html.ElementNode && (n.DataAtom == atom.Script || n.DataAtom == atom.Style) {
			return false
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	walk(n)
	return strings.TrimSpace(collapse(clean(b.String())))
}

func blockAtom(a atom.Atom) bool {
	switch a {
	case atom.P, atom.Div, atom.Li, atom.Ul, atom.Ol, atom.Tr, atom.Td, atom.Th, atom.Table, atom.H1, atom.H2, atom.H3,
		atom.H4, atom.H5, atom.H6, atom.Pre, atom.Hr, atom.Section, atom.Article, atom.Header, atom.Footer, atom.Blockquote,
		atom.Address, atom.Dl, atom.Dt, atom.Dd:
		return true
	}
	return false
}

// Text rules work on lines and apply to plain text and HTML alike: '>' quoting, the localised
// "On … wrote:" lines, Outlook's From:/Sent: header block, and forward and original-message
// separators.
var (
	// attribution lines, localised. Each must end the (joined) line.
	attributionRes = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^(on|am|le|el|il|op|em|dne|dňa|v|w|den|på|el día)\b.{4,300}\b(wrote|schrieb|a écrit|escribió|ha scritto|schreef|escreveu|napísal\(a\)|napísal|napísala|napsal\(a\)|napsal|napsala|napisał\(a\)|napisał|napisała|skrev)\s*:$`),
		// Gmail in Slovak and Czech starts with the date: "ut 12. 3. 2024 o 10:15 Bob <bob@…> napísal(a):".
		regexp.MustCompile(`(?i)^.{0,120}\d.{0,200}(<[^>]+@[^>]+>|\S+@\S+).{0,40}\b(wrote|schrieb|napísal\(a\)|napísal|napísala|napsal\(a\)|napsal|napsala|a écrit|escribió|ha scritto|schreef|escreveu|napisał\(a\)|napisał|skrev)\s*:$`),
		// German and Dutch put the name after the verb: "Am 2. März 2026 schrieb Bob <bob@…>:".
		regexp.MustCompile(`(?i)^(am|op|on|le)\b.{0,200}\d.{0,200}\b(schrieb|schreef|wrote)\b.{1,160}:$`),
		// "Bob <bob@example.com> wrote:" and "Bob wrote:" with an address.
		regexp.MustCompile(`(?i)^.{1,120}(<[^>]+@[^>]+>|\[mailto:[^\]]+\]).{0,20}\b(wrote|schrieb|napísal\(a\)|napísal|napsal\(a\)|napsal|a écrit|escribió)\s*:$`),
	}
	originalRe  = regexp.MustCompile(`(?i)^\s*-{2,}\s*(original message|ursprüngliche nachricht|pôvodná správa|původní zpráva|message d'origine|mensaje original|messaggio originale|oorspronkelijk bericht)\s*-{2,}\s*$`)
	separatorRe = regexp.MustCompile(`^\s*_{20,}\s*$`)
	// The first line of Outlook's header block, and the lines that must follow it.
	outlookHeader  = regexp.MustCompile(`(?i)^\s*\*?(from|von|od|de|van|da|från|fra|feladó|от)\s*:\*?\s*\S`)
	outlookSentTo  = regexp.MustCompile(`(?i)^\s*\*?(sent|date|gesendet|datum|odoslané|odesláno|odoslan[éa]|envoyé|enviado|verzonden|inviato|data|skickat|sendt|küldve|to|an|komu|à|para|aan|a|till|til|címzett|subject|betreff|predmet|předmět|objet|asunto|onderwerp|oggetto|ämne|emne|tárgy)\s*:`)
	outlookSubject = regexp.MustCompile(`(?i)^\s*\*?(subject|betreff|predmet|předmět|objet|asunto|onderwerp|oggetto|ämne|emne|tárgy|sent|date|gesendet|odoslané|odesláno|envoyé|enviado|verzonden|inviato|datum)\s*:`)
)

// textRules applies the text-level markers to the lines that are still new text.
func textRules(lines []Line, forwardSubj bool) []Line {
	// '>' quoting first: it is per line.
	for i := range lines {
		if !lines[i].IsNew() {
			continue
		}
		t := lines[i].Text
		depth := 0
		for {
			s := strings.TrimLeft(t, " ")
			if !strings.HasPrefix(s, ">") {
				break
			}
			depth++
			t = strings.TrimPrefix(s, ">")
		}
		if depth > 0 {
			lines[i] = Line{Text: strings.TrimSpace(t), Region: RegionQuote, Depth: depth, Client: ClientPlain}
		}
	}
	hasQuoted := func(from int) bool {
		for j := from; j < len(lines) && j < from+4; j++ {
			if lines[j].Region == RegionQuote && lines[j].Client == ClientPlain {
				return true
			}
			if strings.TrimSpace(lines[j].Text) != "" && lines[j].IsNew() {
				return false
			}
		}
		return false
	}
	markRest := func(from int, region, client string) {
		for j := from; j < len(lines); j++ {
			if lines[j].IsNew() {
				d := lines[j].Depth
				if d == 0 {
					d = 1
				}
				lines[j] = Line{Text: lines[j].Text, Region: region, Depth: d, Client: client}
			}
		}
	}
	for i := 0; i < len(lines); i++ {
		if !lines[i].IsNew() {
			continue
		}
		t := strings.TrimSpace(lines[i].Text)
		if t == "" {
			continue
		}
		switch {
		case forwardText.MatchString(t) && !originalRe.MatchString(t) && len(t) < 80:
			markRest(i, RegionForward, clientOf(lines[i].Client, ""))
			return lines
		case originalRe.MatchString(t):
			kind := RegionQuote
			if forwardSubj {
				kind = RegionForward
			}
			markRest(i, kind, clientOf(lines[i].Client, ClientOutlook))
			return lines
		case isOutlookHeader(lines, i):
			start := i
			if j := prevNonEmpty(lines, i); j >= 0 && separatorRe.MatchString(lines[j].Text) {
				start = j
			}
			kind := RegionQuote
			if forwardSubj {
				kind = RegionForward
			}
			markRest(start, kind, clientOf(lines[i].Client, ClientOutlook))
			return lines
		}
		if shortAttribution.MatchString(t) && hasQuoted(i+1) {
			// "Bob wrote:" over '>' lines.
			lines[i] = Line{Text: lines[i].Text, Region: RegionQuote, Depth: 1, Client: ClientPlain}
			continue
		}
		if n := attributionAt(lines, i); n > 0 {
			if hasQuoted(i + n) {
				// Bottom-posted or inline replies: the attribution belongs to the '>' lines
				// under it, and text after them is new again.
				for j := i; j < i+n; j++ {
					lines[j] = Line{Text: lines[j].Text, Region: RegionQuote, Depth: 1, Client: ClientPlain}
				}
				i += n - 1
				continue
			}
			markRest(i, RegionQuote, clientOf(lines[i].Client, ClientPlain))
			return lines
		}
	}
	return lines
}

func clientOf(c, fallback string) string {
	if c != "" {
		return c
	}
	return fallback
}

func prevNonEmpty(lines []Line, i int) int {
	for j := i - 1; j >= 0; j-- {
		if strings.TrimSpace(lines[j].Text) != "" {
			return j
		}
	}
	return -1
}

// isOutlookHeader reports an Outlook header block at line i: From:, then within the next lines a
// Sent: or Date: and a To: or Subject:. A single line holding all of them counts too (Outlook's
// HTML often puts the block in one paragraph).
func isOutlookHeader(lines []Line, i int) bool {
	t := lines[i].Text
	if !outlookHeader.MatchString(t) {
		return false
	}
	if inline := outlookInline.FindAllStringIndex(t, -1); len(inline) >= 2 {
		return true
	}
	seen := 0
	subject := false
	for j, n := i+1, 0; j < len(lines) && n < 7; j++ {
		s := strings.TrimSpace(lines[j].Text)
		if s == "" {
			continue
		}
		n++
		if outlookSentTo.MatchString(s) {
			seen++
			if outlookSubject.MatchString(s) {
				subject = true
			}
		}
	}
	return seen >= 2 && subject
}

var shortAttribution = regexp.MustCompile(`(?i)^.{1,80}\b(wrote|schrieb|napísal\(a\)|napísal|napsal\(a\)|napsal|a écrit|escribió|ha scritto|schreef|escreveu|napisał)\s*:$`)

var outlookInline = regexp.MustCompile(`(?i)\b(sent|date|gesendet|odoslané|odesláno|envoyé|enviado|to|an|komu|subject|betreff|predmet|předmět)\s*:`)

// attributionAt reports an attribution line starting at line i, joined with up to two following
// lines (clients wrap long ones), and how many lines it takes.
func attributionAt(lines []Line, i int) int {
	joined := ""
	for n := 0; n < 3 && i+n < len(lines); n++ {
		t := strings.TrimSpace(lines[i+n].Text)
		if t == "" || !lines[i+n].IsNew() {
			break
		}
		if joined != "" {
			joined += " "
		}
		joined += t
		if len(joined) > 400 {
			return 0
		}
		if strings.HasSuffix(joined, ":") {
			for _, re := range attributionRes {
				if re.MatchString(joined) {
					return n + 1
				}
			}
			return 0
		}
	}
	return 0
}

// blocks groups the quoted and forwarded lines into blocks, each with its attribution.
func blocks(lines []Line) []Block {
	var out []Block
	var cur *Block
	var text []string
	finish := func() {
		if cur != nil {
			cur.Text = strings.TrimSpace(strings.Join(text, "\n"))
			out = append(out, *cur)
		}
		cur, text = nil, nil
	}
	for _, l := range lines {
		if l.IsNew() {
			if strings.TrimSpace(l.Text) != "" {
				finish()
			}
			continue
		}
		if cur == nil || cur.Kind != l.Region || (l.Depth < cur.Depth) {
			finish()
			cur = &Block{Kind: l.Region, Client: l.Client, Depth: l.Depth}
		}
		if len(text) == 0 && cur.Attribution == "" && strings.HasSuffix(strings.TrimSpace(l.Text), ":") && len(l.Text) < 300 {
			cur.Attribution = strings.TrimSpace(l.Text)
			continue
		}
		text = append(text, l.Text)
	}
	finish()
	return out
}
