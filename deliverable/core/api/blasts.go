package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"most/core/store"
)

type blastGroupParams struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	ProfileID string `json:"profile_id"`
	Members   []struct {
		ThreadID       string `json:"thread_id"`
		ConversationID *int64 `json:"conversation_id"`
		RouteID        string `json:"route_id"`
	} `json:"members"`
}

type blastPreviewParams struct {
	ID          int64             `json:"id"`
	Body        string            `json:"body"`
	Channels    map[string]int64  `json:"channels"`
	RouteIDs    map[string]string `json:"route_ids"`
	ExampleOnly bool              `json:"example_only"`
}

type blastActionParams struct {
	ID          int64  `json:"id"`
	BroadcastID int64  `json:"broadcast_id"`
	RecipientID int64  `json:"recipient_id"`
	ReviewID    string `json:"review_id"`
	BeforeTS    int64  `json:"before_ts"`
	Limit       int    `json:"limit"`
}

type blastSearchParams struct {
	ID int64 `json:"id"`
	store.TimelineQuery
}

type blastGroup struct {
	ID             int64                        `json:"id"`
	Name           string                       `json:"name"`
	Members        []*broadcastPreviewRecipient `json:"members"`
	AvatarMembers  []store.AvatarMember         `json:"avatar_members,omitempty"`
	Unseen         int                          `json:"unseen"`
	LastTS         int64                        `json:"last_ts"`
	SearchNetworks []string                     `json:"search_networks,omitempty"`
	Preview        string                       `json:"preview,omitempty"`
}

type blastPreview struct {
	broadcastPreview
	AvailableTokens []string `json:"available_tokens"`
	CanSend         bool     `json:"can_send"`
	ReviewID        string   `json:"review_id,omitempty"`
}

type blastEntry struct {
	Kind              string              `json:"kind"`
	TS                int64               `json:"ts"`
	Broadcast         *store.Broadcast    `json:"broadcast,omitempty"`
	Item              *store.Item         `json:"item,omitempty"`
	Conversation      *store.Conversation `json:"conversation,omitempty"`
	QuotedBroadcastID int64               `json:"quoted_broadcast_id,omitempty"`
	Association       string              `json:"association,omitempty"`
}

type blastReview struct {
	groupID   int64
	revision  int64
	body      string
	lanes     []*store.BroadcastRecipient
	expiresAt time.Time
}

type blastReviews struct {
	mu      sync.Mutex
	reviews map[string]*blastReview
}

const blastReviewLifetime = 15 * time.Minute

func (c *Core) blastChanged(id int64, read bool) {
	event := map[string]any{"type": "blast.changed"}
	if id != 0 {
		event["id"] = id
	}
	if read {
		event["read"] = true
	}
	c.publish(event)
}

func (c *Core) readBlastGroup(id int64) (*store.BlastGroup, error) {
	if id <= 0 {
		return nil, errors.New("no such Blast")
	}
	rows, err := c.Store.BlastGroups(c.ctx, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("no such Blast")
	}
	return rows[0], nil
}

func missingBlastMember(index int) string {
	return "missing:" + strconv.Itoa(index)
}

