package store

import (
	"context"
	"sort"
	"strings"
	"time"
)

type EventPreview struct {
	ItemID int64 `json:"item_id"`
	Start  int64 `json:"start"`
	AllDay bool  `json:"all_day,omitempty"`
}

// Thread is one hub row (views.md): a person thread merges all of a person's 1:1 channels; a group
// or standalone thread is one conversation.
type Thread struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	PersonID *int64 `json:"person_id,omitempty"`
	// GroupID is the anchor conversation of a merged group thread (views.md "Merged groups").
	GroupID int64 `json:"group_id,omitempty"`
	// ConversationID is the thread's most recently active conversation.
	ConversationID           int64          `json:"conversation_id"`
	ArchiveReadOnly          bool           `json:"archive_read_only,omitempty"`
	ConversationKind         string         `json:"conversation_kind"`
	ConversationIDs          []int64        `json:"conversation_ids"`
	IncognitoOptionIDs       []int64        `json:"incognito_option_ids,omitempty"`
	IncognitoConversationIDs []int64        `json:"incognito_conversation_ids,omitempty"`
	Title                    string         `json:"title"`
	Avatar                   string         `json:"avatar,omitempty"`
	AvatarMembers            []AvatarMember `json:"avatar_members,omitempty"`
	Networks                 []string       `json:"networks"`
	AccountIDs               []string       `json:"account_ids"`
	LastActivityTS           int64          `json:"last_activity_ts"`
	UnreadCount              int            `json:"unread_count"`
	Muted                    bool           `json:"muted"`
	// UnreadMention marks a row with an unread message that mentions the user, even when muted
	// (views.md "Hub list").
	UnreadMention  bool   `json:"unread_mention,omitempty"`
	Preview        string `json:"preview"`
	PreviewFromMe  bool   `json:"preview_from_me"`
	PreviewSender  string `json:"preview_sender,omitempty"`
	PreviewNetwork string `json:"preview_network,omitempty"`
	Pinned         bool   `json:"pinned"`
	PinPosition    int    `json:"pin_position,omitempty"`

	// SearchAliases are the titles of visible member chats used by Hub search before ranking.
	SearchAliases []string `json:"-"`

	// RecentNetworks are Networks ordered by each network's latest activity, most recent first
	// (views.md "Network branding", the avatar's network cluster).
	RecentNetworks []string `json:"recent_networks,omitempty"`
	// ReachableNetworks are the other networks a person thread's person can be reached on in the
	// profile, without a conversation there yet (views.md "Avatar badges"): an account of that
	// network in the profile knows one of the person's identities on it.
	ReachableNetworks []string `json:"reachable_networks,omitempty"`
	// PreviewCall is set when the preview item is a call (views.md "Hub list").
	PreviewCall  *CallPreview  `json:"preview_call,omitempty"`
	PreviewEvent *EventPreview `json:"preview_event,omitempty"`
	// User-curated state (views.md "Drafts", "Archive", "Reminders and snooze").
	Draft    string    `json:"draft,omitempty"`
	Archived bool      `json:"archived,omitempty"`
	Reminder *Reminder `json:"reminder,omitempty"`
	// Hidden marks a hidden person's thread with no activity since the hide; Blocked a person
	// blocked in mux (people.md "Hiding, blocking and forgetting").
	Hidden  bool `json:"hidden,omitempty"`
	Blocked bool `json:"blocked,omitempty"`
	// Scheduled counts the thread's pending send-later messages, for the row's clock mark.
	Scheduled int     `json:"scheduled,omitempty"`
	Labels    []int64 `json:"labels,omitempty"`
	// GitHubRepos are the repositories ("owner/name") of the thread's GitHub conversations.
	GitHubRepos []string `json:"github_repos,omitempty"`
	// Spaces are the Discord guilds of the thread's guild channels (chat-networks.md "Discord").
	Spaces []ThreadSpace `json:"spaces,omitempty"`
	// GitHubReason is a GitHub thread's reason label ("Review", "Mention"…), filled by the API
	// (github.md "Sync").
	GitHubReason string `json:"github_reason,omitempty"`
	// TrackingType is a tracking chat's type ("deliveries", "flights", …, "trips"), for the rail's
	// Deliveries and Travel groups (views.md "Channel rail").
	TrackingType string `json:"tracking_type,omitempty"`
}

