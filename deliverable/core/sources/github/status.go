package github

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"most/core/knowledge"
)

// User status and pronouns (github.md "Profiles and pictures"): read with the people pass's
// profile query, kept as the person's GitHub status for this account and a pronouns fact.

// UserStatus is GitHub's GraphQL UserStatus.
type UserStatus struct {
	Emoji                        string `json:"emoji"`
	EmojiHTML                    string `json:"emojiHTML"`
	Message                      string `json:"message"`
	IndicatesLimitedAvailability bool   `json:"indicatesLimitedAvailability"`
	ExpiresAt                    string `json:"expiresAt"`
	UpdatedAt                    string `json:"updatedAt"`
}

const statusMax = 512

// statusEmoji is the character GitHub renders for a status emoji, or its shortcode for a custom one.
func statusEmoji(s *UserStatus) string {
	if rendered := strings.TrimSpace(tagRe.ReplaceAllString(s.EmojiHTML, "")); rendered != "" &&
		!strings.ContainsAny(rendered, ":<>&") && utf8.RuneCountInString(rendered) <= 16 {
		return rendered
	}
	return strings.TrimSpace(s.Emoji)
}

// StatusText is a status as one line: "🌴 On vacation", with " · Busy" for limited availability.
func StatusText(s *UserStatus) string {
	if s == nil {
		return ""
	}
	text := strings.TrimSpace(strings.Join(strings.Fields(statusEmoji(s)+" "+s.Message), " "))
	if s.IndicatesLimitedAvailability {
		if text == "" {
			text = "Busy"
		} else {
			text += " · Busy"
		}
	}
	return truncate(text, statusMax)
}

// applyStatus records a login's status (empty clears it) and its pronouns for this account.
func (a *Account) applyStatus(ctx context.Context, login string, status *UserStatus, pronouns string) error {
	st := a.opts.Store
	now := a.opts.Now()
	updated := now
	var expires int64
	text := StatusText(status)
	if status != nil && text != "" {
		if t, err := time.Parse(time.RFC3339, status.UpdatedAt); err == nil && !t.After(now) {
			updated = t
		}
		if t, err := time.Parse(time.RFC3339, status.ExpiresAt); err == nil {
			expires = t.UnixMilli()
		}
	}
	if _, err := st.RecordProfileAbout(ctx, a.opts.AccountID, Network, []string{login}, text, updated.UnixMilli(), expires); err != nil {
		return err
	}
	pronouns = strings.TrimSpace(pronouns)
	var facts []knowledge.Fact
	var clear []string
	if pronouns != "" && utf8.ValidString(pronouns) && len(pronouns) <= 128 {
		facts = append(facts, knowledge.Fact{Predicate: "profile.pronouns", ValueType: "text", Value: pronouns})
	} else {
		clear = append(clear, "profile.pronouns")
	}
	_, err := st.RecordProviderProfileFields(ctx, a.opts.AccountID, Network, login, facts, clear)
	return err
}
