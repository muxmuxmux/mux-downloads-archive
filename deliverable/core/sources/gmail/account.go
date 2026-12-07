// Package gmail is the Gmail native source (email.md): IMAP with Gmail's extensions for sync and
// push, SMTP for replies. Each X-GM-THRID is one email_thread conversation and each message one
// email item.
package gmail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/rs/zerolog"

	"most/core/people"
	"most/core/sources"
	"most/core/store"
)

const (
	Network         = "gmail"
	DefaultIMAPAddr = "imap.gmail.com:993"
	DefaultSMTPAddr = "smtp.gmail.com:465"

	// initialMessages is how many of the newest All Mail messages a new account fetches.
	initialMessages = 200
	// flagWindow is how far back flags and labels are refreshed at each full sync.
	flagWindow  = 30 * 24 * time.Hour
	bodyBatch   = 20
	idleRestart = 9 * time.Minute
	fullRefresh = 15 * time.Minute
	// allFlagsRefresh is how often the flags of every stored message are refreshed.
	allFlagsRefresh = 6 * time.Hour
)

// AccountID is the most account ID of a Gmail address.
func AccountID(address string) string {
	return Network + ":" + people.NormalizeEmail(address)
}

// Options configures one Gmail account.
type Options struct {
	AccountID string
	Address   string
	Auth      Auth
	Store     *store.Store
	Blobs     sources.BlobStore
	Sink      sources.Sink
	Log       zerolog.Logger

	// Provider is the mail service; the zero value is Gmail.
	Provider Provider

	// IMAPAddr and SMTPAddr default to Gmail's servers. Plain turns TLS off, for tests against
	// local fake servers only.
	IMAPAddr     string
	SMTPAddr     string
	OutgoingSMTP *SMTPSettings
	Plain        bool
	POP3Addr     string
	TLSConfig    *tls.Config

	// PollInterval is how long to wait between checks of a server without IMAP IDLE; nil uses
	// DefaultPollInterval (email.md "Receiving").
	PollInterval func() time.Duration
}

// DefaultPollInterval is the wait between checks of a server without IMAP IDLE.
const DefaultPollInterval = time.Minute

// Account syncs one Gmail account and sends its replies.
type Account struct {
	opts         Options
	log          zerolog.Logger
	kick         chan struct{}
	outgoingSMTP atomic.Pointer[SMTPSettings]

	itemMu      sync.Mutex // serializes local item flags and recounts with remote flag refreshes
	mu          sync.Mutex
	uidValidity uint32
	pending     []op
	inFlight    []op
	newMail     bool
	expunged    bool
	flagSeqs    []uint32
	lastState   string
	// lastAllFlags is when every stored message's flags were last refreshed (session goroutine only).
	lastAllFlags time.Time
	mailboxes    mailboxes

	wakeCh chan wakeReq
	// busy is set while the session runs commands, which prove the connection is alive.
	busy bool

	// retryAt is when the followed mailbox's retry list is next due, or zero (session goroutine
	// only). The Sent mailbox's list is retried on full passes.
	retryAt time.Time

	// synced, when set, is called after each sync pass (tests).
	synced func()
}

func New(opts Options) *Account {
	if opts.Provider.Network == "" {
		opts.Provider = GmailProvider
	}
	if opts.IMAPAddr == "" && !IsGenericMailNetwork(opts.Provider.Network) {
		opts.IMAPAddr = DefaultIMAPAddr
	}
	if opts.SMTPAddr == "" && !IsGenericMailNetwork(opts.Provider.Network) {
		opts.SMTPAddr = DefaultSMTPAddr
	}
	opts.Address = people.NormalizeEmail(opts.Address)
	if opts.AccountID == "" {
		opts.AccountID = AccountID(opts.Address)
	}
	outgoing := opts.OutgoingSMTP
	opts.OutgoingSMTP = nil
	a := &Account{
		opts:   opts,
		log:    opts.Log.With().Str("source", opts.Provider.Network).Str("account", opts.AccountID).Logger(),
		kick:   make(chan struct{}, 1),
		wakeCh: make(chan wakeReq, 1),
	}
	a.SetOutgoingSMTP(outgoing)
	return a
}

