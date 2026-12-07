package api

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"
	_ "time/tzdata" // schedules need zones even where the system has no zoneinfo

	"most/core/store"
)

// Profiles (views.md "Profiles"): the profile requests, the notification decision for incoming
// messages (chat-networks.md "Profiles and notifications") and the summaries at schedule edges.

// profileState holds the phone's time zone, which schedules are read in. Go's time.Local is UTC on
// Android, because apps get no TZ, so the app tells the core its zone.
type profileState struct {
	mu  sync.Mutex
	loc *time.Location
}

const quietPref = "notify.quiet"

func (c *Core) location() *time.Location {
	c.profiles.mu.Lock()
	defer c.profiles.mu.Unlock()
	if c.profiles.loc != nil {
		return c.profiles.loc
	}
	if c.cfg.Location != nil {
		return c.cfg.Location
	}
	return time.Local
}

func (c *Core) quiet(ctx context.Context) (*store.Quiet, error) {
	prefs, err := c.Store.Prefs(ctx, "")
	if err != nil {
		return nil, err
	}
	return store.ParseQuiet(prefs[quietPref]), nil
}

// profileList is the switcher's and the editor's view of the profiles.
type profileList struct {
	Profiles         []*store.Profile `json:"profiles"`
	EverythingUnread int              `json:"everything_unread"`
	Quiet            *store.Quiet     `json:"quiet"`
}

// listProfiles answers profiles.list from the read pool (architecture.md "The UI's reads").
func (c *Core) listProfiles(ctx context.Context) (*profileList, error) {
	ps, err := c.reads.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	unread, err := c.reads.ProfileUnread(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		p.UnreadThreads = unread[p.ID]
	}
	prefs, err := c.reads.Prefs(ctx, "")
	if err != nil {
		return nil, err
	}
	q := store.ParseQuiet(prefs[quietPref])
	return &profileList{Profiles: ps, EverythingUnread: unread[store.EverythingProfile], Quiet: q}, nil
}

// profilesChanged tells the UI that profiles, and so every scoped list, changed, and re-arms the
// timer for summary edges.
func (c *Core) profilesChanged() {
	c.publish(map[string]any{"type": "profiles.changed"})
	c.publishHubChanged()
	c.publishNextTimer()
}

