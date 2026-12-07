package api

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"

	"most/core/graph"
	"most/core/localmx"
	"most/core/networks"
	"most/core/presence"
	"most/core/store"
)

// Graph's stories, statuses and Telegram birthdays (graph.md "Stories and statuses", "Telegram
// stories and birthdays"): the Telegram polls, within Telegram's limits, and the one explicit write,
// Mark seen.

const (
	tgStoriesEvery   = 45 * time.Minute
	tgBirthdaysEvery = 7 * time.Hour
	tgStoryMaxBytes  = 20 << 20
	// tgStoriesTimeout and tgBirthdaysTimeout bound one poll, so a stuck call never blocks the next.
	tgStoriesTimeout   = 3 * time.Minute
	tgBirthdaysTimeout = time.Minute
)

// graphTelegram guards against two polls at once; when each fetch is next due lives in graph.db
// (graph.TelegramDue), so it survives restarts.
type graphTelegram struct {
	mu              sync.Mutex
	running         bool
	lastProfileRead time.Time
	storyMu         sync.Mutex
	storyRevision   map[string]uint64
}

// tgMaxDownloads bounds the story files one stories fetch downloads.
const tgMaxDownloads = 10

// pollGraphTelegram runs the Telegram story and birthday fetches that are due, one run at a time,
// off the timer's goroutine (graph.md "Telegram stories and birthdays"). A fetch is due only past
// its spacing since the last attempt, kept across restarts, and past any FLOOD_WAIT; starting the
// app never causes one by itself.
func (c *Core) pollGraphTelegram() {
	if c.graph == nil || c.graph.State() != graph.StateOn || networks.Graph.TelegramStories == nil {
		return
	}
	wantStories := c.graph.SourceOn(c.ctx, graph.SourceTGStories)
	wantBirthdays := c.graph.SourceOn(c.ctx, graph.SourceTGBirthdays)
	if !wantStories && !wantBirthdays {
		return
	}
	// A poll: only at the passes the wake policy allows (battery.md "Polls").
	if !c.pollsAllowed() {
		return
	}
	t := &c.graphTG
	t.mu.Lock()
	if t.running {
		t.mu.Unlock()
		return
	}
	t.running = true
	t.mu.Unlock()
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		defer func() { t.mu.Lock(); t.running = false; t.mu.Unlock() }()
		if c.runGraphTelegram(c.ctx, c.graph, wantStories, wantBirthdays, networks.Graph) {
			c.graphChanged()
		}
	}()
}

