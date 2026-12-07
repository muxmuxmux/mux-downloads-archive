// Package devicecontacts writes a device's own address book (Android ContactsContract, later the
// macOS Contacts framework) as contact cards (contacts.md "Phone contacts on Android"). The platform
// reads the address book and sends it whole; Sync makes the cards match that list exactly. Cards glue
// identities into persons by their phone and email keys (people.md); they never take part in a
// conversation.
package devicecontacts

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"most/core/graph/geo"
	"most/core/people"
	"most/core/store"
)

// Contact is one address-book entry as the platform reads it.
type Contact struct {
	// Key is the platform's stable ID of the contact (Android's lookup key).
	Key    string   `json:"key"`
	Name   string   `json:"name"`
	Phones []string `json:"phones"`
	Emails []string `json:"emails"`
	// Photo is the contact's thumbnail (JPEG or PNG bytes); empty when it has none.
	Photo []byte `json:"photo,omitempty"`
	// The Mac host may omit a thumbnail when its independent photo budget is exhausted.
	PhotoOmitted bool `json:"photo_omitted,omitempty"`
	// Addresses are the contact's postal addresses. Here they only hint the country of numbers
	// written without one; they are not stored on the card (Graph reads them separately).
	Addresses []Address                  `json:"addresses,omitempty"`
	Details   []store.ContactDetailValue `json:"details,omitempty"`
}

// Address is a postal address as the platform reads it.
type Address struct {
	Formatted string `json:"formatted,omitempty"`
	City      string `json:"city,omitempty"`
	Region    string `json:"region,omitempty"`
	Country   string `json:"country,omitempty"`
	// Label is the address's type as the card names it ("Home"), for Graph.
	Label string `json:"label,omitempty"`
}

// Blobs keeps photos content-addressed.
type Blobs interface {
	Put(data []byte) (string, error)
}

// Options configure one device address book.
type Options struct {
	// Network is the contacts network: "androidcontacts" or "maccontacts".
	Network string
	Store   *store.Store
	Blobs   Blobs
	// AvatarURI turns a blob hash into the avatar URI stored on the card.
	AvatarURI func(hash string) string
}

// AccountID is the account of a device address book, e.g. "androidcontacts:device".
func AccountID(network string) string { return network + ":device" }

// nativePrefix is the card native_id prefix: native_id is "device/<key>".
const nativePrefix = "device/"

// Result says what a sync changed.
type Result struct {
	Cards   int `json:"cards"`
	Changed int `json:"changed"`
	Removed int `json:"removed"`
}

// Sync writes contacts as cards and removes every card of this address book that is not among them.
// Phone numbers without a country code are read in region (the SIM's or locale's country).
func Sync(ctx context.Context, o Options, region string, contacts []Contact) (*Result, error) {
	st := o.Store
	acc := &store.Account{ID: AccountID(o.Network), Kind: "contacts", Network: o.Network, RemoteName: sourceName(o.Network)}
	if err := st.UpsertAccount(ctx, acc); err != nil {
		return nil, err
	}
	res := &Result{}
	keep := map[string]bool{}
	for i := range contacts {
		c := &contacts[i]
		if strings.TrimSpace(c.Key) == "" {
			continue
		}
		native := nativePrefix + c.Key
		if keep[native] {
			continue
		}
		keep[native] = true
		changed, err := apply(ctx, o, region, native, c)
		if err != nil {
			return res, err
		}
		res.Cards++
		if changed {
			res.Changed++
		}
	}
	cards, err := st.IdentitiesWithPrefix(ctx, o.Network, nativePrefix)
	if err != nil {
		return res, err
	}
	for _, card := range cards {
		if !keep[card.NativeID] {
			if err = st.DeleteIdentity(ctx, card.ID); err != nil {
				return res, err
			}
			res.Removed++
		}
	}
	// The account's health on the Accounts screen (contacts.md): synced, with how many.
	noun := "contacts"
	if res.Cards == 1 {
		noun = "contact"
	}
	_, err = st.SetAccountState(ctx, acc.ID, StateSynced, "", fmt.Sprintf("Synced %d %s", res.Cards, noun), "")
	return res, err
}

