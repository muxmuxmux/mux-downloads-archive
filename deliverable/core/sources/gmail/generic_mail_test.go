package gmail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/rs/zerolog"

	"most/core/sources/gmail/gmailtest"
	"most/core/store"
)

const exampleLogin = "reader@example.com"
const examplePassword = "fixture password"

func testMailTLS(t *testing.T) (server, client *tls.Config) {
	t.Helper()
	http := httptest.NewTLSServer(nil)
	defer http.Close()
	roots := x509.NewCertPool()
	roots.AddCert(http.Certificate())
	return &tls.Config{Certificates: http.TLS.Certificates, MinVersion: tls.VersionTLS12},
		&tls.Config{RootCAs: roots, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
}

type popFixture struct {
	uidl string
	raw  []byte
}

func newPOP3Fixture(t *testing.T, config *tls.Config, input func() []popFixture) (string, func() []string) {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", config)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var commands []string
	var sessions sync.WaitGroup
	listening := make(chan struct{})
	go func() {
		defer close(listening)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			msgs := input()
			sessions.Add(1)
			go func() {
				defer sessions.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				c := textproto.NewConn(conn)
				if c.PrintfLine("+OK ready") != nil {
					return
				}
				authenticated := false
				for {
					line, err := c.ReadLine()
					if err != nil {
						return
					}
					command, arg, _ := strings.Cut(line, " ")
					mu.Lock()
					commands = append(commands, command)
					mu.Unlock()
					switch command {
					case "USER":
						if arg != exampleLogin {
							_ = c.PrintfLine("-ERR invalid user")
						} else {
							_ = c.PrintfLine("+OK")
						}
					case "PASS":
						authenticated = arg == examplePassword
						if authenticated {
							_ = c.PrintfLine("+OK")
						} else {
							_ = c.PrintfLine("-ERR rejected")
						}
					case "UIDL":
						if !authenticated || c.PrintfLine("+OK") != nil {
							return
						}
						w := c.DotWriter()
						for i, m := range msgs {
							_, _ = fmt.Fprintf(w, "%d %s\n", i+1, m.uidl)
						}
						_ = w.Close()
					case "RETR":
						n, _ := strconv.Atoi(arg)
						if !authenticated || n <= 0 || n > len(msgs) || c.PrintfLine("+OK") != nil {
							return
						}
						w := c.DotWriter()
						_, _ = w.Write(msgs[n-1].raw)
						_ = w.Close()
					case "QUIT":
						_ = c.PrintfLine("+OK")
						return
					default:
						_ = c.PrintfLine("-ERR invalid command")
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-listening
		sessions.Wait()
	})
	return ln.Addr().String(), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(commands)
	}
}

func TestPOP3UIDLSurvivesRenumberAndKeepsLocalState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tlsServer, tlsClient := testMailTLS(t)
	first := popFixture{"fixture-a", mkMail("alice@example.com", exampleLogin, "", "Plans", "fixture-1@example.com", "", "First message\n.leading dot")}
	second := popFixture{"fixture-b", mkMail("alice@example.com", exampleLogin, "", "Re: Plans", "fixture-2@example.com", "fixture-1@example.com", "Second message")}
	var mu sync.Mutex
	messages := []popFixture{first}
	addr, log := newPOP3Fixture(t, tlsServer, func() []popFixture {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(messages)
	})
	st := openStore(t)
	sink := &testSink{}
	opts := Options{AccountID: "pop3:fixture", Address: exampleLogin, Provider: POP3Provider, POP3Addr: addr,
		Auth: AppPassword{Username: exampleLogin, Password: examplePassword}, Store: st,
		Blobs: &memBlobs{}, Sink: sink, Log: zerolog.Nop()}
	if err := st.UpsertAccount(ctx, &store.Account{ID: opts.AccountID, Kind: "email", Network: POP3Network}); err != nil {
		t.Fatal(err)
	}
	if err := VerifyContext(ctx, opts); err == nil || len(log()) != 0 {
		t.Fatal("untrusted TLS accepted or sent a credential")
	}
	opts.TLSConfig = tlsClient
	if err := VerifyContext(ctx, opts); err != nil {
		t.Fatal(err)
	}
	a := New(opts)
	if more, err := a.pollPOP3(ctx); more || err != nil || len(sink.added) != 1 {
		t.Fatalf("bootstrap: more=%v err=%v added=%d", more, err, len(sink.added))
	}
	it := sink.added[0]
	if sink.notified[it.NativeID] || !strings.Contains(it.Summary, ".leading dot") {
		t.Fatal("initial history was not silent or the dot-stuffed body changed")
	}
	if err := a.MarkThreadSeen(ctx, it.ConversationID); err != nil {
		t.Fatal(err)
	}
	if err := a.Action(ctx, it.ConversationID, it.ID, ActionDelete, ""); err == nil {
		t.Fatal("POP3 accepted a destructive action")
	}
	mu.Lock()
	messages = []popFixture{second, first}
	mu.Unlock()
	a = New(opts) // another process/session reads the same durable store
	if more, err := a.pollPOP3(ctx); more || err != nil || len(sink.added) != 2 {
		t.Fatalf("renumbered poll: more=%v err=%v added=%d", more, err, len(sink.added))
	}
	if got := sink.added[1]; got.ConversationID != it.ConversationID || !sink.notified[got.NativeID] {
		t.Fatal("live incoming message did not join its referenced thread")
	}
	retained, err := st.GetItem(ctx, it.ID)
	if err != nil {
		t.Fatal(err)
	}
	p, err := DecodePayload(retained.Payload)
	if err != nil || !p.Seen {
		t.Fatal("POP3 read state did not survive polling")
	}
	retrieved := false
	for _, command := range log() {
		switch command {
		case "USER":
			retrieved = false
		case "RETR":
			retrieved = true
		case "DELE":
			t.Fatal("POP3 wrote a server deletion")
		case "QUIT":
			if retrieved {
				t.Fatal("POP3 allowed download-and-delete mode after RETR")
			}
		}
	}
}

func TestGenericIMAPTLSAndUIDValidity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tlsServer, tlsClient := testMailTLS(t)
	fake := gmailtest.NewTLS(t, exampleLogin, examplePassword, tlsServer)
	st := openStore(t)
	sink := &testSink{}
	opts := Options{AccountID: "imap:fixture", Address: exampleLogin, Provider: IMAPProvider, IMAPAddr: fake.Addr(),
		Auth: AppPassword{Username: exampleLogin, Password: examplePassword}, Store: st, Blobs: &memBlobs{}, Sink: sink,
		Log: zerolog.Nop(), TLSConfig: tlsClient}
	if err := VerifyContext(ctx, opts); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAccount(ctx, &store.Account{ID: opts.AccountID, Kind: "email", Network: IMAPNetwork}); err != nil {
		t.Fatal(err)
	}
	fake.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", exampleLogin, "", "Plans", "fixture-root@example.com", "", "First")})
	a := New(opts)
	sync := func() {
		t.Helper()
		c, err := dialGenericIMAP(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Logout()
		if err = opts.Auth.LoginIMAP(c); err != nil {
			t.Fatal(err)
		}
		mb, err := c.Select("INBOX", false)
		if err != nil || mb.UidValidity == 0 {
			t.Fatalf("select: %v", err)
		}
		if err = a.sync(ctx, c, true); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	if len(sink.added) != 1 || a.CanSend() {
		t.Fatal("IMAP did not receive one message or offers sends")
	}
	fake.RenumberInbox(8, 1)
	fake.Add(&gmailtest.Msg{Flags: []string{imap.SeenFlag}, Raw: mkMail("alice@example.com", exampleLogin, "", "Re: Plans", "fixture-next@example.com", "fixture-root@example.com", "Second")})
	sync()
	if len(sink.added) != 2 || sink.added[0].ConversationID != sink.added[1].ConversationID {
		t.Fatal("IMAP UID reset duplicated or disconnected the thread")
	}
	item, err := st.GetItem(ctx, sink.added[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	p, err := DecodePayload(item.Payload)
	if err != nil || p.UIDValidity != 8 || p.UID != 1 {
		t.Fatalf("local message kept obsolete UID: %v", err)
	}
}
