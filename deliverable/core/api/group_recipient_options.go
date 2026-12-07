package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"most/core/people"
)

type groupRecipientOption struct {
	IdentityID   int64  `json:"identity_id"`
	Address      string `json:"address,omitempty"`
	Label        string `json:"label"`
	RecipientKey string `json:"recipient_key"`
	seat         string
}

type groupRecipientChoices struct {
	PersonID int64                  `json:"person_id"`
	Name     string                 `json:"name"`
	Options  []groupRecipientOption `json:"options"`
}

type groupJoinedRecipient struct {
	PersonID int64  `json:"person_id"`
	Name     string `json:"name"`
	Address  string `json:"address,omitempty"`
	Label    string `json:"label"`
}

func whatsappSeatLabel(native string) (address, label string) {
	digits := strings.TrimPrefix(native, "lid-")
	if digits == "" || strings.ContainsFunc(digits, func(r rune) bool { return r < '0' || r > '9' }) {
		return "", ""
	}
	if strings.HasPrefix(native, "lid-") {
		return "", "WhatsApp ID " + digits
	}
	address = people.NormalizePhone("+"+digits, "")
	return address, address
}

func groupRecipientKey(profileID, account string, personID, identityID int64, native, seat string) string {
	route, _ := json.Marshal([]any{profileID, account, personID, identityID, native, seat})
	return fmt.Sprintf("%x", sha256.Sum256(route))
}

func (c *Core) whatsappGroupCandidate(selection groupSelection, scope newChatScope, opts *groupCreationOptions,
	caps *NetworkChatCaps, account string, canCreate bool, valid func(*people.IdentityInfo) bool,
) (groupCreationCandidate, error) {
	out := groupCandidateBase(opts, caps, account, canCreate)
	if out.Reason != "" {
		return out, nil
	}
	login, _ := strings.CutPrefix(account, "whatsapp:")
	perPerson := make([][]*people.IdentityInfo, len(opts.Members))
	var lids []any
	for i, member := range opts.Members {
		for _, identity := range member.Identities {
			if identity.Network != "whatsapp" || !valid(identity) || !scope.all && !identityAddressInAccounts(identity, scope.accounts) {
				continue
			}
			if _, label := whatsappSeatLabel(identity.NativeID); label == "" {
				continue
			}
			perPerson[i] = append(perPerson[i], identity)
			if lid, ok := strings.CutPrefix(identity.NativeID, "lid-"); ok {
				lids = append(lids, lid)
			}
		}
	}
	aliases, err := c.whatsappRosterAliases(login, lids)
	if err != nil {
		return out, err
	}
	ids := make([]int64, 0, len(opts.Members))
	fixed := map[string]bool{}
	for i, member := range opts.Members {
		row := groupRecipientChoices{PersonID: member.ID, Name: member.DisplayName, Options: []groupRecipientOption{}}
		seen := map[string]bool{}
		// An exact phone identity is stable and provides a useful label when both aliases exist.
		slices.SortStableFunc(perPerson[i], func(a, b *people.IdentityInfo) int {
			return strings.Compare(a.NativeID, b.NativeID)
		})
		for _, identity := range perPerson[i] {
			native, seat := identity.NativeID, identity.NativeID
			if lid, ok := strings.CutPrefix(native, "lid-"); ok && aliases[lid] != "" {
				seat = aliases[lid]
			}
			if seat == login || seen[seat] {
				continue
			}
			address, label := whatsappSeatLabel(seat)
			if label == "" {
				continue
			}
			seen[seat] = true
			row.Options = append(row.Options, groupRecipientOption{IdentityID: identity.ID, Address: address, Label: label,
				RecipientKey: groupRecipientKey(canonicalNewChatProfile(selection.ProfileID), account, member.ID, identity.ID, native, seat), seat: seat})
		}
		if len(row.Options) == 0 {
			out.Reason = "A selected person has no verified WhatsApp recipient on this account"
			return out, nil
		}
		if len(row.Options) == 1 {
			if fixed[row.Options[0].seat] {
				out.Reason = "Two selected people resolve to the same WhatsApp recipient"
				return out, nil
			}
			fixed[row.Options[0].seat] = true
			ids = append(ids, row.Options[0].IdentityID)
		} else {
			out.RequiresRecipientChoice = true
		}
		out.RecipientOptions = append(out.RecipientOptions, row)
	}
	out.Available = true
	if !out.RequiresRecipientChoice {
		out.IdentityIDs = ids
	}
	return out, nil
}

func reviewGroupRecipientChoices(candidate groupCreationCandidate, requested map[int64]string) ([]int64, error) {
	errChanged := errors.New("WhatsApp recipients changed or are ambiguous. Review the group again.")
	if len(candidate.RecipientOptions) == 0 {
		return nil, errChanged
	}
	ids := make([]int64, 0, len(candidate.RecipientOptions))
	used := map[string]bool{}
	resolved := 0
	for _, person := range candidate.RecipientOptions {
		key, provided := requested[person.PersonID]
		index := 0
		if provided {
			resolved++
			index = slices.IndexFunc(person.Options, func(option groupRecipientOption) bool { return option.RecipientKey == key })
		} else if len(person.Options) != 1 {
			return nil, errChanged
		}
		if index < 0 || used[person.Options[index].seat] {
			return nil, errChanged
		}
		used[person.Options[index].seat] = true
		ids = append(ids, person.Options[index].IdentityID)
	}
	if resolved != len(requested) {
		return nil, errChanged
	}
	return ids, nil
}