func (c *Core) handleProfiles(method string, params json.RawMessage) (result any, ok bool, err error) {
	ctx := c.ctx
	ok = true
	switch method {
	case "profiles.list":
		res, err := c.listProfiles(ctx)
		return res, ok, err

	case "profiles.create":
		p, err := parse[struct {
			Name  string `json:"name"`
			Icon  string `json:"icon"`
			Color string `json:"color"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		prof, err := c.Store.CreateProfile(ctx, p.Name, p.Icon, p.Color)
		if err == nil {
			c.profilesChanged()
		}
		return prof, ok, err

	case "profiles.update":
		p, err := parse[struct {
			ID string `json:"id"`
			store.ProfileSettings
		}](params)
		if err != nil {
			return nil, ok, err
		}
		prof, err := c.Store.UpdateProfile(ctx, p.ID, p.ProfileSettings)
		if err == nil {
			c.profilesChanged()
		}
		return prof, ok, err

	case "profiles.delete":
		p, err := parse[struct {
			ID string `json:"id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.Store.DeleteProfile(ctx, p.ID); err == nil {
			c.mcpForget(p.ID, "")
			c.profilesChanged()
		}
		return nil, ok, err

	case "profiles.reorder":
		p, err := parse[struct {
			IDs []string `json:"ids"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.Store.ReorderProfiles(ctx, p.IDs); err == nil {
			c.profilesChanged()
		}
		return nil, ok, err

	case "profiles.set_account":
		p, err := parse[struct {
			ProfileID string `json:"profile_id"`
			AccountID string `json:"account_id"`
			Member    bool   `json:"member"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if p.AccountID == "" {
			return nil, ok, errors.New("account_id is required")
		}
		if err = c.Store.SetAccountMember(ctx, p.ProfileID, p.AccountID, p.Member); err == nil {
			c.profilesChanged()
		}
		return nil, ok, err

	case "profiles.set_person":
		p, err := parse[struct {
			ProfileID string `json:"profile_id"`
			PersonID  int64  `json:"person_id"`
			Member    bool   `json:"member"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.Store.SetPersonMember(ctx, p.ProfileID, p.PersonID, p.Member); err == nil {
			c.profilesChanged()
		}
		return nil, ok, err

	case "profiles.assign":
		// An empty profile_id returns the thread to automatic.
		p, err := parse[struct {
			threadParams
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		tid, err := c.threadIDOf(p.threadParams)
		if err != nil {
			return nil, ok, err
		}
		if err = c.Store.AssignThread(ctx, tid, p.ProfileID); err == nil {
			c.profilesChanged()
		}
		return nil, ok, err

	case "profiles.exclude":
		p, err := parse[struct {
			threadParams
			ProfileID string `json:"profile_id"`
			Excluded  bool   `json:"excluded"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		tid, err := c.threadIDOf(p.threadParams)
		if err != nil {
			return nil, ok, err
		}
		if err = c.Store.ExcludeThread(ctx, tid, p.ProfileID, p.Excluded); err == nil {
			c.profilesChanged()
		}
		return nil, ok, err

	case "profiles.of_thread":
		p, err := parse[threadParams](params)
		if err != nil {
			return nil, ok, err
		}
		tid, err := c.threadIDOf(p)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.Store.ProfilesOfThread(ctx, tid)
		return res, ok, err

	case "profiles.matches":
		p, err := parse[struct {
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.Store.ProfileMatches(ctx, p.ProfileID)
		if res == nil && err == nil {
			res = []*store.ProfileMatch{}
		}
		return res, ok, err

	case "profiles.set_quiet":
		p, err := parse[struct {
			Windows []store.Window `json:"windows"`
			Mode    string         `json:"mode"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		q := &store.Quiet{Windows: p.Windows, Mode: p.Mode, SummaryTS: c.now().UnixMilli()}
		if q.Windows == nil {
			q.Windows = []store.Window{}
		}
		if err = store.ValidateWindows(q.Windows); err != nil {
			return nil, ok, err
		}
		if q.Mode != "silent" && q.Mode != "summary" && q.Mode != "mute" {
			return nil, ok, errors.New("mode must be silent, summary or mute")
		}
		val := q.Encode()
		if len(q.Windows) == 0 {
			val = ""
		}
		if err = c.Store.SetPref(ctx, "", quietPref, val); err == nil {
			c.profilesChanged()
		}
		return q, ok, err

	case "device.timezone":
		p, err := parse[struct {
			Zone string `json:"zone"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		loc, err := time.LoadLocation(p.Zone)
		if err != nil {
			return nil, ok, err
		}
		c.profiles.mu.Lock()
		c.profiles.loc = loc
		c.profiles.mu.Unlock()
		c.publishNextTimer()
		return nil, ok, nil
	}
	return nil, false, nil
}

// threadIDOf names a thread by its ID or by one of its conversations.
func (c *Core) threadIDOf(p threadParams) (string, error) {
	if p.ThreadID != "" {
		return p.ThreadID, nil
	}
	if p.ConversationID == 0 {
		return "", errors.New("thread_id or conversation_id is required")
	}
	conv, err := c.Store.ConversationLite(c.ctx, p.ConversationID)
	if err != nil {
		return "", err
	}
	if conv == nil {
		return "", errors.New("no such conversation")
	}
	return store.ThreadIDOf(conv), nil
}

// ---- delivery of incoming messages ----

// delivery decides how a message that the notification policy lets through is delivered, by the
// profiles of its conversation (chat-networks.md "Profiles and notifications").
func (c *Core) delivery(ctx context.Context, convID int64, at time.Time, call bool) (store.Delivery, *store.Membership, error) {
	conv, err := c.Store.ConversationLite(ctx, convID)
	if err != nil || conv == nil {
		m, _ := c.Store.LoadMembership(ctx)
		return store.Delivery{Level: store.LevelLoud, ProfileID: store.GlobalProfile}, m, err
	}
	return c.deliveryOf(ctx, conv, at, call)
}

// deliveryOf is delivery for a conversation already loaded, or one a request stands for
// (requests.md "Notifications").
func (c *Core) deliveryOf(ctx context.Context, conv *store.Conversation, at time.Time, call bool) (store.Delivery, *store.Membership, error) {
	m, err := c.Store.LoadMembership(ctx)
	if err != nil {
		return store.Delivery{}, nil, err
	}
	q, err := c.quiet(ctx)
	if err != nil {
		return store.Delivery{}, nil, err
	}
	return m.Decide(conv, at, c.location(), q, call), m, nil
}

// deliveryFieldsOf formats the event's profile fields: delivery, the owning profile with its
// name and colour (empty for Global), and every profile of the conversation.
func (c *Core) deliveryFieldsOf(d store.Delivery, m *store.Membership, err error) (map[string]any, bool) {
	if err != nil || m == nil {
		c.log.Warn().Err(err).Msg("Profile delivery failed; notifying normally")
		return map[string]any{"delivery": "loud"}, true
	}
	out := map[string]any{"delivery": d.Level.String(), "profiles": d.Profiles}
	if p := m.Profile(d.ProfileID); p != nil {
		if d.ProfileID != store.GlobalProfile {
			out["profile_id"], out["profile_name"], out["profile_color"] = p.ID, p.Name, p.Color
		} else if m.HasCustom() {
			// Global names itself too while there are custom profiles; it keeps the per-source
			// channels, so it carries no profile_id (apps.md "Android notifications").
			out["profile_name"], out["profile_color"] = p.Name, p.Color
		}
	}
	return out, d.Level >= store.LevelSilent
}

// ---- summaries ----

// nextProfileEdge is the next time a summary may be due: the next schedule start of a profile
// that summarises outside its schedule, or the next end of quiet hours that summarise. 0 is none.
func (c *Core) nextProfileEdge() int64 {
	ctx := c.ctx
	now := time.Now()
	loc := c.location()
	var next int64
	consider := func(t time.Time, ok bool) {
		if ok && (next == 0 || t.UnixMilli() < next) {
			next = t.UnixMilli()
		}
	}
	ps, err := c.Store.ListProfiles(ctx)
	if err != nil {
		return 0
	}
	for _, p := range ps {
		if p.Outside == "summary" && len(p.Schedule) > 0 {
			consider(store.NextStart(store.Intervals(p.Schedule, now, loc), now))
		}
	}
	if q, err := c.quiet(ctx); err == nil && q.Mode == "summary" && len(q.Windows) > 0 {
		consider(store.NextEnd(store.Intervals(q.Windows, now, loc), now))
	}
	return next
}

// summaryLine is one chat of a summary.
type summaryLine struct {
	ConversationID int64  `json:"conversation_id,omitempty"`
	BlastID        int64  `json:"blast_id,omitempty"`
	Title          string `json:"title"`
	Count          int    `json:"count"`
	Category       string `json:"category"`
}

// fireProfileSummaries announces the summaries that came due: a profile's at the start of its
// schedule window, quiet hours' at their end. Each held period is announced once. When most was
// off across several periods, one summary covers every held period since the last summary. The
// mark is written after the announcement, so a stop in between announces it again, never loses it.
func (c *Core) fireProfileSummaries() {
	c.summaryMu.Lock()
	defer c.summaryMu.Unlock()
	ctx := c.ctx
	now := c.now()
	loc := c.location()
	ps, err := c.Store.ListProfiles(ctx)
	if err != nil {
		return
	}
	for _, p := range ps {
		if p.Outside != "summary" || len(p.Schedule) == 0 {
			continue
		}
		ivs := store.Intervals(p.Schedule, now, loc)
		cur, in := store.Containing(ivs, now)
		if !in || p.SummaryTS >= cur.Start.UnixMilli() {
			continue
		}
		c.announceHeld(ctx, p, false, profileGaps(ivs, cur, p.SummaryTS))
		if err = c.Store.SetProfileSummaryTS(ctx, p.ID, cur.Start.UnixMilli()); err != nil {
			return
		}
	}
	q, err := c.quiet(ctx)
	if err != nil || q.Mode != "summary" || len(q.Windows) == 0 {
		return
	}
	periods := quietPeriods(store.Intervals(q.Windows, now, loc), now, q.SummaryTS)
	if len(periods) == 0 {
		return
	}
	c.announceHeld(ctx, nil, true, periods)
	q.SummaryTS = periods[len(periods)-1].to
	_ = c.Store.SetPref(ctx, "", quietPref, q.Encode())
}

// heldPeriod is a span [from, to) during which messages were held for a summary.
type heldPeriod struct{ from, to int64 }

// profileGaps are the periods outside a profile's schedule from its last summary (the start of the
// window it was announced for) to the current window cur. Without an earlier summary, only the gap
// just before cur.
func profileGaps(ivs []store.Interval, cur store.Interval, summaryTS int64) []heldPeriod {
	to := cur.Start.UnixMilli()
	if summaryTS <= 0 {
		var from int64
		if prev, ok := store.LastEnded(ivs, cur.Start); ok {
			from = prev.End.UnixMilli()
		}
		return []heldPeriod{{from, to}}
	}
	var out []heldPeriod
	for i, iv := range ivs {
		if iv.End.After(cur.Start) {
			break
		}
		gap := heldPeriod{iv.End.UnixMilli(), to}
		if i+1 < len(ivs) && ivs[i+1].Start.UnixMilli() < to {
			gap.to = ivs[i+1].Start.UnixMilli()
		}
		if gap.to <= summaryTS {
			continue
		}
		gap.from = max(gap.from, summaryTS)
		out = append(out, gap)
	}
	if len(out) == 0 {
		out = append(out, heldPeriod{summaryTS, to})
	}
	return out
}

// quietPeriods are the quiet-hours periods that ended after the last summary, up to now. Without an
// earlier summary, only the last one.
func quietPeriods(ivs []store.Interval, now time.Time, summaryTS int64) []heldPeriod {
	var out []heldPeriod
	for _, iv := range ivs {
		end := iv.End.UnixMilli()
		if iv.End.After(now) || end <= summaryTS {
			continue
		}
		out = append(out, heldPeriod{max(iv.Start.UnixMilli(), summaryTS), end})
	}
	if summaryTS <= 0 && len(out) > 1 {
		out = out[len(out)-1:]
	}
	return out
}

// announceSummary publishes profiles.summary for the conversations whose messages in [from, to)
// were held for this profile (or for quiet hours) and are still unread.
func (c *Core) announceSummary(ctx context.Context, p *store.Profile, quiet bool, from, to int64) {
	c.announceHeld(ctx, p, quiet, []heldPeriod{{from, to}})
}

// announceHeld publishes one profiles.summary for the conversations whose messages in the periods
// were held for this profile (or for quiet hours) and are still unread.
func (c *Core) announceHeld(ctx context.Context, p *store.Profile, quiet bool, periods []heldPeriod) {
	if len(periods) == 0 {
		return
	}
	m, err := c.Store.LoadMembership(ctx)
	if err != nil {
		return
	}
	q, err := c.quiet(ctx)
	if err != nil {
		return
	}
	held := map[int64]int{}
	categories, err := c.notificationCategories(ctx)
	if err != nil {
		return
	}
	blastHeld := map[int64][]store.HeldBlastCount{}
	var order []int64
	convs := map[int64]*store.Conversation{}
	for _, per := range periods {
		if per.to <= per.from {
			continue
		}
		chatStart := categories.earliest(noticeChat, per.to)
		emailStart := categories.earliest(noticeEmail, per.to)
		counts, err := c.Store.HeldCounts(ctx, per.from, per.to, chatStart, emailStart)
		if err != nil {
			return
		}
		blasts, err := c.Store.HeldBlastCounts(ctx, per.from, per.to, chatStart, emailStart)
		if err != nil {
			return
		}
		at := time.UnixMilli(per.to - 1)
		for convID, n := range counts {
			conv, ok := convs[convID]
			if !ok {
				conv, err = c.Store.GetConversation(ctx, convID)
				if err != nil {
					return
				}
				convs[convID] = conv
			}
			if conv == nil || conv.Muted || conv.UnreadCount == 0 {
				continue
			}
			// Only what was held for this summary: the decision at the end of the held period.
			d := m.Decide(conv, at, c.location(), q, false)
			if d.Level != store.LevelSummary || d.Quiet != quiet || (!quiet && d.ProfileID != p.ID) {
				continue
			}
			if _, seen := held[convID]; !seen {
				order = append(order, convID)
			}
			held[convID] += n
			blastHeld[convID] = append(blastHeld[convID], blasts[convID]...)
		}
	}
	var lines []summaryLine
	type blastSummaryKey struct {
		id       int64
		category string
	}
	blastLines := map[blastSummaryKey]summaryLine{}
	total := 0
	for _, convID := range order {
		conv := convs[convID]
		category := conversationNoticeCategory(conv)
		remaining := min(held[convID], conv.UnreadCount)
		for _, b := range blastHeld[convID] {
			n := min(remaining, b.Unseen)
			remaining = max(0, remaining-b.Total)
			if n > 0 {
				key := blastSummaryKey{id: b.GroupID, category: category}
				line := blastLines[key]
				line.BlastID, line.Title, line.Count, line.Category = b.GroupID, b.GroupName, line.Count+n, category
				blastLines[key] = line
				total += n
			}
		}
		if remaining > 0 {
			lines = append(lines, summaryLine{ConversationID: convID, Title: conv.Title, Count: remaining, Category: category})
			total += remaining
		}
	}
	for _, line := range blastLines {
		lines = append(lines, line)
	}
	if total == 0 {
		return
	}
	from, to := periods[0].from, periods[len(periods)-1].to
	evt := map[string]any{"type": "profiles.summary", "quiet": quiet, "from_ts": from, "to_ts": to,
		"total": total, "conversations": lines}
	if p != nil {
		if p.ID != store.GlobalProfile {
			evt["profile_id"] = p.ID
		}
		evt["profile_name"], evt["profile_color"] = p.Name, p.Color
	}
	c.log.Info().Bool("quiet", quiet).Int("total", total).Int("chats", len(lines)).Msg("Profile summary")
	c.publish(evt)
}
