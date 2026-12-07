package muxrules

import (
	"slices"
	"strings"
	"time"
)

// Event is one committed incoming item, described by connector-supplied routing evidence only.
// It never carries message text: rules cannot match on it, and nothing here can log it.
type Event struct {
	Type    EventType
	Profile string
	// ItemID is the committed item. DedupKey, when set, is the stable key for claims; it defaults
	// to network/account/item.
	ItemID           string
	DedupKey         string
	AccountID        string
	ConversationID   string
	Network          string
	SenderAddress    string // a verified address, for mail
	SenderProviderID string // a provider ID, for chats
	Time             time.Time
	// Live is true only for a new incoming item. Backfill, imports, restored history and the
	// user's own items are not live and never reach a rule.
	Live bool
}

// Ref is the item reference stored in claims and the run log.
func (e Event) Ref() string {
	if e.DedupKey != "" {
		return e.DedupKey
	}
	return e.Network + "/" + e.AccountID + "/" + e.ItemID
}

// selfNetwork is the mux assistant's own network; its cards never trigger a rule.
const selfNetwork = "muxai"

// Matches reports whether ev satisfies the rule's event types, accounts and conditions. It does
// not look at state, approval, expiry or budgets; the Rules list uses it for a synthetic preview.
func (r Rule) Matches(ev Event) bool {
	return r.Spec.Matches(ev)
}

// Matches is Rule.Matches for a spec.
func (s Spec) Matches(ev Event) bool {
	if ev.Network == selfNetwork || !slices.Contains(s.Events, ev.Type) || !slices.Contains(s.Accounts, ev.AccountID) {
		return false
	}
	return s.When == nil || s.When.eval(ev)
}

func (c Condition) eval(ev Event) bool {
	switch {
	case c.All != nil:
		for _, k := range c.All {
			if !k.eval(ev) {
				return false
			}
		}
		return true
	case c.Any != nil:
		for _, k := range c.Any {
			if k.eval(ev) {
				return true
			}
		}
		return false
	}
	switch c.Field {
	case FieldAccount:
		return ev.AccountID == c.Value
	case FieldConversation:
		return ev.ConversationID != "" && ev.ConversationID == c.Value
	case FieldSenderProviderID:
		return ev.SenderProviderID != "" && ev.SenderProviderID == c.Value
	case FieldSenderAddress:
		return ev.SenderAddress != "" && strings.EqualFold(strings.TrimSpace(ev.SenderAddress), c.Value)
	case FieldActiveHours:
		return c.Hours != nil && c.Hours.contains(ev.Time)
	}
	return false
}

func (h ActiveHours) contains(t time.Time) bool {
	loc, err := time.LoadLocation(h.TimeZone)
	if err != nil {
		return false
	}
	lt := t.In(loc)
	start, _ := parseClock(h.Start)
	end, _ := parseClock(h.End)
	m := lt.Hour()*60 + lt.Minute()
	day := int(lt.Weekday())
	in := false
	if start < end {
		in = m >= start && m < end
	} else if m >= start {
		in = true
	} else if m < end {
		// The window started the previous day.
		in, day = true, (day+6)%7
	}
	return in && (len(h.Days) == 0 || slices.Contains(h.Days, day))
}
