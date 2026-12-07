// Package gmailtest is a local, scripted stand-in for Gmail's IMAP server, for tests only. Tests never
// talk to a real account.
package gmailtest

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// IMAP is a fake Gmail IMAP server: one All Mail mailbox, the X-GM-* fetch items, UID SEARCH,
// UID STORE and IDLE.
type IMAP struct {
	t        *testing.T
	ln       net.Listener
	user     string
	pass     string
	mu       sync.Mutex
	msgs     []*Msg
	nextUID  uint32
	validity uint32
	conns    map[*fakeConn]bool
	stores   []string
	logins   int
	moved    []string
	drafts   []*Msg
	// dropNextAppend loses the next appended draft (deleted at once by another client);
	// blindSearches makes that many header searches find nothing.
	dropNextAppend bool
	blindSearches  int
	partFetches    int
	// omitBody leaves out that many whole-message and header sections of a UID's fetches, as a
	// server that answers a FETCH without the literal asked for.
	omitBody   map[uint32]int
	fetchItems []string
	stalled    bool
	// Idling receives a value each time a client starts IDLE.
	Idling chan struct{}
	// NoIdle makes it a server without IMAP IDLE, which the client polls instead. Set it before
	// the client connects.
	NoIdle bool

	// outlook makes it Outlook's IMAP (email.md, Outlook): XOAUTH2 instead of LOGIN, no X-GM-*
	// items, folders named as Outlook names them, and a Sent Items folder of its own.
	outlook bool
	token   string
	sent    []*Msg
	auths   []string
	// searches are the lookback searches received.
	searches []string

	// generic makes it a plain IMAP server (no X-GM-*): INBOX, Sent, Junk and Archive. SpecialUse
	// marks Junk and Archive with their RFC 6154 attributes; NoMove leaves out the MOVE extension
	// and UIDPlus adds UIDPLUS. Set them before the client connects.
	generic    bool
	SpecialUse bool
	NoMove     bool
	UIDPlus    bool
	// folders hold the messages moved or copied out of the followed mailbox, by mailbox name.
	folders  map[string]*[]*Msg
	expunges []string
	// stallNew makes new connections hang without a greeting, as an unreachable server.
	stallNew bool
}

// Msg is one message in All Mail.
type Msg struct {
	UID           uint32
	ThrID         uint64
	GmID          uint64
	Labels        []string
	Flags         []string
	Raw           []byte
	Date          time.Time
	BodyStructure string
}

type fakeConn struct {
	f      *IMAP
	c      net.Conn
	r      *bufio.Reader
	wmu    sync.Mutex
	idling bool
	// inDrafts is set while the Drafts mailbox is selected, inSent while Outlook's Sent Items is;
	// lits are the current command's literals.
	inDrafts bool
	inSent   bool
	lits     []string
	// told is how many messages the client was last told the selected mailbox has; missed holds the
	// untagged responses (EXPUNGE, FETCH) it was not sent because it was not idling. A real server
	// sends them with its next response; this one does when IDLE starts. Guarded by f.mu.
	told    int
	missed  []string
	inInbox bool
	// folder is the selected mailbox when it is one of the moved-to folders.
	folder string
}

// box is the selected mailbox's message list.
func (c *fakeConn) box() *[]*Msg {
	if c.folder != "" {
		return c.f.folderBox(c.folder)
	}
	if c.inDrafts {
		return &c.f.drafts
	}
	if c.inSent {
		return &c.f.sent
	}
	return &c.f.msgs
}

// arg resolves a token that stands for a literal.
func (c *fakeConn) arg(tok string) string {
	if strings.HasPrefix(tok, "\x00LIT") {
		if n, err := strconv.Atoi(strings.Trim(tok[len("\x00LIT"):], "\x00")); err == nil && n < len(c.lits) {
			return c.lits[n]
		}
	}
	return tok
}

// New starts a server that accepts one user and password.
func New(t *testing.T, user, pass string) *IMAP {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return newIMAP(t, ln, user, pass)
}

func NewTLS(t *testing.T, user, pass string, config *tls.Config) *IMAP {
	ln, err := tls.Listen("tcp", "127.0.0.1:0", config)
	if err != nil {
		t.Fatal(err)
	}
	return newIMAP(t, ln, user, pass)
}

func (f *IMAP) RenumberInbox(validity uint32, firstUID uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.validity = validity
	f.nextUID = firstUID
	for _, m := range f.msgs {
		m.UID = f.nextUID
		f.nextUID++
	}
}

func newIMAP(t *testing.T, ln net.Listener, user, pass string) *IMAP {
	f := &IMAP{t: t, ln: ln, user: user, pass: pass, nextUID: 100, validity: 7, conns: map[*fakeConn]bool{},
		Idling: make(chan struct{}, 16)}
	// The Spam and Junk folders exist from the start, so selecting one never shows the Inbox.
	for _, name := range []string{"[Gmail]/Spam", "Junk Email", "Junk"} {
		f.folderBox(name)
	}
	go f.serve()
	t.Cleanup(func() {
		_ = ln.Close()
		f.mu.Lock()
		for c := range f.conns {
			_ = c.c.Close()
		}
		f.mu.Unlock()
	})
	return f
}

