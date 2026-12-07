package people

import (
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/nyaruka/phonenumbers"
)

// defaultRegion is the region a phone number without a country code is read in (people.md: the
// core configuration's default_region, otherwise the device locale's country).
var defaultRegion atomic.Pointer[string]

// SetDefaultRegion sets the ISO 3166 region ("CA", "US", …) used for numbers without a country code.
func SetDefaultRegion(region string) {
	region = strings.ToUpper(strings.TrimSpace(region))
	defaultRegion.Store(&region)
}

// DefaultRegion returns the configured default region, or "" when none is set.
func DefaultRegion() string {
	if r := defaultRegion.Load(); r != nil {
		return *r
	}
	return ""
}

// HasCountryCode reports whether a number is written in international form ("+…" or "00…").
func HasCountryCode(raw string) bool {
	raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "tel:"))
	return strings.HasPrefix(raw, "+") || strings.HasPrefix(raw, "00")
}

// NormalizePhoneValid reads a number written without a country code in a hinted region (people.md
// "Keys") and returns its E.164 form only when it is a valid number of that region, else "".
func NormalizePhoneValid(raw, region string) string {
	region = strings.ToUpper(strings.TrimSpace(region))
	if region == "" || HasCountryCode(raw) || NormalizePhone(raw, region) == "" {
		return ""
	}
	num, err := phonenumbers.Parse(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "tel:")), region)
	if err != nil || !phonenumbers.IsValidNumberForRegion(num, region) {
		return ""
	}
	return phonenumbers.Format(num, phonenumbers.E164)
}

// PhoneRegion is the region (ISO 3166 code) of an E.164 number, or "" when unknown.
func PhoneRegion(e164 string) string {
	num, err := phonenumbers.Parse(e164, "ZZ")
	if err != nil {
		return ""
	}
	r := phonenumbers.GetRegionCodeForNumber(num)
	if r == "ZZ" || r == "001" {
		return ""
	}
	return r
}

// NormalizePhone returns the E.164 form of a phone number, or "" when it is not a usable phone
// number (short codes, alphanumeric senders, garbage). A number written without a country code is
// read in region; an empty region means the configured default region.
func NormalizePhone(raw, region string) string {
	raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "tel:"))
	if raw == "" {
		return ""
	}
	digits := 0
	for _, r := range raw {
		if unicode.IsDigit(r) {
			digits++
		} else if unicode.IsLetter(r) {
			return "" // alphanumeric sender IDs and handles are not phone numbers
		}
	}
	if digits < 7 || digits > 17 {
		return ""
	}
	if strings.HasPrefix(raw, "00") {
		raw = "+" + raw[2:]
	}
	if region == "" {
		region = DefaultRegion()
	}
	if region == "" && !strings.HasPrefix(raw, "+") {
		return ""
	}
	if region == "" {
		region = "ZZ"
	}
	num, err := phonenumbers.Parse(raw, strings.ToUpper(region))
	if err != nil || !phonenumbers.IsPossibleNumber(num) {
		return ""
	}
	return phonenumbers.Format(num, phonenumbers.E164)
}

// NormalizeEmail returns the stored form of an email key: the address, trimmed and lowercased.
func NormalizeEmail(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "mailto:")))
	at := strings.LastIndexByte(raw, '@')
	if at <= 0 || at == len(raw)-1 || strings.ContainsAny(raw, " \t<>") {
		return ""
	}
	return raw
}

// MatchEmail returns the form two email keys are compared in (people.md): Gmail addresses drop dots
// and +tags in the local part and fold googlemail.com into gmail.com; other domains drop +tags.
func MatchEmail(email string) string {
	email = NormalizeEmail(email)
	at := strings.LastIndexByte(email, '@')
	if at <= 0 {
		return email
	}
	local, domain := email[:at], email[at+1:]
	if plus := strings.IndexByte(local, '+'); plus > 0 {
		local = local[:plus]
	}
	if domain == "gmail.com" || domain == "googlemail.com" {
		local = strings.ReplaceAll(local, ".", "")
		domain = "gmail.com"
	}
	return local + "@" + domain
}

// matchKey is the form a stored identity key is compared in.
func matchKey(typ, value string) string {
	switch typ {
	case "email":
		return "email:" + MatchEmail(value)
	default:
		return typ + ":" + value
	}
}

// KeysFromIdentifiers turns the contact identifiers a bridge reports for a ghost (tel:, mailto:)
// into identity keys.
func KeysFromIdentifiers(identifiers []string) [][2]string {
	var out [][2]string
	for _, ident := range identifiers {
		switch {
		case strings.HasPrefix(ident, "tel:"):
			if phone := NormalizePhone(ident, ""); phone != "" {
				out = append(out, [2]string{"phone", phone})
			}
		case strings.HasPrefix(ident, "mailto:"):
			if email := NormalizeEmail(ident); email != "" {
				out = append(out, [2]string{"email", email})
			}
		}
	}
	return out
}

// KeysFromNativeID returns the keys a network's user ID itself carries: the phone of a WhatsApp
// phone JID, and the phone or email of a Google Messages or iMessage handle that is one.
func KeysFromNativeID(network, nativeID string) [][2]string {
	switch network {
	case "whatsapp":
		if nativeID == "" {
			return nil
		}
		for _, r := range nativeID {
			if r < '0' || r > '9' {
				return nil // LIDs, bots: the phone comes from the LID map through identifiers
			}
		}
		if phone := NormalizePhone("+"+nativeID, ""); phone != "" {
			return [][2]string{{"phone", phone}}
		}
	case "imessage", "sms":
		if email := NormalizeEmail(nativeID); email != "" {
			return [][2]string{{"email", email}}
		}
		if phone := NormalizePhone(nativeID, ""); phone != "" {
			return [][2]string{{"phone", phone}}
		}
	}
	return nil
}