// HubFilter narrows the hub list. Empty fields do not filter.
type HubFilter struct {
	Networks   []string `json:"networks,omitempty"`
	AccountIDs []string `json:"account_ids,omitempty"`
	Kinds      []string `json:"kinds,omitempty"`
	UnreadOnly bool     `json:"unread_only,omitempty"`
	// MutedOnly keeps only muted rows (views.md "Hub list", the Muted filter).
	MutedOnly bool `json:"muted_only,omitempty"`
	// MentionsOnly keeps only rows with an unread mention of the user (views.md "Mentions").
	MentionsOnly bool `json:"mentions_only,omitempty"`
	// HasDraft keeps only the threads with a composer draft (views.md "Drafts").
	HasDraft        bool `json:"has_draft,omitempty"`
	IncludeArchived bool `json:"include_archived,omitempty"`
	// ArchivedOnly lists only the threads the user archived (views.md "Archive").
	ArchivedOnly bool `json:"archived_only,omitempty"`
	// PastOnly lists only conversations their source archived, such as Tracking's past trips
	// (tracking.md "Past trips").
	PastOnly bool `json:"past_only,omitempty"`
	// SnoozedOnly lists only the threads with a snooze not yet due, archived or not (views.md
	// "Reminders and snooze").
	SnoozedOnly bool `json:"snoozed_only,omitempty"`
	// LabelIDs keeps the threads with any of these user labels (views.md "Labels").
	LabelIDs []int64 `json:"label_ids,omitempty"`
	// ProfileID keeps only the profile's conversations (views.md "Profiles"); empty or
	// "everything" keeps every conversation.
	ProfileID string `json:"profile_id,omitempty"`
	// Repos keeps only GitHub conversations of these repositories (github.md "Repositories"):
	// repo:<account id>/<owner>/<name>, or <name> "*" for every repository of the owner.
	Repos []string `json:"repos,omitempty"`
	// Spaces keeps only Discord guild channels of these guilds (views.md "Channel rail"):
	// space:<account id>/<guild portal id>.
	Spaces []string `json:"spaces,omitempty"`
	// TrackingTypes keeps only tracking chats of these types (tracking.TypeOf, or "trips"), for the
	// rail's Deliveries and Travel groups (views.md "Channel rail").
	TrackingTypes []string `json:"tracking_types,omitempty"`
	Limit         int      `json:"limit,omitempty"`

	// SearchTitles includes visible member chat titles for search.
	SearchTitles bool `json:"-"`
	// ThreadID keeps only that thread's conversations, for GetThread.
	ThreadID string `json:"-"`

	// Mute beyond the chats' own flag (views.md "Hub list"), filled by the API: muted accounts
	// (account settings) and the conversations and persons of muted profiles.
	MutedAccounts map[string]bool `json:"-"`
	MutedConvs    map[int64]bool  `json:"-"`
	MutedPersons  map[int64]bool  `json:"-"`
}

// IsHubList reports whether f asks for the hub list itself, narrowed or not by the rail's channel
// or the filter chips, rather than for the Archived or Snoozed lists and the rail's counts of
// them, which also use hub.threads.
func (f HubFilter) IsHubList() bool {
	return !f.ArchivedOnly && !f.SnoozedOnly && !f.IncludeArchived && !f.PastOnly
}

// ThreadSpace is a Discord guild a thread's conversation belongs to.
type ThreadSpace struct {
	AccountID string `json:"account_id"`
	ID        string `json:"id"`
	Name      string `json:"name"`
}

// SpaceKey is the hub filter key of a guild on an account.
func SpaceKey(accountID, spaceID string) string { return "space:" + accountID + "/" + spaceID }

type personInfo struct {
	name, avatar string
	self         bool
}

