package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"

	"most/core/localmx"
	"most/core/people"
	"most/core/store"
)

// Merged groups (views.md "Merged groups", people.md "Group merging").

// GroupChannel is one member conversation of a group thread, for the reply picker and the profile.
type GroupChannel struct {
	*store.Conversation
	LastSentTS int64 `json:"last_sent_ts"`
}

// GroupDetail is a group thread: its member conversations, members and pin.
type GroupDetail struct {
	// ID is the anchor conversation (the group itself when it is not merged).
	ID                  int64                   `json:"id"`
	ThreadID            string                  `json:"thread_id"`
	Title               string                  `json:"title"`
	CustomName          string                  `json:"custom_name,omitempty"`
	Avatar              string                  `json:"avatar,omitempty"`
	Merged              bool                    `json:"merged"`
	Pinned              bool                    `json:"pinned"`
	Conversations       []*GroupChannel         `json:"conversations"`
	ReplyConversationID int64                   `json:"reply_conversation_id,omitempty"`
	Members             []*people.PersonSummary `json:"members"`
	Roster              *groupRoster            `json:"roster,omitempty"`
	// Photo is the chosen photo, absent for Automatic (views.md "Choose photo").
	Photo *store.PhotoChoice `json:"photo,omitempty"`
}

// GroupSuggestionView is a group suggestion with both conversations.
type GroupSuggestionView struct {
	ID            string                `json:"id"`
	Reason        string                `json:"reason"`
	Conversations []*store.Conversation `json:"conversations"`
	ExactRoster   bool                  `json:"exact_roster,omitempty"`
	MemberCount   int                   `json:"member_count,omitempty"`
}

