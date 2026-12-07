package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"most/core/outbound"
	"most/core/people"
	"most/core/store"
)

type calendarAudienceParams struct {
	ProfileID         string                                `json:"profile_id"`
	CalendarAccountID string                                `json:"calendar_account_id"`
	CalendarID        string                                `json:"calendar_id"`
	PersonIDs         []int64                               `json:"person_ids"`
	GroupIDs          []int64                               `json:"group_ids"`
	CanInvite         bool                                  `json:"can_invite"`
	Edit              bool                                  `json:"edit"`
	ResolveOnly       bool                                  `json:"resolve_only"`
	Title             string                                `json:"title"`
	Start             int64                                 `json:"start"`
	End               int64                                 `json:"end"`
	AllDay            bool                                  `json:"all_day"`
	TZ                string                                `json:"tz"`
	ManualEmails      []string                              `json:"manual_emails"`
	ExcludedKeys      []string                              `json:"excluded_keys"`
	EmailOverrides    map[string]string                     `json:"email_overrides"`
	ChatOverrides     map[string]calendarAudienceChatChoice `json:"chat_overrides,omitempty"`
	frozenChats       map[int64]calendarAudienceDestination
}

type calendarAudienceChatChoice struct {
	ConversationID int64  `json:"conversation_id"`
	Network        string `json:"network"`
	AccountID      string `json:"account_id"`
}

type calendarAudienceChatOption struct {
	calendarInviteRoute
	AccountLabel string `json:"account_label"`
}

type calendarAudienceRow struct {
	Key          string                       `json:"key"`
	PersonID     int64                        `json:"person_id"`
	Name         string                       `json:"name"`
	Avatar       string                       `json:"avatar,omitempty"`
	Address      string                       `json:"address,omitempty"`
	Route        *calendarInviteRoute         `json:"route,omitempty"`
	Reason       string                       `json:"reason,omitempty"`
	EmailOptions []string                     `json:"email_options"`
	ChatOptions  []calendarAudienceChatOption `json:"chat_options"`
	StaleChoice  bool                         `json:"stale_choice,omitempty"`
}

const calendarAudienceStaleChoice = "The chosen destination is no longer available. Choose another destination or remove this guest."

type calendarAudienceReview struct {
	SnapshotID     string                `json:"snapshot_id,omitempty"`
	Rows           []calendarAudienceRow `json:"rows"`
	AttendeeEmails []string              `json:"attendee_emails"`
	HiddenCount    int                   `json:"hidden_count"`
	Incomplete     bool                  `json:"incomplete"`
	Text           string                `json:"text,omitempty"`
	lanes          []*store.BroadcastRecipient
}

type calendarAudienceSnapshot struct {
	input   calendarAudienceParams
	review  *calendarAudienceReview
	expires time.Time
}

type calendarAudienceReviews struct {
	sync.Mutex
	snapshots map[string]calendarAudienceSnapshot
}

type calendarAudienceAction struct {
	ProfileID  string `json:"profile_id"`
	SnapshotID string `json:"snapshot_id"`
	ReviewID   string `json:"review_id"`
}

type recordedCalendarAudience struct {
	Input calendarAudienceParams `json:"input"`
	// BroadcastRecipient's frozen fields are intentionally omitted from its public DTO.
	Destinations []calendarAudienceDestination `json:"destinations"`
}

type calendarAudienceDestination struct {
	SeatKey        string `json:"seat_key"`
	PersonID       int64  `json:"person_id"`
	ConversationID int64  `json:"conversation_id"`
	Network        string `json:"network"`
	AccountID      string `json:"account_id"`
	NativeID       string `json:"native_id"`
}

var errCalendarAudienceStale = errors.New("the Calendar audience review changed or expired; review it again")

func (p calendarAudienceParams) noticeProof() calendarNoticeProof {
	return calendarNoticeProof{
		calendarNoticeEvent: calendarNoticeEvent{ProfileID: p.ProfileID, CalendarAccountID: p.CalendarAccountID,
			CalendarID: p.CalendarID, OccurrenceStart: p.Start},
		Title: strings.TrimSpace(p.Title), Start: p.Start, End: p.End, AllDay: p.AllDay, TZ: p.TZ,
	}
}

