package api

import (
	"context"
	"strings"
	"unicode/utf8"

	"maunium.net/go/mautrix/bridgev2"

	"most/core/knowledge"
	"most/core/people"
)

func googleChatProfileFacts(info *bridgev2.UserInfo) []knowledge.Fact {
	var facts []knowledge.Fact
	if info.Name != nil {
		name := strings.TrimSpace(*info.Name)
		if name != "" && len(name) <= 1024 && utf8.ValidString(name) && !strings.ContainsRune(name, '\x00') {
			facts = append(facts, knowledge.Fact{Predicate: "contact.name", ValueType: "text", Value: name})
		}
	}
	for _, identifier := range info.Identifiers {
		email, ok := strings.CutPrefix(identifier, "mailto:")
		if !ok || len(email) > 320 || strings.ContainsAny(email, "\x00\r\n") || !utf8.ValidString(email) {
			continue
		}
		if email = people.NormalizeEmail(email); email != "" {
			facts = append(facts, knowledge.Fact{Predicate: "contact.email", ValueType: "email", Value: email})
		}
	}
	return facts
}

func (c *Core) recordGoogleChatProfile(ctx context.Context, personID int64, refresh profileRefresh, info *bridgev2.UserInfo) {
	changed, err := c.Store.RecordProviderProfile(ctx, refresh.target.accountID, "googlechat", string(refresh.userID), googleChatProfileFacts(info))
	if err == nil && changed {
		c.publish(map[string]any{"type": "contact.details_changed", "person_id": personID})
	}
}