func (s *Store) personInfos(ctx context.Context) (map[int64]personInfo, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, display_name, avatar, is_self FROM most_person`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]personInfo{}
	for rows.Next() {
		var id int64
		var p personInfo
		if err = rows.Scan(&id, &p.name, &p.avatar, &p.self); err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, rows.Err()
}

// ThreadIDOf returns the local thread ID a conversation belongs to.
func ThreadIDOf(c *Conversation) string {
	if c.ThreadKind == "person" && c.ThreadPersonID != nil {
		return PersonThreadID(*c.ThreadPersonID)
	}
	if c.ThreadKind == "group" && c.ThreadGroupID != nil {
		return ConversationThreadID(*c.ThreadGroupID)
	}
	return ConversationThreadID(c.ID)
}

// ListThreads returns the hub in activity order, with pins first outside network filters.
func (s *Store) ListThreads(ctx context.Context, f HubFilter) ([]*Thread, error) {
	phases := newListPhases()
	// A pending message request lives in Requests, not in the hub (requests.md).
	where := []string{`c.last_activity_ts > 0`, `c.kind <> 'story_feed'`, `NOT EXISTS (SELECT 1 FROM most_request_chat rc WHERE rc.conversation_id = c.id)`,
		// A tracking chat that a trip gathers is listed as the trip (tracking.md "Trips").
		`NOT EXISTS (SELECT 1 FROM most_tracking_trip tt WHERE tt.conversation_id = c.id)`,
		// An email thread or text chat that only carries a tracking chat's sources is listed as
		// that chat (tracking.md "Folded in the hub").
		`NOT EXISTS (SELECT 1 FROM most_tracking_folded tf WHERE tf.conversation_id = c.id)`}
	var args []any
	if f.PastOnly {
		where = append(where, `c.archived = 1`)
	} else if !f.IncludeArchived {
		where = append(where, `c.archived = 0`)
	}
	if len(f.Networks) > 0 {
		where = append(where, `coalesce(a.network,ac.network,'') IN (`+placeholders(len(f.Networks))+`)`)
		for _, n := range f.Networks {
			args = append(args, n)
		}
	}
	if f.ThreadID != "" {
		cond, arg, err := threadMembership(f.ThreadID)
		if err != nil {
			return nil, err
		}
		where = append(where, cond)
		args = append(args, arg)
	}
	if len(f.AccountIDs) > 0 {
		where = append(where, `c.account_id IN (`+placeholders(len(f.AccountIDs))+`)`)
		for _, a := range f.AccountIDs {
			args = append(args, a)
		}
	}
	rows, err := s.DB.QueryContext(ctx, conversationSelect+` WHERE `+strings.Join(where, ` AND `)+` ORDER BY c.last_activity_ts DESC, c.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	var convs []*Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		convs = append(convs, c)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	phases.mark("query")
	if f.ProfileID != "" && f.ProfileID != EverythingProfile {
		// A row in a profile is built from only its conversations in that profile.
		m, err := s.LoadMembership(ctx)
		if err != nil {
			return nil, err
		}
		kept := convs[:0]
		for _, c := range convs {
			if m.In(c, f.ProfileID) {
				kept = append(kept, c)
			}
		}
		convs = kept
	}
	if len(f.Repos) > 0 {
		kept := convs[:0]
		for _, c := range convs {
			if matchesRepoFilter(c, f.Repos) {
				kept = append(kept, c)
			}
		}
		convs = kept
	}
	if len(f.Spaces) > 0 {
		kept := convs[:0]
		for _, c := range convs {
			if c.Space != "" && containsStr(f.Spaces, SpaceKey(c.AccountID, c.Space)) {
				kept = append(kept, c)
			}
		}
		convs = kept
	}
	convs, err = s.preferLiveArchiveChats(ctx, convs)
	if err != nil {
		return nil, err
	}
	phases.mark("membership")
	mentions, err := s.UnreadMentions(ctx)
	if err != nil {
		return nil, err
	}
	phases.mark("mentions")
	trackingTypes, err := s.TrackingTypesByConversation(ctx)
	if err != nil {
		return nil, err
	}
	if len(f.TrackingTypes) > 0 {
		kept := convs[:0]
		for _, c := range convs {
			if t, ok := trackingTypes[c.ID]; ok && containsStr(f.TrackingTypes, t) {
				kept = append(kept, c)
			}
		}
		convs = kept
	}
	phases.mark("tracking")
	incognito, err := s.Prefs(ctx, incognitoScope)
	if err != nil {
		return nil, err
	}
	persons, err := s.personInfos(ctx)
	if err != nil {
		return nil, err
	}
	pins, err := s.PinnedThreads(ctx)
	if err != nil {
		return nil, err
	}

	phases.mark("people_pins")
	senderPics, err := s.emailSenderPictures(ctx, 0)
	if err != nil {
		return nil, err
	}

	byID := map[string]*Thread{}
	photoConvs := map[string][]*Conversation{}
	var order []*Thread
	for _, c := range convs {
		eligible := IncognitoEligible(c)
		marked := eligible && incognito[incognitoKey(c)] == "1"
		tid := ThreadIDOf(c)
		t := byID[tid]
		if t == nil {
			// Conversations arrive newest first, so the first one is the thread's latest.
			t = &Thread{ID: tid, Kind: c.ThreadKind, ConversationID: c.ID, ConversationKind: c.Kind, ArchiveReadOnly: c.ArchiveReadOnly,
				Title: c.Title, Avatar: c.Avatar, LastActivityTS: c.LastActivityTS, Muted: true,
				Preview: c.Preview, PreviewFromMe: c.PreviewFromMe, PreviewSender: c.PreviewSender,
				PreviewNetwork: c.Network, PreviewCall: c.PreviewCall, PreviewEvent: c.PreviewEvent, Networks: []string{}, AccountIDs: []string{}, TrackingType: trackingTypes[c.ID]}
			if c.ThreadKind == "person" && c.ThreadPersonID != nil {
				pid := *c.ThreadPersonID
				t.PersonID = &pid
				if p, ok := persons[pid]; ok {
					if p.self {
						t.Title = "Me"
					} else if p.name != "" {
						t.Title = p.name
					}
					if p.avatar != "" {
						t.Avatar = p.avatar
					}
				}
			} else if c.ThreadKind == "group" && c.ThreadGroupID != nil {
				t.GroupID = *c.ThreadGroupID
			} else if c.ThreadKind == "person" {
				t.Kind = "standalone"
			}
			// An email thread that is not a person's shows its newest sender's picture (views.md
			// "Hub rows"): a newsletter's or a no-reply sender's logo, a cc'd thread's latest writer.
			if t.Avatar == "" && t.PersonID == nil && t.GroupID == 0 {
				t.Avatar = senderPics[c.ID]
			}
			if pos, ok := pins[tid]; ok {
				t.Pinned, t.PinPosition = true, pos
			}
			byID[tid] = t
			order = append(order, t)
		}
		t.ConversationIDs = append(t.ConversationIDs, c.ID)
		if eligible {
			t.IncognitoOptionIDs = append(t.IncognitoOptionIDs, c.ID)
		}
		if marked {
			t.IncognitoConversationIDs = append(t.IncognitoConversationIDs, c.ID)
		}
		usesTitleAlias := (t.PersonID != nil && c.Kind == "dm") || (t.Kind == "group" && c.Kind == "group")
		if f.SearchTitles && usesTitleAlias && !c.NeedsMessengerGroupTitle() && c.Title != "" && c.Title != t.Title && !containsStr(t.SearchAliases, c.Title) {
			t.SearchAliases = append(t.SearchAliases, c.Title)
		}
		t.UnreadCount += c.UnreadCount
		t.UnreadMention = t.UnreadMention || mentions[c.ID]
		// A thread is muted when every conversation of it is: by its own flag, its account or a profile.
		convMuted := c.Muted || f.MutedAccounts[c.AccountID] || f.MutedConvs[c.ID] ||
			(c.ThreadPersonID != nil && c.ThreadKind == "person" && f.MutedPersons[*c.ThreadPersonID])
		t.Muted = t.Muted && convMuted
		if !containsStr(t.Networks, c.Network) {
			t.Networks = append(t.Networks, c.Network)
		}
		if !containsStr(t.AccountIDs, c.AccountID) {
			t.AccountIDs = append(t.AccountIDs, c.AccountID)
		}
		if c.GitHubRepo != "" && !containsStr(t.GitHubRepos, c.GitHubRepo) {
			t.GitHubRepos = append(t.GitHubRepos, c.GitHubRepo)
		}
		if c.Space != "" && !hasSpace(t.Spaces, c.AccountID, c.Space) {
			t.Spaces = append(t.Spaces, ThreadSpace{AccountID: c.AccountID, ID: c.Space, Name: c.SpaceName})
		}
		if t.Avatar == "" && c.Avatar != "" {
			t.Avatar = c.Avatar
		}
		if t.Kind == "group" || (c.Kind == "thread" && c.Network == GitHubNetwork) {
			photoConvs[tid] = append(photoConvs[tid], c)
		}
	}
	phases.mark("sender_pictures_rows")
	if err = s.applyThreadPhotos(ctx, byID, photoConvs); err != nil {
		return nil, err
	}
	if len(photoConvs) > 0 {
		if err = s.fillMessengerThreadTitles(ctx, order, photoConvs); err != nil {
			return nil, err
		}
		if err = s.applyGroupNames(ctx, byID, f.SearchTitles); err != nil {
			return nil, err
		}
	}

	phases.mark("photos_titles")
	if err = s.decorateThreads(ctx, order); err != nil {
		return nil, err
	}
	out := make([]*Thread, 0, len(order))
	for _, t := range order {
		if t.Hidden {
			continue
		}
		if f.SnoozedOnly {
			// A snoozed chat is listed whether it is hidden until its time or came back early.
			if t.Reminder == nil || t.Reminder.DueTS == 0 || t.Reminder.FiredTS != 0 {
				continue
			}
		} else if f.ArchivedOnly && !t.Archived || !f.ArchivedOnly && !f.IncludeArchived && t.Archived {
			continue
		}
		if len(f.Kinds) > 0 && !containsStr(f.Kinds, t.Kind) {
			continue
		}
		if len(f.LabelIDs) > 0 && !hasAnyLabel(t.Labels, f.LabelIDs) {
			continue
		}
		if f.UnreadOnly && t.UnreadCount == 0 {
			continue
		}
		if f.MutedOnly && !t.Muted {
			continue
		}
		if f.MentionsOnly && !t.UnreadMention {
			continue
		}
		if f.HasDraft && t.Draft == "" {
			continue
		}
		// Conversations arrived newest first, so Networks is in recency order until sorted.
		t.RecentNetworks = append([]string(nil), t.Networks...)
		sort.Strings(t.Networks)
		out = append(out, t)
	}
	phases.mark("decorate")
	if err := s.addReachableNetworks(ctx, out, f.ProfileID); err != nil {
		return nil, err
	}
	showPins := len(f.Networks) == 0
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if showPins {
			if a.Pinned != b.Pinned {
				return a.Pinned
			}
			if a.Pinned {
				return a.PinPosition < b.PinPosition
			}
		}
		// Unmuted rows, then muted rows, each by last message time (views.md "Hub list"). A muted
		// row with an unread mention sorts with the unmuted rows.
		if aQuiet, bQuiet := a.Muted && !a.UnreadMention, b.Muted && !b.UnreadMention; aQuiet != bQuiet {
			return !aQuiet
		}
		return a.sortTS() > b.sortTS()
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	phases.mark("reachable_sort")
	if err = s.applyGroupAvatarMembers(ctx, out); err != nil {
		return nil, err
	}
	var participantThreadIDs []int64
	for _, thread := range out {
		if thread.PersonID == nil && (thread.ConversationKind == "email_thread" ||
			thread.ConversationKind == "thread" && containsStr(thread.Networks, GitHubNetwork)) {
			participantThreadIDs = append(participantThreadIDs, thread.ConversationID)
		}
	}
	phases.mark("group_avatars")
	threadMembers, err := s.ThreadAvatarMembers(ctx, participantThreadIDs, f.ProfileID)
	if err != nil {
		return nil, err
	}
	for _, thread := range out {
		if members := threadMembers[thread.ConversationID]; len(members) > 0 {
			thread.AvatarMembers = members
		}
	}
	phases.mark("thread_members")
	if err = s.applyCalendarAvatarMembers(ctx, out, f.ProfileID); err != nil {
		return nil, err
	}
	phases.mark("calendar_avatars")
	phases.report(s.SlowList, len(out))
	return out, nil
}