// wakeReq asks the session to prove its connection is alive; reset reports whether it had to be
// dropped.
type wakeReq struct {
	reset chan bool
}

// wakeAnswer bounds how long a woken connection may take to answer before it is dropped.
var wakeAnswer = 10 * time.Second

// Wake checks the connection after the device woke or changed networks (email.md, Waking): IDLE is
// ended, and a connection that does not answer is closed and reconnected. An account waiting to
// reconnect retries at once. checked is false when a check was already pending.
func (a *Account) Wake(ctx context.Context) (checked, reset bool) {
	a.mu.Lock()
	busy := a.busy
	a.mu.Unlock()
	if busy {
		return true, false
	}
	req := wakeReq{reset: make(chan bool, 1)}
	select {
	case a.wakeCh <- req:
	default:
		return false, false
	}
	select {
	case r := <-req.reset:
		return true, r
	case <-ctx.Done():
		return true, false
	}
}

func (a *Account) ID() string      { return a.opts.AccountID }
func (a *Account) Address() string { return a.opts.Address }

// Kick wakes the account from IDLE to run pending work (flag changes) and sync.
func (a *Account) Kick() {
	select {
	case a.kick <- struct{}{}:
	default:
	}
}

func dialIMAP(addr string, plain bool) (*client.Client, error) {
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: time.Minute}
	if plain {
		return client.DialWithDialer(d, addr)
	}
	host, _, _ := net.SplitHostPort(addr)
	return client.DialWithDialerTLS(d, addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
}

func mailTLS(addr string, config *tls.Config) *tls.Config {
	if config != nil {
		return config.Clone()
	}
	host, _, _ := net.SplitHostPort(addr)
	return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
}

func dialGenericIMAP(ctx context.Context, opts Options) (*client.Client, error) {
	dialer := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 30 * time.Second}, Config: mailTLS(opts.IMAPAddr, opts.TLSConfig)}
	c, err := dialer.DialContext(ctx, "tcp", opts.IMAPAddr)
	if err != nil {
		return nil, err
	}
	_ = c.SetDeadline(time.Now().Add(time.Minute))
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	imap, err := client.New(c)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return imap, nil
}

func dialAccountIMAP(ctx context.Context, opts Options) (*client.Client, error) {
	if opts.Provider.Network == IMAPNetwork {
		return dialGenericIMAP(ctx, opts)
	}
	return dialIMAP(opts.IMAPAddr, opts.Plain)
}

// Verify checks an address and credential against IMAP without saving anything. A rejected login
// returns ErrBadCredentials.
func Verify(opts Options) error {
	return VerifyContext(context.Background(), opts)
}

func VerifyContext(ctx context.Context, opts Options) error {
	if opts.Provider.Network == POP3Network {
		c, err := openPOP3(ctx, opts.POP3Addr, opts.Auth, mailTLS(opts.POP3Addr, opts.TLSConfig))
		if err != nil {
			return err
		}
		defer c.close()
		_, err = c.list()
		if err == nil {
			_ = c.command("QUIT")
		}
		return err
	}
	if opts.IMAPAddr == "" && !IsGenericMailNetwork(opts.Provider.Network) {
		opts.IMAPAddr = DefaultIMAPAddr
	}
	if opts.Provider.Network == "" {
		opts.Provider = GmailProvider
	}
	name := opts.Provider.Name
	c, err := dialAccountIMAP(ctx, opts)
	if err != nil {
		return fmt.Errorf("could not reach %s: %w", name, err)
	}
	defer func() { _ = c.Logout() }()
	if opts.Provider.Network == IMAPNetwork {
		stop := context.AfterFunc(ctx, func() { _ = c.Terminate() })
		defer stop()
	}
	c.Timeout = time.Minute
	if err = opts.Auth.LoginIMAP(c); err != nil {
		if isNetworkError(err) {
			return fmt.Errorf("could not reach %s: %w", name, err)
		}
		return fmt.Errorf("%w: %v", ErrBadCredentials, err)
	}
	if opts.Provider.Network == IMAPNetwork {
		_, err = c.Select("INBOX", true)
		return err
	}
	return nil
}