// folderBox is one moved-to folder's list; INBOX (or Gmail's All Mail) is the followed mailbox.
// Callers hold f.mu.
func (f *IMAP) folderBox(name string) *[]*Msg {
	if strings.EqualFold(name, "INBOX") || name == "[Gmail]/All Mail" {
		return &f.msgs
	}
	if f.folders == nil {
		f.folders = map[string]*[]*Msg{}
	}
	if f.folders[name] == nil {
		f.folders[name] = &[]*Msg{}
	}
	return f.folders[name]
}

// NewGeneric starts a fake plain IMAP server over TLS (no Gmail extensions).
func NewGeneric(t *testing.T, user, pass string, config *tls.Config) *IMAP {
	f := NewTLS(t, user, pass, config)
	f.mu.Lock()
	f.generic = true
	f.mu.Unlock()
	return f
}

// Folder returns a copy of a moved-to folder's messages.
func (f *IMAP) Folder(name string) []Msg {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []Msg{}
	for _, m := range *f.folderBox(name) {
		out = append(out, *m)
	}
	return out
}

// Expunges lists the EXPUNGE and UID EXPUNGE commands received.
func (f *IMAP) Expunges() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.expunges...)
}

// NewOutlook starts a fake Outlook server that accepts XOAUTH2 for one user with token.
func NewOutlook(t *testing.T, user, token string) *IMAP {
	f := New(t, user, "")
	f.mu.Lock()
	f.outlook, f.token = true, token
	f.mu.Unlock()
	return f
}

// SetToken changes the access token the server accepts, as when the old one expires.
func (f *IMAP) SetToken(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.token = token
}

// Auths lists the tokens of every AUTHENTICATE XOAUTH2, accepted or not.
func (f *IMAP) Auths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auths...)
}

// AddSent puts a message in Outlook's Sent Items.
func (f *IMAP) AddSent(m *Msg) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	m.UID = f.nextUID
	f.nextUID += 3
	if m.Date.IsZero() {
		m.Date = time.Now()
	}
	f.sent = append(f.sent, m)
	return m.UID
}

// Sent returns a copy of Outlook's Sent Items.
func (f *IMAP) Sent() []Msg {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Msg, 0, len(f.sent))
	for _, m := range f.sent {
		out = append(out, *m)
	}
	return out
}

// Inbox returns a copy of the Inbox (All Mail for Gmail).
func (f *IMAP) Inbox() []Msg {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Msg, 0, len(f.msgs))
	for _, m := range f.msgs {
		out = append(out, *m)
	}
	return out
}

// xoauth2 checks one XOAUTH2 initial response.
func (c *fakeConn) xoauth2(b64 string) bool {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return false
	}
	var user, tok string
	for _, part := range strings.Split(string(raw), "\x01") {
		if v, ok := strings.CutPrefix(part, "user="); ok {
			user = v
		} else if v, ok := strings.CutPrefix(part, "auth=Bearer "); ok {
			tok = v
		}
	}
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	c.f.auths = append(c.f.auths, tok)
	return user == c.f.user && tok != "" && tok == c.f.token
}

func (f *IMAP) capabilities() string {
	caps := "IMAP4rev1 IDLE MOVE X-GM-EXT-1"
	if f.generic {
		caps = "IMAP4rev1 IDLE"
		if !f.NoMove {
			caps += " MOVE"
		}
		if f.UIDPlus {
			caps += " UIDPLUS"
		}
		if f.SpecialUse {
			caps += " SPECIAL-USE"
		}
	}
	if f.outlook {
		caps = "IMAP4rev1 IDLE MOVE UIDPLUS AUTH=XOAUTH2 SASL-IR"
	}
	if f.NoIdle {
		caps = strings.Replace(caps, " IDLE", "", 1)
	}
	return caps
}

// Addr is the server's host:port.
func (f *IMAP) Addr() string { return f.ln.Addr().String() }

func (f *IMAP) serve() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		fc := &fakeConn{f: f, c: c, r: bufio.NewReader(c)}
		f.mu.Lock()
		f.conns[fc] = true
		f.mu.Unlock()
		go fc.run()
	}
}

// Add appends a message, assigns its UID and tells idling clients about it.
func (f *IMAP) Add(m *Msg) uint32 {
	f.mu.Lock()
	m.UID = f.nextUID
	f.nextUID += 3 // UIDs in All Mail are sparse
	if m.GmID == 0 {
		m.GmID = 9000 + uint64(m.UID)
	}
	if m.Date.IsZero() {
		m.Date = time.Now()
	}
	f.msgs = append(f.msgs, m)
	n := len(f.msgs)
	var idlers []*fakeConn
	for c := range f.conns {
		if c.idling {
			idlers = append(idlers, c)
		}
	}
	f.mu.Unlock()
	for _, c := range idlers {
		f.mu.Lock()
		c.told = n
		f.mu.Unlock()
		c.write(fmt.Sprintf("* %d EXISTS\r\n", n))
	}
	return m.UID
}

// SetFlags changes a message's flags as another client would, and tells idling clients.
func (f *IMAP) SetFlags(uid uint32, flags ...string) {
	f.mu.Lock()
	seq := 0
	for i, m := range f.msgs {
		if m.UID == uid {
			m.Flags = flags
			seq = i + 1
		}
	}
	line := fmt.Sprintf("* %d FETCH (FLAGS (%s))\r\n", seq, strings.Join(flags, " "))
	var idlers []*fakeConn
	for c := range f.conns {
		if seq == 0 || !c.inInbox {
			continue
		}
		if c.idling {
			idlers = append(idlers, c)
		} else {
			c.missed = append(c.missed, line)
		}
	}
	f.mu.Unlock()
	for _, c := range idlers {
		c.write(line)
	}
}

