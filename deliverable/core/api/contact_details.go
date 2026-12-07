package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"most/core/people"
	"most/core/sources/gphotos"
	"most/core/store"
)

type contactDetailSource struct {
	Network         string `json:"network"`
	IdentityID      int64  `json:"identity_id"`
	Label           string `json:"label,omitempty"`
	Value           string `json:"value"`
	DetailID        string `json:"detail_id,omitempty"`
	Account         string `json:"account,omitempty"`
	Collection      string `json:"collection,omitempty"`
	SourceID        string `json:"source_id,omitempty"`
	Original        string `json:"original,omitempty"`
	OriginalNetwork string `json:"original_network,omitempty"`
	accountID       string
}

type contactDetailRow struct {
	Kind    string                `json:"kind"`
	Value   string                `json:"value"`
	Sources []contactDetailSource `json:"sources"`
}

type contactPhoneCard struct {
	Network    string `json:"network"`
	Key        string `json:"key"`
	Name       string `json:"name"`
	IdentityID int64  `json:"identity_id"`
}

type contactDetails struct {
	Rows                   []contactDetailRow `json:"rows"`
	PhoneCards             []contactPhoneCard `json:"phone_cards"`
	CanAddLocal            bool               `json:"can_add_local"`
	HasPhotos              bool               `json:"has_photos,omitempty"`
	CombinedSourcesVisible bool               `json:"combined_sources_visible,omitempty"`
}

var supportedContactDetails = []string{
	"name", "given_name", "middle_name", "family_name", "name_prefix", "name_suffix", "phonetic_given_name", "phonetic_middle_name", "phonetic_family_name", "nickname", "pronouns", "gender", "phone", "email", "username", "im", "website", "profile_url",
	"company", "title", "department", "occupation", "workspace", "office_location", "headline", "bio", "verified", "status", "postal", "city", "timezone", "language",
	"birthday", "anniversary", "contact_event", "event", "relationship", "connection_since", "follows_since", "following_since", "note", "custom",
}

func contactDetailKey(v store.ContactDetailValue) string {
	if v.Normalized != "" && v.Kind == "phone" {
		return v.Kind + "\x00" + v.Normalized
	}
	var key string
	switch v.Kind {
	case "phone":
		key = people.NormalizePhone(v.Value, "")
	case "email":
		key = people.NormalizeEmail(v.Value)
	case "website", "profile_url":
		if u := contactWebsiteURL(v.Value); u != nil {
			key = u.String()
		}
	case "custom":
		key = cases.Fold().String(norm.NFC.String(strings.Join(strings.Fields(v.Label), " "))) + "\x00" + strings.TrimSpace(v.Value)
	}
	if key == "" {
		key = norm.NFC.String(strings.Join(strings.Fields(v.Value), " "))
		if v.Kind != "note" {
			key = cases.Fold().String(key)
		}
	}
	return v.Kind + "\x00" + key
}

func contactWebsiteURL(value string) *url.URL {
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	u, err := url.Parse(value)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil
	}
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u
}

func (c *Core) contactDetailIdentities(ctx context.Context, personID int64, profileID string) ([]*people.IdentityInfo, error) {
	p, err := c.people.Person(ctx, personID)
	if err != nil {
		return nil, err
	}
	if p == nil || profileID == "" {
		return nil, errors.New("this contact is unavailable in the active profile")
	}
	if profileID != store.EverythingProfile && profileID != store.GlobalProfile {
		if profile, err := c.Store.GetProfile(ctx, profileID); err != nil || profile == nil {
			return nil, errors.New("the selected profile is no longer available")
		}
	}
	allowed, all, err := c.Store.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	identities := contactIdentitiesInAccounts(p.Identities, allowed, all)
	if len(identities) == 0 {
		return nil, errors.New("this contact is unavailable in the active profile")
	}
	return identities, nil
}

func contactIdentitiesInAccounts(identities []*people.IdentityInfo, allowed map[string]bool, all bool) []*people.IdentityInfo {
	return slices.DeleteFunc(slices.Clone(identities), func(id *people.IdentityInfo) bool {
		return !all && !identityObservedInAccounts(id, allowed) && !(id.Network == gphotos.Network && allowed[gphotos.AccountID]) &&
			!slices.ContainsFunc(id.Sources, func(src *store.IdentitySource) bool {
				owner, imported := strings.CutPrefix(src.AccountID, "file-import/")
				return imported && src.Origin == store.OriginDirectory && allowed[owner]
			})
	})
}

