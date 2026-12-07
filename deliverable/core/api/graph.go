package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"most/core/graph"
	"most/core/store"
)

// circleGroupRoute uses the actual source conversation as the route anchor. The merged
// destination can display all its conversations, so a scoped route requires all of them.
func (c *Core) circleGroupRoute(ctx context.Context, id int64, title string, membership *store.Membership) *graph.CircleGroupRoute {
	convs, _, err := c.Store.GroupConversations(ctx, id)
	if err != nil {
		return nil
	}
	return circleGroupRouteOf(convs, id, title, membership.Of)
}

func circleGroupRouteOf(convs []*store.Conversation, id int64, title string, profilesOf func(*store.Conversation) []string) *graph.CircleGroupRoute {
	var source *store.Conversation
	for _, conv := range convs {
		if conv.Kind != "group" {
			return nil
		}
		if conv.ID == id {
			source = conv
		}
	}
	if source == nil || source.Archived || source.Title != title {
		return nil
	}
	profiles := []string{}
	for _, profile := range profilesOf(source) {
		all := true
		for _, conv := range convs {
			if !slices.Contains(profilesOf(conv), profile) {
				all = false
				break
			}
		}
		if all {
			profiles = append(profiles, profile)
		}
	}
	return &graph.CircleGroupRoute{Merged: source.ThreadGroupID != nil, Profiles: profiles}
}

// Graph (graph.md): the optional layer of facts about people and the Today feed. The API only asks
// Graph for things when the UI does, and hands it the extra card fields while it is on; nothing
// else in the core consults it.

// graphWarmDelay is how long after start Graph's network is computed in the background.
var graphWarmDelay = 20 * time.Second

// warmGraph computes the Graph page's network in the background shortly after start (graph.md
// "Graph page"), so the first open finds the gazetteer, the edges and the network already in
// memory. It runs once, off the main thread, and only when the wake policy allows background work.
func (c *Core) warmGraph() {
	if c.graph == nil {
		return
	}
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(graphWarmDelay):
		}
		if c.graph.State() != graph.StateOn || !c.pollsAllowed() {
			return
		}
		start := time.Now()
		r, err := c.graph.Network(c.ctx, 0)
		if err != nil {
			c.log.Debug().Err(err).Msg("Graph's network warm-up failed")
			return
		}
		c.log.Info().Int("people", len(r.Nodes)).Int("links", len(r.Links)).Dur("took", time.Since(start)).Msg("Graph's network warmed")
	}()
}

// openGraph opens Graph beside the main store. A Graph that fails to open is left off: chat never
// depends on it.
func (c *Core) openGraph() {
	g, err := graph.New(c.cfg.DataDir, c.db.RawDB)
	if err != nil {
		c.log.Err(err).Msg("Failed to open Graph; it stays off")
	}
	if g != nil {
		g.Location = c.location
		g.Now = c.now
		// Hub search's Graph terms are ready before the first search (graph.md "In search").
		g.WarmSearchIndex()
	}
	c.graph = g
}

func (c *Core) graphChanged() {
	c.markDiscoveryDirty()
	c.publish(map[string]any{"type": "graph.changed"})
}

// graphCards hands the address book's Graph fields to Graph while it is on (graph.md "Card
// facts"); while it is off they are discarded.
func (c *Core) graphCards(network string, contacts []deviceContact) {
	if c.graph == nil || !c.graph.On() {
		return
	}
	cards := make([]graph.ContactCard, 0, len(contacts))
	for _, ct := range contacts {
		if strings.TrimSpace(ct.Key) == "" {
			continue
		}
		var addresses []graph.CardAddress
		for _, a := range ct.Addresses {
			addresses = append(addresses, graph.CardAddress{Formatted: a.Formatted, City: a.City, Region: a.Region,
				Country: a.Country, Label: a.Label})
		}
		cards = append(cards, graph.ContactCard{NativeID: "device/" + ct.Key, Events: ct.Events, Addresses: addresses,
			Company: ct.Company, Title: ct.Title, Labels: ct.Labels})
	}
	res, err := c.graph.IngestCards(c.ctx, network, network+":device", cards)
	if err != nil {
		c.log.Err(err).Msg("Graph failed to read contact cards")
		return
	}
	if res.Changed > 0 || res.Removed > 0 {
		c.log.Info().Int("cards", res.Cards).Int("changed", res.Changed).Int("removed", res.Removed).Msg("Graph read contact cards")
		c.graphChanged()
	}
}

