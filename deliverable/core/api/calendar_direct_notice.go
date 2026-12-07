package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"most/core/outbound"
	"most/core/people"
	"most/core/sources/devicecalendar"
	"most/core/store"
)

type calendarNoticeEvent struct {
	ProfileID         string `json:"profile_id"`
	CalendarAccountID string `json:"calendar_account_id"`
	CalendarID        string `json:"calendar_id"`
	EventID           string `json:"event_id"`
	UID               string `json:"uid,omitempty"`
	OccurrenceStart   int64  `json:"occurrence_start"`
}

func (e calendarNoticeEvent) key() string {
	key, _ := json.Marshal([3]string{e.CalendarAccountID, e.CalendarID, e.EventID})
	return string(key)
}

type calendarNoticeProof struct {
	calendarNoticeEvent
	Title          string                    `json:"title"`
	Start          int64                     `json:"start"`
	End            int64                     `json:"end"`
	AllDay         bool                      `json:"all_day"`
	TZ             string                    `json:"tz"`
	SnapshotID     string                    `json:"snapshot_id,omitempty"`
	AttendeeEmails []string                  `json:"attendee_emails,omitempty"`
	Audience       *recordedCalendarAudience `json:"audience,omitempty"`
}

type calendarNoticeSyncWindow struct {
	Start, End, Observed int64
}

type calendarNoticeSelection struct {
	Key            string `json:"key"`
	ConversationID int64  `json:"conversation_id"`
}

type calendarNoticePreviewParams struct {
	calendarNoticeEvent
	GroupID        int64                     `json:"group_id"`
	ConversationID int64                     `json:"conversation_id"`
	Recipients     []calendarNoticeSelection `json:"recipients"`
}

type calendarNoticePreviewRoute struct {
	calendarInviteRoute
	Key  string `json:"key"`
	Name string `json:"name"`
}

type calendarNoticePreview struct {
	ReviewID   string                       `json:"review_id,omitempty"`
	DispatchID int64                        `json:"dispatch_id,omitempty"`
	Text       string                       `json:"text,omitempty"`
	Recipients []calendarNoticePreviewRoute `json:"recipients"`
}

type calendarNoticeReview struct {
	owner   store.CalendarNotice
	text    string
	lanes   []*store.BroadcastRecipient
	expires time.Time
}

type calendarNoticeReviews struct {
	sync.Mutex
	reviews map[string]calendarNoticeReview
}

type calendarNoticeAction struct {
	ReviewID     string  `json:"review_id"`
	ProfileID    string  `json:"profile_id"`
	DispatchID   int64   `json:"dispatch_id"`
	RecipientIDs []int64 `json:"recipient_ids"`
}

var errCalendarNoticeUnavailable = outbound.RouteUnavailable("this saved Calendar event or notice is unavailable in the active profile")