var providerDetailKinds = map[string]string{
	"contact.name": "name", "contact.phone": "phone", "contact.email": "email", "contact.postal": "postal",
	"contact.profile_url": "profile_url", "contact.website": "website", "contact.birthday": "birthday",
	"contact.anniversary": "anniversary", "contact.pronouns": "pronouns", "profile.pronouns": "pronouns",
	"profile.gender": "gender", "profile.username": "username", "profile.nickname": "nickname",
	"profile.headline": "headline", "profile.bio": "bio", "profile.verified": "verified", "profile.status": "status", "profile.location": "city",
	"profile.timezone": "timezone", "profile.workspace": "workspace", "profile.language": "language", "employment.company": "company",
	"employment.title": "title", "employment.department": "department", "employment.occupation": "occupation",
	"connection.date": "connection_since", "connection.followed_on": "follows_since",
	"connection.following_on": "following_since", "relationship.kind": "relationship",
}

func contactDetailSourceID(nativeID, key, field string, value store.ContactDetailValue) string {
	parts, _ := json.Marshal([]string{nativeID, key, field, contactDetailKey(value), value.Label})
	hash := sha256.Sum256(parts)
	return hex.EncodeToString(hash[:])
}

func (c *Core) contactDetails(ctx context.Context, personID int64, profileID string, identities []*people.IdentityInfo) (*contactDetails, error) {
	out := &contactDetails{Rows: []contactDetailRow{}, PhoneCards: []contactPhoneCard{}, CanAddLocal: len(identities) > 0}
	accounts, all, err := c.reads.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	local, err := c.reads.LocalContactDetails(ctx, personID)
	if err != nil {
		return nil, err
	}
	positions := map[string]int{}
	legacyVisible := map[int64]bool{}
	visible := map[int64]*people.IdentityInfo{}
	for _, identity := range identities {
		visible[identity.ID] = identity
		if identity.Network == gphotos.Network {
			out.HasPhotos = true
		}
	}
	out.CombinedSourcesVisible, err = c.profileAllowsAggregateSource(ctx, profileID, func(*store.Account) bool { return true })
	if err != nil {
		return nil, err
	}
	type sourceKey struct {
		identity int64
		key      string
	}
	replaced := map[sourceKey]contactDetailSource{}
	for _, detail := range local {
		if detail.Replaces != "" && visible[detail.IdentityID] != nil {
			replaced[sourceKey{detail.IdentityID, detail.Replaces}] = contactDetailSource{}
		}
	}
	add := func(v store.ContactDetailValue, src contactDetailSource) {
		if !slices.Contains(supportedContactDetails, v.Kind) || v.Value == "" {
			return
		}
		src.Label, src.Value = v.Label, v.Value
		if src.SourceID != "" {
			key := sourceKey{src.IdentityID, src.SourceID}
			if _, ok := replaced[key]; ok {
				replaced[key] = src
				return
			}
		}
		key := contactDetailKey(v)
		i, exists := positions[key]
		if !exists {
			i = len(out.Rows)
			positions[key] = i
			out.Rows = append(out.Rows, contactDetailRow{Kind: v.Kind, Value: v.Value})
		}
		if !slices.Contains(out.Rows[i].Sources, src) {
			out.Rows[i].Sources = append(out.Rows[i].Sources, src)
		}
	}
	archiveProfile := c.archiveReadProfile(ctx, profileID)
	owner, err := c.reads.ArchivePersonScope(ctx, personID)
	if err != nil {
		return nil, err
	}
	if owner != "" {
		if archiveProfile != store.EverythingProfile && archiveProfile != owner {
			return &contactDetails{Rows: []contactDetailRow{}, PhoneCards: []contactPhoneCard{}}, nil
		}
		out.CanAddLocal = false
	}
	archived, err := c.reads.ArchivePersonDetails(ctx, personID, archiveProfile)
	if err != nil {
		return nil, err
	}
	for _, field := range archived {
		add(store.ContactDetailValue{Kind: field.Kind, Value: field.Value},
			contactDetailSource{Network: "mux_archive", OriginalNetwork: field.Network})
	}
	for _, ident := range identities {
		src := contactDetailSource{Network: ident.Network, IdentityID: ident.ID}
		addIdentity := func(v store.ContactDetailValue) {
			source := src
			source.SourceID = contactDetailSourceID(ident.Network+"/"+ident.NativeID, "identity", v.Kind, v)
			add(v, source)
		}
		var typedPhones, typedEmails bool
		device := ident.Network == "androidcontacts" || ident.Network == "maccontacts"
		if device {
			var values []store.ContactDetailValue
			if err := c.reads.IdentityExtraField(ctx, ident.ID, store.DeviceContactDetailsField, &values); err != nil {
				return nil, err
			}
			for _, value := range values {
				addIdentity(value)
				typedPhones = typedPhones || value.Kind == "phone"
				typedEmails = typedEmails || value.Kind == "email"
			}
			if strings.HasPrefix(ident.NativeID, "device/") {
				out.PhoneCards = append(out.PhoneCards, contactPhoneCard{Network: ident.Network, Key: strings.TrimPrefix(ident.NativeID, "device/"),
					Name: ident.DisplayName, IdentityID: ident.ID})
			}
		}
		// Legacy identity fields do not record the account that supplied each value.
		if !all && !device && ident.Network != "qrcontacts" && slices.ContainsFunc(ident.Sources, func(origin *store.IdentitySource) bool {
			return !accounts[strings.TrimPrefix(origin.AccountID, "file-import/")] && origin.Origin != store.OriginSearch && origin.Origin != store.OriginLookup
		}) {
			continue
		}
		legacyVisible[ident.ID] = true
		addIdentity(store.ContactDetailValue{Kind: "name", Value: ident.DisplayName})
		addIdentity(store.ContactDetailValue{Kind: "username", Value: ident.Username})
		if !typedPhones {
			for _, phone := range ident.Phones {
				addIdentity(store.ContactDetailValue{Kind: "phone", Value: phone})
			}
		}
		if !typedEmails {
			for _, email := range ident.Emails {
				addIdentity(store.ContactDetailValue{Kind: "email", Value: email})
			}
		}
	}
	provider, err := c.reads.ContactProviderFields(ctx, personID, accounts, all, c.now())
	if err != nil {
		return nil, err
	}
	for _, field := range provider {
		identity := visible[field.IdentityID]
		kind, known := providerDetailKinds[field.Kind]
		if !known || identity == nil {
			continue
		}
		v := store.ContactDetailValue{Kind: kind, Value: field.Value}
		src := contactDetailSource{Network: field.Network, Account: field.Account, IdentityID: field.IdentityID, Collection: field.Collection, accountID: field.AccountID}
		src.SourceID = contactDetailSourceID(identity.Network+"/"+identity.NativeID, field.AccountID+"/"+field.Collection+"/"+field.Key, field.Kind, v)
		add(v, src)
	}
	for _, detail := range local {
		if visible[detail.IdentityID] != nil && (detail.SourceAccount == "" || all || accounts[detail.SourceAccount]) &&
			(detail.Replaces == "" || detail.SourceAccount != "" || legacyVisible[detail.IdentityID]) {
			original := replaced[sourceKey{detail.IdentityID, detail.Replaces}]
			src := contactDetailSource{Network: "most", IdentityID: detail.IdentityID, DetailID: detail.ID, Original: original.Value, OriginalNetwork: original.Network}
			src.Collection, src.Account = original.Collection, original.Account
			add(detail.ContactDetailValue, src)
		}
	}
	slices.SortStableFunc(out.Rows, func(a, b contactDetailRow) int {
		return slices.Index(supportedContactDetails, a.Kind) - slices.Index(supportedContactDetails, b.Kind)
	})
	return out, nil
}

