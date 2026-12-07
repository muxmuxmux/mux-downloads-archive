package api

import (
	"context"

	"most/core/people"
	"most/core/sources/gmail"
	"most/core/store"
)

// GitHubMarkAvatar is the picture of a thread face that stands for GitHub itself: the app draws
// the GitHub mark (github.md "GitHub addresses are not people").
const GitHubMarkAvatar = "brand:github"

// headerParticipants builds the faces of email threads without participant identities from the
// From, To and Cc headers of their visible messages, newest message first, without the user's own
// addresses (views.md "Hub rows"). GitHub's system addresses become one GitHub face. Other faces
// use their domain's eligible website icon, else initials.
func (c *Core) headerParticipants(ctx context.Context, conversationIDs []int64, exactAccount string, limit int) (map[int64][]store.AvatarMember, error) {
	out := map[int64][]store.AvatarMember{}
	type face struct {
		conv  int64
		index int
		addr  string
	}
	var pending []face
	for _, convID := range conversationIDs {
		conv, err := c.reads.GetConversation(ctx, convID)
		if err != nil {
			return nil, err
		}
		if conv == nil || conv.Kind != "email_thread" || (exactAccount != "" && conv.AccountID != exactAccount) {
			continue
		}
		items, err := c.reads.ThreadEmails(ctx, convID)
		if err != nil || len(items) == 0 {
			if err != nil {
				return nil, err
			}
			continue
		}
		self, err := c.selfEmail(ctx, conv.AccountID)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		var members []store.AvatarMember
		github := false
		for i := len(items) - 1; i >= 0; i-- {
			p, err := gmail.DecodePayload(items[i].Payload)
			if err != nil {
				continue
			}
			for _, list := range [][]gmail.Address{{p.From}, p.To, p.Cc} {
				for _, a := range list {
					addr := people.NormalizeEmail(a.Addr)
					if addr == "" || seen[addr] || self(addr) {
						continue
					}
					seen[addr] = true
					if limit > 0 && len(members) >= limit {
						continue
					}
					if people.IsGitHubSystemAddress(addr) {
						if !github {
							github = true
							members = append(members, store.AvatarMember{PersonID: headerFaceID(len(members)), Name: "GitHub", Avatar: GitHubMarkAvatar})
						}
						continue
					}
					name := a.Name
					if name == "" {
						name = addr
					}
					pending = append(pending, face{convID, len(members), addr})
					members = append(members, store.AvatarMember{PersonID: headerFaceID(len(members)), Name: name})
				}
			}
		}
		out[convID] = members
	}
	if len(pending) == 0 {
		return out, nil
	}
	recipients := map[string]int64{}
	for _, f := range pending {
		recipients[f.addr] = 0
	}
	icons, err := c.participantIcons(ctx, recipients)
	if err != nil {
		return nil, err
	}
	for _, f := range pending {
		if icon := icons[f.addr]; icon != "" {
			out[f.conv][f.index].Avatar = icon
		}
	}
	return out, nil
}

// headerFaceID is a face's key: negative and far from identity IDs, unique within its thread.
func headerFaceID(i int) int64 { return -(1<<40 + int64(i)) }
