package api

import (
	"encoding/json"
	"os"
	"strings"

	"maunium.net/go/mautrix/id"

	"most/core/people"
	"most/core/sources/gmail"
	"most/core/store"
)

type emailHeaderContact struct {
	PersonID int64  `json:"person_id"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar,omitempty"`
}

type emailDisplay struct {
	Avatar         string                        `json:"avatar,omitempty"`
	BCC            []gmail.Address               `json:"bcc,omitempty"`
	Contacts       map[string]emailHeaderContact `json:"contacts,omitempty"`
	RecipientIcons map[string]string             `json:"recipient_icons,omitempty"`
	ExportImport   *emailExportImport            `json:"export_import,omitempty"`
	// Self lists the item's header addresses that are the user's own (email.md "Thread participants").
	Self []string `json:"self,omitempty"`
}

func (c *Core) emailDisplayFor(itemID int64, profileID string) (emailDisplay, error) {
	item, payload, err := c.emailItem(itemID)
	if err != nil || item.Redacted {
		return emailDisplay{}, err
	}
	accounts, all, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil {
		return emailDisplay{}, err
	}
	if !all {
		membership, err := c.reads.LoadMembership(c.ctx)
		if err != nil {
			return emailDisplay{}, err
		}
		conv, err := c.reads.GetConversation(c.ctx, item.ConversationID)
		if err != nil || conv == nil || !membership.In(conv, profileID) {
			return emailDisplay{}, err
		}
	}
	var display emailDisplay
	display.ExportImport, err = c.emailExportImportFor(item, payload, accounts, all)
	if err != nil {
		return display, err
	}
	if item.FromMe {
		// Some providers strip BCC even from Sent. Use the cached outgoing header as evidence.
		display.BCC = c.cachedOutgoingBCC(item)
	} else if profileID == "" && item.SenderIdentityID != nil {
		display.Avatar = c.cachedEmailSenderAvatar(*item.SenderIdentityID)
	}
	self, err := c.selfEmail(c.ctx, item.AccountID)
	if err != nil {
		return display, err
	}
	display.Self = selfAddressesOn(payload, display.BCC, self)
	keys := map[string]bool{}
	for _, addresses := range [][]gmail.Address{{payload.From}, payload.To, payload.Cc, display.BCC} {
		for _, address := range addresses {
			if key := people.NormalizeEmail(address.Addr); key != "" {
				keys[key] = true
			}
		}
	}
	display.Contacts, err = c.emailHeaderContacts(item, keys, accounts, all)
	if err != nil {
		return display, err
	}
	display.RecipientIcons, err = c.cachedRecipientFavicons(c.ctx, item, payload, display)
	if err != nil || item.FromMe || item.SenderIdentityID == nil {
		return display, err
	}
	from := people.NormalizeEmail(payload.From.Addr)
	if all {
		if contact, ok := display.Contacts[from]; ok {
			contact.Avatar = c.cachedEmailSenderAvatar(*item.SenderIdentityID)
			display.Contacts[from] = contact
		}
		return display, nil
	}
	if contact, ok := display.Contacts[from]; ok && contact.Avatar == "" {
		personID, avatar, err := c.reads.ScopedEmailSenderLogo(c.ctx, *item.SenderIdentityID, from)
		if err != nil {
			return display, err
		}
		if personID == contact.PersonID && avatar != "" {
			if _, err := c.blobs.PathFor(id.ContentURIString(avatar)); err == nil {
				contact.Avatar = avatar
				display.Contacts[from] = contact
			}
		}
	}
	return display, nil
}