// runGraphTelegram does one pass over the Telegram accounts with the given Graph and hooks; it
// reports whether Graph learned something.
func (c *Core) runGraphTelegram(ctx context.Context, g *graph.Graph, wantStories, wantBirthdays bool, hooks networks.GraphHooks) bool {
	accounts, err := c.Store.ListAccountsByNetwork(ctx, "telegram")
	if err != nil {
		return false
	}
	changed := false
	for _, acc := range accounts {
		storiesDue := wantStories && g.TelegramDue(ctx, graph.TGFetchStories, acc.ID)
		birthdaysDue := wantBirthdays && hooks.TelegramBirthdays != nil && g.TelegramDue(ctx, graph.TGFetchBirthdays, acc.ID)
		if !storiesDue && !birthdaysDue {
			continue
		}
		loginOf := c.bridgeLogin
		if c.graphTGLogin != nil {
			loginOf = c.graphTGLogin
		}
		login, err := loginOf(acc)
		if err != nil {
			c.log.Debug().Str("account", acc.ID).Err(err).Msg("Graph's Telegram poll waits for the account")
			continue
		}
		if storiesDue {
			// The attempt is recorded before the call, so a crash or restart cannot repeat it.
			_ = g.TelegramStarted(ctx, graph.TGFetchStories, acc.ID)
			start := time.Now()
			fctx, cancel := context.WithTimeout(ctx, tgStoriesTimeout)
			ch, n, calls, err := c.fetchTelegramStories(fctx, g, acc.ID, login, hooks)
			cancel()
			if err != nil {
				c.log.Warn().Err(err).Str("account", acc.ID).Int("stories", n.stories).Int("list_calls", calls.Lists).
					Int("downloads", calls.Downloads).Msg("Graph could not read Telegram stories")
				if c.telegramFlood(ctx, g, err, hooks) {
					return changed
				}
			} else {
				c.log.Info().Str("account", acc.ID).Int("stories", n.stories).Int("people", n.people).Int("media", n.media).
					Int("list_calls", calls.Lists).Int("downloads", calls.Downloads).Bool("changed", ch).
					Dur("took", time.Since(start)).Msg("Graph read Telegram stories")
			}
			changed = changed || ch
		}
		if birthdaysDue && g.TelegramDue(ctx, graph.TGFetchBirthdays, acc.ID) {
			_ = g.TelegramStarted(ctx, graph.TGFetchBirthdays, acc.ID)
			fctx, cancel := context.WithTimeout(ctx, tgBirthdaysTimeout)
			bs, err := hooks.TelegramBirthdays(fctx, login) // one contacts.getBirthdays call
			cancel()
			if err != nil {
				c.log.Warn().Err(err).Str("account", acc.ID).Msg("Graph could not read Telegram birthdays")
				if c.telegramFlood(ctx, g, err, hooks) {
					return changed
				}
				continue
			}
			in := make([]graph.TelegramBirthdayIn, 0, len(bs))
			for _, b := range bs {
				in = append(in, graph.TelegramBirthdayIn{UserID: b.UserID, Day: b.Day, Month: b.Month, Year: b.Year})
			}
			ch, err := g.IngestTelegramBirthdays(ctx, acc.ID, in)
			if err != nil {
				c.log.Err(err).Msg("Graph failed to store Telegram birthdays")
			}
			c.log.Info().Str("account", acc.ID).Int("birthdays", len(in)).Int("calls", 1).Bool("changed", ch).Msg("Graph read Telegram birthdays")
			changed = changed || ch
		}
	}
	return changed
}

// telegramFlood records a FLOOD_WAIT so no Graph call goes to Telegram before it has passed (×1.5),
// logged once; it reports whether err was one.
func (c *Core) telegramFlood(ctx context.Context, g *graph.Graph, err error, hooks networks.GraphHooks) bool {
	if hooks.FloodWait == nil {
		return false
	}
	wait, ok := hooks.FloodWait(err)
	if !ok {
		return false
	}
	until, serr := g.TelegramFlood(ctx, wait)
	if serr != nil {
		c.log.Err(serr).Msg("Graph failed to remember Telegram's flood wait")
	}
	c.log.Warn().Dur("wait", wait).Time("not_before", until).Msg("Telegram asked Graph to wait; no Graph call to Telegram before then")
	return true
}

func (c *Core) onTelegramStoryUpdate(ctx context.Context, accountID string, update networks.TelegramStoryUpdate) {
	g := c.graph
	if g == nil || g.State() != graph.StateOn || !g.SourceOn(ctx, graph.SourceTGStories) {
		return
	}
	t := &c.graphTG
	t.storyMu.Lock()
	var changed bool
	var err error
	if update.MaxReadID > 0 {
		changed, err = g.ApplyTelegramStoryRead(ctx, accountID, update.Story.UserID, update.MaxReadID)
	} else {
		changed, err = g.IngestTelegramStories(ctx, accountID, []graph.TelegramStoryIn{telegramStoryInput(update.Story)}, false)
		if err == nil && (changed || update.Story.Deleted) {
			if t.storyRevision == nil {
				t.storyRevision = make(map[string]uint64)
			}
			t.storyRevision[accountID]++
		}
	}
	t.storyMu.Unlock()
	if err != nil {
		c.log.Warn().Msg("Graph could not apply a Telegram story update")
	}
	if changed {
		c.storiesChanged()
	}
}