func (c *Core) handleCalendarDirectNotice(method string, params json.RawMessage) (any, error) {
	switch method {
	case "calendar.direct_notice_record_save":
		proof, err := parse[calendarNoticeProof](params)
		if err != nil {
			return nil, err
		}
		if err := c.recordCalendarNoticeSave(proof); err != nil {
			return nil, err
		}
		return map[string]bool{"recorded": true}, nil
	case "calendar.direct_notice_preview":
		p, err := parse[calendarNoticePreviewParams](params)
		if err != nil {
			return nil, err
		}
		return c.previewCalendarNotice(p)
	}
	p, err := parse[calendarNoticeAction](params)
	if err != nil {
		return nil, err
	}
	if method == "calendar.direct_notice_confirm" {
		return c.confirmCalendarNotice(p)
	}
	n, err := c.Store.CalendarNoticeByDispatch(c.ctx, p.DispatchID)
	if err != nil {
		return nil, err
	}
	if n == nil || n.ProfileID != p.ProfileID {
		return nil, errCalendarNoticeUnavailable
	}
	if method == "calendar.direct_notice_retry" {
		// One explicit recipient per retry keeps the update atomic and the target unambiguous.
		if len(p.RecipientIDs) != 1 {
			return nil, errors.New("choose one failed notice to retry")
		}
		b, err := c.calendarNoticeStatus(n)
		if err != nil {
			return nil, err
		}
		for _, r := range b.Recipients {
			if r.ID == p.RecipientIDs[0] {
				if err := c.validateCalendarNoticeLane(n, r); err != nil {
					return nil, err
				}
				if err := c.Store.RetryCalendarNoticeRecipient(c.ctx, n.DispatchID, r.ID); err != nil {
					return nil, err
				}
				c.wakeBroadcasts()
				return c.calendarNoticeStatus(n)
			}
		}
		return nil, errors.New("the selected notice is unavailable")
	}
	if method == "calendar.direct_notice_recheck" || method == "calendar.direct_notice_cancel" {
		if len(p.RecipientIDs) != 1 {
			return nil, errors.New("choose one notice that needs attention")
		}
		b, err := c.calendarNoticeStatus(n)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(b.Recipients, func(r *store.BroadcastRecipient) bool { return r.ID == p.RecipientIDs[0] }) {
			return nil, errors.New("the selected notice is unavailable")
		}
		if err := c.leaveRouteAttention(n.DispatchID, p.RecipientIDs[0], method == "calendar.direct_notice_recheck"); err != nil {
			return nil, err
		}
		return c.calendarNoticeStatus(n)
	}
	return c.calendarNoticeStatus(n)
}

// The local device bridge calls this after a successful write and an exact read-back of the new
// provider row. It carries only that event, so it also works outside the normal sync window.
func (c *Core) recordCalendarNoticeSave(proof calendarNoticeProof) error {
	eventID, err := strconv.ParseInt(proof.EventID, 10, 64)
	if err != nil || eventID <= 0 || strconv.FormatInt(eventID, 10) != proof.EventID ||
		proof.Start <= 0 || proof.Start != proof.OccurrenceStart || proof.End <= proof.Start ||
		strings.TrimSpace(proof.Title) == "" {
		return errors.New("a verified new event save is required")
	}
	if _, err := time.LoadLocation(proof.TZ); err != nil || proof.TZ == "" {
		return errors.New("the saved event needs a valid time zone")
	}
	if err := c.calendarNoticeCalendarVisible(proof.calendarNoticeEvent); err != nil {
		return err
	}
	proof.Audience = nil
	if proof.SnapshotID != "" {
		cache := &c.calendarAudienceReviews
		cache.Lock()
		defer cache.Unlock()
		if err := c.recordCalendarAudienceSave(&proof); err != nil {
			return err
		}
	} else {
		proof.AttendeeEmails = nil
	}
	raw, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	return c.Store.RecordCalendarNoticeSave(c.ctx, store.CalendarNotice{
		EventKey: proof.key(), ProfileID: proof.ProfileID, Proof: string(raw), RecordedTS: c.now().UnixMilli(),
	})
}

func (c *Core) calendarNoticeCalendarVisible(e calendarNoticeEvent) error {
	_, err := c.calendarNoticeCalendar(e)
	return err
}

func (c *Core) calendarNoticeCalendar(e calendarNoticeEvent) (workspaceCalendar, error) {
	if e.ProfileID == "" || e.CalendarID == "" || e.CalendarAccountID == "" {
		return workspaceCalendar{}, errCalendarNoticeUnavailable
	}
	if e.ProfileID != store.EverythingProfile {
		profile, err := c.Store.GetProfile(c.ctx, e.ProfileID)
		if err != nil {
			return workspaceCalendar{}, err
		}
		if profile == nil {
			return workspaceCalendar{}, errCalendarNoticeUnavailable
		}
	}
	workspace, err := c.calendarWorkspace(e.ProfileID)
	if err != nil {
		return workspaceCalendar{}, err
	}
	for _, cal := range workspace.Calendars {
		if cal.ID == e.CalendarID && cal.AccountID == e.CalendarAccountID && cal.Shown && cal.Writable {
			return cal, nil
		}
	}
	return workspaceCalendar{}, errCalendarNoticeUnavailable
}