func (c *Core) saveBlastGroup(p blastGroupParams) (*blastGroup, error) {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return nil, errors.New("the Blast needs a name")
	}
	var previous *store.BlastGroup
	var revision int64
	var err error
	profileID := p.ProfileID
	if p.ID != 0 {
		previous, err = c.readBlastGroup(p.ID)
		if err != nil {
			return nil, err
		}
		revision = previous.Revision
		if p.ProfileID != "" && previous.ProfileID != "" && p.ProfileID != previous.ProfileID {
			return nil, errors.New("this Blast belongs to another profile")
		}
		profileID = previous.ProfileID
	}
	scope, err := c.newChatSelectionScope(profileID)
	if err != nil {
		return nil, err
	}
	members := make([]store.BlastMember, 0, len(p.Members))
	seenKeys, seenThreads := map[string]bool{}, map[string]bool{}
	for _, m := range p.Members {
		var row store.BlastMember
		if index, ok := strings.CutPrefix(m.ThreadID, "missing:"); ok {
			i, parseErr := strconv.Atoi(index)
			if parseErr != nil || previous == nil || i < 0 || i >= len(previous.Members) || m.RouteID != "" || m.ConversationID != nil && *m.ConversationID != 0 {
				return nil, errors.New("that member is no longer available")
			}
			row = previous.Members[i]
			if tid, err := c.Store.BlastMemberThread(c.ctx, row.ThreadKey); err != nil {
				return nil, err
			} else if tid != "" {
				return nil, errors.New("the member changed; reopen the Blast before saving")
			}
		} else {
			kind, id, err := store.ParseThreadID(m.ThreadID)
			if err != nil || id <= 0 {
				return nil, errors.New("choose an existing person or group")
			}
			if kind == 'c' {
				conv, err := c.Store.GetConversation(c.ctx, id)
				if err != nil {
					return nil, err
				}
				if conv == nil || conv.Kind != "group" || conv.ThreadKind != "group" {
					return nil, errors.New("choose an existing group chat")
				}
			} else {
				var available bool
				if err = c.Store.DB.QueryRowContext(c.ctx, `SELECT EXISTS (SELECT 1 FROM most_person WHERE id = ? AND is_self = 0)`, id).Scan(&available); err != nil {
					return nil, err
				}
				if !available {
					return nil, errors.New("choose an existing person other than yourself")
				}
			}
			row.ThreadKey, err = c.Store.ThreadKeyFor(c.ctx, m.ThreadID)
			if err != nil {
				return nil, err
			}
			canonical, err := c.Store.BlastMemberThread(c.ctx, row.ThreadKey)
			if err != nil {
				return nil, err
			}
			if seenThreads[canonical] {
				continue
			}
			seenThreads[canonical] = true
			if previous != nil {
				for _, old := range previous.Members {
					oldThread, err := c.Store.BlastMemberThread(c.ctx, old.ThreadKey)
					if err != nil {
						return nil, err
					}
					if oldThread == canonical {
						row = old
						break
					}
				}
			}
			choice := blastChoice{route: m.RouteID}
			if m.ConversationID != nil {
				choice.conversation = *m.ConversationID
			}
			if choice.route != "" && choice.conversation != 0 {
				return nil, errors.New("choose one route for each Blast destination")
			}
			if choice != (blastChoice{}) || !scope.all {
				entry, lane, err := c.blastRouteOptions(canonical, choice, profileID, row.ThreadKey, scope)
				if err != nil {
					return nil, err
				}
				if entry.Kind == "" || choice != (blastChoice{}) && lane == nil {
					return nil, errors.New(entry.Reason)
				}
			}
			switch {
			case choice.route != "":
				row.ConversationKey = choice.route
			case choice.conversation != 0:
				row.ConversationKey, err = c.Store.ConversationKey(c.ctx, choice.conversation)
				if err != nil {
					return nil, err
				}
			case m.ConversationID != nil:
				row.ConversationKey = ""
			}
		}
		if !seenKeys[row.ThreadKey] {
			members = append(members, row)
			seenKeys[row.ThreadKey] = true
		}
	}
	id, err := c.Store.SaveBlastGroupInProfile(c.ctx, p.ID, revision, name, profileID, members)
	if err != nil {
		return nil, err
	}
	c.blastChanged(id, false)
	group, err := c.readBlastGroup(id)
	if err != nil {
		return nil, err
	}
	return c.describeBlastGroup(group, true)
}

func (c *Core) blastPreferred(ctx context.Context, member store.BlastMember) (blastChoice, error) {
	if strings.HasPrefix(member.ConversationKey, blastAddressPrefix) {
		return blastChoice{route: member.ConversationKey}, nil
	}
	id, err := c.Store.BlastMemberConversation(ctx, member.ConversationKey)
	return blastChoice{conversation: id, missing: member.ConversationKey != "" && id == 0}, err
}