// FlagsOf returns a message's flags.
func (f *IMAP) FlagsOf(uid uint32) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.msgs {
		if m.UID == uid {
			return append([]string(nil), m.Flags...)
		}
	}
	return nil
}

func (c *fakeConn) write(s string) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, _ = io.WriteString(c.c, s)
}

var literalRe = regexp.MustCompile(`\{(\d+)\+?\}$`)

// readCommand reads one command line, following literals.
func (c *fakeConn) readCommand() (string, error) {
	var b strings.Builder
	c.lits = nil
	for {
		line, err := c.r.ReadString('\n')
		if err != nil {
			return "", err
		}
		line = strings.TrimRight(line, "\r\n")
		m := literalRe.FindStringSubmatch(line)
		if m == nil {
			b.WriteString(line)
			return b.String(), nil
		}
		n, _ := strconv.Atoi(m[1])
		b.WriteString(line[:len(line)-len(m[0])])
		if !strings.HasSuffix(m[0], "+}") {
			c.write("+ go ahead\r\n")
		}
		buf := make([]byte, n)
		if _, err = io.ReadFull(c.r, buf); err != nil {
			return "", err
		}
		b.WriteString(fmt.Sprintf("\x00LIT%d\x00", len(c.lits)))
		c.lits = append(c.lits, string(buf))
	}
}

