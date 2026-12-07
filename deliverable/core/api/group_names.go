package api

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"most/core/people"
)

func (c *Core) groupSelfName(scope newChatScope) (string, error) {
	ids, err := c.Store.SelfPersonIDs(c.ctx)
	if err != nil || len(ids) == 0 {
		return "", err
	}
	peopleByID, err := c.people.Summaries(c.ctx, ids)
	if err != nil {
		return "", err
	}
	var accounts map[string]bool
	if !scope.all {
		accounts = scope.accounts
	}
	for _, personID := range ids {
		p := peopleByID[personID]
		if p == nil || shortGroupMemberName(p.DisplayName) == "" {
			continue
		}
		if scope.all || scope.person(personID) {
			return p.DisplayName, nil
		}
		for _, identity := range p.Identities {
			if accounts[identity.Network+":"+identity.NativeID] {
				return p.DisplayName, nil
			}
			for _, source := range identity.Sources {
				if accounts[source.AccountID] {
					return p.DisplayName, nil
				}
			}
		}
	}
	return "", nil
}

func shortGroupMemberName(display string) string {
	parts := strings.Fields(display)
	if len(parts) == 0 || strings.Contains(display, "@") || !strings.ContainsFunc(display, unicode.IsLetter) ||
		strings.EqualFold(display, "Unknown") || strings.EqualFold(display, "You") {
		return ""
	}
	return parts[0]
}

func suggestedNewGroupName(self string, members []*people.PersonSummary, maxBytes int) string {
	if maxBytes <= 0 || maxBytes > 36 {
		maxBytes = 36
	}
	names := make([]string, 0, len(members)+1)
	if own := shortGroupMemberName(self); own != "" {
		names = append(names, own)
	}
	for _, m := range members {
		if other := shortGroupMemberName(m.DisplayName); other != "" {
			names = append(names, other)
		}
	}
	if len(names) == 0 {
		return clipGroupName("New group", maxBytes)
	}
	if len(names) == 1 && len(members) > 0 {
		return clipGroupName(names[0]+" · Group", maxBytes)
	}
	limit := min(3, len(names))
	for count := limit; count > 0; count-- {
		brief := strings.Join(names[:count], " · ")
		if count < len(names) {
			brief += fmt.Sprintf(" +%d", len(names)-count)
		}
		if len(brief) <= maxBytes {
			return brief
		}
	}
	return clipGroupName(names[0], maxBytes)
}

func clipGroupName(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	for maxBytes > 0 && !utf8.RuneStart(value[maxBytes]) {
		maxBytes--
	}
	return strings.TrimSpace(value[:maxBytes])
}