// GetThread returns one hub row by its local thread ID, or nil when it has no active conversation.
func (s *Store) GetThread(ctx context.Context, threadID string) (*Thread, error) {
	// Only this thread's conversations: listing every thread to find one took seconds on a large
	// library, on each chat open.
	filter := HubFilter{IncludeArchived: true, ThreadID: threadID}
	if _, _, err := ParseThreadID(threadID); err != nil {
		// Not a person or conversation thread (a trip, say): look through the whole list.
		filter.ThreadID = ""
	}
	threads, err := s.ListThreads(ctx, filter)
	if err != nil {
		return nil, err
	}
	for _, t := range threads {
		if t.ID == threadID {
			return t, nil
		}
	}
	return nil, nil
}

// TimelineEntry is one row of the person view: an item of the person thread, or a group the person
// is in, collapsed into one row at its latest activity (views.md).
type TimelineEntry struct {
	Type      string           `json:"type"` // "item", "group" or "multi_send"
	TS        int64            `json:"ts"`
	Network   string           `json:"network"`
	Item      *Item            `json:"item,omitempty"`
	Group     *Conversation    `json:"group,omitempty"`
	MultiSend *PersonMultiSend `json:"multi_send,omitempty"`
	CursorID  int64            `json:"cursor_id,omitempty"`
}

