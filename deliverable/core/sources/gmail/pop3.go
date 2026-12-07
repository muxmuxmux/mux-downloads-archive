package gmail

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/textproto"
	"sort"
	"strconv"
	"strings"
	"time"

	"most/core/sources"
)

const (
	maxPOP3PreviewWire = 2 << 20
	pop3Interval       = 5 * time.Minute
	pop3MaxUIDLs       = 100000
)

type pop3Client struct {
	conn net.Conn
	io   *textproto.Conn
	stop func() bool
}

func openPOP3(ctx context.Context, addr string, auth Auth, tlsConfig *tls.Config) (*pop3Client, error) {
	credential, ok := auth.(AppPassword)
	if !ok || !ValidMailCredential(credential.Username) || !ValidMailCredential(credential.Password) {
		return nil, ErrBadCredentials
	}
	dialer := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 30 * time.Second}, Config: tlsConfig}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	p := &pop3Client{conn: conn, io: textproto.NewConn(conn), stop: context.AfterFunc(ctx, func() { _ = conn.Close() })}
	if err = p.readStatus(); err != nil {
		p.close()
		return nil, err
	}
	if err = p.command("USER %s", credential.Username); err == nil {
		err = p.command("PASS %s", credential.Password)
	}
	if err != nil {
		p.close()
		if errors.Is(err, errPOP3Rejected) {
			return nil, ErrBadCredentials
		}
		return nil, err
	}
	return p, nil
}

func (p *pop3Client) close() {
	p.stop()
	_ = p.conn.Close()
}

var errPOP3Rejected = errors.New("the POP3 server rejected the command")
var ErrPOP3UIDL = errors.New("the POP3 server must support UIDL")

// ValidMailCredential excludes command separators and bounds text supplied to the mail protocols.
func ValidMailCredential(value string) bool {
	return value != "" && len(value) <= 1024 && !strings.ContainsAny(value, "\x00\r\n")
}

func (p *pop3Client) readStatus() error {
	_ = p.conn.SetDeadline(time.Now().Add(time.Minute))
	line, err := p.io.R.ReadSlice('\n')
	if err != nil {
		return err
	}
	line = bytes.TrimRight(line, "\r\n")
	switch {
	case bytes.Equal(line, []byte("+OK")) || bytes.HasPrefix(line, []byte("+OK ")):
		return nil
	case bytes.Equal(line, []byte("-ERR")) || bytes.HasPrefix(line, []byte("-ERR ")):
		return errPOP3Rejected
	default:
		return errors.New("invalid POP3 reply")
	}
}

func (p *pop3Client) command(format string, args ...any) error {
	_ = p.conn.SetDeadline(time.Now().Add(time.Minute))
	if err := p.io.PrintfLine(format, args...); err != nil {
		return err
	}
	return p.readStatus()
}

type pop3Message struct {
	number int
	key    string
}

func (p *pop3Client) list() ([]pop3Message, error) {
	if err := p.command("UIDL"); err != nil {
		if errors.Is(err, errPOP3Rejected) {
			return nil, ErrPOP3UIDL
		}
		return nil, err
	}
	scan := bufio.NewScanner(p.io.DotReader())
	scan.Buffer(make([]byte, 256), 4096)
	var messages []pop3Message
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) != 2 || len(fields[1]) > 70 || strings.IndexFunc(fields[1], func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
			return nil, errors.New("invalid POP3 UIDL entry")
		}
		n, err := strconv.ParseInt(fields[0], 10, 32)
		if err != nil || n <= 0 || len(messages) >= pop3MaxUIDLs {
			return nil, errors.New("invalid or oversized POP3 mailbox list")
		}
		sum := sha256.Sum256([]byte(fields[1]))
		messages = append(messages, pop3Message{number: int(n), key: "pop-" + hex.EncodeToString(sum[:])})
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	sort.Slice(messages, func(i, j int) bool { return messages[i].number < messages[j].number })
	for i := 1; i < len(messages); i++ {
		if messages[i-1].number == messages[i].number {
			return nil, errors.New("duplicate POP3 message number")
		}
	}
	return messages, nil
}