func (c *Core) handleCalendarAudience(method string, params json.RawMessage) (any, error) {
	cache := &c.calendarAudienceReviews
	cache.Lock()
	defer cache.Unlock()
	switch method {
	case "calendar.audience_review":
		p, err := parse[calendarAudienceParams](params)
		if err != nil {
			return nil, err
		}
		review, err := c.resolveCalendarAudience(p)
		if err != nil {
			return nil, err
		}
		validEvent := p.Start > 0 && p.End > p.Start && p.TZ != "" && strings.TrimSpace(p.Title) != ""
		if validEvent {
			review.Text, err = calendarNoticeText(p.noticeProof())
		}
		if p.ResolveOnly {
			return review, nil
		}
		if slices.ContainsFunc(review.Rows, func(row calendarAudienceRow) bool { return row.StaleChoice }) {
			return nil, errors.New(calendarAudienceStaleChoice)
		}
		if !validEvent {
			return nil, errors.New("enter a title, valid time and time zone to review invitations")
		}
		if err != nil {
			return nil, err
		}
		now := time.Now()
		if cache.snapshots == nil {
			cache.snapshots = map[string]calendarAudienceSnapshot{}
		}
		for key, cached := range cache.snapshots {
			if now.After(cached.expires) {
				delete(cache.snapshots, key)
			}
		}
		if len(cache.snapshots) >= 64 {
			return nil, errors.New("too many active Calendar reviews; try again later")
		}
		review.SnapshotID = uuid.NewString()
		cache.snapshots[review.SnapshotID] = calendarAudienceSnapshot{p, review, now.Add(blastReviewLifetime)}
		return review, nil
	case "calendar.audience_validate":
		p, err := parse[calendarAudienceAction](params)
		if err != nil {
			return nil, err
		}
		snapshot, err := c.currentCalendarAudience(p.ProfileID, p.SnapshotID)
		if err != nil {
			return nil, err
		}
		if prior, err := c.Store.CalendarNoticeBySnapshot(c.ctx, p.SnapshotID); err != nil {
			return nil, err
		} else if prior != nil {
			return nil, errors.New("this Calendar operation already has a saved event")
		}
		return snapshot.review, nil
	default:
		p, err := parse[calendarAudienceAction](params)
		if err != nil {
			return nil, err
		}
		return c.confirmCalendarAudience(p)
	}
}

func (c *Core) currentCalendarAudience(profileID, snapshotID string) (calendarAudienceSnapshot, error) {
	snapshot, ok := c.calendarAudienceReviews.snapshots[snapshotID]
	if !ok || snapshot.input.ProfileID != profileID || time.Now().After(snapshot.expires) {
		return calendarAudienceSnapshot{}, errCalendarAudienceStale
	}
	review, err := c.resolveCalendarAudience(snapshot.input)
	if err != nil {
		return calendarAudienceSnapshot{}, err
	}
	review.SnapshotID, review.Text = snapshot.review.SnapshotID, snapshot.review.Text
	if !sameCalendarAudienceReview(review, snapshot.review) {
		return calendarAudienceSnapshot{}, errCalendarAudienceStale
	}
	return snapshot, nil
}

// Available alternatives are discovery data. Only the selected routes and their
// frozen proof, attendee set, and review metadata have to survive unchanged.
func sameCalendarAudienceReview(a, b *calendarAudienceReview) bool {
	withoutOptions := func(review *calendarAudienceReview) calendarAudienceReview {
		out := *review
		out.Rows = slices.Clone(review.Rows)
		for i := range out.Rows {
			out.Rows[i].EmailOptions = nil
			out.Rows[i].ChatOptions = nil
		}
		return out
	}
	return reflect.DeepEqual(withoutOptions(a), withoutOptions(b))
}

func (c *Core) calendarAudienceOrganizer(p calendarAudienceParams) (string, bool, error) {
	cal, err := c.calendarNoticeCalendar(p.noticeProof().calendarNoticeEvent)
	if err != nil {
		return "", false, err
	}
	owned := cal.Access >= 700 && cal.AccountName != "" && strings.EqualFold(cal.AccountName, cal.Owner)
	return people.NormalizeEmail(cal.Owner), owned, nil
}

