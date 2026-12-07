package gmail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"

	"most/core/people"
	"most/core/store"
)

// Outgoing is a reply ready for SMTP.
type Outgoing struct {
	MessageID   string
	Subject     string
	To, Cc, Bcc []Address
	InReplyTo   string
	References  []string
	Raw         []byte
	Attachments []Attachment
}

// replyRecipients picks a reply-all's recipients from the message replied to (email.md, Sending):
// its Reply-To or sender, plus everyone else on it except the user. A reply to the user's own
// message goes to that message's recipients again.
func (a *Account) replyRecipients(p *Payload, fromMe bool) (to, cc []Address) {
	seen := map[string]bool{}
	add := func(list *[]Address, addrs ...Address) {
		for _, x := range addrs {
			k := people.MatchEmail(x.Addr)
			if k == "" || seen[k] || a.isMe(x.Addr) {
				continue
			}
			seen[k] = true
			*list = append(*list, x)
		}
	}
	if fromMe {
		add(&to, p.To...)
		add(&cc, p.Cc...)
		return to, cc
	}
	if len(p.ReplyTo) > 0 {
		add(&to, p.ReplyTo...)
	} else {
		add(&to, p.From)
	}
	add(&cc, p.To...)
	add(&cc, p.Cc...)
	return to, cc
}

func newMessageID(address string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	domain := "most.local"
	if at := strings.LastIndexByte(address, '@'); at >= 0 && at < len(address)-1 {
		domain = address[at+1:]
	}
	return "most." + hex.EncodeToString(b[:]) + "@" + domain
}

// BuildReply composes a plain-text reply-all to the latest message of a thread.
func (a *Account) BuildReply(latest *Payload, latestFromMe bool, text string, now time.Time) (*Outgoing, error) {
	return a.buildReplyTo(latest, latestFromMe, true, text, now)
}

// buildReplyTo answers one message: its Reply-To or sender, and with all everyone else on it.
func (a *Account) buildReplyTo(orig *Payload, origFromMe, all bool, text string, now time.Time) (*Outgoing, error) {
	to, cc := a.replyRecipients(orig, origFromMe)
	if !all {
		cc = nil
	}
	if len(to) == 0 {
		to, cc = cc, nil
	}
	if len(to) == 0 {
		return nil, errors.New("this email has nobody to reply to")
	}
	return a.buildThreadReply(orig, to, cc, text, now)
}

func (a *Account) buildThreadReply(orig *Payload, to, cc []Address, text string, now time.Time) (*Outgoing, error) {
	base := BaseSubject(orig.Subject)
	subject := "Re: " + base
	if base == "" {
		subject = "Re:"
	}
	var inReplyTo string
	var refs []string
	if orig.MessageID != "" {
		inReplyTo = orig.MessageID
		refs = append(append([]string(nil), orig.References...), orig.MessageID)
		if len(refs) > 20 {
			// Keep the thread root and the most recent ancestors, as RFC 5322 suggests.
			refs = append(refs[:1], refs[len(refs)-19:]...)
		}
	}
	return a.buildMessage(to, cc, subject, inReplyTo, refs, text, now)
}

// buildMessage writes a plain-text message from the account.
func (a *Account) buildMessage(to, cc []Address, subject, inReplyTo string, refs []string, text string, now time.Time) (*Outgoing, error) {
	return a.buildMessageWithAttachment(to, cc, subject, inReplyTo, refs, text, now, nil, nil)
}