func (c *Core) emailHeaderContacts(item *store.Item, keys, accounts map[string]bool, all bool) (map[string]emailHeaderContact, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	addresses := make([]string, 0, len(keys))
	for address := range keys {
		addresses = append(addresses, address)
	}
	raw, err := json.Marshal(addresses)
	if err != nil {
		return nil, err
	}

	rows, err := c.reads.DB.QueryContext(c.ctx, `
  SELECT k.value, i.id, i.network, p.id, i.display_name, i.avatar, p.display_name, p.avatar,
   (i.id = ? OR EXISTS (SELECT 1 FROM most_item_identity mi
    WHERE mi.item_id = ? AND mi.identity_id = i.id)) AS on_item
  FROM json_each(?) a
  JOIN most_identity_key k ON k.type = 'email' AND k.value = a.value
  JOIN most_identity i ON i.id = k.identity_id
  JOIN most_person_identity pi ON pi.identity_id = i.id
  JOIN most_person p ON p.id = pi.person_id AND p.is_self = 0
  ORDER BY i.network NOT IN ('androidcontacts', 'maccontacts', 'qrcontacts'), i.id`,
		senderID(item), item.ID, string(raw))
	if err != nil {
		return nil, err
	}
	type candidate struct {
		address  string
		identity people.IdentityInfo
		contact  emailHeaderContact
		onItem   bool
	}
	var candidates []candidate
	var ids []int64
	for rows.Next() {
		var m candidate
		if err := rows.Scan(&m.address, &m.identity.ID, &m.identity.Network, &m.contact.PersonID,
			&m.identity.DisplayName, &m.identity.Avatar, &m.contact.Name, &m.contact.Avatar, &m.onItem); err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, m)
		ids = append(ids, m.identity.ID)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(candidates) == 0 {
		return nil, err
	}

	hidden := map[int64]bool{}
	if c.graph != nil {
		people, err := c.graph.HiddenPeople(c.ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range people {
			hidden[p.PersonID] = true
		}
	}
	var sources map[int64][]*store.IdentitySource
	if !all {
		sources, err = c.reads.IdentitySources(c.ctx, ids)
		if err != nil {
			return nil, err
		}
	}
	matches := map[string]emailHeaderContact{}
	ambiguous := map[string]bool{}
	for _, m := range candidates {
		if hidden[m.contact.PersonID] {
			continue
		}
		if !all {
			m.identity.Sources = sources[m.identity.ID]
			if !m.onItem && !identityAddressInAccounts(&m.identity, accounts) {
				continue
			}
			// The merged name or avatar can come from an identity outside the active profile.
			m.contact.Name, m.contact.Avatar = m.identity.DisplayName, m.identity.Avatar
		}
		m.contact.Name = strings.TrimSpace(m.contact.Name)
		if m.contact.Name == "" {
			m.contact.Name = m.address
		}
		if _, err := c.blobs.PathFor(id.ContentURIString(m.contact.Avatar)); err != nil {
			m.contact.Avatar = ""
		}
		if previous, ok := matches[m.address]; ok {
			if previous.PersonID != m.contact.PersonID {
				ambiguous[m.address] = true
			}
			continue
		}
		matches[m.address] = m.contact
	}
	for address := range ambiguous {
		delete(matches, address)
	}
	return matches, nil
}

func senderID(item *store.Item) int64 {
	if item.SenderIdentityID != nil {
		return *item.SenderIdentityID
	}
	return 0
}

func (c *Core) cachedOutgoingBCC(item *store.Item) []gmail.Address {
	if item.BlobRef == "" || !item.FromMe {
		return nil
	}
	path, err := c.blobs.PathFor(c.blobs.URI(item.BlobRef))
	if err != nil {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	return gmail.StoredBCC(file)
}

func (c *Core) cachedEmailSenderAvatar(identityID int64) string {
	isLocal := func(uri string) bool {
		if uri == "" {
			return false
		}
		_, err := c.blobs.PathFor(id.ContentURIString(uri))
		return err == nil
	}
	// The stored portrait or exact sender-approved logo is local, so rendering does no fetch.
	if avatar, err := c.reads.EmailSenderAvatarOfIdentity(c.ctx, identityID); err == nil && isLocal(avatar) {
		return avatar
	}
	if sender, err := c.Store.GetIdentity(c.ctx, identityID); err == nil && sender != nil && isLocal(sender.Avatar) {
		return sender.Avatar
	}
	return ""
}