func telegramStoryInput(s networks.TelegramStory) graph.TelegramStoryIn {
	return graph.TelegramStoryIn{UserID: s.UserID, AccessHash: s.AccessHash, StoryID: s.StoryID, Date: s.Date,
		Expire: s.Expire, Deleted: s.Deleted, Stub: s.Stub, Caption: s.Caption, Mime: s.Mime, KnownOnly: s.KnownOnly,
		MaxReadID: s.MaxReadID}
}

// storyCounts is what one poll found, for its log line (counts only, never names).
type storyCounts struct{ stories, people, media int }

// fetchTelegramStories lists one account's contacts' stories, downloads only new ones' media into
// the blob store, and hands Graph the list.
func (c *Core) fetchTelegramStories(ctx context.Context, g *graph.Graph, accountID string, login *bridgev2.UserLogin, hooks networks.GraphHooks) (bool, storyCounts, networks.TelegramCalls, error) {
	var n storyCounts
	t := &c.graphTG
	t.storyMu.Lock()
	revision := t.storyRevision[accountID]
	t.storyMu.Unlock()
	known := g.KnownTelegramStories(ctx, accountID)
	stories, calls, err := hooks.TelegramStories(ctx, login, tgStoryMaxBytes, tgMaxDownloads, known)
	if err != nil && len(stories) == 0 {
		return false, n, calls, err
	}
	in := make([]graph.TelegramStoryIn, 0, len(stories))
	people := map[int64]bool{}
	for _, s := range stories {
		blob := ""
		if len(s.Data) > 0 {
			if h, perr := c.blobs.Put(s.Data); perr == nil {
				blob = h
				n.media++
			}
		}
		people[s.UserID] = true
		item := telegramStoryInput(s)
		item.BlobRef = blob
		in = append(in, item)
	}
	n.stories, n.people = len(in), len(people)
	t.storyMu.Lock()
	defer t.storyMu.Unlock()
	if revision != t.storyRevision[accountID] {
		return false, n, calls, err
	}
	// Storing must not be cut short by the poll's deadline.
	changed, ierr := g.IngestTelegramStories(c.ctx, accountID, in, !calls.Partial && err == nil)
	if ierr != nil {
		return changed, n, calls, ierr
	}
	return changed, n, calls, err
}

func (c *Core) loadTelegramStory(ctx context.Context, personID int64, key string, accounts map[string]bool) error {
	hooks := networks.Graph
	if hooks.TelegramLoadStory == nil {
		return errors.New("Telegram is unavailable")
	}
	stories, err := c.graph.PersonStoriesInAccounts(ctx, personID, accounts)
	if err != nil {
		return err
	}
	eligible := false
	for _, story := range stories {
		if story.Key == key && story.Network == "telegram" && story.Stub {
			eligible = true
			break
		}
	}
	if !eligible {
		return errors.New("this story is no longer available to load")
	}
	target, err := c.graph.SeenTargetInAccounts(ctx, key, accounts)
	if err != nil {
		return err
	}
	if !target.Stub || target.AccessHash == 0 || target.UserID <= 0 || target.StoryID <= 0 {
		return errors.New("this story is missing its Telegram address")
	}
	account, err := c.reads.GetAccount(ctx, target.AccountID)
	if err != nil {
		return err
	}
	if account == nil || account.Network != "telegram" {
		return errors.New("the Telegram account is gone")
	}
	login, err := c.bridgeLogin(account)
	if err != nil {
		return err
	}

	release, err := c.startTelegramProfileRead(ctx)
	if err != nil {
		return err
	}
	defer release()

	loadCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	t := &c.graphTG
	t.storyMu.Lock()
	revision := t.storyRevision[target.AccountID]
	t.storyMu.Unlock()
	item, err := hooks.TelegramLoadStory(loadCtx, login, target.UserID, target.AccessHash, target.StoryID, tgStoryMaxBytes)
	if err != nil {
		c.telegramFlood(c.ctx, c.graph, err, hooks)
		return err
	}
	if item == nil {
		return errors.New("Telegram did not return this story")
	}
	in := graph.TelegramStoryIn{UserID: item.UserID, AccessHash: item.AccessHash, StoryID: item.StoryID,
		Date: item.Date, Expire: item.Expire, Caption: item.Caption, Mime: item.Mime, Deleted: item.Deleted}
	if len(item.Data) > 0 {
		in.BlobRef, err = c.blobs.Put(item.Data)
		if err != nil {
			return err
		}
	}
	t.storyMu.Lock()
	defer t.storyMu.Unlock()
	if revision != t.storyRevision[target.AccountID] {
		return errors.New("Telegram stories changed while loading")
	}
	changed, err := c.graph.IngestTelegramStories(ctx, target.AccountID, []graph.TelegramStoryIn{in}, false)
	if changed {
		c.storiesChanged()
	}
	return err
}