func (a *Account) buildMessageWithAttachment(to, cc []Address, subject, inReplyTo string, refs []string, text string,
	now time.Time, attachment *store.PersonMultiSendAttachment, data []byte) (*Outgoing, error) {
	out := &Outgoing{MessageID: newMessageID(a.opts.Address), To: to, Cc: cc, Subject: subject, InReplyTo: inReplyTo, References: refs}
	var h mail.Header
	h.SetDate(now)
	h.SetAddressList("From", []*mail.Address{{Address: a.opts.Address}})
	h.SetAddressList("To", mailAddrs(to))
	if len(cc) > 0 {
		h.SetAddressList("Cc", mailAddrs(cc))
	}
	h.SetSubject(subject)
	h.SetMessageID(out.MessageID)
	if inReplyTo != "" {
		h.SetMsgIDList("In-Reply-To", []string{inReplyTo})
		h.SetMsgIDList("References", refs)
	}
	if attachment != nil {
		if len(data) == 0 || int64(len(data)) != attachment.Size {
			return nil, errors.New("the saved attachment is unavailable")
		}
		raw, err := buildAttachedMessage(h, text, attachment, data)
		if err != nil {
			return nil, err
		}
		out.Raw = raw
		for _, p := range ListAttachments(raw, "") {
			out.Attachments = append(out.Attachments, Attachment{Name: p.Name, Type: p.Type, Size: p.Size, Part: p.Part, ContentID: p.ContentID})
		}
		return out, nil
	}
	h.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	h.Set("Content-Transfer-Encoding", "quoted-printable")
	var buf bytes.Buffer
	w, err := mail.CreateSingleInlineWriter(&buf, h)
	if err != nil {
		return nil, err
	}
	if _, err = w.Write([]byte(strings.ReplaceAll(text, "\n", "\r\n"))); err != nil {
		return nil, err
	}
	if err = w.Close(); err != nil {
		return nil, err
	}
	out.Raw = buf.Bytes()
	return out, nil
}

func buildAttachedMessage(header mail.Header, text string, attachment *store.PersonMultiSendAttachment, data []byte) ([]byte, error) {
	var buf bytes.Buffer
	writer, err := mail.CreateWriter(&buf, header)
	if err != nil {
		return nil, err
	}
	var body mail.InlineHeader
	body.Set("Content-Type", "text/plain; charset=utf-8")
	body.Set("Content-Transfer-Encoding", "quoted-printable")
	inline, err := writer.CreateInline()
	if err != nil {
		return nil, err
	}
	part, err := inline.CreatePart(body)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write([]byte(strings.ReplaceAll(text, "\n", "\r\n"))); err != nil {
		return nil, err
	}
	if err := part.Close(); err != nil {
		return nil, err
	}
	if err := inline.Close(); err != nil {
		return nil, err
	}
	var file mail.AttachmentHeader
	file.Set("Content-Type", attachment.Mime)
	file.Set("Content-Transfer-Encoding", "base64")
	file.SetFilename(attachment.Name)
	part, err = writer.CreateAttachment(file)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(data); err != nil {
		return nil, err
	}
	if err := part.Close(); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func mailAddrs(list []Address) []*mail.Address {
	out := make([]*mail.Address, 0, len(list))
	for _, x := range list {
		out = append(out, &mail.Address{Name: x.Name, Address: x.Addr})
	}
	return out
}

// Reply sends text as a reply-all to a thread's latest email. It is only ever called for a message
// the user typed and sent (safety.md). The item is stored at once as pending; SMTP runs in the
// background and the copy Gmail files in All Mail later merges into the same item by Message-ID.
func (a *Account) Reply(ctx context.Context, convID int64, text string) (*store.Item, error) {
	items, err := a.opts.Store.ConversationItems(ctx, convID)
	if err != nil {
		return nil, err
	}
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == "email" {
			return a.ReplyTo(ctx, items[i].ID, true, text)
		}
	}
	return nil, errors.New("this thread has no email to reply to")
}

// ReplyTo answers one email (email.md, Replying to one message), in that email's conversation.
func (a *Account) ReplyTo(ctx context.Context, itemID int64, all bool, text string) (*store.Item, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("empty message")
	}
	orig, err := a.opts.Store.GetItem(ctx, itemID)
	if err != nil {
		return nil, err
	} else if orig == nil || orig.Kind != "email" || orig.AccountID != a.opts.AccountID {
		return nil, errors.New("no such email in this account")
	}
	op, err := DecodePayload(orig.Payload)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out, err := a.buildReplyTo(op, orig.FromMe, all, text, now)
	if err != nil {
		return nil, err
	}
	return a.storeOutgoing(ctx, orig.ConversationID, op.GmThrID, out, text, now)
}