// tokens splits command arguments: quoted strings, parenthesized lists and atoms (which may hold
// a bracketed section with spaces).
func tokens(s string) []string {
	var out []string
	i := 0
	for i < len(s) {
		switch {
		case s[i] == ' ':
			i++
		case s[i] == '"':
			j := i + 1
			var b strings.Builder
			for j < len(s) && s[j] != '"' {
				if s[j] == '\\' && j+1 < len(s) {
					j++
				}
				b.WriteByte(s[j])
				j++
			}
			out = append(out, b.String())
			i = j + 1
		case s[i] == '(':
			depth, j := 0, i
			for ; j < len(s); j++ {
				if s[j] == '(' {
					depth++
				} else if s[j] == ')' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			out = append(out, s[i:min(j+1, len(s))])
			i = j + 1
		default:
			j, bracket := i, 0
			for ; j < len(s); j++ {
				if s[j] == '[' {
					bracket++
				} else if s[j] == ']' {
					bracket--
				} else if s[j] == ' ' && bracket == 0 {
					break
				}
			}
			out = append(out, s[i:j])
			i = j
		}
	}
	return out
}

func (c *fakeConn) run() {
	defer func() {
		c.f.mu.Lock()
		delete(c.f.conns, c)
		c.f.mu.Unlock()
		_ = c.c.Close()
	}()
	c.f.mu.Lock()
	caps := c.f.capabilities()
	outlook := c.f.outlook
	c.f.mu.Unlock()
	c.f.mu.Lock()
	hang := c.f.stallNew
	c.f.mu.Unlock()
	if hang {
		_, _ = io.Copy(io.Discard, c.r)
		return
	}
	c.write("* OK [CAPABILITY " + caps + "] fake server ready\r\n")
	selected := false
	for {
		line, err := c.readCommand()
		if err != nil {
			return
		}
		tok := tokens(line)
		if len(tok) < 2 {
			continue
		}
		tag, cmd, args := tok[0], strings.ToUpper(tok[1]), tok[2:]
		uid := false
		if cmd == "UID" && len(args) > 0 {
			uid, cmd, args = true, strings.ToUpper(args[0]), args[1:]
		}
		switch cmd {
		case "CAPABILITY":
			c.write("* CAPABILITY " + caps + "\r\n" + tag + " OK done\r\n")
		case "AUTHENTICATE":
			if !outlook || len(args) == 0 || !strings.EqualFold(args[0], "XOAUTH2") {
				c.write(tag + " NO unsupported mechanism\r\n")
				continue
			}
			resp := ""
			if len(args) > 1 {
				resp = args[1]
			} else {
				c.write("+ \r\n")
				line, err := c.r.ReadString('\n')
				if err != nil {
					return
				}
				resp = line
			}
			if c.xoauth2(resp) {
				c.write(tag + " OK AUTHENTICATE completed.\r\n")
				continue
			}
			// Outlook sends an error challenge, then NO once the client answers it.
			c.write("+ eyJzdGF0dXMiOiI0MDEiLCJzY2hlbWVzIjoiQmVhcmVyIiwic2NvcGUiOiIifQ==\r\n")
			if _, err := c.r.ReadString('\n'); err != nil {
				return
			}
			c.write(tag + " NO AUTHENTICATE failed.\r\n")
		case "LOGIN":
			c.f.mu.Lock()
			c.f.logins++
			ok := !c.f.outlook && len(args) == 2 && c.arg(args[0]) == c.f.user && c.arg(args[1]) == c.f.pass
			c.f.mu.Unlock()
			if ok {
				c.write(tag + " OK [CAPABILITY " + c.f.capabilities() + "] logged in\r\n")
			} else {
				c.write(tag + " NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)\r\n")
			}
		case "LIST":
			if outlook {
				c.write("* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n* LIST (\\HasNoChildren \\Sent) \"/\" \"Sent Items\"\r\n" +
					"* LIST (\\HasNoChildren \\Trash) \"/\" \"Deleted Items\"\r\n* LIST (\\HasNoChildren \\Junk) \"/\" \"Junk Email\"\r\n" +
					"* LIST (\\HasNoChildren \\Archive) \"/\" \"Archive\"\r\n* LIST (\\HasNoChildren \\Drafts) \"/\" \"Drafts\"\r\n" +
					"* LIST (\\HasNoChildren) \"/\" \"Projects\"\r\n" + tag + " OK LIST completed.\r\n")
				continue
			}
			if c.f.generic {
				junk, archive, sent := "", "", ""
				if c.f.SpecialUse {
					junk, archive, sent = ` \Junk`, ` \Archive`, ` \Sent`
				}
				c.write("* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n* LIST (\\HasNoChildren" + sent + ") \"/\" \"Sent\"\r\n" +
					"* LIST (\\HasNoChildren" + junk + ") \"/\" \"Junk\"\r\n* LIST (\\HasNoChildren" + archive + ") \"/\" \"Archive\"\r\n" +
					tag + " OK listed\r\n")
				continue
			}
			c.write("* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n* LIST (\\HasChildren \\Noselect) \"/\" \"[Gmail]\"\r\n" +
				"* LIST (\\All \\HasNoChildren) \"/\" \"[Gmail]/All Mail\"\r\n* LIST (\\Trash \\HasNoChildren) \"/\" \"[Gmail]/Trash\"\r\n" +
				"* LIST (\\Junk \\HasNoChildren) \"/\" \"[Gmail]/Spam\"\r\n* LIST (\\Drafts \\HasNoChildren) \"/\" \"[Gmail]/Drafts\"\r\n* LIST (\\HasNoChildren) \"/\" \"Work\"\r\n" +
				"* LIST (\\HasNoChildren) \"/\" \"Family trips\"\r\n" + tag + " OK listed\r\n")
		case "SELECT", "EXAMINE":
			c.f.mu.Lock()
			c.inDrafts = len(args) > 0 && strings.Contains(args[0], "Drafts")
			c.inSent = c.f.outlook && len(args) > 0 && strings.Contains(c.arg(args[0]), "Sent Items")
			c.folder = ""
			if len(args) > 0 && !c.inDrafts && !c.inSent && c.f.folders[c.arg(args[0])] != nil {
				c.folder = c.arg(args[0])
			}
			n, v, next := len(*c.box()), c.f.validity, c.f.nextUID
			if c.folder != "" {
				v = 11
			}
			if c.inDrafts {
				v = 3
			}
			if c.inSent {
				v = 5
			}
			c.told = n
			c.missed = nil
			c.inInbox = !c.inDrafts && !c.inSent && c.folder == ""
			c.f.mu.Unlock()
			selected = true
			c.write(fmt.Sprintf("* FLAGS (\\Answered \\Flagged \\Draft \\Deleted \\Seen)\r\n* %d EXISTS\r\n* 0 RECENT\r\n* OK [UIDVALIDITY %d] ok\r\n* OK [UIDNEXT %d] ok\r\n%s OK [READ-WRITE] selected\r\n", n, v, next, tag))
		case "STATUS":
			// Only MESSAGES: Drafts and Outlook's Sent Items have their own lists, every other
			// folder shows All Mail (or the Inbox).
			name := ""
			if len(args) > 0 {
				name = c.arg(args[0])
			}
			c.f.mu.Lock()
			n := len(c.f.msgs)
			switch {
			case strings.Contains(name, "Drafts"):
				n = len(c.f.drafts)
			case c.f.outlook && strings.Contains(name, "Sent Items"):
				n = len(c.f.sent)
			}
			c.f.mu.Unlock()
			c.write(fmt.Sprintf("* STATUS %s (MESSAGES %d)\r\n%s OK status\r\n", strconv.Quote(name), n, tag))
		case "SEARCH":
			var since time.Time
			for k := 0; k+1 < len(args); k++ {
				if strings.EqualFold(args[k], "SINCE") {
					since, _ = time.Parse("2-Jan-2006", strings.Trim(args[k+1], `"`))
				}
			}
			// Gmail's X-GM-RAW: any quoted phrase of the query in the message (newer_than is ignored);
			// an OR of SUBJECT, BODY or HEADER terms: any of them.
			var anyOf []string
			for k := 0; k+1 < len(args); k++ {
				switch strings.ToUpper(args[k]) {
				case "X-GM-RAW":
					for _, p := range strings.Split(c.arg(args[k+1]), `"`)[1:] {
						if p = strings.TrimSpace(p); p != "" && p != "OR" && p != ")" {
							anyOf = append(anyOf, strings.ToLower(p))
						}
					}
				}
			}
			if len(anyOf) == 0 && strings.Contains(strings.ToUpper(line), " OR ") {
				toks := tokens(strings.NewReplacer("(", " ", ")", " ").Replace(line))
				for k := 0; k+1 < len(toks); k++ {
					switch strings.ToUpper(toks[k]) {
					case "SUBJECT", "BODY":
						anyOf = append(anyOf, strings.ToLower(c.arg(toks[k+1])))
					case "HEADER":
						if k+2 < len(toks) {
							anyOf = append(anyOf, strings.ToLower(c.arg(toks[k+2])))
						}
					}
				}
			}
			if len(anyOf) > 0 {
				var ids []string
				c.f.mu.Lock()
				for i, m := range *c.box() {
					if !since.IsZero() && m.Date.Before(since) {
						continue
					}
					low := strings.ToLower(string(m.Raw))
					hit := false
					for _, p := range anyOf {
						if strings.Contains(low, p) {
							hit = true
						}
					}
					if !hit {
						continue
					}
					if uid {
						ids = append(ids, strconv.FormatUint(uint64(m.UID), 10))
					} else {
						ids = append(ids, strconv.Itoa(i+1))
					}
				}
				c.f.mu.Unlock()
				c.f.searches = append(c.f.searches, line)
				c.write("* SEARCH " + strings.Join(ids, " ") + "\r\n" + tag + " OK searched\r\n")
				continue
			}
			var headerName, headerVal string
			for k := 0; k+2 < len(args); k++ {
				if strings.EqualFold(args[k], "HEADER") {
					headerName, headerVal = args[k+1], args[k+2]
				}
			}
			uidSet := ""
			for k := 0; k+1 < len(args); k++ {
				if strings.EqualFold(args[k], "UID") {
					uidSet = args[k+1]
				}
			}
			deleted := slices.ContainsFunc(args, func(a string) bool { return strings.EqualFold(a, "DELETED") })
			// Gmail's X-GM-THRID: every message of one thread.
			var thrid uint64
			for k := 0; k+1 < len(args); k++ {
				if strings.EqualFold(args[k], "X-GM-THRID") && !outlook {
					thrid, _ = strconv.ParseUint(args[k+1], 10, 64)
				}
			}
			c.f.mu.Lock()
			blind := headerName != "" && c.f.blindSearches > 0
			if blind {
				c.f.blindSearches--
			}
			var ids []string
			for i, m := range *c.box() {
				if blind {
					break
				}
				if !since.IsZero() && m.Date.Before(since) {
					continue
				}
				if thrid != 0 && m.ThrID != thrid {
					continue
				}
				if deleted && !slices.Contains(m.Flags, `\Deleted`) {
					continue
				}
				if uidSet != "" && !inSet(uidSet, m.UID, c.f.nextUID) {
					continue
				}
				if headerName != "" {
					h, _ := splitMessage(m.Raw)
					if !strings.Contains(headerValue(h, headerName), headerVal) {
						continue
					}
				}
				if uid {
					ids = append(ids, strconv.FormatUint(uint64(m.UID), 10))
				} else {
					ids = append(ids, strconv.Itoa(i+1))
				}
			}
			c.f.mu.Unlock()
			c.write("* SEARCH " + strings.Join(ids, " ") + "\r\n" + tag + " OK searched\r\n")
		case "FETCH":
			if !selected || len(args) < 2 {
				c.write(tag + " BAD fetch\r\n")
				continue
			}
			if outlook && strings.Contains(strings.ToUpper(strings.Join(args[1:], " ")), "X-GM-") {
				c.write(tag + " BAD Command Argument Error. 11\r\n")
				continue
			}
			c.fetch(uid, args[0], strings.Join(args[1:], " "))
			c.write(tag + " OK fetched\r\n")
		case "STORE":
			if len(args) < 3 {
				c.write(tag + " BAD store\r\n")
				continue
			}
			c.store(uid, args[0], strings.ToUpper(args[1]), strings.Join(args[2:], " "))
			c.write(tag + " OK stored\r\n")
		case "MOVE":
			if len(args) < 2 || (c.f.generic && c.f.NoMove) {
				c.write(tag + " BAD move\r\n")
				continue
			}
			idx := c.matching(uid, args[0])
			c.f.copyTo(c.box(), idx, c.arg(args[1]))
			for _, seq := range c.f.remove(c.box(), idx, args[1]) {
				c.write(fmt.Sprintf("* %d EXPUNGE\r\n", seq))
			}
			c.write(tag + " OK moved\r\n")
		case "COPY":
			if len(args) < 2 {
				c.write(tag + " BAD copy\r\n")
				continue
			}
			c.f.copyTo(c.box(), c.matching(uid, args[0]), c.arg(args[1]))
			c.write(tag + " OK copied\r\n")
		case "APPEND":
			// APPEND mailbox [(flags)] [date] literal
			if len(args) < 2 || !strings.Contains(args[0], "Drafts") {
				c.write(tag + " NO [TRYCREATE] only Drafts in this fake\r\n")
				continue
			}
			raw := []byte(c.arg(args[len(args)-1]))
			var flags []string
			if strings.HasPrefix(args[1], "(") {
				flags = strings.Fields(strings.Trim(args[1], "()"))
			}
			c.f.mu.Lock()
			drop := c.f.dropNextAppend
			c.f.dropNextAppend = false
			c.f.mu.Unlock()
			var newUID uint32
			if !drop {
				newUID = c.f.AddDraft(&Msg{Flags: flags, Labels: []string{`\Draft`}, Raw: raw})
			}
			c.write(fmt.Sprintf("%s OK [APPENDUID 3 %d] appended\r\n", tag, newUID))
		case "EXPUNGE":
			set := ""
			if uid {
				if !c.f.UIDPlus || len(args) == 0 {
					c.write(tag + " BAD UID EXPUNGE needs UIDPLUS\r\n")
					continue
				}
				set = args[0]
			}
			for _, seq := range c.f.expunge(c.box(), set) {
				c.write(fmt.Sprintf("* %d EXPUNGE\r\n", seq))
			}
			c.write(tag + " OK expunged\r\n")
		case "IDLE":
			c.f.mu.Lock()
			c.idling = true
			// A message that arrived while the client was not idling is reported now, as a real
			// server reports new messages with its next response.
			n, grew := len(*c.box()), false
			if n > c.told {
				c.told, grew = n, true
			}
			missed := c.missed
			c.missed = nil
			c.f.mu.Unlock()
			c.write("+ idling\r\n")
			for _, line := range missed {
				c.write(line)
			}
			if grew {
				c.write(fmt.Sprintf("* %d EXISTS\r\n", n))
			}
			select {
			case c.f.Idling <- struct{}{}:
			default:
			}
			done, err := c.r.ReadString('\n')
			c.f.mu.Lock()
			c.idling = false
			stalled := c.f.stalled
			c.f.mu.Unlock()
			if err != nil {
				return
			}
			if stalled {
				// A dead connection: nothing answers until the client gives up and closes it.
				_, _ = io.Copy(io.Discard, c.r)
				return
			}
			if strings.EqualFold(strings.TrimSpace(done), "DONE") {
				c.write(tag + " OK idle done\r\n")
			} else {
				c.write(tag + " BAD expected DONE\r\n")
			}
		case "NOOP":
			c.write(tag + " OK noop\r\n")
		case "LOGOUT":
			c.write("* BYE bye\r\n" + tag + " OK logout\r\n")
			return
		default:
			c.write(tag + " BAD unknown command " + cmd + "\r\n")
		}
	}
}

// inSet reports whether n is in an IMAP sequence set; star is the largest number.
func inSet(set string, n, star uint32) bool {
	for _, part := range strings.Split(set, ",") {
		lo, hi, isRange := strings.Cut(part, ":")
		parse := func(s string) uint32 {
			if s == "*" {
				return star
			}
			v, _ := strconv.ParseUint(s, 10, 32)
			return uint32(v)
		}
		a := parse(lo)
		b := a
		if isRange {
			b = parse(hi)
		}
		if a > b {
			a, b = b, a
		}
		if n >= a && n <= b {
			return true
		}
	}
	return false
}

func (c *fakeConn) matching(uid bool, set string) []int {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	var star uint32
	msgs := *c.box()
	if len(msgs) > 0 {
		star = uint32(len(msgs))
		if uid {
			star = msgs[len(msgs)-1].UID
		}
	}
	var out []int
	for i, m := range msgs {
		n := uint32(i + 1)
		if uid {
			n = m.UID
		}
		if inSet(set, n, star) {
			out = append(out, i)
		}
	}
	return out
}

func splitMessage(raw []byte) (header, body []byte) {
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		return raw[:i+4], raw[i+4:]
	}
	return raw, nil
}