// startTelegramProfileRead serializes a foreground profile read with the background poll.
func (c *Core) startTelegramProfileRead(ctx context.Context) (func(), error) {
	if c.graph == nil {
		return nil, errors.New("Telegram profile reads are unavailable")
	}
	gate := &c.graphTG
	gate.mu.Lock()
	defer gate.mu.Unlock()
	now := c.now()
	if gate.running || now.Sub(gate.lastProfileRead) < 10*time.Second ||
		now.Before(c.graph.TelegramFloodUntil(ctx)) {
		return nil, errors.New("Telegram profile reads are temporarily paused")
	}
	gate.running, gate.lastProfileRead = true, now
	return func() { gate.mu.Lock(); gate.running = false; gate.mu.Unlock() }, nil
}

// requestStoryRefresh asks each polled story tray for new stories when the app comes to the
// foreground (graph.md "Stories and statuses"). Each tray reads once in the background under its
// manual spacing, backoff and challenge stop; the caller does not wait for providers.
func (c *Core) requestStoryRefresh() { storyRefresh(c) }

// storyRefreshWait remembers which networks' open/resume refresh found the bridge login not yet
// ready, so the refresh runs once when that bridge reports connected instead of being dropped.
type storyRefreshWait struct {
	mu      sync.Mutex
	pending map[string]bool
}

func (w *storyRefreshWait) hold(network string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pending == nil {
		w.pending = map[string]bool{}
	}
	w.pending[network] = true
}

// take reports and clears a pending refresh for network.
func (w *storyRefreshWait) take(network string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.pending[network] {
		return false
	}
	delete(w.pending, network)
	return true
}

// storyBridgeConnected runs a deferred open/resume refresh once the network's bridge connects.
func (c *Core) storyBridgeConnected(network string) {
	if !c.storyRefreshWait.take(network) {
		return
	}
	switch network {
	case "instagram":
		c.requestInstagramStoryRefresh()
	case "messenger":
		c.requestMessengerStoryRefresh()
	}
}

// storyRefresh is a variable so tests can observe when the foreground asks for stories.
var storyRefresh = func(c *Core) {
	c.requestInstagramStoryRefresh()
	c.requestMessengerStoryRefresh()
}

// logStoryLoad records the class of one on-demand story load, never the story or account.
func (c *Core) logStoryLoad(network string, err error) {
	result := "loaded"
	switch {
	case err == nil:
	case errors.Is(err, sql.ErrNoRows):
		result = "not_found"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		result = "timeout"
	default:
		result = storyLoadErrorClass(err)
	}
	c.log.Info().Str("network", network).Str("result", result).Msg("Story load request")
}

