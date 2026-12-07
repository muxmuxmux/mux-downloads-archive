package gmail

import (
	"context"
	"slices"
	"strings"

	"most/core/calendarinvite"
	"most/core/store"
)

// CalendarInvites binds each scheduling component to the receiving login. Mail body heuristics,
// display names, mailbox aliases and Reply-To cannot choose either end of a calendar response.
func CalendarInvites(p *Parsed, receiver, network string) []store.CalendarInvite {
	receiver = calendarinvite.Mailbox(receiver)
	directRecipient := slices.ContainsFunc(append(slices.Clone(p.To), p.Cc...), func(address Address) bool {
		return strings.EqualFold(calendarinvite.Mailbox(address.Addr), receiver)
	})
	from := ""
	if len(p.From) == 1 {
		from = calendarinvite.Mailbox(p.From[0].Addr)
	}
	senderVerified := from != "" && p.Auth.Authenticated(network, from)
	var out []store.CalendarInvite
	for _, raw := range p.Calendars {
		for _, e := range calendarinvite.Parse(raw) {
			matched := 0
			for _, addr := range e.Attendees {
				if strings.EqualFold(receiver, addr) {
					matched++
				}
			}
			organizerMail := strings.EqualFold(from, e.Organizer) || strings.EqualFold(from, e.SentBy) ||
				strings.EqualFold(from, "calendar-notification@google.com")
			i := store.CalendarInvite{Event: e}
			if receiver != "" && directRecipient && (matched == 1 || e.Method == "CANCEL" && len(e.Attendees) == 0) {
				i.Attendee = receiver
				i.Authoritative = senderVerified && organizerMail && !strings.EqualFold(receiver, e.Organizer)
			}
			out = append(out, i)
		}
	}
	return out
}

type calendarInviteSink interface{ CalendarInvitesChanged() }

func (a *Account) notifyCalendarInvitesChanged() {
	if sink, ok := a.opts.Sink.(calendarInviteSink); ok {
		sink.CalendarInvitesChanged()
	}
}

func (a *Account) reconcileCalendarReply(ctx context.Context, m *meta, from, messageID string) {
	if (!m.sentCopy && !hasFlag(m.labels, `\Sent`)) || messageID == "" || !strings.EqualFold(from, a.opts.Address) {
		return
	}
	changed, err := a.opts.Store.FinishCalendarReply(ctx, a.opts.AccountID, messageID, "sent")
	if err != nil {
		a.log.Warn().Err(err).Msg("Failed to reconcile a calendar reply")
	}
	if changed {
		a.notifyCalendarInvitesChanged()
	}
}