// BlastReplyAddress names the one existing remote party. A list, forwarded Reply-To, or
// multi-party message cannot supply a reviewed 1:1 destination.
func BlastReplyAddress(p *Payload, fromMe bool, own string) string {
	own = people.MatchEmail(own)
	if own == "" || p == nil || fromMe && people.MatchEmail(p.From.Addr) != own {
		return ""
	}
	values := map[string]bool{}
	ownInRecipients := false
	for _, addr := range append(append([]Address(nil), p.To...), p.Cc...) {
		if email := people.NormalizeEmail(addr.Addr); email != "" {
			if people.MatchEmail(email) == own {
				ownInRecipients = true
			} else {
				values[email] = true
			}
		}
	}
	if !fromMe {
		sender := people.NormalizeEmail(p.From.Addr)
		if sender == "" || people.MatchEmail(sender) == own || !ownInRecipients {
			return ""
		}
		values[sender] = true
		if len(p.ReplyTo) != 0 && (len(p.ReplyTo) != 1 || people.NormalizeEmail(p.ReplyTo[0].Addr) != sender) {
			return ""
		}
	}
	if len(values) == 1 {
		for email := range values {
			return email
		}
	}
	return ""
}

// SendBlastReply uses the exact reviewed address without reply-all, CC or rerouting.
func (a *Account) SendBlastReply(ctx context.Context, itemID int64, address, text string) (*store.Item, error) {
	if store.BlastRecipientInContext(ctx) == 0 || strings.TrimSpace(text) == "" || address == "" {
		return nil, errors.New("the Blast email needs a reviewed recipient and text")
	}
	orig, err := a.opts.Store.GetItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if orig == nil || orig.Kind != "email" || orig.Redacted || orig.AccountID != a.opts.AccountID {
		return nil, errors.New("the reviewed email no longer exists")
	}
	p, err := DecodePayload(orig.Payload)
	if err != nil {
		return nil, err
	}
	if BlastReplyAddress(p, orig.FromMe, a.opts.Address) != address {
		return nil, errors.New("the reviewed email recipient changed")
	}
	now := time.Now()
	out, err := a.buildThreadReply(p, []Address{{Addr: address}}, nil, text, now)
	if err != nil {
		return nil, err
	}
	return a.storeOutgoing(ctx, orig.ConversationID, p.GmThrID, out, text, now)
}

// SendNew sends a new email, starting a new thread (email.md, New email). Its conversation is
// provisional until Gmail's copy moves the item into the Gmail thread.
func (a *Account) SendNew(ctx context.Context, to, cc []Address, subject, text string) (*store.Item, error) {
	return a.SendNewWithBCC(ctx, to, cc, nil, subject, text)
}

func (a *Account) SendNewWithBCC(ctx context.Context, to, cc, bcc []Address, subject, text string) (*store.Item, error) {
	return a.sendNew(ctx, to, cc, bcc, subject, text, 0, nil, nil)
}

// SendNewWithAttachment sends a new email with one file attached, through the same outbox and
// SMTP submission as SendNew (a feedback report, login-and-health.md "From the mux assistant").
func (a *Account) SendNewWithAttachment(ctx context.Context, to []Address, subject, text string,
	attachment *store.PersonMultiSendAttachment, data []byte) (*store.Item, error) {
	if attachment == nil {
		return nil, errors.New("no attachment")
	}
	return a.sendNew(ctx, to, nil, nil, subject, text, 0, attachment, data)
}

// SendPersonMulti submits one address through a frozen person multi-send route.
func (a *Account) SendPersonMulti(ctx context.Context, personID int64, address, subject, text string,
	attachment *store.PersonMultiSendAttachment, data []byte) (*store.Item, error) {
	if personID <= 0 || store.BlastRecipientInContext(ctx) == 0 {
		return nil, errors.New("a prepared person send is required")
	}
	return a.sendNew(ctx, []Address{{Addr: address}}, nil, nil, subject, text, personID, attachment, data)
}