// PersonConversations lists the person thread's conversations (the person's 1:1 channels), most
// recently active first, with the time the user last sent in each.
func (s *Store) PersonConversations(ctx context.Context, personID int64) ([]*Conversation, map[int64]int64, error) {
	rows, err := s.DB.QueryContext(ctx, conversationSelect+` WHERE c.thread_kind = 'person' AND c.thread_person_id = ? ORDER BY c.last_activity_ts DESC, c.id DESC`, personID)
	if err != nil {
		return nil, nil, err
	}
	var convs []*Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			rows.Close()
			return nil, nil, err
		}
		convs = append(convs, c)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	lastSent := map[int64]int64{}
	rows, err = s.DB.QueryContext(ctx, `
		SELECT it.conversation_id, MAX(it.ts) FROM most_item it JOIN most_conversation c ON c.id = it.conversation_id
		WHERE c.thread_kind = 'person' AND c.thread_person_id = ? AND it.from_me = 1 AND it.relation_type = ''
		GROUP BY it.conversation_id`, personID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, ts int64
		if err = rows.Scan(&id, &ts); err != nil {
			return nil, nil, err
		}
		lastSent[id] = ts
	}
	return convs, lastSent, rows.Err()
}

// PersonGroups lists the group threads one of the person's identities takes part in: group chats
// they are a member of and group email threads that include them.
func (s *Store) PersonGroups(ctx context.Context, personID int64) ([]*Conversation, error) {
	rows, err := s.DB.QueryContext(ctx, conversationSelect+`
		WHERE c.thread_kind = 'group' AND c.last_activity_ts > 0 AND c.id IN (
			SELECT ci.conversation_id FROM most_conversation_identity ci
			JOIN most_person_identity pi ON pi.identity_id = ci.identity_id WHERE pi.person_id = ?
			UNION
			SELECT it.conversation_id FROM most_item it
			JOIN most_item_identity ii ON ii.item_id = it.id
			JOIN most_person_identity pi ON pi.identity_id = ii.identity_id
			JOIN most_conversation gc ON gc.id = it.conversation_id
			WHERE pi.person_id = ? AND gc.kind NOT IN ('dm', 'group'))
		ORDER BY c.last_activity_ts DESC, c.id DESC`, personID, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// PersonTimeline returns a page of the person view, oldest first: the items of the person thread,
// which holds only the person's 1:1 conversations (views.md), narrowed by q.
func (s *Store) PersonTimeline(ctx context.Context, personID int64, q TimelineQuery) ([]*TimelineEntry, error) {
	networks, err := s.accountNetworks(ctx)
	if err != nil {
		return nil, err
	}
	scope, args := archiveTimeline(`SELECT id FROM most_conversation WHERE thread_kind='person' AND thread_person_id=?`,
		[]any{personID}, q.ArchiveProfile)
	items, err := s.timelineItems(ctx, scope, args, q)
	if err != nil {
		return nil, err
	}
	out := make([]*TimelineEntry, 0, len(items))
	for _, it := range items {
		out = append(out, &TimelineEntry{Type: "item", TS: it.TS, Network: networks[it.AccountID], Item: it})
	}
	return out, nil
}

// PersonActivity returns a page of the contact profile's All activity (views.md), oldest first,
// narrowed by q: the items of the person thread, the messages the person sent in group chats, and
// the items of group email threads, events and meetings that include them. Items outside the person
// thread carry their group conversation.
func (s *Store) PersonActivity(ctx context.Context, personID int64, q TimelineQuery) ([]*TimelineEntry, error) {
	return s.personActivity(ctx, personActivityScope, []any{personID, personID, personID}, q)
}

func (s *Store) personActivity(ctx context.Context, scope string, scopeArgs []any, q TimelineQuery) ([]*TimelineEntry, error) {
	networks, err := s.accountNetworks(ctx)
	if err != nil {
		return nil, err
	}
	items, err := s.timelineItems(ctx, scope, scopeArgs, q)

	if err != nil {
		return nil, err
	}
	convs := map[int64]*Conversation{}
	out := make([]*TimelineEntry, 0, len(items))
	for _, it := range items {
		c, ok := convs[it.ConversationID]
		if !ok {
			if c, err = s.GetConversation(ctx, it.ConversationID); err != nil {
				return nil, err
			}
			convs[it.ConversationID] = c
		}
		e := &TimelineEntry{Type: "item", TS: it.TS, Network: networks[it.AccountID], Item: it}
		if c != nil && c.ThreadKind != "person" {
			e.Group = c
		}
		out = append(out, e)
	}
	return out, nil
}

// GroupConversations lists the member conversations of a group thread, most recently active first,
// with the time the user last sent in each: every member of a merged group, or the one group
// conversation when id is not merged.
func (s *Store) GroupConversations(ctx context.Context, id int64) ([]*Conversation, map[int64]int64, error) {
	rows, err := s.DB.QueryContext(ctx, conversationSelect+`
		WHERE c.id = ? OR c.thread_group_id = (SELECT thread_group_id FROM most_conversation WHERE id = ?)
		ORDER BY c.last_activity_ts DESC, c.id DESC`, id, id)
	if err != nil {
		return nil, nil, err
	}
	var convs []*Conversation
	var ids []any
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			rows.Close()
			return nil, nil, err
		}
		convs = append(convs, c)
		ids = append(ids, c.ID)
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(convs) == 0 {
		return convs, nil, err
	}
	lastSent := map[int64]int64{}
	rows, err = s.DB.QueryContext(ctx, `SELECT conversation_id, MAX(ts) FROM most_item
		WHERE from_me = 1 AND relation_type = '' AND conversation_id IN (`+placeholders(len(ids))+`) GROUP BY conversation_id`, ids...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, ts int64
		if err = rows.Scan(&id, &ts); err != nil {
			return nil, nil, err
		}
		lastSent[id] = ts
	}
	return convs, lastSent, rows.Err()
}

// GroupSuggestionRooms returns every native group room, including hidden leaves of linked groups.
// Callers can require the entire linked group to be visible before proposing a merge.
func (s *Store) GroupSuggestionRooms(ctx context.Context) ([]*Conversation, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT c.id, c.account_id, COALESCE(a.network, ''), c.native_id, c.title, c.avatar,
			c.last_activity_ts, c.archived, c.thread_group_id,
			EXISTS(SELECT 1 FROM most_request_chat r WHERE r.conversation_id = c.id)
		FROM most_conversation c LEFT JOIN most_account a ON a.id = c.account_id
		WHERE c.kind = 'group' AND c.thread_kind = 'group' ORDER BY c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Conversation
	for rows.Next() {
		c := &Conversation{Kind: "group", ThreadKind: "group"}
		if err := rows.Scan(&c.ID, &c.AccountID, &c.Network, &c.NativeID, &c.Title, &c.Avatar,
			&c.LastActivityTS, &c.Archived, &c.ThreadGroupID, &c.Request); err != nil {
			return nil, err
		}
		c.markMessengerTitle(c.Title)
		out = append(out, c)
	}
	return out, rows.Err()
}

// GroupTimeline returns a page of a group thread's timeline, oldest first, narrowed by q: the items
// of all its member conversations, interleaved by time (views.md).
func (s *Store) GroupTimeline(ctx context.Context, id int64, q TimelineQuery) ([]*TimelineEntry, error) {
	networks, err := s.accountNetworks(ctx)
	if err != nil {
		return nil, err
	}
	scope, args := archiveTimeline(`SELECT id FROM most_conversation WHERE id = ?
		OR thread_group_id = (SELECT thread_group_id FROM most_conversation WHERE id = ?)`, []any{id, id}, q.ArchiveProfile)
	items, err := s.timelineItems(ctx, scope, args, q)
	if err != nil {
		return nil, err
	}
	out := make([]*TimelineEntry, 0, len(items))
	for _, it := range items {
		out = append(out, &TimelineEntry{Type: "item", TS: it.TS, Network: networks[it.AccountID], Item: it})
	}
	return out, nil
}

func (s *Store) accountNetworks(ctx context.Context) (map[string]string, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT id, network FROM most_account UNION ALL
		SELECT 'archive-chat:'||id,network FROM most_current_archive_conversation`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, network string
		if err = rows.Scan(&id, &network); err != nil {
			return nil, err
		}
		out[id] = network
	}
	return out, rows.Err()
}

// applyThreadPhotos sets each eligible thread's chosen photo (data-model.md "Chosen photo").
func (s *Store) applyThreadPhotos(ctx context.Context, threads map[string]*Thread, convs map[string][]*Conversation) error {
	if len(convs) == 0 {
		return nil
	}
	photos, err := s.PhotoChoices(ctx)
	if err != nil || len(photos) == 0 {
		return err
	}
	for tid, cs := range convs {
		var best *PhotoPref
		for _, c := range cs {
			if pp, ok := photos["conv:"+c.NativeID]; ok && (best == nil || pp.UpdatedTS > best.UpdatedTS) {
				best = &pp
			}
		}
		if best != nil {
			t := threads[tid]
			t.Avatar = GroupAvatar(&best.Choice, cs, t.Avatar)
		}
	}
	return nil
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func hasSpace(spaces []ThreadSpace, accountID, id string) bool {
	for _, sp := range spaces {
		if sp.AccountID == accountID && sp.ID == id {
			return true
		}
	}
	return false
}

const personActivityScope = `
			it.conversation_id IN (SELECT id FROM most_conversation WHERE thread_kind = 'person' AND thread_person_id = ?)
			OR (it.sender_identity_id IN (SELECT identity_id FROM most_person_identity WHERE person_id = ?)
				AND it.conversation_id IN (SELECT id FROM most_conversation WHERE thread_kind = 'group'))
			OR (it.conversation_id IN (SELECT id FROM most_conversation WHERE thread_kind = 'group' AND kind NOT IN ('dm', 'group'))
				AND it.id IN (SELECT ii.item_id FROM most_item_identity ii
					JOIN most_person_identity pi ON pi.identity_id = ii.identity_id WHERE pi.person_id = ?))`

// PersonActivityNetworks lists the networks represented in the contact's All activity.
func (s *Store) PersonActivityNetworks(ctx context.Context, id int64) ([]string, error) {
	return s.personActivityNetworks(ctx, personActivityScope, []any{id, id, id})
}

func (s *Store) personActivityNetworks(ctx context.Context, scope string, scopeArgs []any) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT a.network FROM most_item it
		JOIN most_conversation c ON c.id = it.conversation_id
		JOIN most_account a ON a.id = it.account_id
		WHERE c.kind <> 'story_feed' AND (`+scope+`) AND `+searchableItemSQL+` AND `+EventSurfacedSQL+`
		ORDER BY a.network`, append(scopeArgs, now())...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var network string
		if err := rows.Scan(&network); err != nil {
			return nil, err
		}
		out = append(out, network)
	}
	return out, rows.Err()
}