var partialRe = regexp.MustCompile(`<(\d+)\.(\d+)>$`)

func (c *fakeConn) fetch(uid bool, set, items string) {
	items = strings.TrimSuffix(strings.TrimPrefix(items, "("), ")")
	names := tokens(items)
	c.f.mu.Lock()
	c.f.fetchItems = append(c.f.fetchItems, names...)
	c.f.mu.Unlock()
	for _, i := range c.matching(uid, set) {
		c.f.mu.Lock()
		m := *(*c.box())[i]
		c.f.mu.Unlock()
		var b strings.Builder
		fmt.Fprintf(&b, "* %d FETCH (", i+1)
		var parts []string
		if uid {
			parts = append(parts, fmt.Sprintf("UID %d", m.UID))
		}
		for _, name := range names {
			up := strings.ToUpper(name)
			switch {
			case up == "UID":
				if !uid {
					parts = append(parts, fmt.Sprintf("UID %d", m.UID))
				}
			case up == "FLAGS":
				parts = append(parts, "FLAGS ("+strings.Join(m.Flags, " ")+")")
			case up == "INTERNALDATE":
				parts = append(parts, `INTERNALDATE "`+m.Date.Format("02-Jan-2006 15:04:05 -0700")+`"`)
			case up == "RFC822.SIZE":
				parts = append(parts, fmt.Sprintf("RFC822.SIZE %d", len(m.Raw)))
			case up == "BODYSTRUCTURE" && m.BodyStructure != "":
				parts = append(parts, "BODYSTRUCTURE "+m.BodyStructure)
			case up == "X-GM-THRID":
				parts = append(parts, fmt.Sprintf("X-GM-THRID %d", m.ThrID))
			case up == "X-GM-MSGID":
				parts = append(parts, fmt.Sprintf("X-GM-MSGID %d", m.GmID))
			case up == "X-GM-LABELS":
				var ls []string
				for _, l := range m.Labels {
					ls = append(ls, strconv.Quote(l))
				}
				parts = append(parts, "X-GM-LABELS ("+strings.Join(ls, " ")+")")
			case strings.HasPrefix(up, "BODY.PEEK[") || strings.HasPrefix(up, "BODY["):
				section := up[strings.Index(up, "[")+1 : strings.Index(up, "]")]
				if section == "" || section == "HEADER" {
					c.f.mu.Lock()
					omit := c.f.omitBody[m.UID] > 0
					if omit {
						c.f.omitBody[m.UID]--
					}
					c.f.mu.Unlock()
					if omit {
						continue
					}
				}
				header, body := splitMessage(m.Raw)
				var data []byte
				respName := "BODY[" + section + "]"
				switch {
				case section == "":
					data = m.Raw
				case section == "HEADER":
					data = header
				case section == "TEXT":
					data = body
				case section != "" && section[0] >= '0' && section[0] <= '9':
					// A numbered part, or its MIME header.
					path, mimeOnly := strings.CutSuffix(section, ".MIME")
					h, b := partOf(m.Raw, path)
					data = b
					if mimeOnly {
						data = h
					}
					c.f.mu.Lock()
					c.f.partFetches++
					c.f.mu.Unlock()
				case strings.HasPrefix(section, "HEADER.FIELDS"):
					want := map[string]bool{}
					for _, f := range strings.Fields(strings.Trim(strings.TrimPrefix(section, "HEADER.FIELDS"), " ()")) {
						want[f] = true
					}
					keep := false
					for _, l := range strings.Split(string(header), "\r\n") {
						if l == "" {
							continue
						}
						if l[0] != ' ' && l[0] != '\t' {
							k, _, _ := strings.Cut(l, ":")
							keep = want[strings.ToUpper(strings.TrimSpace(k))]
						}
						if keep {
							data = append(data, []byte(l+"\r\n")...)
						}
					}
					data = append(data, '\r', '\n')
				}
				if pm := partialRe.FindStringSubmatch(up); pm != nil {
					off, _ := strconv.Atoi(pm[1])
					n, _ := strconv.Atoi(pm[2])
					data = data[min(off, len(data)):min(off+n, len(data))]
					respName += "<" + pm[1] + ">"
				}
				parts = append(parts, fmt.Sprintf("%s {%d}\r\n%s", respName, len(data), data))
			}
		}
		b.WriteString(strings.Join(parts, " "))
		b.WriteString(")\r\n")
		c.write(b.String())
	}
}

