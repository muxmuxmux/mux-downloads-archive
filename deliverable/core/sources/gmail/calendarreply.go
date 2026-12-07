package gmail

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"github.com/emersion/go-message/mail"

	"most/core/calendarinvite"
)

// CalendarReplyID is kept before submission so a later Sent copy can establish delivery.
func (a *Account) CalendarReplyID() string { return newMessageID(a.opts.Address) }

// SubmitCalendarReply performs one explicitly confirmed iMIP submission. The caller owns
// idempotency and correlation with the sent mailbox.
func (a *Account) SubmitCalendarReply(event calendarinvite.Event, choice, id string, now time.Time) (string, error) {
	if !a.CanSend() || id == "" {
		return "failed", ErrUnsupported
	}
	out, err := CalendarReplyMessage(a.opts.Address, event, choice, id, now)
	if err != nil {
		return "failed", err
	}
	if err = a.sendSMTP(out); err != nil {
		if smtpDefinitelyFailed(err) {
			return "failed", err
		}
		return "uncertain", err
	}
	a.Kick()
	return "sent", nil
}

// CalendarReplyMessage forms a readable alternative and a standards-compliant calendar part.
func CalendarReplyMessage(from string, event calendarinvite.Event, choice, id string, now time.Time) (*Outgoing, error) {
	ics, err := calendarinvite.Reply(event, from, choice, now)
	if err != nil {
		return nil, err
	}
	subject := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(event.Title))
	if subject == "" {
		subject = "Calendar invitation"
	}
	action := map[string]string{"accepted": "Accepted", "tentative": "Tentative", "declined": "Declined"}[choice]
	subject = action + ": " + subject
	out := &Outgoing{MessageID: id, Subject: subject, To: []Address{{Addr: event.Organizer}}}
	var h mail.Header
	h.SetDate(now)
	h.SetAddressList("From", mailAddrs([]Address{{Addr: from}}))
	h.SetAddressList("To", mailAddrs(out.To))
	h.SetSubject(subject)
	h.SetMessageID(id)
	var buf bytes.Buffer
	w, err := mail.CreateWriter(&buf, h)
	if err != nil {
		return nil, err
	}
	alt, err := w.CreateInline()
	if err != nil {
		return nil, err
	}
	for _, part := range []struct {
		content, kind string
		parameters    map[string]string
	}{
		{fmt.Sprintf("%s: %s\r\n", action, strings.TrimPrefix(subject, action+": ")), "text/plain", map[string]string{"charset": "utf-8"}},
		{ics, "text/calendar", map[string]string{"charset": "utf-8", "method": "REPLY"}},
	} {
		var h mail.InlineHeader
		h.SetContentType(part.kind, part.parameters)
		h.Set("Content-Transfer-Encoding", "quoted-printable")
		body, err := alt.CreatePart(h)
		if err != nil {
			return nil, err
		}
		if _, err = body.Write([]byte(part.content)); err != nil {
			return nil, err
		}
		if err = body.Close(); err != nil {
			return nil, err
		}
	}
	if err = alt.Close(); err != nil {
		return nil, err
	}
	if err = w.Close(); err != nil {
		return nil, err
	}
	out.Raw = buf.Bytes()
	return out, nil
}
