//go:build !no_xmpp

package networks

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	xmpp "github.com/keplersj/mautrix-xmpp/pkg/connector"
	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"mellium.im/xmpp/jid"

	"most/core/localmx"
	"most/core/presence"
	"most/core/store"
)

func TestXMPPRegistered(t *testing.T) {
	n, err := Get("xmpp")
	if err != nil {
		t.Fatal(err)
	}
	if n.DisplayName != "XMPP" || n.NeedsConfig(&Settings{}) != "" || n.Recommended != "password" {
		t.Errorf("unexpected network: %+v", n)
	}
	connector, err := n.New(&Settings{})
	if err != nil {
		t.Fatal(err)
	}
	xc, ok := connector.(*xmpp.XMPPConnector)
	if !ok {
		t.Fatalf("connector is %T", connector)
	}
	cfg := xc.Config
	if cfg.ResourcePrefix != XMPPResourcePrefix || time.Duration(cfg.PingInterval) != XMPPPingInterval || cfg.Metrics.Enabled ||
		cfg.LogMessageContent || !cfg.SendReadMarkers || !cfg.SendTyping || cfg.MAM.PageSize <= 0 {
		t.Errorf("config = %+v", cfg)
	}
	flows := n.Flows(connector)
	if len(flows) != 1 || flows[0].ID != "password" || flows[0].Name != "JID and password" {
		t.Errorf("flows = %+v", flows)
	}
	step := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: XMPPCredentialsStep, Instructions: "The bridge connects."}
	n.AdjustLoginStep(step)
	if strings.Contains(step.Instructions, "bridge") || !strings.Contains(step.Instructions, "OMEMO") {
		t.Errorf("instructions = %q", step.Instructions)
	}
}

// fakeTLSServer is an XMPP server that offers STARTTLS with a certificate nobody trusts.
func fakeTLSServer(t *testing.T) (addr string, handshook chan error) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "example.org"}, DNSNames: []string{"example.org"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	handshook = make(chan error, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				readUntil := func(s string) bool {
					var got strings.Builder
					for !strings.Contains(got.String(), s) {
						b, err := r.ReadByte()
						if err != nil {
							return false
						}
						got.WriteByte(b)
					}
					return true
				}
				if !readUntil("stream:stream") || !readUntil(">") {
					return
				}
				_, _ = conn.Write([]byte(`<?xml version='1.0'?><stream:stream xmlns='jabber:client' xmlns:stream='http://etherx.jabber.org/streams' id='s1' from='example.org' version='1.0'>` +
					`<stream:features><starttls xmlns='urn:ietf:params:xml:ns:xmpp-tls'><required/></starttls></stream:features>`))
				if !readUntil("starttls") || !readUntil(">") {
					return
				}
				_, _ = conn.Write([]byte(`<proceed xmlns='urn:ietf:params:xml:ns:xmpp-tls'/>`))
				tc := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
				handshook <- tc.Handshake()
			}()
		}
	}()
	return ln.Addr().String(), handshook
}