func (a *Account) sendNew(ctx context.Context, to, cc, bcc []Address, subject, text string, personID int64,
	attachment *store.PersonMultiSendAttachment, data []byte) (*store.Item, error) {
	if !a.CanSend() {
		return nil, ErrUnsupported
	}
	text = strings.TrimSpace(text)
	if text == "" && attachment == nil {
		return nil, errors.New("empty message")
	}
	if len(to) == 0 {
		return nil, errors.New("no recipient")
	}
	for _, x := range append(append(append([]Address(nil), to...), cc...), bcc...) {
		if people.NormalizeEmail(x.Addr) == "" {
			return nil, fmt.Errorf("%q is not an email address", x.Addr)
		}
	}
	now := time.Now()
	out, err := a.buildMessageWithAttachment(to, cc, strings.TrimSpace(subject), "", nil, text, now, attachment, data)
	if err != nil {
		return nil, err
	}
	out.Bcc = bcc
	st := a.opts.Store
	convID, _, err := st.EnsureConversation(ctx, a.opts.AccountID+"/out/"+out.MessageID, a.opts.AccountID, "email_thread")
	if err != nil {
		return nil, err
	}
	title := out.Subject
	if title == "" {
		title = "(no subject)"
	}
	if err = st.SetConversationTitle(ctx, convID, title); err != nil {
		return nil, err
	}
	if personID != 0 {
		if err := st.BindPersonMultiSendConversation(ctx, convID, personID, a.opts.AccountID, "email_thread"); err != nil {
			return nil, err
		}
	}
	return a.storeOutgoing(ctx, convID, "", out, text, now)
}