// Account states of a device address book, beyond the usual ones (contacts.md).
const (
	// StateSynced: the last sync succeeded.
	StateSynced = "CONNECTED"
	// StateAccessOff: the user turned contacts access off; nothing is read.
	StateAccessOff = "CONTACTS_OFF"
	// StateError: the last sync failed.
	StateError = "UNKNOWN_ERROR"
)

// SetState records a state the platform reports: access turned off, or a failed sync.
func SetState(ctx context.Context, st *store.Store, network, state, msg string) error {
	acc := &store.Account{ID: AccountID(network), Kind: "contacts", Network: network, RemoteName: sourceName(network)}
	if err := st.UpsertAccount(ctx, acc); err != nil {
		return err
	}
	_, err := st.SetAccountState(ctx, acc.ID, state, "", msg, "")
	return err
}

// rawPhone is a number kept as written: trimmed, inner whitespace collapsed, or "" when it has no
// digit at all.
func rawPhone(p string) string {
	p = strings.Join(strings.Fields(p), " ")
	if !strings.ContainsFunc(p, unicode.IsDigit) {
		return ""
	}
	return p
}

// Phone country hints, recorded per number in the card's extra.phone_country_hint (contacts.md). A
// number without one was written with its country code or read in the SIM's country.
const (
	HintAddress  = "address"
	HintIdentity = "identity"
)

// countryHints are the countries a card's numbers without a country code may be read in, besides the
// SIM's: its own addresses' countries, then those of its person's other numbers (looked up once).
type countryHints struct {
	addresses  []string
	identities []string
	looked     bool
}

// addressRegions are the countries of a card's postal addresses, in order: the country written on
// the address, else its city or formatted text through the gazetteer.
func addressRegions(addrs []Address) []string {
	var out []string
	for _, a := range addrs {
		cc := ""
		if strings.TrimSpace(a.Country) != "" {
			cc = geo.CountryCode(a.Country)
		}
		if cc == "" && strings.TrimSpace(a.City) != "" {
			if p, ok := geo.City(a.City, ""); ok {
				cc = p.Country
			}
		}
		if cc == "" && strings.TrimSpace(a.Formatted) != "" {
			if p, c, ok := geo.LocateIn(a.Formatted, ""); ok {
				cc = p.Country
			} else {
				cc = c
			}
		}
		if cc != "" && !slices.Contains(out, cc) {
			out = append(out, cc)
		}
	}
	return out
}

// readPhone reads one of a card's numbers: in the SIM's country (or as written, with a country
// code), else in a hinted country where it is a valid number. Hints that give different numbers
// cancel out, and with no hint nothing is guessed. It returns the E.164 form ("" when unread) and,
// for a number read in a hinted country, which hint gave it.
func readPhone(ctx context.Context, st *store.Store, id int64, p, region string, h *countryHints) (string, string, error) {
	if norm := people.NormalizePhone(p, region); norm != "" {
		return norm, "", nil
	}
	if people.HasCountryCode(p) || rawPhone(p) == "" {
		return "", "", nil
	}
	if !h.looked {
		h.looked = true
		keys, err := st.PersonPhoneKeys(ctx, id)
		if err != nil {
			return "", "", err
		}
		for _, k := range keys {
			if r := people.PhoneRegion(k); r != "" && !slices.Contains(h.identities, r) {
				h.identities = append(h.identities, r)
			}
		}
	}
	norm, hint := "", ""
	for _, c := range []struct {
		hint    string
		regions []string
	}{{HintAddress, h.addresses}, {HintIdentity, h.identities}} {
		for _, r := range c.regions {
			v := people.NormalizePhoneValid(p, r)
			if v == "" {
				continue
			}
			if norm != "" && v != norm {
				return "", "", nil // hints disagree: kept as written
			}
			if norm == "" {
				norm, hint = v, c.hint
			}
		}
	}
	return norm, hint, nil
}

