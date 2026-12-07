package api

import (
	"encoding/json"
	"errors"
	"slices"
	"time"

	"most/core/logos"
	"most/core/people"
	"most/core/sources/github"
	"most/core/store"
)

// Person grouping, the hub's threads, the person view, merge management and pins (people.md,
// views.md). Store writes mark people dirty through store.Hooks; a single loop recomputes grouping
// and thread classification shortly after, then pushes hub.changed and people.changed events.

// startPeople prepares grouping at startup: it repairs identity keys from the bridges' ghosts,
// recomputes once, seeds hub pins from the networks' own pins, and starts the recompute loop.
func (c *Core) startPeople() {
	people.SetDefaultRegion(c.cfg.DefaultRegion)
	c.people = people.NewEngine(c.Store)
	if c.blobs != nil {
		c.people.AvatarIndex = people.NewAvatarIndex(c.blobs.ReadBounded)
		c.people.AvatarAvailable = c.blobs.HasLocalAvatar
	}
	c.peopleReads = people.NewEngine(c.reads)
	c.people.NearbyAlias, c.peopleReads.NearbyAlias = c.nearbyContactAlias, c.nearbyContactAlias
	c.peopleDirty = make(chan struct{}, 1)
	c.discoveryDirty = make(chan struct{}, 1)
	c.people.DiscoveryExcluded = c.discoveryHidden
	if n, err := c.people.RekeyFromGhosts(c.ctx); err != nil {
		c.log.Warn().Err(err).Msg("Failed to re-derive identity keys")
	} else if n > 0 {
		c.log.Info().Int("identities", n).Msg("Re-derived identity keys")
	}
	if n, err := c.people.KeysFromLIDMap(c.ctx); err != nil {
		c.log.Warn().Err(err).Msg("Failed to read the WhatsApp LID map")
	} else if n > 0 {
		c.log.Info().Int("identities", n).Msg("Paired WhatsApp LIDs with their phone numbers")
	}
	start := time.Now()
	if ch, err := c.people.Recompute(c.ctx); err != nil {
		c.log.Err(err).Msg("Failed to group people")
	} else {
		// The phases show where a slow start went (load, write, classify threads and groups, suggest).
		c.log.Info().Dur("took", time.Since(start)).Int("identities", ch.Identities).Dur("load", ch.Load).
			Dur("write", ch.Write).Dur("classify", ch.Classify).Dur("classify_threads", ch.Threads).Dur("classify_groups", ch.Groups).Dur("suggest", ch.Suggest).Bool("persons_changed", ch.Persons).
			Msg("Grouped people")
	}
	if _, err := c.Store.SeedPinsFromNetworks(c.ctx); err != nil {
		c.log.Warn().Err(err).Msg("Failed to seed hub pins")
	}
	// Hooks are attached after the first pass so its own writes do not queue a second one.
	c.Store.Hooks = store.Hooks{
		IdentityChanged:     func(int64) { c.markPeopleDirty() },
		ConversationChanged: func(int64) { c.markPeopleDirty() },
	}
	c.peopleWG.Add(2)
	go c.peopleLoop()
	go c.discoveryLoop()
	if c.people.AvatarIndex != nil {
		c.peopleWG.Add(1)
		go c.avatarSuggestionLoop()
	}
}

func (c *Core) markPeopleDirty() {
	select {
	case c.peopleDirty <- struct{}{}:
	default:
	}
}

// peopleLoop recomputes after writes settle: 400 ms after the last change, at most every 3 s while
// history keeps syncing.
func (c *Core) peopleLoop() {
	defer c.peopleWG.Done()
	const quiet, maxWait = 400 * time.Millisecond, 3 * time.Second
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.peopleDirty:
		}
		first := time.Now()
		timer := time.NewTimer(quiet)
	settle:
		for {
			select {
			case <-c.ctx.Done():
				timer.Stop()
				return
			case <-c.peopleDirty:
				if time.Since(first) < maxWait {
					timer.Reset(quiet)
				}
			case <-timer.C:
				break settle
			}
		}
		// LID pairings arrive over time; their phone keys let a LID and its phone JID auto-merge.
		if _, err := c.people.KeysFromLIDMap(c.ctx); err != nil && c.ctx.Err() == nil {
			c.log.Warn().Err(err).Msg("Failed to read the WhatsApp LID map")
		}
		steamRosterChanged := c.steamRosterDirty.Swap(false)
		change, err := c.people.Recompute(c.ctx)
		if err != nil {
			if steamRosterChanged {
				c.steamRosterDirty.Store(true)
			}
			if c.ctx.Err() == nil {
				c.log.Err(err).Msg("Failed to regroup people")
			}
			continue
		}
		c.publishPeopleChange(change)
		if steamRosterChanged {
			c.publish(map[string]any{"type": "directory.changed"})
			if c.graph != nil {
				c.graph.MainChanged()
				c.graphChanged()
			}
		}
	}
}

