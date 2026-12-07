package api

import (
	"context"

	"most/core/mailparticipants"
	"most/core/people"
	"most/core/sources/gmail"
)

// threadParticipant is one roster entry with its uniquely matched visible contact.
type threadParticipant struct {
	mailparticipants.RosterEntry
	Contact *emailHeaderContact `json:"contact,omitempty"`
}

type threadParticipants struct {
	FirstItemID int64                            `json:"first_item_id,omitempty"`
	Points      map[int64]mailparticipants.Point `json:"points"`
	Roster      []threadParticipant              `json:"roster"`
}

// selfEmail reports the user's own normalised addresses: the accounts' addresses, addresses
// marked as the user's own and the self person's addresses.
func (c *Core) selfEmail(ctx context.Context, accountIDs ...string) (func(string) bool, error) {
	own, err := c.reads.SelfEmailAddresses(ctx)
	if err != nil {
		return nil, err
	}
	for _, accountID := range accountIDs {
		account, err := c.reads.GetAccount(ctx, accountID)
		if err != nil {
			return nil, err
		}
		if account == nil {
			continue
		}
		for _, addr := range []string{account.LoginID, account.RemoteName} {
			if key := people.NormalizeEmail(addr); key != "" {
				own[key] = true
			}
		}
	}
	return func(addr string) bool { return own[people.NormalizeEmail(addr)] }, nil
}

func toParticipantAddresses(list []gmail.Address) []mailparticipants.Address {
	out := make([]mailparticipants.Address, 0, len(list))
	for _, a := range list {
		out = append(out, mailparticipants.Address{Name: a.Name, Addr: a.Addr})
	}
	return out
}

// emailThreadParticipants computes the baseline, change points and roster of one email
// thread visible in the profile (email.md "Thread participants").
func (c *Core) emailThreadParticipants(ctx context.Context, conversationID int64, profileID string) (threadParticipants, error) {
	empty := threadParticipants{Points: map[int64]mailparticipants.Point{}, Roster: []threadParticipant{}}
	conv, err := c.reads.GetConversation(ctx, conversationID)
	if err != nil || conv == nil || conv.Kind != "email_thread" {
		return empty, err
	}
	accounts, all, err := c.reads.ProfileAccounts(ctx, profileID)
	if err != nil {
		return empty, err
	}
	if !all {
		membership, err := c.reads.LoadMembership(ctx)
		if err != nil || !membership.In(conv, profileID) {
			return empty, err
		}
	}
	items, err := c.reads.ThreadEmails(ctx, conv.ID)
	if err != nil || len(items) == 0 {
		return empty, err
	}
	accountIDs := []string{conv.AccountID}
	for _, it := range items {
		if it.AccountID != conv.AccountID {
			accountIDs = append(accountIDs, it.AccountID)
		}
	}
	self, err := c.selfEmail(ctx, accountIDs...)
	if err != nil {
		return empty, err
	}
	messages := make([]mailparticipants.Message, 0, len(items))
	contacts := map[string]emailHeaderContact{}
	ambiguous := map[string]bool{}
	for _, it := range items {
		p, err := gmail.DecodePayload(it.Payload)
		if err != nil {
			continue
		}
		m := mailparticipants.Message{ID: it.ID, From: mailparticipants.Address{Name: p.From.Name, Addr: p.From.Addr},
			To: toParticipantAddresses(p.To), Cc: toParticipantAddresses(p.Cc)}
		var bcc []gmail.Address
		if it.FromMe {
			// Bcc is known only on the user's own sent mail whose cached header retains it.
			if bcc = c.cachedOutgoingBCC(it); len(bcc) > 0 {
				m.Bcc, m.BccKnown = toParticipantAddresses(bcc), true
			}
		}
		messages = append(messages, m)
		keys := map[string]bool{}
		for _, list := range [][]gmail.Address{{p.From}, p.To, p.Cc, bcc} {
			for _, a := range list {
				if key := people.NormalizeEmail(a.Addr); key != "" && !self(key) {
					keys[key] = true
				}
			}
		}
		found, err := c.emailHeaderContacts(it, keys, accounts, all)
		if err != nil {
			return empty, err
		}
		for addr, contact := range found {
			if previous, ok := contacts[addr]; ok && previous.PersonID != contact.PersonID {
				ambiguous[addr] = true
			} else if !ok {
				contacts[addr] = contact
			}
		}
	}
	thread := mailparticipants.Compute(messages, self)
	out := threadParticipants{FirstItemID: thread.First, Points: thread.Points, Roster: make([]threadParticipant, 0, len(thread.Roster))}
	for _, e := range thread.Roster {
		entry := threadParticipant{RosterEntry: e}
		key := people.NormalizeEmail(e.Addr)
		if contact, ok := contacts[key]; ok && !e.Self && !ambiguous[key] {
			entry.Contact = &contact
		}
		out.Roster = append(out.Roster, entry)
	}
	return out, nil
}

// selfAddressesOn lists the item's header addresses that are the user's own.
func selfAddressesOn(p *gmail.Payload, bcc []gmail.Address, self func(string) bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, list := range [][]gmail.Address{{p.From}, p.To, p.Cc, bcc} {
		for _, a := range list {
			if key := people.NormalizeEmail(a.Addr); key != "" && !seen[key] && self(key) {
				seen[key] = true
				out = append(out, key)
			}
		}
	}
	return out
}