// graphStatus is Graph's settings screen.
type graphStatus struct {
	State   string `json:"state"`
	HasData bool   `json:"has_data"`
	// NotifyBirthdays and NotifyInTown are the notification switches (graph.md "Notifications").
	NotifyBirthdays bool                 `json:"notify_birthdays"`
	NotifyInTown    bool                 `json:"notify_in_town"`
	MyCity          *graph.City          `json:"my_city,omitempty"`
	Sources         []graph.Source       `json:"sources"`
	Hidden          []graph.HiddenPerson `json:"hidden"`
}

func (c *Core) graphStatus() (*graphStatus, error) {
	st := &graphStatus{State: c.graph.State(), HasData: c.graph.HasData(), Sources: c.graph.SourceList(c.ctx),
		NotifyBirthdays: c.graph.NotifyBirthdays(c.ctx), NotifyInTown: c.graph.NotifyInTown(c.ctx), MyCity: c.graph.MyCity(c.ctx)}
	hidden, err := c.graph.HiddenPeople(c.ctx)
	if err != nil {
		return nil, err
	}
	st.Hidden = hidden
	return st, nil
}

func (c *Core) handleGraph(method string, params json.RawMessage) (result any, ok bool, err error) {
	if !strings.HasPrefix(method, "graph.") {
		return nil, false, nil
	}
	ok = true
	if c.graph == nil {
		if method == "graph.storage.counts" {
			return map[string]int64{}, ok, nil
		}
		if method == "graph.status" {
			return &graphStatus{State: graph.StateOff, Sources: []graph.Source{}, Hidden: []graph.HiddenPerson{}}, ok, nil
		}
		return nil, ok, graph.ErrOff
	}
	ctx := c.ctx
	switch method {
	case "graph.storage.counts":
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		counts, err := c.graph.StorageCounts(ctx)
		return counts, ok, err

	case "graph.status":
		st, err := c.graphStatus()
		return st, ok, err

	case "graph.set_state":
		p, err := parse[struct {
			State string `json:"state"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		was := c.graph.State()
		if err = c.graph.SetState(ctx, p.State); err != nil {
			return nil, ok, err
		}
		c.log.Info().Str("from", was).Str("to", c.graph.State()).Msg("Graph state changed")
		if c.graph.State() == graph.StateOff {
			// Delete Graph's data also deletes what the GitHub people pass learned.
			if err = c.forgetGitHubPeople(); err != nil {
				c.log.Warn().Err(err).Msg("Failed to forget GitHub people")
			}
		}
		c.kickGitHubPeople()
		if p.State == graph.StateOn && was != graph.StateOn {
			// Card facts arrive at once instead of at the next address-book change (graph.md "On and off").
			c.publish(map[string]any{"type": "graph.reread_contacts"})
		}
		c.graphChanged()
		c.publishNextTimer()
		st, err := c.graphStatus()
		return st, ok, err

	case "graph.source.set":
		p, err := parse[struct {
			ID string `json:"id"`
			On bool   `json:"on"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.graph.SetSourceOn(ctx, p.ID, p.On); err != nil {
			return nil, ok, err
		}
		if p.On && p.ID == graph.SourceContacts {
			c.publish(map[string]any{"type": "graph.reread_contacts"})
		}
		if p.ID == graph.SourceGitHub {
			c.kickGitHubPeople()
		}
		c.graphChanged()
		st, err := c.graphStatus()
		return st, ok, err

	case "graph.forget":
		p, err := parse[struct {
			Source string `json:"source"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.graph.Forget(ctx, p.Source); err != nil {
			return nil, ok, err
		}
		if p.Source == graph.SourceGitHub {
			// The people pass keeps its state with each GitHub account (graph.md "Privacy").
			if err = c.forgetGitHubPeople(); err != nil {
				return nil, ok, err
			}
		}
		c.log.Info().Str("source", p.Source).Msg("Graph forgot a source")
		c.graphChanged()
		st, err := c.graphStatus()
		return st, ok, err

	case "graph.today":
		feed, err := c.graph.Today(ctx)
		return feed, ok, err

	case "graph.seen":
		p, err := parse[struct {
			Keys []string `json:"keys"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.graph.Seen(ctx, p.Keys); err != nil {
			return nil, ok, err
		}
		c.graphChanged()
		return nil, ok, nil

	case "graph.act":
		p, err := parse[struct {
			Key    string `json:"key"`
			Action string `json:"action"`
			LastTS int64  `json:"last_ts"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.graph.Act(ctx, p.Key, p.Action, p.LastTS); err != nil {
			return nil, ok, err
		}
		c.graphChanged()
		return nil, ok, nil

	case "graph.hide_person":
		p, err := parse[struct {
			PersonID int64 `json:"person_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.graph.HidePerson(ctx, p.PersonID); err != nil {
			return nil, ok, err
		}
		c.graphChanged()
		return nil, ok, nil

	case "graph.show_person":
		p, err := parse[struct {
			Identities []string `json:"identities"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.graph.ShowPerson(ctx, p.Identities); err != nil {
			return nil, ok, err
		}
		c.graphChanged()
		st, err := c.graphStatus()
		return st, ok, err

	case "graph.places":
		p, err := parse[struct {
			Query string `json:"query"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		places, err := c.graph.Places(ctx, p.Query)
		return places, ok, err

	case "graph.nearby":
		n, err := c.graph.Nearby(ctx)
		return n, ok, err

	case "graph.nearby.set":
		// Coordinates from one on-demand location read are matched to a city and then dropped
		// (graph.md "Nearby"); they are never stored or logged.
		p, err := parse[struct {
			Name string   `json:"name"`
			Lat  *float64 `json:"lat"`
			Lon  *float64 `json:"lon"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if _, err = c.graph.SetMyCity(ctx, p.Name, p.Lat, p.Lon); err != nil {
			return nil, ok, err
		}
		c.graphChanged()
		n, err := c.graph.Nearby(ctx)
		return n, ok, err

	case "graph.github":
		// The profile's GitHub block (graph.md "GitHub").
		p, err := parse[struct {
			PersonID  int64  `json:"person_id"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		visible, err := c.profileAllowsAggregateSource(ctx, p.ProfileID, func(a *store.Account) bool { return a.Network == "github" })
		if err != nil || !visible {
			return []graph.GitHubSection{}, ok, err
		}
		secs, err := c.graph.GitHubProfile(ctx, p.PersonID, p.ProfileID)
		return secs, ok, err

	case "graph.connections":
		p, err := parse[struct {
			PersonID  int64  `json:"person_id"`
			ProfileID string `json:"profile_id"`
			Limit     int    `json:"limit"` // 0 for 12, -1 for all
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if p.ProfileID != "" {
			cs, err := c.graphProfileConnections(p.ProfileID, p.PersonID, p.Limit)
			return cs, ok, err
		}
		cs, err := c.graph.Connections(ctx, p.PersonID, p.Limit)
		return cs, ok, err

	case "graph.connection.save", "graph.connection.remove":
		p, err := parse[manualConnectionParams](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.setGraphConnection(p, method == "graph.connection.remove"); err != nil {
			return nil, ok, err
		}
		return struct{}{}, ok, nil

	case "graph.layout":
		p, err := parse[struct {
			Key   string  `json:"key"`
			Value *string `json:"value"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if p.Value != nil {
			return nil, ok, c.graph.SaveLayout(ctx, p.Key, *p.Value)
		}
		value, err := c.graph.Layout(ctx, p.Key)
		return value, ok, err

	case "graph.network":
		p, err := parse[struct {
			Limit int `json:"limit"` // 0 for everyone with a link, else the most connected
			// Also the people with no link, when the page asks to show them.
			Unlinked   bool   `json:"unlinked"`
			ProfileID  string `json:"profile_id"`
			CircleSize int    `json:"circle_size"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		r, err := c.graph.NetworkWithCircleSize(ctx, p.Limit, p.Unlinked, p.ProfileID, p.CircleSize)
		if err != nil || r == nil || r.State != graph.StateOn {
			return r, ok, err
		}
		if p.ProfileID != "" {
			r, err = c.graphNetworkManual(r, p.ProfileID, p.Limit)
			if err != nil {
				return nil, ok, err
			}
		}
		var directoryOwners map[string][]int64
		if p.Unlinked {
			r, directoryOwners, err = c.graphUnlinkedDirectory(ctx, c.reads, r, p.ProfileID)
			if err != nil {
				return nil, ok, err
			}
		}
		if len(r.Nodes) == 0 {
			return r, ok, nil
		}
		// Each person's profiles, for the page's profile filter; on a copy, the result is cached.
		out := *r
		out.Nodes = make([]graph.NetworkNode, len(r.Nodes))
		copy(out.Nodes, r.Nodes)
		if err := c.graphNetworkAccounts(ctx, &out, p.ProfileID); err != nil {
			return nil, ok, err
		}
		if profiles, err := c.Store.ListProfiles(ctx); err == nil {
			in := map[int64][]string{}
			imported := map[string][]int64{}
			for _, node := range out.Nodes {
				for _, owner := range node.LinkedInImportOwners {
					imported[owner] = append(imported[owner], node.Person.ID)
				}
			}
			for account, ids := range directoryOwners {
				imported[account] = append(imported[account], ids...)
			}
			for _, pr := range profiles {
				if _, persons, err := c.Store.ProfileScope(ctx, pr.ID); err == nil {
					if len(imported) > 0 {
						if accounts, all, err := c.Store.ProfileAccounts(ctx, pr.ID); err == nil {
							for owner, ids := range imported {
								if all || accounts[owner] {
									for _, id := range ids {
										persons[id] = true
									}
								}
							}
						}
					}
					for id := range persons {
						in[id] = append(in[id], pr.ID)
					}
				}
			}
			if p.ProfileID != "" && p.ProfileID != store.EverythingProfile {
				for _, link := range r.Links {
					if link.Manual {
						for _, id := range []int64{link.A, link.B} {
							if !slices.Contains(in[id], p.ProfileID) {
								in[id] = append(in[id], p.ProfileID)
							}
						}
					}
				}
			}
			for i := range out.Nodes {
				for _, profile := range in[out.Nodes[i].Person.ID] {
					if !slices.Contains(out.Nodes[i].Profiles, profile) {
						out.Nodes[i].Profiles = append(slices.Clone(out.Nodes[i].Profiles), profile)
					}
				}
			}
		}
		out.Circles = slices.Clone(r.Circles)
		if membership, err := c.Store.LoadMembership(ctx); err == nil {
			routes := map[int64]*graph.CircleGroupRoute{}
			for i := range out.Circles {
				circle := &out.Circles[i]
				if names := circle.NameSource; names != nil && names.Kind == "group" {
					route, checked := routes[names.ConversationID]
					if !checked {
						route = c.circleGroupRoute(ctx, names.ConversationID, circle.Name, membership)
						routes[names.ConversationID] = route
					}
					circle.GroupRoute = route
				}
			}
		}
		return &out, ok, nil

	case "graph.circle_group":
		p, err := parse[struct {
			ConversationID int64    `json:"conversation_id"`
			Title          string   `json:"title"`
			Profiles       []string `json:"profiles"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		membership, err := c.Store.LoadMembership(ctx)
		if err != nil {
			return nil, ok, err
		}
		route := c.circleGroupRoute(ctx, p.ConversationID, p.Title, membership)
		if route != nil {
			for _, profile := range p.Profiles {
				if !slices.Contains(route.Profiles, profile) {
					return nil, ok, nil
				}
			}
		}
		return route, ok, nil

	case "graph.circles":
		cs, err := c.graph.Circles(ctx)
		return cs, ok, err

	case "graph.who":
		p, err := parse[struct {
			Query string `json:"query"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		ws, err := c.graph.WhoAt(ctx, p.Query)
		return ws, ok, err

	case "graph.ics.list":
		return c.graph.Feeds(ctx), ok, nil

	case "graph.ics.add", "graph.ics.remove":
		p, err := parse[struct {
			URL string `json:"url"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if method == "graph.ics.add" {
			err = c.graph.AddFeed(ctx, p.URL)
		} else {
			err = c.graph.RemoveFeed(ctx, p.URL)
		}
		if err != nil {
			return nil, ok, err
		}
		if method == "graph.ics.add" {
			c.fetchGraphFeeds()
		}
		c.graphChanged()
		return c.graph.Feeds(ctx), ok, nil

	case "graph.stories":
		p, err := parse[struct {
			GroupID   int64  `json:"group_id"`
			PersonID  int64  `json:"person_id"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		accounts, _, err := c.reads.ProfileAccounts(ctx, p.ProfileID)
		if err != nil {
			return nil, ok, err
		}
		if p.GroupID > 0 {
			st, err := c.graph.SignalGroupStories(ctx, p.GroupID, accounts)
			return st, ok, err
		}
		st, err := c.graph.PersonStoriesInAccounts(ctx, p.PersonID, accounts)
		return st, ok, err

	case "graph.story_rings":
		p, err := parse[struct {
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		accounts, _, err := c.reads.ProfileAccounts(ctx, p.ProfileID)
		if err != nil {
			return nil, ok, err
		}
		rings, err := c.graph.StoryPeopleInAccounts(ctx, accounts)
		if err != nil {
			return nil, ok, err
		}
		ids := make([]int64, 0, len(rings))
		for _, person := range rings {
			if person.GroupID == 0 && person.UnseenTS > 0 {
				ids = append(ids, person.Person.ID)
			}
		}
		return map[string]any{"person_ids": ids, "people": rings}, ok, nil

	case "graph.story.viewed":
		p, err := parse[struct {
			GroupID   int64  `json:"group_id"`
			PersonID  int64  `json:"person_id"`
			Key       string `json:"key"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		accounts, _, err := c.reads.ProfileAccounts(ctx, p.ProfileID)
		if err != nil {
			return nil, ok, err
		}
		var changed bool
		if p.GroupID > 0 {
			changed, err = c.graph.ViewSignalGroupStory(ctx, p.GroupID, p.Key, accounts)
		} else {
			changed, err = c.graph.ViewStoryInAccounts(ctx, p.PersonID, p.Key, accounts)
		}
		if changed {
			c.storiesChanged()
		}
		return nil, ok, err

	case "graph.instagram_stories.refresh":
		return nil, ok, c.refreshInstagramStories(ctx, true)

	case "graph.stories.refresh":
		c.requestStoryRefresh()
		return nil, ok, nil

	case "graph.story.prefetch":
		p, err := parse[storyPrefetchRequest](params)
		if err != nil {
			return nil, ok, err
		}
		c.setStoryPrefetch(p)
		return nil, ok, nil

	case "graph.story.prefetch.cancel":
		p, err := parse[struct {
			Viewer string `json:"viewer"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		c.storyPrefetch.cancel(p.Viewer)
		return nil, ok, nil

	case "graph.story.load":
		p, err := parse[struct {
			PersonID  int64  `json:"person_id"`
			Key       string `json:"key"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		accounts, _, err := c.reads.ProfileAccounts(ctx, p.ProfileID)
		if err != nil {
			return nil, ok, err
		}
		if strings.HasPrefix(p.Key, "fb:") {
			if c.storyPrefetch.wait(ctx, p.ProfileID, p.PersonID, p.Key) {
				return nil, ok, nil
			}
			err = c.loadMessengerStory(ctx, p.PersonID, p.Key, accounts)
			c.logStoryLoad("messenger", err)
			return nil, ok, err
		}
		if strings.HasPrefix(p.Key, "ig:") {
			if c.storyPrefetch.wait(ctx, p.ProfileID, p.PersonID, p.Key) {
				return nil, ok, nil
			}
			err = c.loadInstagramStory(ctx, p.PersonID, p.Key, accounts)
			c.logStoryLoad("instagram", err)
			return nil, ok, err
		}
		return nil, ok, c.loadTelegramStory(ctx, p.PersonID, p.Key, accounts)

	case "graph.story.seen":
		p, err := parse[struct {
			Key           string `json:"key"`
			ProfileID     string `json:"profile_id"`
			ActiveProfile string `json:"active_profile_id"`
			Automatic     bool   `json:"automatic"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		result, err := c.markStorySeen(p.Key, p.ProfileID, p.ActiveProfile, p.Automatic)
		return result, ok, err

	case "graph.life_events":
		p, err := parse[struct {
			PersonID int64 `json:"person_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		ev, err := c.graph.PersonLifeEvents(ctx, p.PersonID)
		return ev, ok, err

	case "graph.map":
		p, err := parse[struct {
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		m, err := c.graph.MapInProfile(ctx, p.ProfileID)
		return m, ok, err

	case "graph.map.settings":
		return c.graph.MapSettings(ctx), ok, nil

	case "graph.map.markers":
		p, err := parse[graph.MapMarkerQuery](params)
		if err != nil {
			return nil, ok, err
		}
		page, err := c.graph.MapMarkers(ctx, p)
		return page, ok, err

	case "graph.map.place_photos":
		p, err := parse[struct {
			PersonID int64  `json:"person_id"`
			PlaceID  string `json:"place_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		photos, err := c.mapPlacePhotos(p.PersonID, p.PlaceID)
		return map[string]any{"photos": photos}, ok, err

	case "graph.map.person":
		p, err := parse[struct {
			PersonID   int64  `json:"person_id"`
			PhotoLimit int    `json:"photo_limit"`
			ProfileID  string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		focus, err := c.personMapFocus(p.PersonID, p.PhotoLimit, p.ProfileID)
		return focus, ok, err

	case "graph.map.search_people":
		p, err := parse[struct {
			Query     string `json:"query"`
			Limit     int    `json:"limit"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		found, err := c.searchMapPeople(p.Query, p.Limit, p.ProfileID)
		return map[string]any{"people": found}, ok, err

	case "graph.map.photos":
		// The Map's Photos button, remembered (graph.md "Layers").
		p, err := parse[struct {
			On bool `json:"on"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.graph.SetMapPhotosOn(ctx, p.On); err != nil {
			return nil, ok, err
		}
		return map[string]bool{"photos_on": c.graph.MapPhotosOn(ctx)}, ok, nil

	case "graph.map.guesses":
		// The Map's Guesses button, remembered (graph.md "Map").
		p, err := parse[struct {
			On bool `json:"on"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.graph.SetMapGuessesOn(ctx, p.On); err != nil {
			return nil, ok, err
		}
		return map[string]bool{"guesses_on": c.graph.MapGuessesOn(ctx)}, ok, nil

	case "graph.location":
		// Where a person lives, with every candidate (graph.md "Where people live").
		p, err := parse[struct {
			PersonID int64 `json:"person_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		loc, err := c.graph.PersonLocation(ctx, p.PersonID)
		return map[string]any{"location": loc}, ok, err

	case "graph.location.set":
		// The location picker: Automatic, a candidate, or a custom place.
		p, err := parse[graph.LocationPick](params)
		if err != nil {
			return nil, ok, err
		}
		loc, err := c.graph.SetPersonLocation(ctx, p)
		if err != nil {
			return nil, ok, err
		}
		c.publish(map[string]any{"type": "graph.changed"})
		return map[string]any{"location": loc}, ok, nil

	case "graph.geocode.pending":
		// Exact addresses (graph.md "Exact addresses"): the next addresses for the phone's
		// geocoder. Neither the addresses nor the points are ever logged.
		reqs, err := c.graph.GeocodePending(ctx, graph.GeocodeBatch)
		return map[string]any{"addresses": reqs}, ok, err

	case "graph.geocode.put":
		p, err := parse[struct {
			Results []graph.GeocodeResult `json:"results"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.graph.GeocodePut(ctx, p.Results); err != nil {
			return nil, ok, err
		}
		c.publish(map[string]any{"type": "graph.changed"})
		return c.graph.GeocodeState(ctx), ok, nil

	case "graph.geocode.status":
		return c.graph.GeocodeState(ctx), ok, nil

	case "graph.geocode.answer":
		// The Map's one question: Find exact addresses or Not now.
		p, err := parse[struct {
			On bool `json:"on"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.graph.AnswerGeocode(ctx, p.On); err != nil {
			return nil, ok, err
		}
		c.graphChanged()
		return c.graph.GeocodeState(ctx), ok, nil

	case "graph.map.search":
		p, err := parse[struct {
			Query string `json:"query"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		pl, found := graph.SearchMap(p.Query)
		if !found {
			return nil, ok, errors.New("no such place")
		}
		return pl, ok, nil

	case "graph.moments":
		p, err := parse[struct {
			PersonID int64 `json:"person_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		ms, err := c.graph.PersonMoments(ctx, p.PersonID)
		return ms, ok, err

	case "graph.decorate":
		d, err := c.graph.Decorate(ctx)
		return d, ok, err

	case "graph.reconnect":
		r, err := c.graph.Reconnect(ctx)
		return r, ok, err

	case "graph.keep":
		p, err := parse[struct {
			PersonID int64 `json:"person_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		k, err := c.graph.PersonKeepInfo(ctx, p.PersonID)
		return k, ok, err

	case "graph.star", "graph.cadence":
		p, err := parse[struct {
			PersonID int64 `json:"person_id"`
			On       bool  `json:"on"`
			Days     int   `json:"days"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if method == "graph.star" {
			err = c.graph.SetStar(ctx, p.PersonID, p.On)
		} else {
			err = c.graph.SetCadence(ctx, p.PersonID, p.Days)
		}
		if err != nil {
			return nil, ok, err
		}
		c.graphChanged()
		k, err := c.graph.PersonKeepInfo(ctx, p.PersonID)
		return k, ok, err

	case "graph.notify.set":
		p, err := parse[struct {
			On   bool   `json:"on"`
			Kind string `json:"kind"` // birthdays (default) or in_town
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if p.Kind == "in_town" {
			err = c.graph.SetNotifyInTown(ctx, p.On)
		} else {
			err = c.graph.SetNotifyBirthdays(ctx, p.On)
		}
		if err != nil {
			return nil, ok, err
		}
		c.publishNextTimer()
		st, err := c.graphStatus()
		return st, ok, err

	case "graph.facts":
		p, err := parse[struct {
			PersonID  int64  `json:"person_id"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		accounts, all, err := c.reads.ProfileAccounts(ctx, p.ProfileID)
		if err != nil {
			return nil, ok, err
		}
		var anchors map[string]bool
		if !all {
			identities, err := c.contactDetailIdentities(ctx, p.PersonID, p.ProfileID)
			if err != nil {
				return nil, ok, err
			}
			anchors = make(map[string]bool, len(identities))
			for _, identity := range identities {
				anchors[identity.Network+"/"+identity.NativeID] = true
			}
		}
		facts, err := c.graph.PersonFactsInScope(ctx, p.PersonID, anchors, accounts)
		return facts, ok, err

	case "graph.photo_home":
		// Accept or Not right on a person's city inferred from photos (google-photos.md).
		p, err := parse[struct {
			PersonID int64  `json:"person_id"`
			City     string `json:"city"`
			Accept   bool   `json:"accept"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.graph.SetPhotoHome(ctx, p.PersonID, p.City, p.Accept); err != nil {
			return nil, ok, err
		}
		c.publish(map[string]any{"type": "graph.changed"})
		return map[string]bool{"ok": true}, ok, nil
	}
	return nil, false, nil
}

// fireGraph announces today's birthdays once their time comes (graph.md "Birthday notifications").
func (c *Core) fireGraph(pollsAllowed bool) {
	if c.graph == nil {
		return
	}
	c.announceBirthdays()
	c.fetchGraphFeeds()
	c.pollGraphTelegram()
	c.pollGraphInstagram(pollsAllowed)
	c.pollGraphMessenger(pollsAllowed)
	// The scanning sources read the next batch of stored items (graph.md "Facts from text"); one
	// pass at a time, off the timer's goroutine.
	if c.graph.State() == graph.StateOn && c.graphScanning.CompareAndSwap(false, true) {
		c.sourcesWG.Add(1)
		go func() {
			defer c.sourcesWG.Done()
			defer c.graphScanning.Store(false)
			learned, err := c.graph.ScanPass(c.ctx)
			if err != nil {
				c.log.Err(err).Msg("Graph failed to read stored items")
			}
			if learned {
				c.graphChanged()
			}
		}()
	}
}

var birthdaysMu sync.Mutex

// announceBirthdays publishes today's birthday notices, then marks the day: a stop in between
// announces them at the next start (the app replaces a notice with the same key), never loses them.
// The timer loop and the platform's alarm may both call it; one at a time announces each once.
func (c *Core) announceBirthdays() {
	birthdaysMu.Lock()
	defer birthdaysMu.Unlock()
	notices, day, err := c.graph.PendingBirthdays(c.ctx)
	if err != nil {
		c.log.Err(err).Msg("Graph failed to read today's birthdays")
		return
	}
	if day == "" {
		return
	}
	at, err := time.ParseInLocation(time.DateOnly, day, c.location())
	var due int64
	if err == nil {
		due = time.Date(at.Year(), at.Month(), at.Day(), 9, 0, 0, 0, at.Location()).UnixMilli()
	}
	if c.noticeAllowed(c.ctx, noticeCalendar, due) {
		for _, n := range notices {
			c.publish(map[string]any{"type": "graph.notify", "key": n.Key, "person_id": n.PersonID, "title": n.Text,
				"avatar": n.Avatar, "category": noticeCalendar, "notice_ts": due})
		}
	}
	if err = c.graph.MarkBirthdaysDone(c.ctx, day); err != nil {
		c.log.Err(err).Msg("Graph failed to mark today's birthdays announced")
	}
}

// nextGraphDue is when the birthday notification is next due, 0 for never.
func (c *Core) nextGraphDue() int64 {
	if c.graph == nil {
		return 0
	}
	return c.graph.NextNotifyDue(c.ctx)
}

// fetchGraphFeeds fetches the calendar feeds that are due, off the caller's goroutine, one run at a
// time. Each feed contacts only its own host (graph.md "Events from email and calendar feeds").
func (c *Core) fetchGraphFeeds() {
	if c.graph == nil || c.graph.State() != graph.StateOn || !c.graphFetching.CompareAndSwap(false, true) {
		return
	}
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		defer c.graphFetching.Store(false)
		changed, err := c.graph.FetchFeeds(c.ctx, &http.Client{Timeout: 30 * time.Second})
		if err != nil {
			c.log.Err(err).Msg("Graph failed to store a calendar feed")
		} else if changed {
			c.graphChanged()
		}
	}()
}