func (c *Core) publishPeopleChange(change *people.Change) {
	c.markDiscoveryDirty()
	if change.Empty() {
		return
	}
	// New or regrouped people, and changed group members, change Graph's people, edges and places.
	if c.graph != nil && (change.Persons || len(change.Avatars) > 0 || len(change.Conversations) > 0) {
		c.graph.MainChanged()
		c.graphPeopleChanged()
	}
	if len(change.Avatars) > 0 {
		c.publish(map[string]any{"type": "person.avatars_changed", "person_ids": change.Avatars})
	}
	if change.Persons || len(change.Conversations) > 0 || change.Activities {
		c.publish(map[string]any{"type": "hub.changed"})
	}
	if change.Persons || len(change.Conversations) > 0 {
		// A sender's picture or a thread's kind may have changed (views.md "Hub rows").
		c.kickEmailMosaics()
	}
	if change.Persons || change.SuggestionsChanged {
		c.publishPeopleSuggestions(c.discoveryHidden(c.ctx))
	}
}

// Open Graph and Map screens refresh once people changes settle: graphSettleQuiet after the last
// change, and at least every graphSettleMax while a long first sync keeps changing them (graph.md
// "Map loading").
var graphSettleQuiet, graphSettleMax = 15 * time.Second, time.Minute

func (c *Core) graphPeopleChanged() {
	c.graphSettleMu.Lock()
	defer c.graphSettleMu.Unlock()
	now := time.Now()
	if c.graphSettleFirst.IsZero() {
		c.graphSettleFirst = now
	}
	delay := min(graphSettleQuiet, max(c.graphSettleFirst.Add(graphSettleMax).Sub(now), 0))
	if c.graphSettleTimer == nil {
		c.graphSettleTimer = time.AfterFunc(delay, c.graphPeopleSettled)
	} else {
		c.graphSettleTimer.Reset(delay)
	}
}

func (c *Core) graphPeopleSettled() {
	c.graphSettleMu.Lock()
	c.graphSettleFirst = time.Time{}
	c.graphSettleMu.Unlock()
	if c.ctx.Err() != nil || c.graph == nil {
		return
	}
	c.graphChanged()
}

// selfChanged publishes a change to the user's own identities: Graph's cached people are stale too.
func (c *Core) selfChanged(change *people.Change) {
	if c.graph != nil {
		c.graph.MainChanged()
	}
	c.publishPeopleChange(change)
	c.publishPeopleSuggestions(c.discoveryHidden(c.ctx))
}

func (c *Core) publishHubChanged() {
	c.publish(map[string]any{"type": "hub.changed"})
}

// threadParams names a thread by its local thread ID, or by a conversation (whose thread it is).
type threadParams struct {
	ThreadID       string `json:"thread_id"`
	ConversationID int64  `json:"conversation_id"`
}

func (c *Core) resolveThread(p threadParams) (string, error) {
	if p.ThreadID != "" {
		_, _, err := store.ParseThreadID(p.ThreadID)
		return p.ThreadID, err
	}
	if p.ConversationID == 0 {
		return "", errors.New("thread_id or conversation_id is required")
	}
	conv, err := c.reads.GetConversation(c.ctx, p.ConversationID)
	if err != nil {
		return "", err
	} else if conv == nil {
		return "", errors.New("no such conversation")
	}
	return store.ThreadIDOf(conv), nil
}

type threadInfo struct {
	ThreadID string `json:"thread_id"`
	Kind     string `json:"kind"`
	PersonID *int64 `json:"person_id,omitempty"`
	Pinned   bool   `json:"pinned"`
}

func (c *Core) threadInfo(threadID string) (*threadInfo, error) {
	kind, id, err := store.ParseThreadID(threadID)
	if err != nil {
		return nil, err
	}
	info := &threadInfo{ThreadID: threadID, Kind: "group"}
	if kind == 'p' {
		info.Kind, info.PersonID = "person", &id
	} else if conv, err := c.Store.GetConversation(c.ctx, id); err != nil {
		return nil, err
	} else if conv != nil {
		info.Kind = conv.ThreadKind
		if info.Kind == "person" {
			info.Kind = "standalone"
		}
	}
	pins, err := c.Store.PinnedThreads(c.ctx)
	if err != nil {
		return nil, err
	}
	_, info.Pinned = pins[threadID]
	return info, nil
}

