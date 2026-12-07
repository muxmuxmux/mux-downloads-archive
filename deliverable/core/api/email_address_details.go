package api

import (
	"errors"

	"maunium.net/go/mautrix/id"

	"most/core/people"
	"most/core/store"
)

type addressConversationParams struct {
	Address   string `json:"address"`
	ProfileID string `json:"profile_id"`
	store.TimelineQuery
}

type emailAddressDetails struct {
	Compose        emailAddress        `json:"compose"`
	Contact        *emailHeaderContact `json:"contact,omitempty"`
	MailAccountIDs []string            `json:"mail_account_ids,omitempty"`
}

func (c *Core) emailAddressDetails(address, profileID string) (*emailAddressDetails, error) {
	if address = composeAddress(address); address == "" {
		return nil, nil
	}
	compose, err := c.emailComposeSelection(address, profileID)
	if err != nil {
		return nil, err
	}
	mailAccounts, sourceAccounts, err := c.exactEmailAccounts(profileID, nil)
	if err != nil {
		return nil, err
	}
	out := &emailAddressDetails{Compose: compose, MailAccountIDs: mailAccounts}
	matches, err := c.reads.EmailAddressPeople(c.ctx, people.NormalizeEmail(address), mailAccounts, sourceAccounts, true)
	if err != nil || len(matches) != 1 {
		return out, err
	}
	for personID, identityIDs := range matches {
		sums, err := c.peopleReads.Summaries(c.ctx, []int64{personID})
		if err != nil {
			return out, err
		}
		if p := sums[personID]; p != nil {
			if profileID != "" && profileID != store.EverythingProfile {
				p = scopedEmailPerson(p, identityIDs, address)
			}
			name := p.DisplayName
			if name == "" || composeAddress(name) != "" {
				name = address
			}
			out.Contact = &emailHeaderContact{PersonID: personID, Name: name, Avatar: p.Avatar}
			if _, err := c.blobs.PathFor(id.ContentURIString(out.Contact.Avatar)); err != nil {
				out.Contact.Avatar = ""
			}
		}
	}
	return out, nil
}

func (c *Core) emailAddressTimeline(p addressConversationParams) ([]*store.TimelineEntry, error) {
	address := composeAddress(p.Address)
	if address == "" {
		return nil, errors.New("enter one valid email address")
	}
	accounts, _, err := c.exactEmailAccounts(p.ProfileID, nil)
	if err != nil {
		return nil, err
	}
	p.Limit = min(p.Limit, 200)
	return c.reads.EmailAddressTimeline(c.ctx, people.NormalizeEmail(address), accounts, p.TimelineQuery)
}