func (c *fakeConn) store(uid bool, set, op, values string) {
	idx := c.matching(uid, set)
	values = strings.TrimSpace(values)
	if strings.HasPrefix(values, "(") && strings.HasSuffix(values, ")") {
		values = values[1 : len(values)-1]
	}
	vals := tokens(values)
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	add := strings.HasPrefix(op, "+")
	labels := strings.Contains(op, "X-GM-LABELS")
	for _, i := range idx {
		m := (*c.box())[i]
		list := &m.Flags
		if labels {
			list = &m.Labels
		}
		for _, v := range vals {
			if add && !slices.Contains(*list, v) {
				*list = append(*list, v)
			} else if !add {
				*list = slices.DeleteFunc(*list, func(x string) bool { return x == v })
			}
		}
		c.f.stores = append(c.f.stores, fmt.Sprintf("%d %s %s", m.UID, op, strings.Join(vals, " ")))
	}
}

// remove takes messages out of All Mail (moved to dest) and returns their sequence numbers, highest
// first, as EXPUNGE responses must be sent.
func (f *IMAP) remove(box *[]*Msg, idx []int, dest string) []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	var seqs []int
	for k := len(idx) - 1; k >= 0; k-- {
		i := idx[k]
		f.moved = append(f.moved, fmt.Sprintf("%d %s", (*box)[i].UID, dest))
		*box = append((*box)[:i], (*box)[i+1:]...)
		seqs = append(seqs, i+1)
	}
	return seqs
}