// TestXMPPRefusesUntrustedTLS logs in through the bridge against a server whose certificate no
// root trusts: the connector reaches STARTTLS, refuses the certificate and saves no account.
func TestXMPPRefusesUntrustedTLS(t *testing.T) {
	ctx := context.Background()
	log := zerolog.Nop()
	db, err := dbutil.NewFromConfig("most", dbutil.Config{PoolConfig: dbutil.PoolConfig{
		Type: "sqlite3-fk-wal", URI: "file:" + filepath.Join(t.TempDir(), "most.db") + "?_txlock=immediate", MaxOpenConns: 5, MaxIdleConns: 1,
	}}, dbutil.ZeroLogger(log))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := store.New(db.RawDB)
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	blobs, _ := localmx.NewBlobs(filepath.Join(t.TempDir(), "blobs"))
	n, _ := Get("xmpp")
	connector, err := n.New(&Settings{})
	if err != nil {
		t.Fatal(err)
	}
	br := bridgev2.NewBridge("xmpp", db, log, BridgeConfig("!xmpp"), localmx.New("xmpp", "xmpp", st, blobs, localmx.NopSink{}, log), connector, commands.NewProcessor)
	if err = br.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { br.StopWithTimeout(testBridgeStopTimeout) })

	addr, handshook := fakeTLSServer(t)
	user, err := br.GetUserByMXID(ctx, localmx.OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}
	proc, err := connector.CreateLogin(ctx, user, "password")
	if err != nil {
		t.Fatal(err)
	}
	step, err := proc.Start(ctx)
	if err != nil || step.Type != bridgev2.LoginStepTypeUserInput {
		t.Fatalf("first step = %+v, %v", step, err)
	}
	ids := map[string]string{}
	for _, f := range step.UserInputParams.Fields {
		ids[f.ID] = string(f.Type)
	}
	if ids["jid"] != "username" || ids["password"] != "password" || ids["server"] != "domain" {
		t.Fatalf("fields = %v", ids)
	}
	_, err = proc.(bridgev2.LoginProcessUserInput).SubmitUserInput(ctx, map[string]string{"jid": "alice@example.org", "password": "not-a-real-password", "server": addr})
	if err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("login against an untrusted certificate = %v", err)
	}
	select {
	case herr := <-handshook:
		if herr == nil {
			t.Fatal("the TLS handshake succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the connector never started TLS")
	}
	if logins := user.GetUserLogins(); len(logins) != 0 {
		t.Fatalf("a login was saved: %v", logins)
	}
}

// XMPP's own presence and delivery receipts go through the gate: Incognito keeps the session
// quiet and withholds receipts, a chat's own Incognito withholds its receipts, and a connector
// built without the core announces nothing (safety.md "Incognito and presence").
func TestXMPPAsksTheGate(t *testing.T) {
	chat := networkid.PortalKey{ID: "dm:bob@example.net", Receiver: "alice@example.org"}
	forced := networkid.PortalKey{ID: "dm:eve@example.net", Receiver: "alice@example.org"}
	for _, incognito := range []bool{false, true} {
		s := &Settings{MayBroadcast: func(kind presence.Kind, network string, c networkid.PortalKey) bool {
			if network != "xmpp" {
				t.Errorf("asked for network %q", network)
			}
			return presence.MayBroadcast(kind, presence.State{Incognito: incognito || c == forced, SuppressRead: true, SuppressType: true})
		}}
		may := xmppMayBroadcast(s)
		if got := may(nil, xmpp.BroadcastPresence, networkid.PortalKey{}); got == incognito {
			t.Errorf("incognito=%v: available presence allowed = %v", incognito, got)
		}
		if got := may(nil, xmpp.BroadcastReceipt, chat); got == incognito {
			t.Errorf("incognito=%v: delivery receipt allowed = %v", incognito, got)
		}
		if may(nil, xmpp.BroadcastReceipt, forced) {
			t.Errorf("incognito=%v: a chat in Incognito got a delivery receipt", incognito)
		}
	}
	if xmppMayBroadcast(&Settings{})(nil, xmpp.BroadcastPresence, networkid.PortalKey{}) {
		t.Error("without the core's gate the connector must stay quiet")
	}
	if xmppMayBroadcast(nil)(nil, xmpp.BroadcastReceipt, chat) {
		t.Error("without settings the connector must send no receipts")
	}
}

func TestXMPPContactPresence(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	on := xmppContactPresence(nil, xmpp.ContactPresence{JID: jid.MustParse("bob@example.net"), Available: true, Show: "away"}, now)
	if on.Network != "xmpp" || len(on.Contacts) != 1 || on.Contacts[0].NativeID != "bob@example.net" || !on.Contacts[0].Online ||
		!on.Contacts[0].Expires.Equal(now.Add(XMPPContactPresenceTTL)) {
		t.Fatalf("available = %+v", on)
	}
	off := xmppContactPresence(nil, xmpp.ContactPresence{JID: jid.MustParse("bob@example.net")}, now)
	if off.Contacts[0].Online || !off.Contacts[0].Expires.IsZero() {
		t.Fatalf("unavailable = %+v", off)
	}
	if reset := xmppContactPresence(nil, xmpp.ContactPresence{Reset: true}, now); !reset.Reset || len(reset.Contacts) != 0 {
		t.Fatalf("reset = %+v", reset)
	}
}