func (c *Core) calendarNoticeProof(n *store.CalendarNotice) (calendarNoticeProof, error) {
	var proof calendarNoticeProof
	if err := json.Unmarshal([]byte(n.Proof), &proof); err != nil {
		return proof, outbound.RouteUnavailable("the saved Calendar notice is unreadable")
	}
	return proof, c.calendarNoticeCalendarVisible(proof.calendarNoticeEvent)
}

// A completed normal sync can disprove a proof for an event it covers. Events outside
// that window use the exact saved-row readback from the device bridge.
func (c *Core) validateCalendarNoticeEvent(n *store.CalendarNotice, proof calendarNoticeProof) error {
	if proof.End <= c.now().UnixMilli() {
		return outbound.RouteUnavailable("the saved Calendar event has ended")
	}
	var window calendarNoticeSyncWindow
	if _, err := c.Store.SourceStateJSON(c.ctx, devicecalendar.NetworkAndroid, "notice_sync_window", &window); err != nil {
		return err
	}
	if window.Observed <= n.RecordedTS || proof.Start < window.Start || proof.Start > window.End {
		return nil
	}
	rows, err := c.Store.DB.QueryContext(c.ctx, `SELECT payload FROM most_item WHERE account_id = ? AND kind = 'event'
		AND ts = ? AND json_extract(payload, '$.calendar_id') = ? AND json_extract(payload, '$.event_id') = ?`,
		proof.CalendarAccountID, proof.Start, proof.CalendarID, proof.EventID)
	if err != nil {
		return err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return outbound.RouteUnavailable("the reviewed Calendar event is no longer available")
	}
	var raw []byte
	if err := rows.Scan(&raw); err != nil {
		return err
	}
	var current devicecalendar.Payload
	if err := json.Unmarshal(raw, &current); err != nil {
		return err
	}
	if rows.Next() || current.Cancelled || current.Recurring || !current.FromMe ||
		(proof.UID != "" && current.UID != proof.UID) || strings.TrimSpace(proof.Title) != strings.TrimSpace(current.Title) ||
		proof.Start != current.Start || proof.End != current.End || proof.AllDay != current.AllDay {
		return outbound.RouteUnavailable("the reviewed Calendar event has changed")
	}
	if proof.Audience != nil {
		addresses := make([]string, 0, len(current.Attendees))
		for _, attendee := range current.Attendees {
			addresses = append(addresses, people.NormalizeEmail(attendee.Email))
		}
		slices.Sort(addresses)
		if !slices.Equal(addresses, proof.AttendeeEmails) {
			return outbound.RouteUnavailable("the reviewed Calendar attendees have changed")
		}
	}
	return rows.Err()
}

func calendarNoticeText(proof calendarNoticeProof) (string, error) {
	zone, err := time.LoadLocation(proof.TZ)
	if err != nil {
		return "", err
	}
	start := time.UnixMilli(proof.Start).In(zone)
	end := time.UnixMilli(proof.End).In(zone)
	// Keep titles on one line so the notice's time cannot be spoofed by title formatting.
	title := strings.Join(strings.Fields(proof.Title), " ")
	if proof.AllDay {
		lastDay := end.Add(-time.Millisecond)
		dates := start.Format("Mon, Jan 2, 2006")
		if start.Format(time.DateOnly) != lastDay.Format(time.DateOnly) {
			dates += " to " + lastDay.Format("Mon, Jan 2, 2006")
		}
		return "Event: " + title + "\n" + dates + " (all day)", nil
	}
	return fmt.Sprintf("Event: %s\n%s to %s", title, start.Format("Mon, Jan 2, 2006 at 15:04 MST"),
		end.Format("Mon, Jan 2, 2006 at 15:04 MST")), nil
}