// Expunge deletes a message as another client would, and tells idling clients.
func (f *IMAP) Expunge(uid uint32) {
	f.mu.Lock()
	seq := 0
	for i, m := range f.msgs {
		if m.UID == uid {
			seq = i + 1
			f.msgs = append(f.msgs[:i], f.msgs[i+1:]...)
			break
		}
	}
	var idlers []*fakeConn
	for c := range f.conns {
		if seq == 0 || !c.inInbox {
			continue
		}
		if c.told > 0 {
			c.told--
		}
		if c.idling {
			idlers = append(idlers, c)
		} else {
			c.missed = append(c.missed, fmt.Sprintf("* %d EXPUNGE\r\n", seq))
		}
	}
	f.mu.Unlock()
	for _, c := range idlers {
		c.write(fmt.Sprintf("* %d EXPUNGE\r\n", seq))
	}
}

// copyTo copies messages of box to the named mailbox with new UIDs. A copy into Gmail's INBOX is in
// All Mail with the Inbox label.
func (f *IMAP) copyTo(box *[]*Msg, idx []int, dest string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	target := f.folderBox(dest)
	for _, i := range idx {
		m := *(*box)[i]
		m.UID = f.nextUID
		f.nextUID++
		m.Flags = slices.DeleteFunc(append([]string(nil), m.Flags...), func(x string) bool { return x == `\Deleted` })
		if target == &f.msgs && !f.generic && !f.outlook && !slices.Contains(m.Labels, `\Inbox`) {
			m.Labels = append(append([]string(nil), m.Labels...), `\Inbox`)
		}
		*target = append(*target, &m)
	}
}

// expunge removes the box's \Deleted messages (only those in the UID set when one is given) and
// returns their sequence numbers.
func (f *IMAP) expunge(box *[]*Msg, uidSet string) []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if uidSet == "" {
		f.expunges = append(f.expunges, "EXPUNGE")
	} else {
		f.expunges = append(f.expunges, "UID EXPUNGE "+uidSet)
	}
	var seqs []int
	for i := len(*box) - 1; i >= 0; i-- {
		m := (*box)[i]
		if !slices.Contains(m.Flags, `\Deleted`) || uidSet != "" && !inSet(uidSet, m.UID, f.nextUID) {
			continue
		}
		*box = append((*box)[:i], (*box)[i+1:]...)
		seqs = append(seqs, i+1)
	}
	return seqs
}