// storeOutgoing stores a message being sent as a pending item and hands it to SMTP.
func (a *Account) storeOutgoing(ctx context.Context, convID int64, thrid string, out *Outgoing, text string, now time.Time) (*store.Item, error) {
	if !a.CanSend() {
		return nil, ErrUnsupported
	}
	st := a.opts.Store
	p := &Payload{
		MessageID: out.MessageID, GmThrID: thrid, Subject: out.Subject,
		From: Address{Addr: a.opts.Address}, To: out.To, Cc: out.Cc,
		InReplyTo: out.InReplyTo, References: out.References, Text: text, Seen: true, Attachments: out.Attachments,
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	ids := identityCache{}
	self, err := a.identity(ctx, ids, Address{Addr: a.opts.Address})
	if err != nil {
		return nil, err
	}
	it := &store.Item{
		AccountID: a.opts.AccountID, ConversationID: convID, Kind: "email",
		NativeID: a.itemNativeID(out.MessageID, ""), FromMe: true, TS: now.UnixMilli(),
		Summary: EmailSummary(out.Subject, text), Payload: payload, SendStatus: "pending",
	}
	if len(out.Attachments) > 0 && a.opts.Blobs != nil {
		if it.BlobRef, err = a.opts.Blobs.Put(out.Raw); err != nil {
			return nil, err
		}
	}
	if self != 0 {
		it.SenderIdentityID = &self
	}
	submission := a.smtpSubmission()
	snapshot := smtpSnapshot{AccountID: it.AccountID, Identity: submission.identity, Recipients: smtpRecipients(out), Raw: out.Raw}
	ctx, err = store.WithNativeSendSnapshot(ctx, snapshot)
	if err != nil {
		return nil, err
	}
	inserted, err := st.InsertItem(ctx, it, false)
	if err != nil {
		return nil, err
	}
	if !inserted {
		if store.BlastRecipientInContext(ctx) != 0 {
			return nil, errors.New("the Blast source item already exists")
		}
		return nil, errors.New("the outgoing email already exists")
	}
	for role, list := range map[string][]Address{"to": out.To, "cc": out.Cc} {
		for _, addr := range list {
			if id, err := a.identity(ctx, ids, addr); err == nil && id != 0 {
				_ = st.AddItemIdentity(ctx, it.ID, id, role)
			}
		}
	}
	st.MarkThreadsDirty()
	if a.opts.Sink != nil {
		a.opts.Sink.ItemAdded(ctx, it, false)
	}
	go a.deliver(context.WithoutCancel(ctx), it, submission, snapshot)
	return it, nil
}

func (a *Account) deliver(ctx context.Context, it *store.Item, submission smtpSubmission, snapshot smtpSnapshot) {
	status, message := "sent", ""
	if err := submission.send(snapshot.Recipients, snapshot.Raw); err != nil {
		status, message = "uncertain", err.Error()
		if smtpDefinitelyFailed(err) {
			status = "failed"
		}
		a.log.Warn().Str("status", status).Msg("Email submission ended without confirmation")
	} else {
		a.log.Info().Msg("Sent an email")
	}
	convID, err := a.opts.Store.SetItemSendStatus(ctx, it.NativeID, status, message)
	if err != nil {
		a.log.Err(err).Msg("Failed to save send status")
	} else if convID != 0 && a.opts.Sink != nil {
		a.opts.Sink.ItemChanged(ctx, convID, it.NativeID)
	}
	a.Kick() // A later Sent copy can confirm a submission whose reply was lost.
}

// SMTPSettings holds the explicit submission endpoint and credentials for a generic mail account.
type SMTPSettings struct {
	Addr     string
	StartTLS bool
	Auth     AppPassword
}

func (a *Account) SetOutgoingSMTP(settings *SMTPSettings) {
	a.outgoingSMTP.Store(settings)
}

// VerifySMTP authenticates over verified TLS without starting a mail transaction.
func VerifySMTP(settings *SMTPSettings) error {
	c, err := openSMTP(settings.Addr, settings.StartTLS, false, settings.Auth, nil)
	if err != nil {
		return errors.New("Could not verify SMTP over TLS. Check the hostname, port, security mode and SMTP credentials.")
	}
	defer c.Close()
	return nil
}

func openSMTP(addr string, startTLS, plain bool, credentials Auth, roots *x509.CertPool) (*smtp.Client, error) {
	d := &net.Dialer{Timeout: 30 * time.Second}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	tlsConfig := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: roots}
	var conn net.Conn
	if plain || startTLS {
		conn, err = d.Dial("tcp", addr)
	} else {
		conn, err = tls.DialWithDialer(d, "tcp", addr, tlsConfig)
	}
	if err != nil {
		return nil, fmt.Errorf("SMTP connection: %w", err)
	}
	var c *smtp.Client
	if startTLS && !plain {
		if err = conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
			conn.Close()
			return nil, err
		}
		if c, err = smtp.NewClientStartTLS(conn, tlsConfig); err != nil {
			conn.Close()
			return nil, fmt.Errorf("SMTP STARTTLS: %w", err)
		}
		if err = conn.SetDeadline(time.Time{}); err != nil {
			c.Close()
			return nil, err
		}
	} else {
		c = smtp.NewClient(conn)
	}
	c.CommandTimeout = time.Minute
	c.SubmissionTimeout = 2 * time.Minute
	if err = c.Hello("localhost"); err == nil {
		var auth sasl.Client
		if auth, err = credentials.SMTP(); err == nil {
			err = c.Auth(auth)
		}
	}
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("SMTP login: %w", err)
	}
	return c, nil
}

type smtpIdentity struct {
	Network, Sender, Address, Username, Mechanism string
	StartTLS, Plain                               bool
}

type smtpSnapshot struct {
	AccountID  string
	Identity   smtpIdentity
	Recipients []string
	Raw        []byte
}

type smtpSubmission struct {
	identity smtpIdentity
	auth     Auth
}

func (a *Account) smtpSubmission() smtpSubmission {
	identity := smtpIdentity{Network: a.opts.Provider.Network, Sender: a.opts.Address,
		Address: a.opts.SMTPAddr, StartTLS: a.opts.Provider.SMTPStartTLS, Plain: a.opts.Plain}
	auth := a.opts.Auth
	if IsGenericMailNetwork(identity.Network) {
		settings := a.outgoingSMTP.Load()
		if settings == nil {
			return smtpSubmission{identity: identity}
		}
		identity.Address, identity.StartTLS, identity.Plain, auth = settings.Addr, settings.StartTLS, false, settings.Auth
	}
	switch credentials := auth.(type) {
	case AppPassword:
		identity.Username, identity.Mechanism = credentials.Username, "plain"
	case OAuth:
		identity.Username, identity.Mechanism = credentials.Username, "xoauth2"
	}
	return smtpSubmission{identity: identity, auth: auth}
}