func (a *Account) setState(ctx context.Context, state, msg string) {
	a.mu.Lock()
	same := a.lastState == state+"\x00"+msg
	a.lastState = state + "\x00" + msg
	a.mu.Unlock()
	if same {
		return
	}
	if a.opts.Sink != nil {
		a.opts.Sink.AccountState(ctx, a.opts.AccountID, state, msg)
	}
}

// Run keeps the account connected until ctx ends, reconnecting with backoff.
func (a *Account) Run(ctx context.Context) {
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		a.setState(ctx, sources.StateConnecting, "")
		start := time.Now()
		err := a.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > 2*time.Minute {
			backoff = 5 * time.Second
		}
		wait := backoff
		if errors.Is(err, ErrBadCredentials) {
			// Google locks out logins that keep failing: wait long, or for a new login.
			msg := "Gmail rejected the app password; log in again"
			if !a.opts.Provider.GmailExtensions {
				msg = a.opts.Provider.Name + " rejected the sign-in; log in again"
			}
			a.setState(ctx, sources.StateBadCreds, msg)
			a.log.Warn().Err(err).Msg("Email login rejected")
			wait = 30 * time.Minute
		} else {
			msg := "connection lost"
			if err != nil {
				msg = err.Error()
			}
			a.setState(ctx, sources.StateTransient, msg)
			a.log.Warn().Err(err).Dur("retry_in", wait).Msg("Email connection lost")
			backoff = min(backoff*2, 5*time.Minute)
		}
		t := time.NewTimer(wait)
	waiting:
		for {
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
				break waiting
			case req := <-a.wakeCh:
				req.reset <- false
				if !errors.Is(err, ErrBadCredentials) {
					// The device is awake and maybe on a new network: try now.
					t.Stop()
					backoff = 5 * time.Second
					break waiting
				}
			}
		}
	}
}

// session is one IMAP connection: login, select All Mail, sync, then IDLE until something changes.
func (a *Account) session(ctx context.Context) error {
	if a.opts.Provider.Network == POP3Network {
		return a.pop3Session(ctx)
	}
	c, err := dialAccountIMAP(ctx, a.opts)
	if err != nil {
		return err
	}
	a.setBusy(true)
	if a.opts.Provider.Network == IMAPNetwork {
		stop := context.AfterFunc(ctx, func() { _ = c.Terminate() })
		defer stop()
	}
	defer a.setBusy(false)
	// The client must never block on unilateral updates, so they are drained here and only
	// recorded as work to do.
	updates := make(chan client.Update, 256)
	c.Updates = updates
	wake := make(chan struct{}, 1)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-done:
				return
			case u := <-updates:
				a.mu.Lock()
				switch u := u.(type) {
				case *client.MailboxUpdate:
					a.newMail = true
				case *client.MessageUpdate:
					if u.Message != nil && u.Message.SeqNum > 0 {
						a.flagSeqs = append(a.flagSeqs, u.Message.SeqNum)
					}
				case *client.ExpungeUpdate:
					a.newMail = true
					a.expunged = true
				}
				a.mu.Unlock()
				select {
				case wake <- struct{}{}:
				default:
				}
			}
		}
	}()
	logoutDone := make(chan struct{})
	defer func() {
		go func() { _ = c.Logout(); close(logoutDone) }()
		select {
		case <-logoutDone:
		case <-time.After(5 * time.Second):
			_ = c.Terminate()
		}
	}()
	// Commands time out so a dead connection is noticed; IDLE restarts well within this.
	c.Timeout = idleRestart + time.Minute

	if err = a.opts.Auth.LoginIMAP(c); err != nil {
		if isNetworkError(err) {
			return err
		}
		if a.opts.Provider.Network == IMAPNetwork {
			return ErrBadCredentials
		}
		return fmt.Errorf("%w: %v", ErrBadCredentials, err)
	}
	boxes, err := a.listMailboxes(c)
	if err != nil {
		return err
	}
	if a.opts.Provider.Network != POP3Network {
		boxes.move, _ = c.Support("MOVE")
	}
	a.mu.Lock()
	a.mailboxes = boxes
	a.mu.Unlock()
	mailbox := boxes.all
	if _, err = c.Select(mailbox, false); err != nil {
		return fmt.Errorf("select %s: %w", mailbox, err)
	}
	a.log.Info().Str("mailbox", mailbox).Msg("Email connected")
	a.lastAllFlags = time.Time{} // refresh everything once per connection
	lastFull := time.Time{}
	for {
		// Flag changes arrive during IDLE; label changes (archiving elsewhere) do not, so recent
		// messages are refreshed on connect and every fullRefresh.
		full := time.Since(lastFull) > fullRefresh
		if err = a.sync(ctx, c, full); err != nil {
			return err
		}
		if full && !a.opts.Provider.GmailExtensions {
			// Outlook keeps sent mail in a folder of its own (email.md, Outlook).
			if err = a.syncSent(ctx, c, boxes); err != nil {
				return err
			}
		}
		if full {
			lastFull = time.Now()
		}
		a.setState(ctx, sources.StateConnected, "")
		if a.synced != nil {
			a.synced()
		}
		if err = a.flushOps(ctx, c); err != nil {
			return err
		}
		if err = a.idle(ctx, c, wake); err != nil {
			return err
		}
	}
}