type contactDetailParams struct {
	PersonID   int64  `json:"person_id"`
	ProfileID  string `json:"profile_id"`
	DetailID   string `json:"detail_id"`
	IdentityID int64  `json:"identity_id"`
	SourceID   string `json:"source_id"`
	store.ContactDetailValue
}

func (c *Core) handleContactDetails(method string, params json.RawMessage) (any, error) {
	p, err := parse[contactDetailParams](params)
	if err != nil {
		return nil, err
	}
	if method == "person.detail_website_icon" {
		return nil, c.setContactWebsiteIcon(c.ctx, p)
	}
	identities, err := c.contactDetailIdentities(c.ctx, p.PersonID, p.ProfileID)
	if err != nil {
		return nil, err
	}
	if method == "person.details" {
		return c.contactDetails(c.ctx, p.PersonID, p.ProfileID, identities)
	}
	if method == "person.detail_email" {
		details, err := c.contactDetails(c.ctx, p.PersonID, p.ProfileID, identities)
		if err != nil {
			return nil, err
		}
		address := composeAddress(p.Value)
		if address == "" || !slices.ContainsFunc(details.Rows, func(field contactDetailRow) bool {
			return field.Kind == "email" && composeAddress(field.Value) == address
		}) {
			return nil, errors.New("this email address is no longer visible on the contact")
		}
		options, err := c.emailComposeOptions(address, p.ProfileID)
		if options != nil {
			options.ContactName, options.ContactAvatar = "", ""
		}
		return options, err
	}
	fresh := p.DetailID == "" && method == "person.detail_save"
	p.Replaces, p.SourceAccount = "", ""
	if fresh {
		p.DetailID = uuid.NewString()
		if p.SourceID != "" {
			current, err := c.contactDetails(c.ctx, p.PersonID, p.ProfileID, identities)
			if err != nil {
				return nil, err
			}
			for _, row := range current.Rows {
				for _, src := range row.Sources {
					if src.IdentityID == p.IdentityID && src.SourceID == p.SourceID {
						p.Replaces, p.SourceAccount = p.SourceID, src.accountID
						break
					}
				}
			}
			if p.Replaces == "" {
				return nil, errors.New("this source detail is no longer available")
			}
			p.DetailID = uuid.NewSHA1(uuid.NameSpaceOID, []byte(p.SourceID)).String()
		} else {
			p.IdentityID = identities[0].ID
			for _, identity := range identities {
				if identity.Network != "androidcontacts" && identity.Network != "maccontacts" {
					p.IdentityID = identity.ID
					break
				}
			}
		}
	} else {
		// Confirm that the exact saved field is accessible even if the anchor identity is shared.
		current, err := c.contactDetails(c.ctx, p.PersonID, p.ProfileID, identities)
		if err != nil {
			return nil, err
		}
		visible := slices.ContainsFunc(current.Rows, func(row contactDetailRow) bool {
			return slices.ContainsFunc(row.Sources, func(src contactDetailSource) bool {
				return src.DetailID != "" && src.DetailID == p.DetailID && src.IdentityID == p.IdentityID
			})
		})
		if !visible {
			return nil, errors.New("this detail or contact is no longer available")
		}
		if method == "person.detail_save" {
			local, err := c.reads.LocalContactDetails(c.ctx, p.PersonID)
			if err != nil {
				return nil, err
			}
			for _, field := range local {
				if field.ID == p.DetailID && field.IdentityID == p.IdentityID {
					p.Replaces, p.SourceAccount = field.Replaces, field.SourceAccount
					break
				}
			}
		}
	}
	if _, err := uuid.Parse(p.DetailID); err != nil || !slices.ContainsFunc(identities, func(i *people.IdentityInfo) bool { return i.ID == p.IdentityID }) {
		return nil, errors.New("this detail or contact is no longer available")
	}
	var value *store.ContactDetailValue
	if method == "person.detail_save" {
		p.Value, p.Label, p.Normalized = strings.TrimSpace(p.Value), strings.TrimSpace(p.Label), ""
		if !slices.Contains(supportedContactDetails, p.Kind) || p.Value == "" || len(p.Value) > 4096 ||
			utf8.RuneCountInString(p.Label) > 100 || p.Kind == "custom" && p.Label == "" {
			return nil, errors.New("enter a supported type, value, and label for a custom detail")
		}
		if (p.Kind == "website" || p.Kind == "profile_url") && contactWebsiteURL(p.Value) == nil {
			return nil, errors.New("enter a website address")
		}
		value = &p.ContactDetailValue
	}
	if err := c.Store.SetLocalContactDetail(c.ctx, p.PersonID, p.IdentityID, p.DetailID, value, fresh); err != nil {
		return nil, err
	}
	c.publish(map[string]any{"type": "contact.details_changed", "person_id": p.PersonID})
	return c.contactDetails(c.ctx, p.PersonID, p.ProfileID, identities)
}

// An aggregate is visible only when the profile admits every account that could supply it.
func (c *Core) profileAllowsAggregateSource(ctx context.Context, profileID string, contributes func(*store.Account) bool) (bool, error) {
	allowed, all, err := c.reads.ProfileAccounts(ctx, profileID)
	if err != nil || all {
		return all, err
	}
	accounts, err := c.reads.ListAccounts(ctx)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(accounts, func(a *store.Account) bool { return contributes(a) && !allowed[a.ID] }), nil
}