func (c *Core) blastMemberRows(group *store.BlastGroup, channels map[string]int64, routeIDs map[string]string) ([]*broadcastPreviewRecipient, []*store.BroadcastRecipient, error) {
	rows := []*broadcastPreviewRecipient{}
	lanes := []*store.BroadcastRecipient{}
	seenThreads, seenConversations := map[string]bool{}, map[int64]bool{}
	seenAddresses := map[[2]string]bool{}
	scope, err := c.newChatSelectionScope(group.ProfileID)
	if err != nil {
		return nil, nil, err
	}
	for i, saved := range group.Members {
		tid, err := c.Store.BlastMemberThread(c.ctx, saved.ThreadKey)
		if err != nil {
			return nil, nil, err
		}
		if tid == "" {
			rows = append(rows, &broadcastPreviewRecipient{ThreadID: missingBlastMember(i), Name: "Unavailable member",
				Kind: "person", Channels: []broadcastChannel{}, Reason: "This member no longer has a source on this device"})
			lanes = append(lanes, nil)
			continue
		}
		if seenThreads[tid] {
			continue
		}
		seenThreads[tid] = true
		preferred, err := c.blastPreferred(c.ctx, saved)
		if err != nil {
			return nil, nil, err
		}
		chosen := preferred
		id, haveConversation := channels[tid]
		routeID, haveRoute := routeIDs[tid]
		if haveConversation || haveRoute {
			if id != 0 && routeID != "" {
				return nil, nil, errors.New("choose one route for each Blast destination")
			}
			chosen = blastChoice{conversation: id, route: routeID}
		}
		row, lane, err := c.blastRouteOptions(tid, chosen, group.ProfileID, saved.ThreadKey, scope)
		if err != nil {
			return nil, nil, err
		}
		row.PreferredConversationID, row.PreferredRouteID = preferred.conversation, preferred.route
		if lane != nil {
			if lane.AddressRoute != "" {
				key := [2]string{lane.Network, row.Address}
				if seenAddresses[key] {
					continue
				}
				seenAddresses[key] = true
			} else {
				if seenConversations[lane.ConversationID] {
					continue
				}
				seenConversations[lane.ConversationID] = true
			}
		}
		rows = append(rows, row)
		lanes = append(lanes, lane)
	}
	return rows, lanes, nil
}

func (c *Core) describeBlastGroup(group *store.BlastGroup, members bool) (*blastGroup, error) {
	result := &blastGroup{ID: group.ID, Name: group.Name, LastTS: group.CreatedTS, Members: []*broadcastPreviewRecipient{}}
	if members {
		audiences, err := c.Store.BlastAvatarMembers(c.ctx, group.ID)
		if err != nil {
			return nil, err
		}
		result.AvatarMembers = audiences[group.ID]
		result.Members, _, err = c.blastMemberRows(group, nil, nil)
		if err != nil {
			return nil, err
		}
		result.SearchNetworks, err = c.reads.BlastNetworks(c.ctx, group.ID)
		if err != nil {
			return nil, err
		}
	}
	replies, err := c.Store.BlastIncomingItems(c.ctx, group.ID, 0)
	if err != nil {
		return nil, err
	}
	for _, x := range replies {
		if x.ItemID > group.SeenItemID {
			result.Unseen++
		}
	}
	if len(replies) > 0 {
		latest := replies[len(replies)-1]
		if item, err := c.Store.GetItem(c.ctx, latest.ItemID); err != nil {
			return nil, err
		} else if item != nil && !item.Redacted {
			result.LastTS, result.Preview = latest.TS, item.Summary
		}
	}
	last, err := c.Store.BlastLastDispatch(c.ctx, group.ID)
	if err != nil {
		return nil, err
	}
	if last != nil && last.CreatedTS >= result.LastTS {
		result.LastTS, result.Preview = last.CreatedTS, last.BodyTemplate
	}
	return result, nil
}

func (c *Core) listBlasts() ([]*blastGroup, error) {
	groups, err := c.Store.BlastGroups(c.ctx, 0)
	if err != nil {
		return nil, err
	}
	audiences, err := c.Store.BlastAvatarMembers(c.ctx, 0)
	if err != nil {
		return nil, err
	}
	result := make([]*blastGroup, 0, len(groups))
	for _, group := range groups {
		row, err := c.describeBlastGroup(group, false)
		if err != nil {
			return nil, err
		}
		row.AvatarMembers = audiences[group.ID]
		result = append(result, row)
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].LastTS > result[j].LastTS })
	return result, nil
}

