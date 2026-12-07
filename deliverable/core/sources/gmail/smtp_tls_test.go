package gmail

import (
	"crypto/tls"
	"net"
	"testing"

	"github.com/emersion/go-smtp"
)

func TestGenericMailSMTPVerifiedTLS(t *testing.T) {
	for _, mode := range []string{"tls", "starttls"} {
		t.Run(mode, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			serverTLS, clientTLS := testMailTLS(t)
			startTLS := mode == "starttls"
			addr := ln.Addr().String()
			if !startTLS {
				ln = tls.NewListener(ln, serverTLS)
			}
			fake := &fakeSMTP{}
			srv := smtp.NewServer(smtp.BackendFunc(func(*smtp.Conn) (smtp.Session, error) {
				return &smtpSession{f: fake}, nil
			}))
			srv.Domain, srv.TLSConfig = "localhost", serverTLS
			go func() { _ = srv.Serve(ln) }()
			t.Cleanup(func() { _ = srv.Close() })

			settings := &SMTPSettings{Addr: addr, StartTLS: startTLS, Auth: AppPassword{Username: me, Password: appPass}}
			if err := VerifySMTP(settings); err == nil {
				t.Fatal("accepted an untrusted certificate")
			}
			client, err := openSMTP(addr, startTLS, false, settings.Auth, clientTLS.RootCAs)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = client.Close() })
			if smtpCount(fake) != 0 {
				t.Fatal("SMTP authentication submitted a message")
			}
			recipient := "alice@example.com"
			if err := submitSMTP(client, me, []string{recipient}, []byte("Subject: Test\r\n\r\nFixture\r\n")); err != nil {
				t.Fatal(err)
			}
			if got := lastSMTP(fake, 1); got.from != me || len(got.to) != 1 || got.to[0] != recipient {
				t.Fatalf("wrong SMTP envelope: %+v", got)
			}
		})
	}
}
