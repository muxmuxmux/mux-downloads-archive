package api

import (
	"errors"
	"net/mail"
	"strings"
	"unicode"

	"most/core/people"
	"most/core/sources"
	"most/core/store"
)

type emailComposeOption struct {
	emailAddress
	ContactName   string `json:"contact_name,omitempty"`
	ContactAvatar string `json:"contact_avatar,omitempty"`
}

// composeAddress accepts a single bare address compatible with the email composer's recipient
// fields. It preserves the exact address for sending and never checks it on the network.
func composeAddress(raw string) string {
	address := strings.TrimSpace(raw)
	if strings.ContainsAny(address, "(),;<>:") || strings.ContainsFunc(address, unicode.IsSpace) {
		return ""
	}
	parsed, err := mail.ParseAddress(address)
	if err != nil || parsed.Address != address {
		return ""
	}
	return address
}

func (c *Core) emailComposeOptions(raw, profileID string) (*emailComposeOption, error) {
	address := composeAddress(raw)
	if address == "" {
		return nil, nil
	}
	selection, err := c.emailComposeSelection(address, profileID)
	if err != nil {
		return nil, err
	}
	out := &emailComposeOption{emailAddress: selection}

	var personID int64
	var count int
	err = c.reads.DB.QueryRowContext(c.ctx, `
		SELECT COALESCE(MIN(p.id), 0), COUNT(DISTINCT p.id)
		FROM most_identity_key k JOIN most_person_identity pi ON pi.identity_id = k.identity_id
		JOIN most_person p ON p.id = pi.person_id
		WHERE k.type = 'email' AND k.value = ? AND p.is_self = 0`, people.NormalizeEmail(address)).Scan(&personID, &count)
	if err != nil || count != 1 {
		return out, err
	}
	if profileID != "" && profileID != store.EverythingProfile {
		_, persons, err := c.reads.ProfileScope(c.ctx, profileID)
		if err != nil || !persons[personID] {
			return out, err
		}
	}
	err = c.reads.DB.QueryRowContext(c.ctx, `SELECT display_name, avatar FROM most_person WHERE id = ?`, personID).
		Scan(&out.ContactName, &out.ContactAvatar)
	return out, err
}

func (c *Core) emailComposeSelection(address, profileID string) (emailAddress, error) {
	accounts, err := c.emailComposeAccounts(profileID)
	if err != nil {
		return emailAddress{}, err
	}
	out := emailAddress{
		Address: address, Accounts: accounts, DefaultAccountID: c.defaultEmailAccountFrom(address, accounts),
	}
	for _, a := range accounts {
		if a.ID == out.DefaultAccountID {
			out.DefaultAccount = a.Address
			break
		}
	}
	return out, nil
}

func (c *Core) emailComposeAccounts(profileID string) ([]emailAccountInfo, error) {
	allowed, all, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil {
		return nil, err
	}
	accounts, err := c.emailAccounts()
	if err != nil {
		return nil, err
	}
	out := []emailAccountInfo{}
	for _, a := range accounts {
		if (!all && !allowed[a.ID]) || (a.State != sources.StateConnected && a.State != sources.StateBackfilling) {
			continue
		}
		if acc := c.gmailByID(a.ID); acc != nil && acc.CanSend() && acc.Address() != "" {
			out = append(out, emailAccountInfo{ID: a.ID, Address: acc.Address()})
		}
	}
	return out, nil
}

func (c *Core) checkEmailComposeAccount(profileID, accountID string) error {
	accounts, err := c.emailComposeAccounts(profileID)
	if err != nil {
		return err
	}
	for _, a := range accounts {
		if a.ID == accountID {
			return nil
		}
	}
	return errors.New("the selected email account is no longer available in this profile")
}