func (c *Core) previewCalendarNotice(p calendarNoticePreviewParams) (*calendarNoticePreview, error) {
	n, err := c.Store.CalendarNoticeByKey(c.ctx, p.key())
	if err != nil {
		return nil, err
	}
	if n == nil || n.ProfileID != p.ProfileID {
		return nil, errCalendarNoticeUnavailable
	}
	proof, err := c.calendarNoticeProof(n)
	if err != nil {
		return nil, err
	}
	if proof.Audience != nil || proof.calendarNoticeEvent != p.calendarNoticeEvent {
		return nil, errCalendarNoticeUnavailable
	}
	out := &calendarNoticePreview{Recipients: []calendarNoticePreviewRoute{}}
	if n.DispatchID != 0 {
		if _, err := c.calendarNoticeStatus(n); err != nil {
			return nil, err
		}
		out.DispatchID = n.DispatchID
		return out, nil
	}
	if err := c.validateCalendarNoticeEvent(n, proof); err != nil {
		return nil, err
	}
	if p.ConversationID <= 0 || len(p.Recipients) == 0 {
		return nil, errors.New("choose the exact group room and at least one direct recipient")
	}
	roster, err := c.calendarGroupInviteCandidates(calendarGroupInviteParams{
		GroupID: p.GroupID, ConversationID: p.ConversationID, ProfileID: p.ProfileID,
	})
	if err != nil {
		return nil, err
	}
	out.Text, err = calendarNoticeText(proof)
	if err != nil {
		return nil, err
	}
	n.GroupID, n.RoomID = p.GroupID, p.ConversationID
	review := calendarNoticeReview{owner: *n, text: out.Text, expires: time.Now().Add(blastReviewLifetime)}
	seenSeats, seenPeople := map[string]bool{}, map[int64]bool{}
	for _, chosen := range p.Recipients {
		member, route := calendarNoticeRoute(roster, chosen)
		if member == nil || seenSeats[chosen.Key] || seenPeople[member.PersonID] {
			return nil, errors.New("choose one exact eligible direct chat for each person")
		}
		seenSeats[chosen.Key], seenPeople[member.PersonID] = true, true
		conv, err := c.Store.GetConversation(c.ctx, route.ConversationID)
		if err != nil {
			return nil, err
		}
		if conv == nil || conv.AccountID != route.AccountID || conv.Network != route.Network {
			return nil, errors.New("the selected direct chat changed; review again")
		}
		personID := member.PersonID
		review.lanes = append(review.lanes, &store.BroadcastRecipient{
			CalendarNotice: true, ThreadKey: chosen.Key, PersonID: &personID, ConversationID: conv.ID,
			Network: conv.Network, Name: member.Name, Text: out.Text, FrozenAccountID: conv.AccountID,
			FrozenConversationNativeID: conv.NativeID,
		})
		out.Recipients = append(out.Recipients, calendarNoticePreviewRoute{*route, chosen.Key, member.Name})
	}
	cache := &c.calendarNoticeReviews
	cache.Lock()
	defer cache.Unlock()
	if cache.reviews == nil {
		cache.reviews = map[string]calendarNoticeReview{}
	}
	for key, cached := range cache.reviews {
		if time.Now().After(cached.expires) {
			delete(cache.reviews, key)
		}
	}
	if len(cache.reviews) >= 64 {
		return nil, errors.New("too many unconfirmed Calendar reviews; try again later")
	}
	out.ReviewID = uuid.NewString()
	cache.reviews[out.ReviewID] = review
	return out, nil
}

func calendarNoticeRoute(roster *calendarGroupInviteCandidates, selection calendarNoticeSelection) (*calendarInviteMember, *calendarInviteRoute) {
	for i := range roster.Members {
		member := &roster.Members[i]
		if member.Key != selection.Key {
			continue
		}
		for j := range member.Routes {
			if member.Routes[j].ConversationID == selection.ConversationID {
				return member, &member.Routes[j]
			}
		}
	}
	return nil, nil
}