func (p *pop3Client) retrieve(msg pop3Message) ([]byte, bool, error) {
	if err := p.command("RETR %d", msg.number); err != nil {
		return nil, false, err
	}
	raw, err := io.ReadAll(io.LimitReader(p.io.DotReader(), maxPOP3PreviewWire+1))
	if len(raw) > maxPOP3PreviewWire {
		// A RETR may be much larger than the preview. Close the undrained session after saving
		// this prefix, and use UIDL to resume with another message on the next connection.
		return raw[:maxPOP3PreviewWire], true, err
	}
	return raw, false, err
}

type pop3History struct {
	Omitted []string `json:"omitted,omitempty"`
	Done    bool     `json:"done,omitempty"`
}

func (a *Account) pop3Session(ctx context.Context) error {
	for {
		a.setBusy(true)
		more, err := a.pollPOP3(ctx)
		a.setBusy(false)
		if err != nil {
			return err
		}
		a.setState(ctx, sources.StateConnected, "")
		if more {
			continue
		}
		timer := time.NewTimer(pop3Interval)
		select {
		case <-ctx.Done():
		case <-timer.C:
		case req := <-a.wakeCh:
			req.reset <- false
		}
		timer.Stop()
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func (a *Account) pollPOP3(ctx context.Context) (bool, error) {
	p, err := openPOP3(ctx, a.opts.POP3Addr, a.opts.Auth, mailTLS(a.opts.POP3Addr, a.opts.TLSConfig))
	if err != nil {
		return false, err
	}
	defer p.close()
	messages, err := p.list()
	if err != nil {
		return false, err
	}
	st := a.opts.Store
	const stateKey = "pop3_history"
	var historical pop3History
	found, err := st.SourceStateJSON(ctx, a.ID(), stateKey, &historical)
	if err != nil {
		return false, err
	}
	if !found {
		for _, msg := range messages[:max(0, len(messages)-initialMessages)] {
			historical.Omitted = append(historical.Omitted, msg.key)
		}
		if err = st.SetSourceStateJSON(ctx, a.ID(), stateKey, historical); err != nil {
			return false, err
		}
	}
	skipped := make(map[string]bool, len(historical.Omitted))
	for _, key := range historical.Omitted {
		skipped[key] = true
	}
	rows, err := st.DB.QueryContext(ctx, "SELECT native_id FROM most_item WHERE account_id = ? AND kind = 'email'", a.ID())
	if err != nil {
		return false, err
	}
	known := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return false, err
		}
		known[id] = true
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, err
	}
	touched := map[int64]bool{}
	processed := 0
	more := false
	for _, msg := range messages {
		identity := a.incomingNativeID(&meta{msgid: msg.key}, "", 0)
		if skipped[msg.key] || known[identity] {
			continue
		}
		if processed == initialMessages {
			more = true
			break
		}
		raw, truncated, err := p.retrieve(msg)
		if err != nil {
			return false, errors.Join(err, a.finishConversations(ctx, touched))
		}
		convID, err := a.storeMessage(ctx, &meta{msgid: msg.key, labels: []string{inboxLabel}}, raw, truncated, !historical.Done, 0)
		if err != nil {
			return false, errors.Join(err, a.finishConversations(ctx, touched))
		}
		touched[convID], known[identity] = true, true
		processed++
		if truncated {
			more = true
			break
		}
	}
	if err = a.finishConversations(ctx, touched); err != nil {
		return false, err
	}
	if processed == 0 {
		_ = p.command("QUIT")
	}
	// After RETR, close without QUIT. RFC 1939 permits servers to delete retrieved mail
	// on entering the update state even when the client issued no DELE.
	if !more {
		if !historical.Done {
			historical.Done = true
			err = st.SetSourceStateJSON(ctx, a.ID(), stateKey, historical)
		}
	}
	return more, err
}