func (c *Core) previewBlast(p blastPreviewParams) (*blastPreview, error) {
	group, err := c.readBlastGroup(p.ID)
	if err != nil {
		return nil, err
	}
	rows, lanes, err := c.blastMemberRows(group, p.Channels, p.RouteIDs)
	if err != nil {
		return nil, err
	}
	var textLanes = make([]*store.BroadcastRecipient, 0, len(lanes))
	out := &blastPreview{broadcastPreview: broadcastPreview{Recipients: rows, Warnings: []string{}}, AvailableTokens: []string{}}
	if err = c.resolveBlastTexts(p.Body, rows, lanes, out); err != nil {
		return nil, err
	}
	for i, row := range rows {
		if row.Eligible && lanes[i] != nil {
			textLanes = append(textLanes, lanes[i])
		}
	}
	summarizeBroadcastPreview(&out.broadcastPreview)
	if err = c.warnBlastOverlap(textLanes, &out.Warnings); err != nil {
		return nil, err
	}
	out.CanSend = strings.TrimSpace(p.Body) != "" && len(rows) != 0 && len(textLanes) == len(rows)
	if out.CanSend {
		review := &blastReview{
			groupID: group.ID, revision: group.Revision, body: p.Body, lanes: textLanes,
			expiresAt: time.Now().Add(blastReviewLifetime),
		}
		out.ReviewID = uuid.NewString()
		c.blastReviews.mu.Lock()
		defer c.blastReviews.mu.Unlock()
		if c.blastReviews.reviews == nil {
			c.blastReviews.reviews = map[string]*blastReview{}
		}
		var oldestID string
		oldest := review.expiresAt
		for key, cached := range c.blastReviews.reviews {
			if time.Now().After(cached.expiresAt) {
				delete(c.blastReviews.reviews, key)
			} else if cached.expiresAt.Before(oldest) {
				oldestID, oldest = key, cached.expiresAt
			}
		}
		if len(c.blastReviews.reviews) >= 64 {
			delete(c.blastReviews.reviews, oldestID)
		}
		c.blastReviews.reviews[out.ReviewID] = review
	}
	return out, nil
}

func (c *Core) sendReviewedBlast(p blastActionParams) (*store.Broadcast, error) {
	if p.ID <= 0 || p.ReviewID == "" {
		return nil, errors.New("preview the Blast before sending")
	}
	c.blastReviews.mu.Lock()
	defer c.blastReviews.mu.Unlock()
	if id, err := c.Store.ConfirmedBlastReview(c.ctx, p.ID, p.ReviewID); err != nil {
		return nil, err
	} else if id != 0 {
		return c.Store.GetBroadcast(c.ctx, id)
	}
	review := c.blastReviews.reviews[p.ReviewID]
	if review == nil || review.groupID != p.ID || time.Now().After(review.expiresAt) {
		return nil, errors.New("the review expired; preview the Blast again")
	}
	for _, lane := range review.lanes {
		if !isEmailNetwork(lane.Network) && strings.HasPrefix(lane.Text, "!"+lane.Network) {
			return nil, errors.New("a Blast cannot send a bridge command")
		}
		if err := c.validateBlastLane(c.ctx, lane); err != nil {
			return nil, fmt.Errorf("review the Blast again: %w", err)
		}
	}
	id, err := c.Store.CreateSavedBlast(c.ctx, review.body, review.lanes, review.groupID, review.revision, p.ReviewID)
	if err != nil {
		return nil, err
	}
	delete(c.blastReviews.reviews, p.ReviewID)
	c.wakeBroadcasts()
	c.blastChanged(p.ID, false)
	return c.Store.GetBroadcast(c.ctx, id)
}