func (c *Core) confirmCalendarNotice(p calendarNoticeAction) (*store.Broadcast, error) {
	if p.ProfileID == "" || p.ReviewID == "" {
		return nil, errCalendarNoticeUnavailable
	}
	cache := &c.calendarNoticeReviews
	cache.Lock()
	defer cache.Unlock()
	n, err := c.Store.CalendarNoticeByReview(c.ctx, p.ReviewID)
	if err != nil {
		return nil, err
	}
	if n != nil {
		if n.ProfileID != p.ProfileID {
			return nil, errCalendarNoticeUnavailable
		}
		return c.calendarNoticeStatus(n)
	}
	review, ok := cache.reviews[p.ReviewID]
	if !ok || review.owner.ProfileID != p.ProfileID || time.Now().After(review.expires) {
		return nil, errCalendarNoticeUnavailable
	}
	n, err = c.Store.CalendarNoticeByKey(c.ctx, review.owner.EventKey)
	if err != nil {
		return nil, err
	}
	if n == nil || n.ProfileID != p.ProfileID {
		return nil, errCalendarNoticeUnavailable
	}
	if n.DispatchID != 0 {
		return c.calendarNoticeStatus(n)
	}
	for _, lane := range review.lanes {
		if err := c.validateCalendarNoticeLane(&review.owner, lane); err != nil {
			return nil, err
		}
	}
	n.DispatchID, err = c.Store.CreateCalendarNoticeDispatch(c.ctx, &review.owner, p.ReviewID, review.text, review.lanes)
	if err != nil {
		return nil, err
	}
	n.GroupID, n.RoomID = review.owner.GroupID, review.owner.RoomID
	delete(cache.reviews, p.ReviewID)
	c.wakeBroadcasts()
	c.publish(map[string]any{"type": "broadcasts.changed"})
	return c.calendarNoticeStatus(n)
}

func (c *Core) validateQueuedCalendarNotice(lane *store.BroadcastRecipient) error {
	n, err := c.Store.CalendarNoticeByDispatch(c.ctx, lane.BroadcastID)
	if err != nil {
		return err
	}
	if n == nil {
		return errCalendarNoticeUnavailable
	}
	return c.validateCalendarNoticeLane(n, lane)
}

func (c *Core) validateCalendarNoticeLane(n *store.CalendarNotice, lane *store.BroadcastRecipient) error {
	proof, err := c.calendarNoticeProof(n)
	if err != nil {
		return err
	}
	if err := c.validateCalendarNoticeEvent(n, proof); err != nil {
		return err
	}
	if proof.Audience != nil {
		return c.validateCalendarAudienceLane(proof, lane)
	}
	roster, err := c.calendarGroupInviteCandidates(calendarGroupInviteParams{
		GroupID: n.GroupID, ConversationID: n.RoomID, ProfileID: n.ProfileID,
	})
	if err != nil {
		return err
	}
	member, route := calendarNoticeRoute(roster, calendarNoticeSelection{lane.ThreadKey, lane.ConversationID})
	if member == nil || lane.PersonID == nil || member.PersonID != *lane.PersonID ||
		route.Network != lane.Network || route.AccountID != lane.FrozenAccountID {
		return outbound.RouteUnavailable("the reviewed Calendar destination is no longer eligible")
	}
	conv, err := c.Store.GetConversation(c.ctx, lane.ConversationID)
	if err != nil {
		return err
	}
	if conv == nil || conv.NativeID != lane.FrozenConversationNativeID {
		return outbound.RouteUnavailable("the reviewed Calendar destination changed")
	}
	return nil
}

func (c *Core) calendarNoticeStatus(n *store.CalendarNotice) (*store.Broadcast, error) {
	proof, err := c.calendarNoticeProof(n)
	if err != nil {
		return nil, err
	}
	b, err := c.Store.GetBroadcast(c.ctx, n.DispatchID)
	if err != nil || b == nil {
		return b, err
	}
	chats, _, err := c.Store.ProfileScope(c.ctx, n.ProfileID)
	if err != nil {
		return nil, err
	}
	accounts, all, err := c.Store.ProfileAccounts(c.ctx, n.ProfileID)
	if err != nil {
		return nil, err
	}
	room, err := c.Store.GetConversation(c.ctx, n.RoomID)
	if err != nil {
		return nil, err
	}
	if (proof.Audience == nil && (room == nil || !chats[n.RoomID] || (!all && !accounts[room.AccountID]))) || slices.ContainsFunc(b.Recipients, func(r *store.BroadcastRecipient) bool {
		return !chats[r.ConversationID] || (!all && !accounts[r.FrozenAccountID])
	}) {
		return nil, errCalendarNoticeUnavailable
	}
	return b, nil
}