func (c *Core) groupDetail(convID int64, profileID string, q store.TimelineQuery) (*GroupDetail, error) {
	ctx := c.ctx
	convs, lastSent, err := c.Store.GroupConversations(ctx, convID)
	if err != nil {
		return nil, err
	} else if len(convs) == 0 {
		return nil, errors.New("no such group")
	}
	d := &GroupDetail{ID: convID, Conversations: []*GroupChannel{}, Members: []*people.PersonSummary{}}
	anchor := convs[0]
	for _, cv := range convs {
		if cv.ThreadGroupID != nil {
			d.ID, d.Merged = *cv.ThreadGroupID, true
		}
		if cv.ID == convID {
			anchor = cv
		}
	}
	if anchor.ArchiveReadOnly && !c.archiveProfileAllows(ctx, profileID, anchor.ArchiveProfile) {
		return nil, errors.New("no such group")
	}
	d.ThreadID = store.ThreadIDOf(anchor)
	d.Title, d.Avatar = anchor.Title, anchor.Avatar
	titleSource := anchor
	var best int64
	ids := make([]any, 0, len(convs))
	for _, cv := range convs {
		if cv.ID == d.ID {
			d.Title, d.Avatar = cv.Title, cv.Avatar
			titleSource = cv
			if cv.Kind == "group" && cv.ThreadKind == "group" {
				d.CustomName, err = c.Store.GroupName(ctx, cv.NativeID)
				if err != nil {
					return nil, err
				}
				if d.CustomName != "" {
					d.Title = d.CustomName
				}
			}
		}
		d.Conversations = append(d.Conversations, &GroupChannel{Conversation: cv, LastSentTS: lastSent[cv.ID]})
		if lastSent[cv.ID] > best {
			best, d.ReplyConversationID = lastSent[cv.ID], cv.ID
		}
		ids = append(ids, cv.ID)
	}
	if d.ReplyConversationID == 0 {
		d.ReplyConversationID = convs[0].ID
	}
	displaySources, err := c.fillScopedMessengerGroupTitles(ctx, convs, profileID, q)
	if err != nil {
		return nil, err
	}
	if d.CustomName == "" && titleSource.NeedsMessengerGroupTitle() {
		d.Title = ""
		if len(displaySources) > 0 {
			d.Title = displaySources[0].Title
		}
	}
	pins, err := c.Store.PinnedThreads(ctx)
	if err != nil {
		return nil, err
	}
	_, d.Pinned = pins[d.ThreadID]
	// The chosen photo wins over the conversations' pictures (views.md "Choose photo").
	natives := make([]string, 0, len(convs))
	for _, cv := range convs {
		natives = append(natives, cv.NativeID)
	}
	if d.Photo, err = c.Store.GroupPhoto(ctx, natives); err != nil {
		return nil, err
	}
	d.Avatar = store.GroupAvatar(d.Photo, convs, d.Avatar)
	var personIDs []int64
	if len(convs) == 1 && !anchor.ArchiveReadOnly && anchor.Kind == "group" && anchor.Network == "whatsapp" {
		if d.Roster, err = c.whatsappGroupRoster(anchor); err != nil {
			return nil, err
		}
	}
	if d.Roster != nil {
		seen := map[int64]bool{}
		for _, member := range d.Roster.Members {
			if !member.Self && !member.selfLinked && member.Person > 0 && !seen[member.Person] {
				seen[member.Person] = true
				personIDs = append(personIDs, member.Person)
			}
		}
	} else {
		rows, err := c.Store.DB.QueryContext(ctx, `
		SELECT DISTINCT pi.person_id FROM most_conversation_identity ci
		JOIN most_person_identity pi ON pi.identity_id = ci.identity_id
		JOIN most_person p ON p.id = pi.person_id AND p.is_self = 0
		WHERE ci.conversation_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`)`, ids...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			personIDs = append(personIDs, id)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	summaries, err := c.people.Summaries(ctx, personIDs)
	if err != nil {
		return nil, err
	}
	for _, p := range summaries {
		d.Members = append(d.Members, p)
	}
	sort.Slice(d.Members, func(i, j int) bool {
		return strings.ToLower(d.Members[i].DisplayName) < strings.ToLower(d.Members[j].DisplayName)
	})
	return d, nil
}

// The group API still lists original channels for its normal routing and editing actions.
// Only visible channels may supply a new member-derived title.
func (c *Core) fillScopedMessengerGroupTitles(ctx context.Context, convs []*store.Conversation, profileID string, q store.TimelineQuery) ([]*store.Conversation, error) {
	var candidates []*store.Conversation
	for _, cv := range convs {
		if !cv.NeedsMessengerGroupTitle() {
			continue
		}
		cv.Title = ""
		if (len(q.Networks) == 0 || slices.Contains(q.Networks, cv.Network)) && (len(q.AccountIDs) == 0 || slices.Contains(q.AccountIDs, cv.AccountID)) {
			candidates = append(candidates, cv)
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	if profileID != "" && profileID != store.EverythingProfile {
		membership, err := c.reads.LoadMembership(ctx)
		if err != nil {
			return nil, err
		}
		candidates = slices.DeleteFunc(candidates, func(cv *store.Conversation) bool { return !membership.In(cv, profileID) })
	}
	return candidates, c.reads.FillMessengerGroupTitles(ctx, candidates)
}

// handleGroups answers the merged-group methods; ok is false for any other.
func (c *Core) handleGroups(method string, params json.RawMessage) (result any, ok bool, err error) {
	ok = true
	type groupParams struct {
		ConversationID int64 `json:"conversation_id"`
		groupSuggestionReview
		SuggestionID string  `json:"suggestion_id"`
		Name         *string `json:"name"`
		// group.set_photo: a conversation's picture by native ID, or the app's cropped image file.
		Conversation string `json:"conversation"`
		Path         string `json:"path"`
		Members      bool   `json:"members"`
		Exact        bool   `json:"exact"`
		store.TimelineQuery
	}
	p, err := parse[groupParams](params)
	if err != nil {
		return nil, ok, err
	}
	switch method {
	case "group.get":
		d, err := c.groupDetail(p.ConversationID, p.ProfileID, p.TimelineQuery)
		return d, ok, err
	case "group.set_name":
		if p.Name == nil {
			return nil, ok, errors.New("name is required")
		}
		if err = c.Store.SetGroupName(c.ctx, p.ConversationID, *p.Name); err != nil {
			return nil, ok, err
		}
		c.publishHubChanged()
		return nil, ok, nil
	case "group.set_photo":
		convs, _, err := c.Store.GroupConversations(c.ctx, p.ConversationID)
		if err != nil {
			return nil, ok, err
		} else if len(convs) == 0 {
			return nil, ok, errors.New("no such group")
		}
		natives := make([]string, 0, len(convs))
		for _, cv := range convs {
			natives = append(natives, cv.NativeID)
		}
		var ch *store.PhotoChoice
		if p.Members {
			if p.Conversation != "" || p.Path != "" {
				return nil, ok, errors.New("choose only one group picture")
			}
			ch = &store.PhotoChoice{Members: true}
		} else if ch, err = c.photoChoice(photoParams{Conversation: p.Conversation, Path: p.Path}); err != nil {
			return nil, ok, err
		}
		if err = c.Store.SetGroupPhoto(c.ctx, natives, ch); err != nil {
			return nil, ok, err
		}
		c.publishHubChanged()
		c.publishPeopleSuggestions(c.discoveryHidden(c.ctx))
		return nil, ok, nil
	case "group.timeline":
		p.ArchiveProfile = c.archiveReadProfile(c.ctx, p.ProfileID)
		entries, err := c.Store.GroupTimeline(c.ctx, p.ConversationID, p.TimelineQuery)
		return entries, ok, err
	case "group.seen":
		positions, err := c.reads.GroupSeen(c.ctx, p.ConversationID, p.Exact, p.ProfileID, p.TimelineQuery, localmx.OwnerMXID.String())
		return positions, ok, err
	case "groups.suggestions":
		snapshot, err := c.groupSuggestionSnapshot(p.ProfileID, c.discoveryHidden(c.ctx))
		if err != nil {
			return nil, ok, err
		}
		var convs []*store.Conversation
		for _, view := range snapshot.views {
			for _, conv := range view.Conversations {
				if strings.TrimSpace(conv.Title) == "" {
					convs = append(convs, conv)
				}
			}
		}
		if err = c.reads.FillMessengerGroupTitles(c.ctx, convs); err != nil {
			return nil, ok, err
		}
		return snapshot.views, ok, nil
	case "groups.merge":
		anchor, change, err := c.people.MergeGroups(c.ctx, p.ConversationIDs)
		if err != nil {
			return nil, ok, err
		}
		c.publishPeopleChange(change)
		return map[string]any{"conversation_id": anchor}, ok, nil
	case "groups.merge_suggestions", "groups.accept":
		review := p.groupSuggestionReview
		single := ""
		if method == "groups.accept" {
			if p.SuggestionID == "" {
				return nil, ok, errGroupSuggestionChanged
			}
			single = p.SuggestionID
			review = groupSuggestionReview{ProfileID: p.ProfileID}
		}
		anchor, err := c.reviewGroupSuggestions(review, single, false)
		if err != nil {
			return nil, ok, err
		}
		return map[string]any{"conversation_id": anchor}, ok, nil
	case "groups.split":
		change, err := c.people.SplitGroup(c.ctx, p.ConversationID)
		if err != nil {
			return nil, ok, err
		}
		c.publishPeopleChange(change)
		return nil, ok, nil
	case "groups.dismiss":
		if p.SuggestionID == "" {
			return nil, ok, errGroupSuggestionChanged
		}
		_, err := c.reviewGroupSuggestions(groupSuggestionReview{ProfileID: p.ProfileID}, p.SuggestionID, true)
		return nil, ok, err
	}
	return nil, false, nil
}
