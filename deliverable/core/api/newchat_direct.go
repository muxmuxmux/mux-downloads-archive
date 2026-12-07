package api

import (
	"context"
	"errors"
	"slices"
	"strings"

	"most/core/people"
	"most/core/store"
)

var directUnavailable = errors.New("this chat is unavailable in this profile")

type directChatRequest struct {
	ProfileID      string `json:"profile_id"`
	PersonID       int64  `json:"person_id"`
	GroupID        int64  `json:"group_id"`
	ConversationID int64  `json:"conversation_id"`
	Phone          string `json:"phone"`
}

type directChatTarget struct {
	PersonID       int64  `json:"person_id,omitempty"`
	GroupID        int64  `json:"group_id,omitempty"`
	ConversationID int64  `json:"conversation_id,omitempty"`
	Title          string `json:"title,omitempty"`
}

type startAddressChatRequest struct {
	PersonID  int64  `json:"person_id"`
	ProfileID string `json:"profile_id"`
	AccountID string `json:"account_id"`
	Network   string `json:"network"`
	Address   string `json:"address"`
}

func (c *Core) startPersonAddressChat(ctx context.Context, p startAddressChatRequest) (*store.Conversation, error) {
	if p.PersonID <= 0 || p.AccountID == "" || p.Address == "" || p.Network == "" {
		return nil, directUnavailable
	}
	routes, err := c.directAddressRoutes(p.ProfileID, p.PersonID, "", "")
	if err != nil {
		return nil, err
	}
	for _, r := range routes {
		if r.AccountID == p.AccountID && r.Network == p.Network && r.Address == p.Address {
			return c.openAddressRoute(ctx, r)
		}
	}
	return nil, directUnavailable
}

func (c *Core) openDirectChat(ctx context.Context, p directChatRequest) (*directChatTarget, error) {
	count := 0
	for _, id := range []int64{p.PersonID, p.GroupID, p.ConversationID} {
		if id < 0 {
			return nil, directUnavailable
		}
		if id > 0 {
			count++
		}
	}
	if strings.TrimSpace(p.Phone) != "" {
		count++
	}
	if count != 1 {
		return nil, errors.New("choose exactly one chat")
	}
	if p.PersonID > 0 {
		return c.openDirectPerson(ctx, p.ProfileID, p.PersonID)
	}
	if p.GroupID > 0 || p.ConversationID > 0 {
		return c.openDirectGroup(ctx, p)
	}
	number := people.NormalizePhone(p.Phone, "")
	if number == "" {
		return nil, errors.New("enter a valid phone number with the country code")
	}
	var knownID int64
	var knownCount int
	err := c.reads.DB.QueryRowContext(ctx, `
		SELECT COALESCE(MIN(pi.person_id), 0), COUNT(DISTINCT pi.person_id)
		FROM most_identity_key k JOIN most_person_identity pi ON pi.identity_id = k.identity_id
		JOIN most_person person ON person.id = pi.person_id AND person.is_self = 0
		WHERE k.type = 'phone' AND k.value = ?`, number).Scan(&knownID, &knownCount)
	if err != nil {
		return nil, err
	}
	if knownCount == 1 {
		person, err := c.people.Person(ctx, knownID)
		if err != nil {
			return nil, err
		}
		allowed, all, err := c.reads.ProfileAccounts(ctx, p.ProfileID)
		if err != nil {
			return nil, err
		}
		addresses, err := c.directPersonAddresses(ctx, person, p.ProfileID, allowed, all)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(addresses, func(a directAddress) bool { return a.kind == directPhone && a.value == number }) {
			target, err := c.openDirectPerson(ctx, p.ProfileID, knownID)
			if !errors.Is(err, directUnavailable) {
				return target, err
			}
		}
	}
	routes, err := c.directAddressRoutes(p.ProfileID, 0, number, "")
	if err != nil {
		return nil, err
	}
	if len(routes) == 0 {
		return nil, errors.New("no in-app sending network is available for this phone number")
	}
	// The account order is stable. Once a provider operation starts, do not try another route.
	route := routes[0]
	conv, err := c.openAddressRoute(ctx, route)
	if err != nil {
		return nil, err
	}
	if conv.Request || conv.AccountID != route.AccountID {
		return nil, directUnavailable
	}
	if conv.ThreadPersonID != nil {
		return c.openDirectPerson(ctx, p.ProfileID, *conv.ThreadPersonID)
	}
	return &directChatTarget{ConversationID: conv.ID, Title: conv.Title}, nil
}

func (c *Core) openDirectPerson(ctx context.Context, profileID string, personID int64) (*directChatTarget, error) {
	person, err := c.people.Person(ctx, personID)
	if err != nil {
		return nil, err
	}
	if person == nil {
		return nil, directUnavailable
	}
	convs, persons, err := c.reads.ProfileScope(ctx, profileID)
	if err != nil {
		return nil, err
	}
	if profileID != "" && profileID != store.EverythingProfile {
		allowed, _, err := c.reads.ProfileAccounts(ctx, profileID)
		if err != nil {
			return nil, err
		}
		if !visibleDirectPerson(person.PersonSummary, persons, allowed) {
			phones, err := c.chatPhoneRecipients(ctx, profileID, person.PersonSummary)
			if err != nil {
				return nil, err
			}
			if len(phones) == 0 {
				return nil, directUnavailable
			}
		}
	}
	for _, channel := range person.Channels {
		if convs[channel.ID] && !channel.Request {
			return &directChatTarget{PersonID: personID, Title: person.DisplayName}, nil
		}
	}
	for _, option := range c.scopedNewChatOptions(ctx, person, profileID) {
		if option.Available {
			return &directChatTarget{PersonID: personID, Title: person.DisplayName}, nil
		}
	}
	mail, err := c.scopedPersonEmailAddresses(ctx, person, profileID)
	if err != nil {
		return nil, err
	}
	if len(mail) > 0 {
		return &directChatTarget{PersonID: personID, Title: person.DisplayName}, nil
	}
	return nil, directUnavailable
}

func (c *Core) openDirectGroup(ctx context.Context, p directChatRequest) (*directChatTarget, error) {
	visible, _, err := c.reads.ProfileScope(ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	if p.ConversationID > 0 {
		return c.directGroupLeaf(ctx, p.ConversationID, visible)
	}
	group, _, err := c.reads.GroupConversations(ctx, p.GroupID)
	if err != nil {
		return nil, err
	}
	var first *store.Conversation
	all := true
	for _, conv := range group {
		if !visible[conv.ID] || conv.Kind != "group" || conv.Request {
			all = false
			continue
		}
		if first == nil {
			first = conv
		}
	}
	if first == nil {
		return nil, directUnavailable
	}
	if first.ThreadGroupID != nil && all {
		return &directChatTarget{GroupID: *first.ThreadGroupID, Title: first.Title}, nil
	}
	return &directChatTarget{ConversationID: first.ID, Title: first.Title}, nil
}

func (c *Core) directGroupLeaf(ctx context.Context, id int64, visible map[int64]bool) (*directChatTarget, error) {
	if !visible[id] {
		return nil, directUnavailable
	}
	conv, err := c.reads.GetConversation(ctx, id)
	if err != nil {
		return nil, err
	}
	if conv == nil || conv.Kind != "group" || conv.Request {
		return nil, directUnavailable
	}
	return &directChatTarget{ConversationID: conv.ID, Title: conv.Title}, nil
}