// storyLoadErrorClass maps the fixed error texts of the load paths to short classes.
func storyLoadErrorClass(err error) string {
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "spaced"):
		return "spaced"
	case strings.Contains(text, "already refreshing"):
		return "busy"
	case strings.Contains(text, "paused"):
		return "paused"
	case strings.Contains(text, "rate limit"):
		return "rate_limited"
	case strings.Contains(text, "session"):
		return "session"
	case strings.Contains(text, "unknown"), strings.Contains(text, "not found"):
		return "not_found"
	case strings.Contains(text, "response unavailable"):
		return "response_unavailable"
	}
	return "error"
}

func (c *Core) storyReceiptAllowedLocked(automatic bool) bool {
	// Story Incognito always withholds automatic receipts; Mark seen is the explicit request.
	state := presence.State{Incognito: c.settings.Incognito || c.settings.StoryIncognito, SuppressRead: true, Explicit: !automatic}
	return !c.receiptsDisabled() && presence.MayBroadcast(presence.Receipt, state) && (!automatic || !c.storyPrivacyUnknown)
}

// markStorySeen uses the same exact provider route for an explicit tap and for normal viewing.
func (c *Core) markStorySeen(key, profileID, activeProfile string, automatic bool) (any, error) {
	network := ""
	switch {
	case strings.HasPrefix(key, "fb:"):
		network = "messenger"
	case strings.HasPrefix(key, "ig:"):
		network = "instagram"
	}
	reply := func(outcome networks.WhatsAppStoryReceipt) map[string]networks.WhatsAppStoryReceipt {
		if network != "" {
			// Classes only: which gate decided the request, never the story or account.
			c.log.Info().Str("network", network).Bool("automatic", automatic).Str("outcome", string(outcome)).Msg("Story seen request")
		}
		return map[string]networks.WhatsAppStoryReceipt{"outcome": outcome}
	}
	c.mu.Lock()
	allowed := c.storyReceiptAllowedLocked(automatic || strings.HasPrefix(key, "sg:") || strings.HasPrefix(key, "ig:"))
	c.mu.Unlock()
	if !allowed {
		return reply(networks.WhatsAppReceiptWithheld), nil
	}
	if automatic {
		if activeProfile == "" || (profileID != "" && profileID != activeProfile) || c.checkCompareProfile(c.ctx, activeProfile) != nil {
			return reply(networks.WhatsAppReceiptWithheld), nil
		}
		profileID = activeProfile
	}
	accounts, _, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil {
		return nil, err
	}
	t, err := c.graph.SeenTargetInAccounts(c.ctx, key, accounts)
	if err != nil {
		if strings.HasPrefix(key, "wa:") || strings.HasPrefix(key, "sg:") || strings.HasPrefix(key, "fb:") || strings.HasPrefix(key, "ig:") {
			return reply(networks.WhatsAppReceiptUnavailable), nil
		}
		return nil, err
	}
	var claimed bool
	var blocked networks.WhatsAppStoryReceipt
	permit := func() bool {
		if automatic && c.checkCompareProfile(c.ctx, activeProfile) != nil {
			blocked = networks.WhatsAppReceiptWithheld
			return false
		}
		accounts, _, err := c.reads.ProfileAccounts(c.ctx, profileID)
		if err != nil {
			blocked = networks.WhatsAppReceiptUnavailable
			return false
		}
		current, err := c.graph.SeenTargetInAccounts(c.ctx, key, accounts)
		if err != nil || current == nil || *current != *t {
			blocked = networks.WhatsAppReceiptUnavailable
			return false
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if !c.storyReceiptAllowedLocked(automatic || t.Network == "signal" || t.Network == "instagram") {
			blocked = networks.WhatsAppReceiptWithheld
			return false
		}
		claimed, err = c.graph.ClaimStoryReceipt(c.ctx, key, t)
		if err != nil {
			blocked = networks.WhatsAppReceiptUnavailable
		} else if !claimed {
			blocked = "already_requested"
		}
		return claimed
	}
	defer func() {
		if claimed {
			c.storiesChanged()
		}
	}()
	switch t.Network {
	case "messenger":
		outcome := c.markMessengerStorySeen(t, permit)
		if blocked != "" {
			outcome = blocked
		}
		return reply(outcome), nil
	case "instagram":
		outcome := c.markInstagramStorySeen(t, permit)
		if blocked != "" {
			outcome = blocked
		}
		return reply(outcome), nil
	case "signal":
		outcome := c.markSignalStorySeen(t, permit)
		if blocked != "" {
			outcome = blocked
		}
		return reply(outcome), nil
	case "whatsapp":
		outcome := c.markWhatsAppStatusSeen(t, permit)
		if blocked != "" {
			outcome = blocked
		}
		c.log.Debug().Str("outcome", string(outcome)).Msg("WhatsApp status receipt request")
		return reply(outcome), nil
	case "telegram":
		if t.Stub {
			return nil, errors.New("load this story before marking it seen")
		}
		if networks.Graph.TelegramMarkStorySeen == nil {
			return nil, errors.New("Telegram is not part of this build")
		}
		acc, err := c.Store.GetAccount(c.ctx, t.AccountID)
		if err != nil || acc == nil || acc.Network != "telegram" {
			return nil, errors.New("the Telegram account is gone")
		}
		login, err := c.bridgeLogin(acc)
		if err != nil {
			return nil, err
		}
		if !login.Client.IsLoggedIn() {
			return reply(networks.WhatsAppReceiptDisconnected), nil
		}
		if err = networks.Graph.TelegramMarkStorySeen(c.ctx, login, t.UserID, t.AccessHash, t.StoryID, permit); err != nil {
			return nil, err
		}
		if blocked != "" {
			return reply(blocked), nil
		}
		c.log.Info().Msg("Marked a Telegram story seen")
		return nil, nil
	}
	return nil, errors.New("this story cannot be marked seen")
}

func (c *Core) markWhatsAppStatusSeen(target *graph.SeenTarget, permit networks.StoryReceiptPermit) networks.WhatsAppStoryReceipt {
	send := networks.Graph.WhatsAppMarkStatusSeen
	if send == nil {
		return networks.WhatsAppReceiptUnavailable
	}
	item, err := c.reads.ItemByNativeID(c.ctx, target.ItemNativeID)
	if err != nil || item == nil || item.AccountID != target.AccountID || item.Kind != store.KindStory {
		return networks.WhatsAppReceiptUnavailable
	}
	account, err := c.reads.GetAccount(c.ctx, target.AccountID)
	if err != nil || account == nil || account.Network != "whatsapp" || account.LoginID == "" {
		return networks.WhatsAppReceiptUnavailable
	}
	conversation, err := c.reads.GetConversation(c.ctx, item.ConversationID)
	if err != nil || conversation == nil || conversation.Kind != store.KindStoryFeed || conversation.AccountID != account.ID {
		return networks.WhatsAppReceiptUnavailable
	}
	bridgeID, portal, ok := localmx.ParseRoomID(id.RoomID(conversation.NativeID))
	if !ok || bridgeID != account.BridgeID || portal.ID != "status@broadcast" || portal.Receiver != networkid.UserLoginID(account.LoginID) {
		return networks.WhatsAppReceiptUnavailable
	}
	bridge, err := c.bridge(bridgeID)
	if err != nil {
		return networks.WhatsAppReceiptDisconnected
	}
	login := bridge.br.GetCachedUserLoginByID(portal.Receiver)
	if login == nil || login.Client == nil {
		return networks.WhatsAppReceiptDisconnected
	}
	message, err := bridge.br.DB.Message.GetPartByMXID(c.ctx, id.EventID(target.ItemNativeID))
	if err != nil || message == nil || message.Room != portal {
		return networks.WhatsAppReceiptUnavailable
	}
	return send(c.ctx, login, message.ID, permit)
}
