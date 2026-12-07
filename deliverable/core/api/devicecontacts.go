package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"most/core/graph"
	"most/core/people"
	"most/core/sources/devicecontacts"
)

// handleDeviceContacts answers contacts.device_sync (contacts.md "Phone contacts on Android"): the
// platform sends its whole address book, and the cards are made to match it.
func (c *Core) handleDeviceContacts(method string, params json.RawMessage) (result any, ok bool, err error) {
	if method == "contacts.device_state" {
		// The platform reports what the core can't see: access turned off, or a sync that failed.
		p, err := parse[struct {
			Network string `json:"network"`
			State   string `json:"state"` // "off" or "error"
			Message string `json:"message"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if p.Network == "" {
			p.Network = "androidcontacts"
		}
		state, msg := devicecontacts.StateError, p.Message
		if p.State == "off" {
			state, msg = devicecontacts.StateAccessOff, "Contacts access off"
		}
		if err = devicecontacts.SetState(c.ctx, c.Store, p.Network, state, msg); err != nil {
			return nil, true, err
		}
		c.publishAccount(devicecontacts.AccountID(p.Network))
		return nil, true, nil
	}
	if method == "contacts.person_by_phone" {
		// The dial pad's live match (phone.md "Placing a call"): one indexed key lookup.
		p, err := parse[struct {
			Number string `json:"number"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		id, name, err := c.personByPhone(p.Number)
		return map[string]any{"person_id": id, "name": name}, true, err
	}
	if method == "contacts.card_person" {
		// The person a phone contact just saved from mux belongs to (contacts.md "Saving and editing
		// phone contacts"), once the platform's read has stored its card.
		p, err := parse[struct {
			Network   string `json:"network"`
			LookupKey string `json:"lookup_key"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if p.Network == "" {
			p.Network = "androidcontacts"
		}
		personID, err := c.cardPerson(p.Network, p.LookupKey)
		return map[string]int64{"person_id": personID}, true, err
	}
	if method != "contacts.device_sync" {
		return nil, false, nil
	}
	ok = true
	// One parse serves the cards and Graph: the payload can be tens of megabytes.
	p, err := parse[struct {
		Network  string          `json:"network"`
		Region   string          `json:"region"`
		Contacts []deviceContact `json:"contacts"`
	}](params)
	if err != nil {
		return nil, ok, err
	}
	if p.Network == "" {
		p.Network = "androidcontacts"
	}
	if p.Network != "androidcontacts" && p.Network != "maccontacts" {
		return nil, ok, fmt.Errorf("unknown device contacts network %q", p.Network)
	}
	contacts := make([]devicecontacts.Contact, len(p.Contacts))
	for i := range p.Contacts {
		contacts[i] = p.Contacts[i].Contact
	}
	res, err := devicecontacts.Sync(c.ctx, devicecontacts.Options{
		Network: p.Network, Store: c.Store, Blobs: c.blobs,
		AvatarURI: func(hash string) string { return string(c.blobs.URI(hash)) },
	}, p.Region, contacts)
	// Graph reads the whole address book even when a card failed to save: its facts are keyed by
	// card and replaced as a whole, so the next sync repairs nothing it wrote now.
	c.graphCards(p.Network, p.Contacts)
	if res != nil && (res.Changed > 0 || res.Removed > 0) {
		c.markPeopleDirty()
	}
	if err != nil {
		return nil, ok, err
	}
	c.log.Info().Str("network", p.Network).Int("cards", res.Cards).Int("changed", res.Changed).Int("removed", res.Removed).
		Msg("Synced device contacts")
	c.publishAccount(devicecontacts.AccountID(p.Network))
	return res, ok, nil
}

// deviceContact is one address-book entry with its Graph fields (graph.md "Card facts").
type deviceContact struct {
	devicecontacts.Contact
	Events  []graph.CardEvent `json:"events"`
	Company string            `json:"company"`
	Title   string            `json:"title"`
	Labels  []string          `json:"labels"`
}

// errCardNotSynced reports a phone contact the platform has not read into a card yet.
var errCardNotSynced = errors.New("This contact isn't in mux yet. Try again in a moment")

// cardPerson regroups people and returns the person holding the phone contact's card.
func (c *Core) cardPerson(network, lookupKey string) (int64, error) {
	if lookupKey == "" || (network != "androidcontacts" && network != "maccontacts") {
		return 0, errCardNotSynced
	}
	var id int64
	if err := c.Store.DB.QueryRowContext(c.ctx, `SELECT id FROM most_identity WHERE network = ? AND native_id = ?`,
		network, "device/"+lookupKey).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, errCardNotSynced
		}
		return 0, err
	}
	change, err := c.people.Recompute(c.ctx)
	if err != nil {
		return 0, err
	}
	c.publishPeopleChange(change)
	return people.Resolve(c.ctx, c.Store, id)
}

// personByPhone returns the person holding a phone key for the number, read in the default region,
// or 0. A short code or an incomplete number matches nobody.
func (c *Core) personByPhone(number string) (int64, string, error) {
	phone := people.NormalizePhone(number, "")
	if phone == "" {
		return 0, "", nil
	}
	var id int64
	var name string
	err := c.Store.DB.QueryRowContext(c.ctx, `SELECT p.id, p.display_name FROM most_identity_key k
		JOIN most_person_identity pi ON pi.identity_id = k.identity_id
		JOIN most_person p ON p.id = pi.person_id
		WHERE k.type = 'phone' AND k.value = ? AND p.is_self = 0
		ORDER BY p.tier = 'engaged' DESC, p.id LIMIT 1`, phone).Scan(&id, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return id, name, err
}
