package gmail

import (
	"errors"
	"io"
	"net"
	"strings"

	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-sasl"
)

// Auth logs an account in to IMAP and SMTP (email.md, Login).
type Auth interface {
	LoginIMAP(c *client.Client) error
	SMTP() (sasl.Client, error)
}

// AppPassword logs in with the address and a Google app password.
type AppPassword struct {
	Username string
	Password string
}

// CleanAppPassword removes the spaces Google shows between the four groups of an app password.
func CleanAppPassword(p string) string {
	return strings.Join(strings.Fields(p), "")
}

func (a AppPassword) LoginIMAP(c *client.Client) error {
	return c.Login(a.Username, a.Password)
}

func (a AppPassword) SMTP() (sasl.Client, error) {
	return sasl.NewPlainClient("", a.Username, a.Password), nil
}

// ErrBadCredentials marks a login the server rejected; retrying soon will not help.
var ErrBadCredentials = errors.New("the email server rejected the login")

// ErrAuthUnavailable marks a credential that could not be had for now (the token endpoint was
// unreachable or failed); the session retries with backoff, as after a dropped connection.
var ErrAuthUnavailable = errors.New("could not get a sign-in token")

// TokenSource gives a current OAuth access token (email.md, Outlook, Tokens). Fresh asks for a new one,
// after the server refused the last.
type TokenSource interface {
	Token(fresh bool) (string, error)
}

// OAuth logs in with XOAUTH2 (email.md, Outlook): the address and a bearer access token.
type OAuth struct {
	Username string
	Tokens   TokenSource
}

func (o OAuth) LoginIMAP(c *client.Client) error {
	tok, err := o.Tokens.Token(false)
	if err != nil {
		return err
	}
	if err = c.Authenticate(xoauth2{user: o.Username, token: tok}); err == nil || isNetworkError(err) {
		return err
	}
	// The token may have been revoked or expired early: one fresh try.
	if tok, err = o.Tokens.Token(true); err != nil {
		return err
	}
	return c.Authenticate(xoauth2{user: o.Username, token: tok})
}

func (o OAuth) SMTP() (sasl.Client, error) {
	tok, err := o.Tokens.Token(false)
	if err != nil {
		return nil, err
	}
	return xoauth2{user: o.Username, token: tok}, nil
}

// xoauth2 is the XOAUTH2 SASL mechanism Microsoft and Google use for IMAP and SMTP: one initial
// response, "user=<address>^Aauth=Bearer <token>^A^A". A failure challenge carries a JSON error,
// answered with an empty response so the server sends its final NO.
type xoauth2 struct{ user, token string }

func (x xoauth2) Start() (string, []byte, error) {
	return "XOAUTH2", []byte("user=" + x.user + "\x01auth=Bearer " + x.token + "\x01\x01"), nil
}

func (x xoauth2) Next([]byte) ([]byte, error) { return []byte{}, nil }

// isNetworkError tells a dropped or unreachable connection apart from a server's NO to a login.
func isNetworkError(err error) bool {
	var ne net.Error
	if errors.Is(err, ErrBadCredentials) {
		return false
	}
	if errors.Is(err, ErrAuthUnavailable) || errors.As(err, &ne) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "connection closed") || strings.Contains(s, "connection reset") || strings.Contains(s, "broken pipe")
}