// fillGitHubReasons sets each GitHub hub row's reason label (views.md "Hub list", github.md "Sync").
// A row whose account is not running has none.
func (c *Core) fillGitHubReasons(threads []*store.Thread) {
	for _, t := range threads {
		if t.Kind != "standalone" || len(t.Networks) != 1 || t.Networks[0] != store.GitHubNetwork {
			continue
		}
		conv, err := c.Store.GetConversation(c.ctx, t.ConversationID)
		if err != nil || conv == nil {
			continue
		}
		t.GitHubReason = c.githubReason(conv)
	}
}

// logFirstHub logs, once per core start, how long after the start the hub list itself (not a
// count or picker built on hub.threads) was first answered and
// how long that answer took, so start-up speed can be read from the log. Counts only.
func (c *Core) logFirstHub(start time.Time, rows int) {
	if !c.firstHub.CompareAndSwap(false, true) {
		return
	}
	c.mu.Lock()
	ready := c.ready
	c.mu.Unlock()
	c.log.Info().Int("rows", rows).Dur("took", time.Since(start)).Dur("since_start", time.Since(c.startedAt)).
		Bool("networks_started", ready).Msg("Answered the first hub list")
}

// fillHubMutes adds the mutes beyond a chat's own flag to a hub filter (views.md "Hub list"):
// accounts muted in their settings, and the conversations and persons of muted profiles.
func (c *Core) fillHubMutes(f *store.HubFilter) error {
	ctx, st := c.ctx, c.reads
	accounts, err := st.ListAccounts(ctx)
	if err != nil {
		return err
	}
	f.MutedAccounts = map[string]bool{}
	f.MutedConvs, f.MutedPersons = map[int64]bool{}, map[int64]bool{}
	for _, a := range accounts {
		if accountPrefsIn(ctx, st, a.ID).Muted {
			f.MutedAccounts[a.ID] = true
		}
		if a.Network == github.Network {
			muted, err := github.TeamMutedConversations(ctx, st, a)
			if err != nil {
				c.log.Warn().Err(err).Msg("Could not read GitHub team mutes")
				continue
			}
			for id := range muted {
				f.MutedConvs[id] = true
			}
		}
	}
	profiles, err := st.ListProfiles(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	for _, p := range profiles {
		// A profile is muted while its notifications are Off or a mute (timed, or until turned on) holds.
		muted := p.Notify == "off" || p.MutedUntil < 0 || p.MutedUntil > now
		if p.Builtin() || !muted {
			continue
		}
		convs, persons, err := st.ProfileScope(ctx, p.ID)
		if err != nil {
			return err
		}
		for id := range convs {
			f.MutedConvs[id] = true
		}
		for id := range persons {
			f.MutedPersons[id] = true
		}
	}
	return nil
}

// personView is person.get's answer: the person with their 1:1 channels, plus the networks a 1:1
// could be started on (views.md "Reply channel").
type personView struct {
	*people.PersonDetail
	NewChats []*NewChatOption `json:"new_chats"`
	// DefaultChannel is the person's default send channel, when set and still there (views.md).
	DefaultChannel        *store.DefaultChannel `json:"default_channel,omitempty"`
	DefaultRoutes         []personDefaultRoute  `json:"default_routes,omitempty"`
	UnlinkableIdentityIDs []int64               `json:"unlinkable_identity_ids,omitempty"`
	// Photo is the chosen photo, absent for Automatic (views.md "Choose photo").
	Photo *store.PhotoChoice `json:"photo,omitempty"`
	// LogoVerified is true when the picture is a BIMI logo from a Verified Mark Certificate
	// (views.md "Contact profile").
	LogoVerified bool `json:"logo_verified,omitempty"`
}

// photoParams names a chosen photo: an identity's (person) or a conversation's (group) picture, a
// local image file to keep as the user's own photo, or Automatic when all are empty.
type photoParams struct {
	PersonID       int64  `json:"person_id"`
	ConversationID int64  `json:"conversation_id"`
	Identity       string `json:"identity"`
	Conversation   string `json:"conversation"`
	// Path is the app's cropped image; the core copies it into the blob store.
	Path string `json:"path"`
	// Logo pins a person's sender logo or initials: "bimi", "favicon" or "initials".
	Logo string `json:"logo"`
}

// photoChoice turns photo params into a choice, storing an own photo as a local blob (never uploaded).
func (c *Core) photoChoice(p photoParams) (*store.PhotoChoice, error) {
	switch {
	case p.Path != "":
		hash, err := c.copyIntoBlobs(p.Path)
		if err != nil {
			return nil, err
		}
		return &store.PhotoChoice{Blob: string(c.blobs.URI(hash))}, nil
	case p.Identity != "":
		return &store.PhotoChoice{Identity: p.Identity}, nil
	case p.Conversation != "":
		return &store.PhotoChoice{Conversation: p.Conversation}, nil
	case p.Logo != "":
		switch p.Logo {
		case logos.PinBIMI, logos.PinFavicon, logos.PinInitials:
			return &store.PhotoChoice{Logo: p.Logo}, nil
		}
		return nil, errors.New("unknown logo choice")
	}
	return nil, nil
}

type mergeParams struct {
	ProfileID    string  `json:"profile_id"`
	SuggestionID string  `json:"suggestion_id"`
	PersonID     int64   `json:"person_id"`
	PersonIDs    []int64 `json:"person_ids"`
	IdentityIDs  []int64 `json:"identity_ids"`
	Name         string  `json:"name"`
	// RestIDs are a suggestion card's members the user left unticked (people.cluster_merge).
	RestIDs []int64 `json:"rest_ids"`
}

// handlePeople answers the people, person, hub-thread and pin methods; ok is false for any other.
func (c *Core) handlePeople(method string, params json.RawMessage) (result any, ok bool, err error) {
	ctx := c.ctx
	ok = true
	switch method {
	case "people.compare":
		p, err := parse[comparePeopleParams](params)
		if err != nil {
			return nil, ok, err
		}
		out, err := c.comparePeople(ctx, p)
		return out, ok, err
	case "people.compare_photos":
		p, err := parse[comparePhotosParams](params)
		if err != nil {
			return nil, ok, err
		}
		out, err := c.comparePhotos(ctx, p)
		return out, ok, err
	case "people.compare_candidates":
		p, err := parse[compareCandidateParams](params)
		if err != nil {
			return nil, ok, err
		}
		out, err := c.compareCandidates(ctx, p)
		return out, ok, err
	case "person.details", "person.detail_save", "person.detail_remove", "person.detail_website_icon", "person.detail_email":
		details, err := c.handleContactDetails(method, params)
		return details, ok, err
	case "hub.threads":
		f, err := parse[store.HubFilter](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.fillHubMutes(&f); err != nil {
			return nil, ok, err
		}
		// The hub reads from the read pool, so it is answered while bridges start and catch up
		// (architecture.md "The UI's reads").
		start := time.Now()
		threads, err := c.reads.ListThreads(ctx, f)
		if err == nil {
			c.fillGitHubReasons(threads)
			if f.IsHubList() {
				c.logFirstHub(start, len(threads))
			}
			threads = c.withMCPClientThreads(ctx, f, threads)
		}
		return threads, ok, err

	case "thread.get":
		p, err := parse[threadParams](params)
		if err != nil {
			return nil, ok, err
		}
		tid, err := c.resolveThread(p)
		if err != nil {
			return nil, ok, err
		}
		info, err := c.threadInfo(tid)
		return info, ok, err

	case "hub.pin", "hub.unpin":
		p, err := parse[threadParams](params)
		if err != nil {
			return nil, ok, err
		}
		tid, err := c.resolveThread(p)
		if err != nil {
			return nil, ok, err
		}
		if method == "hub.pin" {
			err = c.Store.PinThread(ctx, tid)
		} else {
			err = c.Store.UnpinThread(ctx, tid)
		}
		if err != nil {
			return nil, ok, err
		}
		c.publishHubChanged()
		info, err := c.threadInfo(tid)
		return info, ok, err

	case "hub.reorder_pins":
		p, err := parse[struct {
			ThreadIDs []string `json:"thread_ids"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.Store.ReorderPins(ctx, p.ThreadIDs); err != nil {
			return nil, ok, err
		}
		c.publishHubChanged()
		return nil, ok, nil

	case "person.profile_about":
		p, err := parse[struct {
			PersonID       int64  `json:"person_id"`
			ConversationID int64  `json:"conversation_id"`
			ProfileID      string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		about, err := c.profileAbout(ctx, p.PersonID, p.ConversationID, p.ProfileID)
		return about, ok, err

	case "person.profile_about.refresh":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		about, err := c.refreshProfileAbout(ctx, p.ConversationID)
		return about, ok, err

	case "person.linkedin_open":
		p, err := parse[struct {
			PersonID  int64  `json:"person_id"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		return c.openLinkedInProfile(ctx, p.PersonID, p.ProfileID), ok, nil

	case "person.get":
		p, err := parse[struct {
			mergeParams
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		owner, err := c.reads.ArchivePersonScope(ctx, p.PersonID)
		if err != nil {
			return nil, ok, err
		}
		if owner != "" && !c.archiveProfileAllows(ctx, p.ProfileID, owner) {
			return nil, ok, errors.New("no such person")
		}
		d, err := c.people.Person(ctx, p.PersonID)
		if err != nil {
			return nil, ok, err
		} else if d == nil {
			return nil, ok, errors.New("no such person")
		}
		def, routes, err := c.scopedPersonDefault(ctx, d, p.ProfileID)
		if err != nil {
			return nil, ok, err
		}
		photo, err := c.Store.PersonPhoto(ctx, d.ID)
		if err != nil {
			return nil, ok, err
		}
		verified, err := c.Store.LogoVerifiedByBlob(ctx, d.Avatar)
		if err != nil {
			return nil, ok, err
		}
		if p.ProfileID != "" && p.ProfileID != store.EverythingProfile {
			convs, _, err := c.reads.ProfileScope(ctx, p.ProfileID)
			if err != nil {
				return nil, ok, err
			}
			d.Channels = slices.DeleteFunc(d.Channels, func(ch *people.Channel) bool { return !convs[ch.ID] })
		}
		if d.IsSelf {
			d.Channels = slices.DeleteFunc(d.Channels, func(ch *people.Channel) bool { return ch.Request })
		}
		unlinkable, err := c.profileUnlinkable(ctx, d, p.ProfileID, routes)
		if err != nil {
			return nil, ok, err
		}
		go c.readPersonPublicHandles(d)
		return &personView{PersonDetail: d, NewChats: c.scopedNewChatOptions(ctx, d, p.ProfileID), DefaultChannel: def, DefaultRoutes: routes, UnlinkableIdentityIDs: unlinkable, Photo: photo, LogoVerified: verified}, ok, nil

	case "person.set_photo":
		p, err := parse[photoParams](params)
		if err != nil {
			return nil, ok, err
		}
		ch, err := c.photoChoice(p)
		if err != nil {
			return nil, ok, err
		}
		if err = c.Store.SetPersonPhoto(ctx, p.PersonID, ch); err != nil {
			return nil, ok, err
		}
		// The engine applies the choice to the person's picture (people.md "Person name and picture").
		change, err := c.people.Recompute(ctx)
		if err != nil {
			return nil, ok, err
		}
		c.publishPeopleChange(change)
		return nil, ok, nil

	case "person.set_default_channel":
		p, err := parse[struct {
			PersonID  int64  `json:"person_id"`
			ProfileID string `json:"profile_id"`
			store.DefaultChannel
		}](params)
		if err != nil {
			return nil, ok, err
		}
		var ch *store.DefaultChannel
		if p.ConversationID != 0 || p.Address != "" {
			if p.Address != "" && p.AccountID == "" {
				return nil, ok, errors.New("choose the exact sending email account")
			}
			person, err := c.people.Person(ctx, p.PersonID)
			if err != nil {
				return nil, ok, err
			}
			routes, err := c.personDefaultRoutes(ctx, person, p.ProfileID)
			if err != nil {
				return nil, ok, err
			}
			ch = selectPersonDefault(&p.DefaultChannel, routes)
			if ch == nil {
				return nil, ok, errors.New("choose an exact eligible destination in this profile")
			}
		}
		if ch == nil && p.ProfileID != "" {
			person, err := c.people.Person(ctx, p.PersonID)
			if err != nil {
				return nil, ok, err
			}
			if person == nil {
				return nil, ok, errors.New("no such person")
			}
			current, _, err := c.scopedPersonDefault(ctx, person, p.ProfileID)
			if err != nil {
				return nil, ok, err
			}
			if current == nil {
				return nil, ok, errors.New("no exact default is available in this profile")
			}
		}
		return nil, ok, c.Store.SetPersonDefaultChannel(ctx, p.PersonID, ch)

	case "person.multi_send_failures":
		res, err := c.personMultiSendFailures()
		return res, ok, err

	case "person.multi_send_send", "person.multi_send_routes", "person.multi_send_preview", "person.multi_send_confirm",
		"person.multi_send_retry", "person.multi_send_discard", "person.multi_send_locate",
		"person.multi_send_recheck", "person.multi_send_cancel":
		res, err := c.handlePersonMultiSend(method, params)
		return res, ok, err

	case "person.voice_clips":
		// The Voice clone page's clips (talk-mode.md "The Voice clone page"); in-app only.
		p, err := parse[struct {
			PersonID int64 `json:"person_id"`
			Own      bool  `json:"own"`
			Limit    int   `json:"limit"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		clips, err := c.Store.PersonVoiceClips(ctx, p.PersonID, p.Own, p.Limit)
		return clips, ok, err

	case "person.activity_networks":
		p, err := parse[struct {
			mergeParams
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		networks, err := c.reads.ScopedPersonActivityNetworks(ctx, p.PersonID, p.ProfileID)
		return networks, ok, err

	case "person.timeline", "person.activity":
		// Networks, accounts and a full-text query narrow the page (views.md "Search in conversation").
		p, err := parse[struct {
			PersonID    int64  `json:"person_id"`
			ProfileID   string `json:"profile_id"`
			AfterCursor *int64 `json:"after_id"`
			store.TimelineQuery
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if p.AfterCursor != nil {
			p.AfterID, p.AfterIDSet = *p.AfterCursor, true
		}
		p.ArchiveProfile = c.archiveReadProfile(ctx, p.ProfileID)
		var entries []*store.TimelineEntry
		if method == "person.timeline" && p.ProfileID != "" {
			entries, err = c.reads.ScopedPersonTimeline(ctx, p.PersonID, p.ProfileID, p.TimelineQuery)
		} else if method == "person.timeline" {
			entries, err = c.Store.PersonTimeline(ctx, p.PersonID, p.TimelineQuery)
		} else {
			entries, err = c.Store.ScopedPersonActivity(ctx, p.PersonID, p.ProfileID, p.TimelineQuery)
		}
		return entries, ok, err

	case "person.groups":
		p, err := parse[struct {
			mergeParams
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		groups, err := c.Store.ScopedPersonGroups(ctx, p.PersonID, p.ProfileID)
		if groups == nil && err == nil {
			groups = []*store.Conversation{}
		}
		return groups, ok, err

	case "person.sender_avatars":
		p, err := parse[struct {
			IdentityIDs []int64 `json:"identity_ids"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		avatars, err := c.reads.SenderAvatars(ctx, p.IdentityIDs)
		return avatars, ok, err

	case "person.of_identity":
		p, err := parse[struct {
			IdentityID int64 `json:"identity_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		var person int64
		err = c.Store.DB.QueryRowContext(ctx, `SELECT person_id FROM most_person_identity WHERE identity_id = ? ORDER BY person_id LIMIT 1`, p.IdentityID).Scan(&person)
		if err != nil {
			return nil, ok, errors.New("no person for this identity")
		}
		return map[string]any{"person_id": person}, ok, nil

	case "chat.capabilities":
		return c.allChatCaps(), ok, nil

	case "chat.group_options":
		p, err := parse[groupSelection](params)
		if err != nil {
			return nil, ok, err
		}
		opts, err := c.groupOptions(p)
		return opts, ok, err

	case "chat.open_group_match":
		p, err := parse[openGroupMatchRequest](params)
		if err != nil {
			return nil, ok, err
		}
		target, err := c.openExistingGroupMatch(p)
		return target, ok, err

	case "chat.add_phone_recipient":
		p, err := parse[struct {
			Phone     string `json:"phone"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		person, err := c.addChatPhoneRecipient(p.ProfileID, p.Phone)
		return person, ok, err

	case "chat.direct_open":
		p, err := parse[directChatRequest](params)
		if err != nil {
			return nil, ok, err
		}
		target, err := c.openDirectChat(ctx, p)
		return target, ok, err

	case "chat.start_address":
		p, err := parse[startAddressChatRequest](params)
		if err != nil {
			return nil, ok, err
		}
		conv, err := c.startPersonAddressChat(ctx, p)
		return conv, ok, err

	case "chat.start":
		p, err := parse[struct {
			IdentityID int64  `json:"identity_id"`
			AccountID  string `json:"account_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		conv, err := c.startChat(p.IdentityID, p.AccountID)
		return conv, ok, err

	case "chat.create_group":
		p, err := parse[struct {
			Network          string           `json:"network"`
			AccountID        string           `json:"account_id"`
			Name             string           `json:"name"`
			IdentityIDs      []int64          `json:"identity_ids"`
			Participants     []string         `json:"participants"`
			RecipientChoices map[int64]string `json:"recipient_choices"`
			groupSelection
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if p.PersonIDs != nil || p.GroupIDs != nil || len(p.Participants) != 0 || len(p.RecipientChoices) != 0 {
			p.Name, p.IdentityIDs, err = c.reviewGroupCreation(p.groupSelection, p.Network, p.AccountID, p.Name, p.IdentityIDs, p.Participants, p.RecipientChoices)
			if err != nil {
				return nil, ok, err
			}
		}
		conv, err := c.createGroup(p.Network, p.AccountID, p.Name, p.IdentityIDs, p.Participants)
		return conv, ok, err

	case "people.search":
		p, err := parse[struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
			// Contacts leaves out Marketplace buyers and sellers (views.md "New conversation").
			Contacts bool `json:"contacts"`
			// ForMerge considers only local identities with evidence beyond a cached search or lookup.
			ForMerge bool `json:"for_merge"`
			// NewChat also offers local contacts and saved directory identities in the profile.
			NewChat   bool   `json:"new_chat"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		scoped := p.ProfileID != "" && p.ProfileID != store.EverythingProfile
		var persons map[int64]bool
		var accounts map[string]bool
		if scoped {
			_, persons, err = c.Store.ProfileScope(ctx, p.ProfileID)
			if err != nil {
				return nil, ok, err
			}
			if p.NewChat {
				accounts, _, err = c.reads.ProfileAccounts(ctx, p.ProfileID)
				if err != nil {
					return nil, ok, err
				}
				if p.ProfileID != store.GlobalProfile {
					profile, err := c.reads.GetProfile(ctx, p.ProfileID)
					if err != nil {
						return nil, ok, err
					}
					if profile == nil {
						return []*people.PersonSummary{}, ok, nil
					}
				}
			}
		}
		var eligible func(*people.PersonSummary) (bool, error)
		if scoped || p.Contacts {
			eligible = func(ps *people.PersonSummary) (bool, error) {
				if p.Contacts && (ps.IsSelf || c.people.IsMarketplaceOnly(ps)) {
					return false, nil
				}
				if !scoped || persons[ps.ID] {
					return true, nil
				}
				if !p.NewChat {
					return false, nil
				}
				if visibleDirectPerson(ps, persons, accounts) {
					return true, nil
				}
				phones, err := c.chatPhoneRecipients(ctx, p.ProfileID, ps)
				return len(phones) != 0, err
			}
		}
		if p.Contacts || p.ForMerge || p.NewChat {
			ctx = nearbyProfile(ctx, p.ProfileID)
		}
		res, err := c.people.SearchFiltered(ctx, p.Query, p.Limit, p.ForMerge, eligible)
		if res == nil && err == nil {
			res = []*people.PersonSummary{}
		}
		return res, ok, err

	case "people.discovery", "people.discovery_set":
		p, err := parse[struct {
			PersonID   int64 `json:"person_id"`
			AlwaysShow bool  `json:"always_show"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if method == "people.discovery_set" {
			if err := c.Store.SetDiscoveryPreference(ctx, p.PersonID, p.AlwaysShow); err != nil {
				return nil, ok, err
			}
			c.markDiscoveryDirty()
		}
		pref, err := c.reads.DiscoveryPreference(ctx, p.PersonID)
		return pref, ok, err

	case "people.recalculate_suggestions":
		p, err := parse[struct {
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.recalculateSuggestions(p.ProfileID); err != nil {
			return nil, ok, err
		}
		return map[string]bool{"ok": true}, ok, nil

	case "people.suggestion_settings":
		settings, err := c.Store.SuggestionSettings(ctx)
		return settings, ok, err

	case "people.set_suggestion_settings":
		settings, err := c.setSuggestionSettings(params)
		return settings, ok, err

	case "people.suggestions":
		p, err := parse[struct {
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.people.SuggestionViews(nearbyProfile(ctx, p.ProfileID), c.discoveryHidden(ctx))
		return res, ok, err

	case "people.dismissed_suggestions":
		p, err := parse[struct {
			ProfileID string `json:"profile_id"`
			Offset    int    `json:"offset"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.dismissedSuggestions(ctx, p.ProfileID, p.Offset)
		return res, ok, err

	case "people.clusters":
		p, err := parse[struct {
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.people.ClusterViews(nearbyProfile(ctx, p.ProfileID), c.discoveryHidden(ctx))
		return res, ok, err

	case "people.merge_dismissed_groups":
		p, err := parse[struct {
			ID              string  `json:"id"`
			ProfileID       string  `json:"profile_id"`
			ConversationIDs []int64 `json:"conversation_ids"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		return nil, ok, c.mergeDismissedGroups(ctx, p.ID, p.ProfileID, p.ConversationIDs)

	case "people.cluster_merge":
		p, err := parse[mergeParams](params)
		if err != nil {
			return nil, ok, err
		}
		ctx = nearbyProfile(ctx, p.ProfileID)
		if err := c.people.CheckNearbyCluster(ctx, p.PersonIDs, c.discoveryHidden(ctx)); err != nil {
			return nil, ok, err
		}
		person, change, undo, err := c.people.MergeClusterOps(ctx, p.PersonIDs, p.RestIDs)
		if err != nil {
			return nil, ok, err
		}
		c.publishPeopleChange(change)
		// The ops it wrote: people.undo_ops removes them (views.md "Merge suggestions page").
		return map[string]any{"person_id": person, "undo": undo}, ok, nil

	case "people.cluster_dismiss":
		p, err := parse[mergeParams](params)
		if err != nil {
			return nil, ok, err
		}
		change, undo, err := c.people.DismissClusterOps(ctx, p.PersonIDs)
		if err != nil {
			return nil, ok, err
		}
		c.publishPeopleChange(change)
		return map[string]any{"undo": undo}, ok, nil

	case "people.undo_ops":
		p, err := parse[struct {
			Undo []string `json:"undo"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		change, err := c.people.UndoOps(ctx, p.Undo)
		if err != nil {
			return nil, ok, err
		}
		c.publishPeopleChange(change)
		return nil, ok, nil

	case "people.merge", "people.accept":
		p, err := parse[mergeParams](params)
		if err != nil {
			return nil, ok, err
		}
		var person int64
		var change *people.Change
		if method == "people.accept" {
			person, change, err = c.people.Accept(nearbyProfile(ctx, p.ProfileID), p.SuggestionID, p.PersonIDs, p.IdentityIDs)
		} else {
			person, change, err = c.people.Merge(ctx, p.PersonIDs, p.IdentityIDs)
		}
		if err != nil {
			return nil, ok, err
		}
		c.publishPeopleChange(change)
		return map[string]any{"person_id": person}, ok, nil

	case "person.unlink_identities":
		p, err := parse[struct {
			mergeParams
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		person, err := c.people.Person(ctx, p.PersonID)
		if err != nil {
			return nil, ok, err
		}
		if person == nil || p.ProfileID == "" {
			return nil, ok, errors.New("this identity cannot be unlinked")
		}
		routes, err := c.personDefaultRoutes(ctx, person, p.ProfileID)
		if err != nil {
			return nil, ok, err
		}
		unlinkable, err := c.profileUnlinkable(ctx, person, p.ProfileID, routes)
		if err != nil {
			return nil, ok, err
		}
		if !exactProfileUnlink(p.IdentityIDs, unlinkable, len(person.Identities), routes) {
			return nil, ok, errors.New("this identity cannot be unlinked")
		}
		_, change, err := c.people.Split(ctx, p.PersonID, p.IdentityIDs)
		if err == nil {
			c.publishPeopleChange(change)
		}
		return nil, ok, err

	case "people.split":
		p, err := parse[mergeParams](params)
		if err != nil {
			return nil, ok, err
		}
		person, change, err := c.people.Split(ctx, p.PersonID, p.IdentityIDs)
		if err != nil {
			return nil, ok, err
		}
		c.publishPeopleChange(change)
		return map[string]any{"person_id": person}, ok, nil

	case "person.set_name":
		p, err := parse[struct {
			PersonID   int64  `json:"person_id"`
			IdentityID int64  `json:"identity_id"`
			Name       string `json:"name"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		change, err := c.people.SetPersonName(ctx, p.PersonID, p.Name, p.IdentityID)
		if err == nil {
			c.publishPeopleChange(change)
		}
		return nil, ok, err

	case "people.rename", "people.dismiss":
		p, err := parse[mergeParams](params)
		if err != nil {
			return nil, ok, err
		}
		var change *people.Change
		if method == "people.rename" {
			change, err = c.people.Rename(ctx, p.PersonID, p.Name)
		} else {
			change, err = c.people.Dismiss(ctx, p.SuggestionID)
		}
		if err != nil {
			return nil, ok, err
		}
		c.publishPeopleChange(change)
		return nil, ok, nil

	case "people.self_mark", "people.self_unmark":
		// people.md "Marking yourself": This is me (a person), This address is mine (an identity),
		// and Remove in My addresses.
		p, err := parse[mergeParams](params)
		if err != nil {
			return nil, ok, err
		}
		var change *people.Change
		if method == "people.self_mark" {
			var persons []int64
			if p.PersonID != 0 {
				persons = append(persons, p.PersonID)
			}
			change, err = c.people.MarkSelf(ctx, append(persons, p.PersonIDs...), p.IdentityIDs)
		} else {
			change, err = c.people.UnmarkSelf(ctx, p.IdentityIDs)
		}
		if err != nil {
			return nil, ok, err
		}
		c.selfChanged(change)
		return nil, ok, nil

	case "people.self_candidate":
		// An "Is this you?" answer: state "mine" (This is me) or "not_mine" (Not me).
		p, err := parse[struct {
			Network  string `json:"network"`
			NativeID string `json:"native_id"`
			State    string `json:"state"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		change, err := c.people.MarkSelfRef(ctx, people.Ref{Network: p.Network, NativeID: p.NativeID}, p.State)
		if err != nil {
			return nil, ok, err
		}
		c.selfChanged(change)
		return nil, ok, nil

	case "people.me":
		ids, err := c.reads.SelfPersonIDs(ctx)
		if err != nil {
			return nil, ok, err
		}
		var id *int64
		if len(ids) > 0 {
			id = &ids[0]
		}
		return map[string]*int64{"person_id": id}, ok, nil

	case "people.self_addresses":
		mine, err := c.people.SelfAddresses(ctx)
		if err != nil {
			return nil, ok, err
		}
		cands, err := c.people.SelfCandidates(ctx)
		if err != nil {
			return nil, ok, err
		}
		return map[string]any{"addresses": mine, "candidates": cands}, ok, nil

	case "people.ops":
		ops, err := c.people.Ops(ctx)
		if ops == nil && err == nil {
			ops = []people.Op{}
		}
		return ops, ok, err
	}
	return nil, false, nil
}