// Moved lists "uid mailbox" for every message moved out of All Mail.
func (f *IMAP) Moved() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.moved...)
}

// LabelsOf returns a message's labels.
func (f *IMAP) LabelsOf(uid uint32) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.msgs {
		if m.UID == uid {
			return append([]string(nil), m.Labels...)
		}
	}
	return nil
}

// SetLabels changes a message's X-GM-LABELS without telling idling clients, as Gmail does when the
// message is archived or labelled in another client.
func (f *IMAP) SetLabels(uid uint32, labels ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.msgs {
		if m.UID == uid {
			m.Labels = labels
		}
	}
}

// Stall makes the server stop answering, as a connection that died while the phone slept.
func (f *IMAP) Stall(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stalled = on
}

// StallNewConnections makes connections opened from now on hang without a greeting.
func (f *IMAP) StallNewConnections(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stallNew = on
}

// Conns counts open client connections.
// Searches are the lookback searches the server received.
func (f *IMAP) Searches() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.searches...)
}

func (f *IMAP) Conns() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.conns)
}

// Logins counts LOGIN commands, accepted or not.
func (f *IMAP) Logins() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.logins
}

// SetFlagsQuietly changes a message's flags without telling idling clients, like a change the
// client missed while disconnected.
func (f *IMAP) SetFlagsQuietly(uid uint32, flags ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.msgs {
		if m.UID == uid {
			m.Flags = flags
		}
	}
}

// Drop closes every client connection, as a network change would.
func (f *IMAP) Drop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for c := range f.conns {
		_ = c.c.Close()
	}
}

// FetchItems returns the observed FETCH item names, in command order.
func (f *IMAP) FetchItems() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.fetchItems...)
}

// PartFetches counts fetches of single numbered parts.
func (f *IMAP) PartFetches() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.partFetches
}

// partOf returns the MIME header and the raw (still encoded) body of a numbered part.
func partOf(raw []byte, path string) (header, body []byte) {
	h, b := splitMessage(raw)
	for _, step := range strings.Split(path, ".") {
		n, err := strconv.Atoi(step)
		if err != nil {
			return nil, nil
		}
		_, params, err := mime.ParseMediaType(headerValue(h, "Content-Type"))
		boundary := params["boundary"]
		if err != nil || boundary == "" {
			if n == 1 {
				return h, b // the single body of a non-multipart entity
			}
			return nil, nil
		}
		chunks := strings.Split(string(b), "--"+boundary)
		// chunks[0] is the preamble; the last is the closing "--" epilogue.
		if n >= len(chunks)-1 {
			return nil, nil
		}
		chunk := strings.TrimPrefix(chunks[n], "\r\n")
		chunk = strings.TrimSuffix(chunk, "\r\n")
		h, b = splitMessage([]byte(chunk))
	}
	return h, b
}

func headerValue(h []byte, key string) string {
	lines := strings.Split(strings.ReplaceAll(string(h), "\r\n\t", " "), "\r\n")
	for _, l := range lines {
		if k, v, ok := strings.Cut(l, ":"); ok && strings.EqualFold(strings.TrimSpace(k), key) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// AddDraft puts a message in the Drafts mailbox. Its thread is the one its In-Reply-To names in All
// Mail, else a new one, as Gmail threads drafts.
func (f *IMAP) AddDraft(m *Msg) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	m.UID = f.nextUID
	f.nextUID += 3
	if m.GmID == 0 {
		m.GmID = 9000 + uint64(m.UID)
	}
	if m.Date.IsZero() {
		m.Date = time.Now()
	}
	if m.ThrID == 0 {
		h, _ := splitMessage(m.Raw)
		irt := headerValue(h, "In-Reply-To")
		for _, x := range f.msgs {
			xh, _ := splitMessage(x.Raw)
			if irt != "" && headerValue(xh, "Message-ID") == irt {
				m.ThrID = x.ThrID
			}
		}
		if m.ThrID == 0 {
			m.ThrID = 70000 + uint64(m.UID)
		}
	}
	f.drafts = append(f.drafts, m)
	return m.UID
}

// Drafts returns a copy of the Drafts mailbox.
func (f *IMAP) Drafts() []Msg {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Msg, 0, len(f.drafts))
	for _, m := range f.drafts {
		out = append(out, *m)
	}
	return out
}

// RemoveDraft deletes a draft as another client would.
func (f *IMAP) RemoveDraft(uid uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, m := range f.drafts {
		if m.UID == uid {
			f.drafts = append(f.drafts[:i], f.drafts[i+1:]...)
			return
		}
	}
}

// DropNextAppend makes the next appended draft vanish, as if another client deleted it at once.
func (f *IMAP) DropNextAppend() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropNextAppend = true
}

// BlindSearches makes the next n header searches find nothing.
// OmitBody makes the next n whole-message or header sections fetched for uid go missing.
func (f *IMAP) OmitBody(uid uint32, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.omitBody == nil {
		f.omitBody = map[uint32]int{}
	}
	f.omitBody[uid] = n
}

func (f *IMAP) BlindSearches(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blindSearches = n
}