func smtpRecipients(out *Outgoing) []string {
	recipients := make([]string, 0, len(out.To)+len(out.Cc)+len(out.Bcc))
	for _, group := range [][]Address{out.To, out.Cc, out.Bcc} {
		for _, recipient := range group {
			recipients = append(recipients, recipient.Addr)
		}
	}
	return recipients
}

func (a *Account) RetrySend(ctx context.Context, item *store.Item, profileID string) (*store.Item, error) {
	st := a.opts.Store
	var snapshot smtpSnapshot
	if err := st.NativeSendSnapshot(ctx, item.ID, profileID, &snapshot); err != nil {
		return nil, err
	}
	submission := a.smtpSubmission()
	if snapshot.AccountID != a.opts.AccountID || snapshot.AccountID != item.AccountID ||
		snapshot.Identity != submission.identity || submission.auth == nil {
		return nil, errors.New("the original SMTP submission identity is unavailable")
	}
	claimed, err := st.ClaimNativeSendRetry(ctx, item, profileID)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return st.GetItem(ctx, item.ID)
	}
	if a.opts.Sink != nil {
		a.opts.Sink.ItemChanged(ctx, item.ConversationID, item.NativeID)
	}
	go a.deliver(context.WithoutCancel(ctx), item, submission, snapshot)
	return st.GetItem(ctx, item.ID)
}

func (a *Account) sendSMTP(out *Outgoing) error {
	return a.smtpSubmission().send(smtpRecipients(out), out.Raw)
}

func (s smtpSubmission) send(recipients []string, raw []byte) error {
	if s.auth == nil {
		return &smtpNotAccepted{ErrUnsupported}
	}
	c, err := openSMTP(s.identity.Address, s.identity.StartTLS, s.identity.Plain, s.auth, nil)
	if err != nil {
		return &smtpNotAccepted{errors.New("Could not connect and authenticate to the outgoing SMTP server.")}
	}
	defer c.Close()

	if err = submitSMTP(c, s.identity.Sender, recipients, raw); err != nil {
		// Server diagnostics can contain addresses, credentials or the message body.
		if smtpDefinitelyFailed(err) {
			return &smtpNotAccepted{errors.New("The outgoing SMTP server did not accept the message.")}
		}
		return errors.New("The outgoing SMTP server did not confirm acceptance.")
	}

	// The server has accepted the message. QUIT is bounded, best-effort cleanup.
	c.CommandTimeout = 2 * time.Second
	_ = c.Quit()
	return nil
}

type smtpNotAccepted struct{ error }

func (e *smtpNotAccepted) Unwrap() error { return e.error }

func smtpDefinitelyFailed(err error) bool {
	var before *smtpNotAccepted
	var rejected *smtp.SMTPError
	return errors.As(err, &before) ||
		(errors.As(err, &rejected) && rejected.Code >= 400 && rejected.Code < 600)
}

// submitSMTP keeps the envelope separate from the MIME content. Only closing the DATA writer
// sends the final terminator, after which an absent or invalid reply leaves acceptance unknown.
func submitSMTP(c *smtp.Client, from string, recipients []string, raw []byte) error {
	var opts *smtp.MailOptions
	needsUTF8 := func(address string) bool {
		return strings.IndexFunc(address, func(r rune) bool { return r > 127 }) >= 0
	}
	if needsUTF8(from) {
		opts = &smtp.MailOptions{UTF8: true}
	}
	for _, recipient := range recipients {
		if needsUTF8(recipient) {
			opts = &smtp.MailOptions{UTF8: true}
			break
		}
	}
	if err := c.Mail(from, opts); err != nil {
		return &smtpNotAccepted{err}
	}
	for _, recipient := range recipients {
		if err := c.Rcpt(recipient, nil); err != nil {
			return &smtpNotAccepted{err}
		}
	}
	writer, err := c.Data()
	if err != nil {
		return &smtpNotAccepted{err}
	}
	n, err := writer.Write(raw)
	if err != nil {
		return &smtpNotAccepted{err}
	}
	if n != len(raw) {
		return &smtpNotAccepted{io.ErrShortWrite}
	}
	return writer.Close()
}