// apply writes one contact and reports whether anything changed.
func apply(ctx context.Context, o Options, region, native string, c *Contact) (bool, error) {
	st := o.Store
	id, created, err := st.EnsureIdentity(ctx, o.Network, native, "")
	if err != nil {
		return false, err
	}
	cur, err := st.GetIdentity(ctx, id)
	if err != nil || cur == nil {
		return false, err
	}
	changed := created
	if name := strings.TrimSpace(c.Name); name != cur.DisplayName {
		if err = st.SetIdentityName(ctx, id, name); err != nil {
			return false, err
		}
		changed = true
	}
	want := map[[2]string]bool{}
	normalizedPhones := map[string]string{}
	var raw []string
	hints := map[string]string{}
	h := &countryHints{addresses: addressRegions(c.Addresses)}
	for _, p := range c.Phones {
		norm, hint, err := readPhone(ctx, st, id, p, region, h)
		if err != nil {
			return false, err
		}
		if norm != "" {
			normalizedPhones[strings.TrimSpace(p)] = norm
			want[[2]string{"phone", norm}] = true
			if hint != "" {
				hints[norm] = hint
			}
		} else if p = rawPhone(p); p != "" && !slices.Contains(raw, p) {
			// No country reads it (a foreign number saved without its country code and no hint, a
			// short code): kept as written for the profile, never a key (contacts.md).
			raw = append(raw, p)
		}
	}
	rawChanged, err := st.SetIdentityRawPhones(ctx, id, raw)
	if err != nil {
		return false, err
	}
	hintsChanged, err := st.SetIdentityPhoneHints(ctx, id, hints)
	if err != nil {
		return false, err
	}
	changed = changed || rawChanged || hintsChanged
	for _, e := range c.Emails {
		// A GitHub system address is a repository or thread, never a key (github.md).
		if norm := people.NormalizeEmail(e); norm != "" && !people.IsGitHubSystemAddress(norm) {
			want[[2]string{"email", norm}] = true
		}
	}
	have, err := st.IdentityKeys(ctx, id)
	if err != nil {
		return false, err
	}
	for _, k := range have {
		if !want[k] {
			if err = st.RemoveIdentityKey(ctx, id, k[0], k[1]); err != nil {
				return false, err
			}
			changed = true
		}
		delete(want, k)
	}
	for k := range want {
		if err = st.AddIdentityKey(ctx, id, k[0], k[1]); err != nil {
			return false, err
		}
		changed = true
	}
	details := []store.ContactDetailValue{}
	for _, d := range c.Details {
		d.Value = strings.TrimSpace(d.Value)
		if d.Value == "" || len(d.Value) > 4096 || len(d.Kind) > 32 || len(d.Label) > 100 || len(details) == 128 {
			continue
		}
		d.Normalized = ""
		if d.Kind == "phone" {
			d.Normalized = normalizedPhones[d.Value]
		}
		details = append(details, d)
	}
	var existing []store.ContactDetailValue
	if err := st.IdentityExtraField(ctx, id, store.DeviceContactDetailsField, &existing); err != nil {
		return false, err
	}
	if !slices.Equal(existing, details) {
		if err := st.SetIdentityExtraField(ctx, id, store.DeviceContactDetailsField, details); err != nil {
			return false, err
		}
		changed = true
	}
	avatar := ""
	if o.Network == "maccontacts" && c.PhotoOmitted {
		avatar = cur.Avatar
	}
	if len(c.Photo) > 0 && o.Blobs != nil && o.AvatarURI != nil {
		hash, err := o.Blobs.Put(c.Photo)
		if err != nil {
			return changed, err
		}
		avatar = o.AvatarURI(hash)
	}
	if avatar != cur.Avatar {
		if err = st.SetIdentityAvatar(ctx, id, avatar); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

func sourceName(network string) string {
	if network == "maccontacts" {
		return "On this Mac"
	}
	return "Phone contacts"
}