func (c *Core) blastTimeline(p blastActionParams) ([]blastEntry, error) {
	if _, err := c.readBlastGroup(p.ID); err != nil {
		return nil, err
	}
	replies, err := c.Store.BlastIncomingItems(c.ctx, p.ID, 0)
	if err != nil {
		return nil, err
	}
	dispatches, err := c.Store.BlastDispatches(c.ctx, p.ID)
	if err != nil {
		return nil, err
	}
	type entryRef struct {
		ts        int64
		broadcast int64
		reply     *store.BlastIncoming
	}
	refs := make([]entryRef, 0, len(replies)+len(dispatches))
	for _, b := range dispatches {
		if p.BeforeTS == 0 || b.CreatedTS < p.BeforeTS {
			refs = append(refs, entryRef{ts: b.CreatedTS, broadcast: b.ID})
		}
	}
	for i := range replies {
		r := &replies[i]
		if p.BeforeTS == 0 || r.TS < p.BeforeTS {
			refs = append(refs, entryRef{ts: r.TS, reply: r})
		}
	}
	sort.SliceStable(refs, func(i, j int) bool { return refs[i].ts < refs[j].ts })
	start := max(0, len(refs)-max(1, min(200, p.Limit)))
	for start > 0 && start < len(refs) && refs[start-1].ts == refs[start].ts {
		start--
	}
	result := []blastEntry{}
	for _, r := range refs[start:] {
		e := blastEntry{TS: r.ts}
		if r.reply == nil {
			e.Kind = "send"
			e.Broadcast, err = c.Store.GetBroadcast(c.ctx, r.broadcast)
		} else {
			e.Kind, e.Association = "incoming", r.reply.Association
			if e.Association == "quote" {
				e.QuotedBroadcastID = r.reply.BroadcastID
			}
			e.Item, err = c.Store.GetItem(c.ctx, r.reply.ItemID)
			if err == nil && e.Item != nil && !e.Item.Redacted {
				e.Conversation, err = c.Store.GetConversation(c.ctx, e.Item.ConversationID)
			}
		}
		if err != nil {
			return nil, err
		}
		if e.Item != nil && !e.Item.Redacted || e.Broadcast != nil {
			result = append(result, e)
		}
	}
	return result, nil
}