// mailboxes are the special-use mailboxes and user labels of an account.
type mailboxes struct {
	all, trash, junk, drafts, sent, archive string
	// junkByAttr and archiveByAttr are the ones marked with RFC 6154 attributes.
	junkByAttr, archiveByAttr string
	move                      bool
	labels                    []string
}

// listMailboxes lists the account's mailboxes; an account without Gmail's labels has none, and its
// Inbox is the mailbox it follows (email.md, Outlook).
func (a *Account) listMailboxes(c *client.Client) (mailboxes, error) {
	boxes, err := listMailboxes(c, !a.opts.Provider.GmailExtensions)
	if err != nil || a.opts.Provider.GmailExtensions {
		return boxes, err
	}
	if a.opts.Provider.Network == IMAPNetwork {
		// A generic server's Junk and Archive count only with their RFC 6154 attributes, never by
		// name (email.md, Report an email, Generic IMAP).
		boxes.junk, boxes.archive = boxes.junkByAttr, boxes.archiveByAttr
	}
	boxes.all, boxes.labels = "INBOX", nil
	return boxes, nil
}

// outlookNames are the English names of Outlook's folders, for a server that does not mark them
// with special-use attributes (email.md, Outlook, Mailboxes).
var outlookNames = map[string]string{
	"sent items": `\sent`, "sent": `\sent`, "deleted items": `\trash`, "deleted": `\trash`,
	"junk email": `\junk`, "junk": `\junk`, "archive": `\archive`, "drafts": `\drafts`,
}

// listMailboxes finds All Mail, Trash and Spam by their special-use attributes ("[Gmail]/All Mail"
// in English accounts) and the user's labels, which are the other selectable mailboxes. byNames also
// finds Outlook's folders by their English names.
func listMailboxes(c *client.Client, byNames bool) (mailboxes, error) {
	ch := make(chan *imap.MailboxInfo, 64)
	errc := make(chan error, 1)
	go func() { errc <- c.List("", "*", ch) }()
	var out mailboxes
	byName := map[string]string{}
	for m := range ch {
		special, noselect := "", false
		for _, attr := range m.Attributes {
			switch strings.ToLower(attr) {
			case `\all`, `\trash`, `\junk`, `\sent`, `\drafts`, `\important`, `\flagged`, `\archive`:
				special = strings.ToLower(attr)
			case `\noselect`:
				noselect = true
			}
		}
		if byNames && special == "" && !noselect {
			if attr := outlookNames[strings.ToLower(m.Name)]; attr != "" && byName[attr] == "" {
				byName[attr] = m.Name
			}
		}
		switch {
		case special == `\all` && out.all == "":
			out.all = m.Name
		case special == `\trash`:
			out.trash = m.Name
		case special == `\junk`:
			out.junk, out.junkByAttr = m.Name, m.Name
		case special == `\drafts`:
			out.drafts = m.Name
		case special == `\sent`:
			out.sent = m.Name
		case special == `\archive`:
			out.archive, out.archiveByAttr = m.Name, m.Name
		case special == "" && !noselect && m.Name != "INBOX" && !strings.HasPrefix(m.Name, "[Gmail]") && !strings.HasPrefix(m.Name, "[Google Mail]"):
			out.labels = append(out.labels, m.Name)
		}
	}
	if err := <-errc; err != nil {
		return out, fmt.Errorf("list mailboxes: %w", err)
	}
	for _, f := range []struct {
		box  *string
		attr string
	}{{&out.sent, `\sent`}, {&out.trash, `\trash`}, {&out.junk, `\junk`}, {&out.archive, `\archive`}, {&out.drafts, `\drafts`}} {
		if name := byName[f.attr]; *f.box == "" && name != "" {
			*f.box = name
			out.labels = slices.DeleteFunc(out.labels, func(l string) bool { return l == name })
		}
	}
	if out.all == "" {
		out.all = "INBOX"
	}
	sort.Strings(out.labels)
	return out, nil
}

