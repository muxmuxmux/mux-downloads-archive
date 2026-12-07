package bonjour

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/keplersj/mautrix-xmpp/pkg/xmppx"
)

// Link-local XMPP streams (XEP-0174 section 4): plain XML streams over TCP between two peers, with
// no TLS, no authentication and no server. The stanzas are the same ones a server relays, so they
// are read and written with mautrix-xmpp's stanza types, the XMPP connector's own.

const (
	nsStream = "http://etherx.jabber.org/streams"
	// maxStanza caps one stanza read from a peer.
	maxStanza = 256 << 10
	// streamIdle closes a stream nobody used for this long.
	streamIdle = 10 * time.Minute
	// writeTimeout bounds one write.
	writeTimeout = 10 * time.Second
	// headerTimeout bounds the wait for the other side's stream header.
	headerTimeout = 15 * time.Second
)

var errStanzaTooLarge = errors.New("stanza too large")

// capReader stops a stream whose stanza grows past maxStanza; the count restarts at each stanza.
type capReader struct {
	r io.Reader
	n int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.n >= maxStanza {
		return 0, errStanzaTooLarge
	}
	if left := maxStanza - c.n; int64(len(p)) > left {
		p = p[:left]
	}
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// streamHandler receives what a stream reads.
type streamHandler interface {
	handleStanza(s *stream, msg *xmppx.Message)
	streamClosed(s *stream)
}

// stream is one XML stream with a peer, opened by either side; both sides send on it.
type stream struct {
	conn    net.Conn
	peer    string // the peer's instance name
	self    string
	inbound bool

	dec *xml.Decoder
	cr  *capReader

	wmu    sync.Mutex
	closed atomic.Bool
	done   chan struct{}
}

func escapeAttr(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return strings.ReplaceAll(b.String(), "'", "&apos;")
}

// header is the stream header this side sends.
func header(from, to string) string {
	h := "<?xml version='1.0' encoding='UTF-8'?><stream:stream xmlns='jabber:client' xmlns:stream='" + nsStream + "'"
	if from != "" {
		h += " from='" + escapeAttr(from) + "'"
	}
	if to != "" {
		h += " to='" + escapeAttr(to) + "'"
	}
	return h + " version='1.0'>"
}

// readHeader reads the other side's stream header.
func (s *stream) readHeader() (xml.StartElement, error) {
	_ = s.conn.SetReadDeadline(time.Now().Add(headerTimeout))
	for {
		tok, err := s.dec.Token()
		if err != nil {
			return xml.StartElement{}, err
		}
		if start, ok := tok.(xml.StartElement); ok {
			if start.Name.Local != "stream" || start.Name.Space != nsStream {
				return xml.StartElement{}, fmt.Errorf("not an XMPP stream: <%s>", start.Name.Local)
			}
			return start, nil
		}
	}
}

func attr(start xml.StartElement, name string) string {
	for _, a := range start.Attr {
		if a.Name.Local == name && (a.Name.Space == "" || a.Name.Space == "jabber:client") {
			return a.Value
		}
	}
	return ""
}

func newStream(conn net.Conn, self string, inbound bool) *stream {
	cr := &capReader{r: conn}
	return &stream{conn: conn, self: self, inbound: inbound, cr: cr, dec: xml.NewDecoder(cr), done: make(chan struct{})}
}

// dialStream opens a stream to a peer and waits for its header.
func dialStream(ctx context.Context, self string, p *Peer) (*stream, error) {
	var d net.Dialer
	d.Timeout = 10 * time.Second
	var conn net.Conn
	var err error
	for _, ip := range p.Addrs {
		conn, err = d.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), fmt.Sprint(p.Port)))
		if err == nil {
			break
		}
	}
	if conn == nil {
		if err == nil {
			err = errors.New("the peer has no address")
		}
		return nil, err
	}
	s := newStream(conn, self, false)
	s.peer = p.Instance
	if err = s.writeRaw(header(self, p.Instance)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if _, err = s.readHeader(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("the peer didn't open its stream: %w", err)
	}
	return s, nil
}

// acceptStream answers a peer that connected: it reads its header, works out who it is, and sends
// this side's header (with empty stream features when the peer speaks XMPP 1.0).
func acceptStream(conn net.Conn, self string, identify func(from string, ip net.IP) string) (*stream, error) {
	s := newStream(conn, self, true)
	start, err := s.readHeader()
	if err != nil {
		return nil, err
	}
	var ip net.IP
	if tcp, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		ip = tcp.IP
	}
	s.peer = identify(attr(start, "from"), ip)
	if s.peer == "" {
		return nil, errors.New("couldn't tell which peer connected")
	}
	h := header(self, s.peer)
	if attr(start, "version") == "1.0" {
		h += "<stream:features/>"
	}
	if err = s.writeRaw(h); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *stream) writeRaw(text string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if s.closed.Load() {
		return net.ErrClosed
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err := io.WriteString(s.conn, text)
	return err
}

// send writes one stanza.
func (s *stream) send(msg *xmppx.Message) error {
	data, err := xml.Marshal(msg)
	if err != nil {
		return err
	}
	return s.writeRaw(string(data))
}

// readLoop hands each message to the handler until the stream ends.
func (s *stream) readLoop(h streamHandler) {
	defer func() {
		s.close()
		h.streamClosed(s)
	}()
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(streamIdle))
		s.cr.n = 0
		tok, err := s.dec.Token()
		if err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local != "message" || (t.Name.Space != "" && t.Name.Space != xmppx.NSClient) {
				if err = s.dec.Skip(); err != nil {
					return
				}
				continue
			}
			t.Name.Space = xmppx.NSClient
			var msg xmppx.Message
			if err = s.dec.DecodeElement(&msg, &t); err != nil {
				return
			}
			h.handleStanza(s, &msg)
		case xml.EndElement:
			return // </stream:stream>
		}
	}
}

// close ends the stream politely.
func (s *stream) close() {
	if s.closed.Swap(true) {
		return
	}
	s.wmu.Lock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = io.WriteString(s.conn, "</stream:stream>")
	s.wmu.Unlock()
	_ = s.conn.Close()
	close(s.done)
}