func (c *Core) resolveCalendarAudience(p calendarAudienceParams) (*calendarAudienceReview, error) {
	organizer, owned, err := c.calendarAudienceOrganizer(p)
	if err != nil {
		return nil, err
	}
	canInvite := owned && p.CanInvite && calendarAudienceEmail(organizer) != ""
	out := &calendarAudienceReview{Rows: []calendarAudienceRow{}, AttendeeEmails: []string{}}
	if len(p.ManualEmails) != 0 && !canInvite {
		return nil, errors.New("the organizer calendar cannot add attendee addresses")
	}
	chats, scopedPeople, err := c.Store.ProfileScope(c.ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	accounts, all, err := c.Store.ProfileAccounts(c.ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	visible := func(conv *store.Conversation) bool {
		return chats[conv.ID] && !conv.Request && (all || accounts[conv.AccountID])
	}
	seats := map[int64]map[string]string{}
	for _, person := range p.PersonIDs {
		seats[person] = map[string]string{}
	}
	seenGroups, seenRooms := map[int64]bool{}, map[int64]bool{}
	hiddenSeats := map[[2]string]bool{}
	for _, groupID := range p.GroupIDs {
		if seenGroups[groupID] {
			continue
		}
		seenGroups[groupID] = true
		anchor, err := c.Store.GetConversation(c.ctx, groupID)
		if err != nil {
			return nil, err
		}
		if anchor == nil || anchor.Kind != "group" || anchor.ThreadKind != "group" ||
			(anchor.ThreadGroupID != nil && *anchor.ThreadGroupID != groupID) {
			return nil, errors.New("a selected group is unavailable in this profile")
		}
		rooms, _, err := c.Store.GroupConversations(c.ctx, groupID)
		if err != nil {
			return nil, err
		}
		hasVisibleRoom := false
		for _, room := range rooms {
			if !visible(room) || room.Kind != "group" || room.ThreadKind != "group" {
				continue
			}
			hasVisibleRoom = true
			if seenRooms[room.ID] {
				continue
			}
			seenRooms[room.ID] = true
			roster, err := c.calendarRoster(room)
			if err != nil {
				return nil, err
			}
			if roster == nil {
				out.Incomplete = true
				continue
			}
			out.Incomplete = out.Incomplete || roster.Incomplete
			out.HiddenCount += roster.unknown
			for _, member := range roster.Members {
				if member.Self || member.selfLinked {
					continue
				}
				if member.Person <= 0 || !scopedPeople[member.Person] {
					if member.native == "" {
						out.HiddenCount++
					} else {
						hiddenSeats[[2]string{room.Network, member.native}] = true
					}
					continue
				}
				if seats[member.Person] == nil {
					seats[member.Person] = map[string]string{}
				}
				peers := seats[member.Person]
				// Distinct seats on a network are ambiguous even when linked to the same contact.
				// calendarRoster has already applied verified provider aliases.
				if previous, ok := peers[room.Network]; ok && previous != member.native {
					peers[room.Network] = ""
				} else {
					peers[room.Network] = member.native
				}
			}
		}
		if !hasVisibleRoom {
			return nil, errors.New("a selected group is unavailable in this profile")
		}
	}
	out.HiddenCount += len(hiddenSeats)
	if err := c.projectCalendarAudience(p, organizer, canInvite, owned, seats, visible, out); err != nil {
		return nil, err
	}
	out.Incomplete = out.Incomplete || out.HiddenCount != 0
	return out, nil
}

func ambiguousCalendarSeats(peers map[string]string) bool {
	for _, native := range peers {
		if native == "" {
			return true
		}
	}
	return false
}

func calendarAudienceEmail(raw string) string {
	address := people.NormalizeEmail(raw)
	parsed, err := mail.ParseAddress(address)
	if err != nil || parsed.Address != address || people.IsGitHubSystemAddress(address) {
		return ""
	}
	return address
}

func (c *Core) projectCalendarAudience(p calendarAudienceParams, organizer string, canInvite, owned bool,
	seats map[int64]map[string]string, visible func(*store.Conversation) bool, out *calendarAudienceReview) error {
	var ids []int64
	for person := range seats {
		ids = append(ids, person)
	}
	slices.Sort(ids)
	var summaries map[int64]*people.PersonSummary
	if len(ids) != 0 {
		var err error
		summaries, err = c.people.Summaries(c.ctx, ids)
		if err != nil {
			return err
		}
	}
	addresses := map[string]bool{}
	for _, raw := range p.ManualEmails {
		email := calendarAudienceEmail(raw)
		if email == "" || email == organizer {
			return errors.New("enter an exact attendee email distinct from the organizer")
		}
		addresses[email] = true
	}
	type candidate struct {
		row       calendarAudienceRow
		emails    []string
		direct    []*store.BroadcastRecipient
		lastSent  map[int64]int64
		preferred *store.DefaultChannel
	}
	var candidates []candidate
	ended := p.End > 0 && p.End <= c.now().UnixMilli()
	addressOwners := map[string]int{}
	explicit := map[int64]bool{}
	for _, person := range p.PersonIDs {
		explicit[person] = true
	}
	scope, err := c.newChatSelectionScope(p.ProfileID)
	if err != nil {
		return err
	}
	for _, person := range ids {
		summary := summaries[person]
		if summary == nil {
			return errors.New("a selected person is unavailable in this profile")
		}
		if summary.IsSelf {
			continue
		}
		key := store.PersonThreadID(person)
		if slices.Contains(p.ExcludedKeys, key) {
			continue
		}
		peers := seats[person]
		if ambiguousCalendarSeats(peers) {
			out.HiddenCount++
			continue
		}
		convs, lastSent, err := c.Store.PersonConversations(c.ctx, person)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(convs, visible) {
			addressScope := scope
			addressScope.people = nil // Explicit address-only picks still require an eligible in-profile account.
			available, err := c.pickerPersonVisible(c.ctx, p.ProfileID, addressScope, person)
			if err != nil {
				return err
			}
			if !explicit[person] || !available {
				out.HiddenCount++
				continue
			}
		}
		row := calendarAudienceRow{Key: key, PersonID: person, Name: summary.DisplayName, Avatar: summary.Avatar,
			EmailOptions: []string{}, ChatOptions: []calendarAudienceChatOption{}}
		var emails []string
		if canInvite {
			emails, err = c.calendarAudienceEmails(person, scope)
			if err != nil {
				return err
			}
		}
		canChat := owned && !p.Edit && !ended
		var direct []*store.BroadcastRecipient
		if canInvite || canChat {
			direct, err = c.calendarAudienceRoutes(person, peers, convs, visible, &emails, canInvite, canChat)
			if err != nil {
				return err
			}
		}
		emails = slices.DeleteFunc(emails, func(email string) bool { return email == organizer })
		slices.Sort(emails)
		emails = slices.Compact(emails)
		for _, email := range emails {
			addressOwners[email]++
		}
		var preferred *store.DefaultChannel
		if len(emails) > 1 || len(direct) > 0 {
			preferred, err = c.Store.PersonDefaultChannel(c.ctx, person)
			if err != nil {
				return err
			}
		}
		candidates = append(candidates, candidate{row, emails, direct, lastSent, preferred})
	}
	pendingChoices := map[string]bool{}
	for key := range p.EmailOverrides {
		pendingChoices[key] = true
	}
	for key := range p.ChatOverrides {
		pendingChoices[key] = true
	}
	accountLabels := map[string]string{}
	for _, item := range candidates {
		row := item.row
		delete(pendingChoices, row.Key)
		for _, address := range item.emails {
			if addressOwners[address] == 1 {
				row.EmailOptions = append(row.EmailOptions, address)
			}
		}
		if p.frozenChats == nil {
			for _, lane := range item.direct {
				label, ok := accountLabels[lane.FrozenAccountID]
				if !ok {
					account, err := c.Store.GetAccount(c.ctx, lane.FrozenAccountID)
					if err != nil {
						return err
					}
					if account != nil {
						label = personMultiSendAccountLabel(account)
					}
					accountLabels[lane.FrozenAccountID] = label
				}
				row.ChatOptions = append(row.ChatOptions, calendarAudienceChatOption{calendarAudienceLaneRoute(row, lane), label})
			}
		}
		var lane *store.BroadcastRecipient
		if frozen, ok := p.frozenChats[row.PersonID]; ok {
			lane = findCalendarAudienceLane(item.direct, func(candidate *store.BroadcastRecipient) bool {
				return matchesCalendarAudienceDestination(frozen, candidate)
			})
			row.StaleChoice = lane == nil
		} else if chat, explicit := p.ChatOverrides[row.Key]; explicit {
			lane = findCalendarAudienceLane(item.direct, func(candidate *store.BroadcastRecipient) bool {
				return candidate.ConversationID == chat.ConversationID &&
					candidate.Network == chat.Network && candidate.FrozenAccountID == chat.AccountID
			})
			_, hasEmail := p.EmailOverrides[row.Key]
			row.StaleChoice = lane == nil || hasEmail
		} else if email, explicit := p.EmailOverrides[row.Key]; explicit {
			row.Address = calendarAudienceEmail(email)
			row.StaleChoice = !slices.Contains(row.EmailOptions, row.Address)
		} else {
			preferred := ""
			if item.preferred != nil {
				preferred = calendarAudienceEmail(item.preferred.Address)
			}
			switch {
			case slices.Contains(row.EmailOptions, preferred):
				row.Address = preferred
			case len(row.EmailOptions) > 0:
				row.Address = row.EmailOptions[0]
				for _, address := range row.EmailOptions {
					if addresses[address] {
						row.Address = address
						break
					}
				}
			default:
				lane = preferredCalendarAudienceRoute(item.direct, item.lastSent, item.preferred)
			}
		}
		if row.StaleChoice {
			row.Address = ""
			row.Reason = calendarAudienceStaleChoice
			out.Rows = append(out.Rows, row)
			continue
		}
		if len(item.emails) != 0 && row.Address == "" {
			row.Reason = "The saved attendee addresses also belong to other selected people"
		}
		switch {
		case row.Address != "":
			addresses[row.Address] = true
		case lane != nil:
			route := calendarAudienceLaneRoute(row, lane)
			row.Route = &route
			lane.Name = row.Name
			row.Reason = ""
			out.lanes = append(out.lanes, lane)
		case row.Reason != "":
		case !owned:
			row.Reason = "Choose a calendar you own to invite this person"
		case p.Edit:
			row.Reason = "No eligible attendee address for this edit. Direct notices require a new event."
		case ended:
			row.Reason = "No eligible attendee address. This event has already ended."
		case !canInvite:
			row.Reason = "This calendar cannot invite by address and no verified direct chat is available"
		default:
			row.Reason = "No verified attendee address or direct chat is available in this profile"
		}
		out.Rows = append(out.Rows, row)
	}
	var unavailable []string
	for key := range pendingChoices {
		unavailable = append(unavailable, key)
	}
	slices.Sort(unavailable)
	for _, key := range unavailable {
		out.Rows = append(out.Rows, calendarAudienceRow{Key: key, Reason: calendarAudienceStaleChoice, StaleChoice: true,
			EmailOptions: []string{}, ChatOptions: []calendarAudienceChatOption{}})
	}
	for address := range addresses {
		out.AttendeeEmails = append(out.AttendeeEmails, address)
	}
	slices.Sort(out.AttendeeEmails)
	return nil
}

func (c *Core) calendarAudienceRoutes(person int64, peers map[string]string, convs []*store.Conversation,
	visible func(*store.Conversation) bool, emails *[]string, canInvite, canChat bool) ([]*store.BroadcastRecipient, error) {
	var direct []*store.BroadcastRecipient
	for _, conv := range convs {
		eligibleKind := conv.Kind == "dm" && canChat || conv.Kind == "email_thread" && canInvite
		if !eligibleKind || !visible(conv) {
			continue
		}
		preview := &broadcastPreviewRecipient{ThreadID: store.PersonThreadID(person), PersonID: &person, ConversationID: conv.ID}
		lane, err := c.blastLane(c.ctx, preview, "")
		if err != nil {
			return nil, err
		}
		if lane == nil {
			continue
		}
		if conv.Kind == "email_thread" {
			if address := calendarAudienceEmail(lane.EmailAddress); address != "" {
				*emails = append(*emails, address)
			}
			continue
		}
		roster, err := c.calendarRoster(conv)
		if err != nil {
			return nil, err
		}
		if roster == nil {
			continue
		}
		for _, member := range roster.Members {
			expected, linked := peers[conv.Network]
			if member.native != "" && (!linked || expected == member.native) &&
				calendarRosterHasExactPeer(roster, member.native, person) {
				lane.ThreadKey = fmt.Sprintf("%x", sha256.Sum256([]byte(conv.Network+"/"+member.native)))
				lane.CalendarNotice = true
				lane.Name = conv.Title
				direct = append(direct, lane)
				break
			}
		}
	}
	return direct, nil
}

func calendarAudienceLaneRoute(row calendarAudienceRow, lane *store.BroadcastRecipient) calendarInviteRoute {
	label := lane.Name
	if label == "" {
		label = row.Name
	}
	return calendarInviteRoute{lane.ConversationID, lane.Network, lane.FrozenAccountID, label}
}

func findCalendarAudienceLane(routes []*store.BroadcastRecipient, matches func(*store.BroadcastRecipient) bool) *store.BroadcastRecipient {
	i := slices.IndexFunc(routes, matches)
	if i < 0 {
		return nil
	}
	return routes[i]
}

func preferredCalendarAudienceRoute(routes []*store.BroadcastRecipient, lastSent map[int64]int64,
	preferred *store.DefaultChannel) *store.BroadcastRecipient {
	var best *store.BroadcastRecipient
	for _, route := range routes {
		if preferred != nil && route.ConversationID == preferred.ConversationID && route.FrozenAccountID == preferred.AccountID &&
			(preferred.Peer == "" || fmt.Sprintf("%x", sha256.Sum256([]byte(route.Network+"/"+preferred.Peer))) == route.ThreadKey) {
			return route
		}
		if best == nil || lastSent[route.ConversationID] > lastSent[best.ConversationID] {
			best = route
		}
	}
	return best
}

func (c *Core) calendarAudienceEmails(person int64, scope newChatScope) ([]string, error) {
	emails, err := c.calendarDeviceContactEmails(person)
	if err != nil {
		return nil, err
	}
	fields, err := c.Store.ContactProviderFields(c.ctx, person, scope.accounts, scope.all, c.now())
	if err != nil {
		return nil, err
	}
	unique := map[int64]bool{}
	for _, f := range fields {
		if f.Kind != "contact.email" {
			continue
		}
		address := calendarAudienceEmail(f.Value)
		if address == "" {
			continue
		}
		ok, checked := unique[f.IdentityID]
		if !checked {
			err := c.Store.DB.QueryRowContext(c.ctx, `SELECT NOT EXISTS (
				SELECT 1 FROM most_person_identity WHERE identity_id = ? AND person_id <> ?)`, f.IdentityID, person).Scan(&ok)
			if err != nil {
				return nil, err
			}
			unique[f.IdentityID] = ok
		}
		if ok {
			emails = append(emails, address)
		}
	}
	return emails, nil
}

// This is called only by the device bridge's existing positive save/read-back path.
func (c *Core) recordCalendarAudienceSave(proof *calendarNoticeProof) error {
	if proof.UID != proof.SnapshotID+"@most.local" || proof.AttendeeEmails == nil {
		return errCalendarAudienceStale
	}
	prior, err := c.Store.CalendarNoticeBySnapshot(c.ctx, proof.SnapshotID)
	if err != nil {
		return err
	}
	if prior != nil {
		var recorded calendarNoticeProof
		if err := json.Unmarshal([]byte(prior.Proof), &recorded); err != nil {
			return err
		}
		proof.Audience = recorded.Audience
		slices.Sort(proof.AttendeeEmails)
		return nil // The store checks exact proof equality for the event, including the attendees.
	}
	snapshot, err := c.currentCalendarAudience(proof.ProfileID, proof.SnapshotID)
	if err != nil {
		return err
	}
	expected := snapshot.input.noticeProof()
	expected.EventID, expected.UID = proof.EventID, proof.UID
	if snapshot.input.Edit || expected.calendarNoticeEvent != proof.calendarNoticeEvent ||
		expected.Title != proof.Title || expected.Start != proof.Start || expected.End != proof.End ||
		expected.AllDay != proof.AllDay || expected.TZ != proof.TZ {
		return errCalendarAudienceStale
	}
	attendees := slices.Clone(proof.AttendeeEmails)
	slices.Sort(attendees)
	if !slices.Equal(attendees, snapshot.review.AttendeeEmails) {
		return errors.New("the Calendar did not confirm the exact reviewed attendee addresses")
	}
	proof.AttendeeEmails = attendees
	recorded := &recordedCalendarAudience{Input: snapshot.input}
	for _, lane := range snapshot.review.lanes {
		recorded.Destinations = append(recorded.Destinations, calendarAudienceDestination{
			SeatKey: lane.ThreadKey, PersonID: *lane.PersonID, ConversationID: lane.ConversationID,
			Network: lane.Network, AccountID: lane.FrozenAccountID, NativeID: lane.FrozenConversationNativeID,
		})
	}
	proof.Audience = recorded
	return nil
}

func (c *Core) confirmCalendarAudience(p calendarAudienceAction) (*store.Broadcast, error) {
	id := p.ReviewID
	if id == "" {
		id = p.SnapshotID
	}
	if id == "" || p.ProfileID == "" {
		return nil, errCalendarNoticeUnavailable
	}
	n, err := c.Store.CalendarNoticeBySnapshot(c.ctx, id)
	if err != nil {
		return nil, err
	}
	if n == nil || n.ProfileID != p.ProfileID {
		return nil, errCalendarNoticeUnavailable
	}
	if n.DispatchID != 0 {
		return c.calendarNoticeStatus(n)
	}
	proof, err := c.calendarNoticeProof(n)
	if err != nil {
		return nil, err
	}
	if proof.Audience == nil || proof.SnapshotID != id {
		return nil, errCalendarNoticeUnavailable
	}
	if len(proof.Audience.Destinations) == 0 {
		return nil, nil
	}
	if err := c.validateCalendarNoticeEvent(n, proof); err != nil {
		return nil, err
	}
	text, err := calendarNoticeText(proof)
	if err != nil {
		return nil, err
	}
	current, err := c.currentRecordedCalendarAudience(proof)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(current.AttendeeEmails, proof.AttendeeEmails) ||
		len(current.lanes) != len(proof.Audience.Destinations) {
		return nil, errCalendarAudienceStale
	}
	for _, lane := range current.lanes {
		if !slices.ContainsFunc(proof.Audience.Destinations, func(dest calendarAudienceDestination) bool {
			return matchesCalendarAudienceDestination(dest, lane)
		}) {
			return nil, errCalendarAudienceStale
		}
		lane.Text = text
	}
	n.DispatchID, err = c.Store.CreateCalendarNoticeDispatch(c.ctx, n, id, text, current.lanes)
	if err != nil {
		return nil, err
	}
	delete(c.calendarAudienceReviews.snapshots, id)
	c.wakeBroadcasts()
	c.publish(map[string]any{"type": "broadcasts.changed"})
	return c.calendarNoticeStatus(n)
}

func matchesCalendarAudienceDestination(dest calendarAudienceDestination, lane *store.BroadcastRecipient) bool {
	return lane.PersonID != nil && dest.PersonID == *lane.PersonID && dest.SeatKey == lane.ThreadKey &&
		dest.ConversationID == lane.ConversationID && dest.Network == lane.Network &&
		dest.AccountID == lane.FrozenAccountID && dest.NativeID == lane.FrozenConversationNativeID
}

func (c *Core) currentRecordedCalendarAudience(proof calendarNoticeProof) (*calendarAudienceReview, error) {
	input := proof.Audience.Input
	input.frozenChats = make(map[int64]calendarAudienceDestination, len(proof.Audience.Destinations))
	for _, dest := range proof.Audience.Destinations {
		input.frozenChats[dest.PersonID] = dest
	}
	return c.resolveCalendarAudience(input)
}

func (c *Core) validateCalendarAudienceLane(proof calendarNoticeProof, lane *store.BroadcastRecipient) error {
	current, err := c.currentRecordedCalendarAudience(proof)
	if err != nil {
		return err
	}
	for _, dest := range proof.Audience.Destinations {
		if matchesCalendarAudienceDestination(dest, lane) && slices.ContainsFunc(current.lanes, func(route *store.BroadcastRecipient) bool {
			return matchesCalendarAudienceDestination(dest, route)
		}) {
			return nil
		}
	}
	return outbound.RouteUnavailable("the reviewed Calendar destination is no longer eligible")
}
