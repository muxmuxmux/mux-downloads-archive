package store

import (
	"context"
	"encoding/json"
	"slices"
)

// profileNarrows reports whether profileID limits what a person's pages show. An empty profile and
// All show everything (views.md "Profiles").
func profileNarrows(profileID string) bool {
	return profileID != "" && profileID != EverythingProfile
}

// profileConversationsJSON returns the profile's conversation IDs as a JSON array for json_each.
func (s *Store) profileConversationsJSON(ctx context.Context, profileID string) (string, error) {
	convs, _, err := s.ProfileScope(ctx, profileID)
	if err != nil {
		return "", err
	}
	ids := make([]int64, 0, len(convs))
	for id := range convs {
		ids = append(ids, id)
	}
	raw, err := json.Marshal(ids)
	return string(raw), err
}

// ScopedPersonActivity is PersonActivity narrowed to the conversations in profileID: All activity
// in a profile shows only what happened in that profile's conversations.
func (s *Store) ScopedPersonActivity(ctx context.Context, personID int64, profileID string, q TimelineQuery) ([]*TimelineEntry, error) {
	if !profileNarrows(profileID) {
		return s.PersonActivity(ctx, personID, q)
	}
	scope, err := s.profileConversationsJSON(ctx, profileID)
	if err != nil {
		return nil, err
	}
	return s.personActivity(ctx, `(`+personActivityScope+`) AND it.conversation_id IN (SELECT value FROM json_each(?))`,
		[]any{personID, personID, personID, scope}, q)
}

// ScopedPersonActivityNetworks lists the networks of ScopedPersonActivity.
func (s *Store) ScopedPersonActivityNetworks(ctx context.Context, personID int64, profileID string) ([]string, error) {
	if !profileNarrows(profileID) {
		return s.PersonActivityNetworks(ctx, personID)
	}
	scope, err := s.profileConversationsJSON(ctx, profileID)
	if err != nil {
		return nil, err
	}
	return s.personActivityNetworks(ctx, `(`+personActivityScope+`) AND it.conversation_id IN (SELECT value FROM json_each(?))`,
		[]any{personID, personID, personID, scope})
}

// ScopedPersonGroups is PersonGroups narrowed to the group conversations in profileID.
func (s *Store) ScopedPersonGroups(ctx context.Context, personID int64, profileID string) ([]*Conversation, error) {
	groups, err := s.PersonGroups(ctx, personID)
	if err != nil || !profileNarrows(profileID) {
		return groups, err
	}
	convs, _, err := s.ProfileScope(ctx, profileID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(groups, func(c *Conversation) bool { return !convs[c.ID] }), nil
}