func (c *Core) searchBlast(p blastSearchParams) ([]blastEntry, error) {
	if _, err := c.readBlastGroup(p.ID); err != nil {
		return nil, err
	}
	p.Limit = max(1, min(200, p.Limit))
	replies, err := c.reads.BlastIncomingItems(c.ctx, p.ID, 0)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(replies))
	for _, reply := range replies {
		ids = append(ids, reply.ItemID)
	}
	matches, err := c.reads.SearchTimelineItems(c.ctx, ids, p.TimelineQuery)
	if err != nil {
		return nil, err
	}
	out := make([]blastEntry, 0, len(matches))
	for _, item := range matches {
		conv, err := c.reads.GetConversation(c.ctx, item.ConversationID)
		if err != nil {
			return nil, err
		}
		if conv != nil {
			out = append(out, blastEntry{Kind: "incoming", TS: item.TS, Item: item, Conversation: conv})
		}
	}
	// Dispatch rows are saved Blast templates and carry no attachments. A route filter applies
	// to the routes saved with that dispatch, including recipients who later left the audience.
	if len(p.Types) == 0 {
		dispatches, err := c.reads.BlastDispatches(c.ctx, p.ID)
		if err != nil {
			return nil, err
		}
		terms := strings.Fields(strings.ToLower(p.Query))
		added := 0
		for i := len(dispatches) - 1; i >= 0 && added < p.Limit; i-- {
			d := dispatches[i]
			body := strings.ToLower(d.BodyTemplate)
			matches := true
			for _, term := range terms {
				matches = matches && strings.Contains(body, term)
			}
			if !matches {
				continue
			}
			if len(p.Networks) > 0 {
				b, err := c.reads.GetBroadcast(c.ctx, d.ID)
				if err != nil {
					return nil, err
				}
				hasNetwork := false
				if b != nil {
					for _, recipient := range b.Recipients {
						hasNetwork = hasNetwork || containsStr(p.Networks, recipient.Network)
					}
				}
				if !hasNetwork {
					continue
				}
			}
			out = append(out, blastEntry{Kind: "send", TS: d.CreatedTS,
				Broadcast: &store.Broadcast{ID: d.ID, BodyTemplate: d.BodyTemplate}})
			added++
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out[max(0, len(out)-p.Limit):], nil
}

func (c *Core) handleBlasts(method string, params json.RawMessage) (any, error) {
	switch method {
	case "blast.search":
		p, err := parse[blastSearchParams](params)
		if err != nil {
			return nil, err
		}
		return c.searchBlast(p)
	case "blast.list":
		return c.listBlasts()
	case "blast.candidates":
		p, err := parse[blastCandidateParams](params)
		if err != nil {
			return nil, err
		}
		return c.blastCandidates(p)
	case "blast.save":
		p, err := parse[blastGroupParams](params)
		if err != nil {
			return nil, err
		}
		return c.saveBlastGroup(p)
	case "blast.preview":
		p, err := parse[blastPreviewParams](params)
		if err != nil {
			return nil, err
		}
		if p.ExampleOnly {
			return c.exampleBlast(p)
		}
		return c.previewBlast(p)
	case "blast.templates":
		return c.Store.BlastTemplates(c.ctx)
	case "blast.template_save", "blast.template_delete":
		t, err := parse[store.BlastTemplate](params)
		if err != nil {
			return nil, err
		}
		if method == "blast.template_delete" {
			return nil, c.Store.DeleteBlastTemplate(c.ctx, t.ID)
		}
		t.Name = strings.TrimSpace(t.Name)
		if t.Name == "" || strings.TrimSpace(t.Body) == "" {
			return nil, errors.New("a template needs a name and text")
		}
		return c.Store.SaveBlastTemplate(c.ctx, t)
	}

	p, err := parse[blastActionParams](params)
	if err != nil {
		return nil, err
	}
	switch method {
	case "blast.get":
		group, err := c.readBlastGroup(p.ID)
		if err != nil {
			return nil, err
		}
		return c.describeBlastGroup(group, true)
	case "blast.timeline":
		if p.Limit <= 0 {
			p.Limit = 50
		}
		return c.blastTimeline(p)
	case "blast.send":
		return c.sendReviewedBlast(p)
	case "blast.retry":
		b, err := c.Store.GetBroadcast(c.ctx, p.BroadcastID)
		if err != nil {
			return nil, err
		}
		if p.ID <= 0 || b == nil || b.BlastGroupID != p.ID {
			return nil, errors.New("no such Blast send")
		}
		if err = c.Store.RetrySavedBlast(c.ctx, p.ID, p.BroadcastID); err != nil {
			return nil, err
		}
		c.wakeBroadcasts()
		c.blastChanged(p.ID, false)
		return c.Store.GetBroadcast(c.ctx, p.BroadcastID)
	case "blast.recheck_route", "blast.cancel_route":
		b, err := c.Store.GetBroadcast(c.ctx, p.BroadcastID)
		if err != nil {
			return nil, err
		}
		if p.ID <= 0 || b == nil || b.BlastGroupID != p.ID {
			return nil, errors.New("no such Blast send")
		}
		if err := c.leaveRouteAttention(p.BroadcastID, p.RecipientID, method == "blast.recheck_route"); err != nil {
			return nil, err
		}
		c.blastChanged(p.ID, false)
		return c.Store.GetBroadcast(c.ctx, p.BroadcastID)
	case "blast.discard_failed":
		b, err := c.Store.GetBroadcast(c.ctx, p.BroadcastID)
		if err != nil {
			return nil, err
		}
		if p.ID <= 0 || b == nil || b.BlastGroupID != p.ID {
			return nil, errors.New("no such Blast send")
		}
		if err := c.discardReviewedRecipient(p.BroadcastID, p.RecipientID); err != nil {
			return nil, err
		}
		c.blastChanged(p.ID, false)
		return nil, nil
	case "blast.read":
		if _, err := c.readBlastGroup(p.ID); err != nil {
			return nil, err
		}
		if err = c.Store.MarkBlastRead(c.ctx, p.ID); err != nil {
			return nil, err
		}
		c.blastChanged(p.ID, true)
		return nil, nil
	default:
		return nil, errors.New("unknown Blast method")
	}
}