// threadMembership is the condition on a conversation c that it belongs to threadID, the SQL form
// of ThreadIDOf(c) == threadID.
func threadMembership(threadID string) (string, int64, error) {
	kind, id, err := ParseThreadID(threadID)
	if err != nil {
		return "", 0, err
	}
	if kind == 'p' {
		return `(c.thread_kind = 'person' AND c.thread_person_id = ?)`, id, nil
	}
	return `(NOT (c.thread_kind = 'person' AND c.thread_person_id IS NOT NULL) AND
		CASE WHEN c.thread_kind = 'group' AND c.thread_group_id IS NOT NULL THEN c.thread_group_id ELSE c.id END = ?)`, id, nil
}

// addReachableNetworks fills each person thread's ReachableNetworks: the networks where an account
// in the profile knows one of the person's identities on that same network, other than by a live
// search or lookup, and where the thread has no conversation yet.
func (s *Store) addReachableNetworks(ctx context.Context, threads []*Thread, profileID string) error {
	byPerson := map[int64][]*Thread{}
	for _, t := range threads {
		if t.PersonID != nil {
			byPerson[*t.PersonID] = append(byPerson[*t.PersonID], t)
		}
	}
	if len(byPerson) == 0 {
		return nil
	}
	allowed, all, err := s.ProfileAccounts(ctx, profileID)
	if err != nil {
		return err
	}
	ids := make([]any, 0, len(byPerson))
	for id := range byPerson {
		ids = append(ids, id)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT pi.person_id, i.network, s.account_id
		FROM most_person_identity pi
		JOIN most_identity i ON i.id = pi.identity_id
		JOIN most_identity_source s ON s.identity_id = i.id AND s.origin NOT IN ('search', 'lookup')
		JOIN most_account a ON a.id = s.account_id AND a.network = i.network
		WHERE pi.person_id IN (`+placeholders(len(ids))+`)`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var person int64
		var network, account string
		if err = rows.Scan(&person, &network, &account); err != nil {
			return err
		}
		if !all && !allowed[account] {
			continue
		}
		for _, t := range byPerson[person] {
			if !containsStr(t.Networks, network) && !containsStr(t.ReachableNetworks, network) {
				t.ReachableNetworks = append(t.ReachableNetworks, network)
			}
		}
	}
	for _, ts := range byPerson {
		for _, t := range ts {
			sort.Strings(t.ReachableNetworks)
		}
	}
	return rows.Err()
}

// SlowListThreshold is how long a hub list may take before its phases are reported.
const SlowListThreshold = 500 * time.Millisecond

// listPhases times ListThreads' phases, so a slow hub list says where its time went
// (diagnostics.md "What is recorded").
type listPhases struct {
	start, last time.Time
	names       []string
	ms          []int64
}

func newListPhases() *listPhases {
	now := time.Now()
	return &listPhases{start: now, last: now}
}

func (p *listPhases) mark(name string) {
	now := time.Now()
	p.names = append(p.names, name)
	p.ms = append(p.ms, now.Sub(p.last).Milliseconds())
	p.last = now
}

// report hands the phases to fn when the whole list took SlowListThreshold or more.
func (p *listPhases) report(fn func(total time.Duration, rows int, phases []string, ms []int64), rows int) {
	if total := time.Since(p.start); fn != nil && total >= SlowListThreshold {
		fn(total, rows, p.names, p.ms)
	}
}