// Labels lists the account's own Gmail labels, as of the last connect.
func (a *Account) Labels() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string{}, a.mailboxes.labels...)
}

// pollWait stands in for IDLE on a server without it: it waits for the poll interval, then the
// session's next sync reads what arrived. The interval is read again for each wait, so it follows
// the app and the screen (email.md "Receiving").
func (a *Account) pollWait(ctx context.Context, c *client.Client, wake <-chan struct{}) error {
	interval := DefaultPollInterval
	if a.opts.PollInterval != nil {
		interval = a.opts.PollInterval()
	}
	a.setBusy(false)
	defer a.setBusy(true)
	t := time.NewTimer(interval)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
	case <-wake:
	case <-a.kick:
	case req := <-a.wakeCh:
		// A NOOP makes the server answer: a dead connection shows here.
		err := c.Noop()
		req.reset <- err != nil
		return err
	}
	return nil
}

func (a *Account) idle(ctx context.Context, c *client.Client, wake <-chan struct{}) error {
	a.mu.Lock()
	pending := a.newMail || len(a.flagSeqs) > 0 || len(a.pending) > 0
	a.mu.Unlock()
	if pending {
		return nil
	}
	if ok, err := c.Support("IDLE"); err != nil {
		return err
	} else if !ok {
		return a.pollWait(ctx, c, wake)
	}
	stop := make(chan struct{})
	done := make(chan error, 1)
	a.setBusy(false)
	defer a.setBusy(true)
	go func() { done <- c.Idle(stop, &client.IdleOptions{LogoutTimeout: idleRestart}) }()
	// A message waiting to be retried ends IDLE when it is due (email.md, Messages that fail to
	// store).
	var retryDue <-chan time.Time
	if !a.retryAt.IsZero() {
		rt := time.NewTimer(max(time.Until(a.retryAt), 0))
		defer rt.Stop()
		retryDue = rt.C
	}
	select {
	case <-ctx.Done():
		close(stop)
		<-done
		return ctx.Err()
	case err := <-done:
		if err == nil {
			err = errors.New("idle ended")
		}
		return err
	case <-wake:
	case <-a.kick:
	case <-retryDue:
	case req := <-a.wakeCh:
		// Ending IDLE makes the server answer: a dead connection shows here.
		close(stop)
		t := time.NewTimer(wakeAnswer)
		defer t.Stop()
		select {
		case err := <-done:
			req.reset <- err != nil
			if err != nil {
				return err
			}
			return ctx.Err()
		case <-t.C:
			a.log.Warn().Msg("The email server did not answer after the device woke; reconnecting")
			_ = c.Terminate()
			<-done
			req.reset <- true
			return errors.New("no answer after waking")
		}
	}
	// Let a burst of updates (a new thread, a flag change on several messages) land first.
	t := time.NewTimer(300 * time.Millisecond)
	select {
	case <-ctx.Done():
	case <-t.C:
	}
	close(stop)
	if err := <-done; err != nil {
		return err
	}
	return ctx.Err()
}

func (a *Account) setBusy(b bool) {
	a.mu.Lock()
	a.busy = b
	a.mu.Unlock()
}
