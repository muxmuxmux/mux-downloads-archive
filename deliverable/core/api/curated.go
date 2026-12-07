package api

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"most/core/store"
	"most/core/wakepolicy"
)

// User-curated thread state (views.md "Drafts", "Archive", "Reminders and snooze"): composer
// drafts saved as the user types, the local archive, and reminders and snoozes with their timer.

// draftDelay is how long typing must pause before a draft is written.
const draftDelay = 600 * time.Millisecond

// drafts debounces composer drafts: the UI sends every change, and the core writes the latest text
// once typing pauses. Reads see unwritten text.
type drafts struct {
	mu      sync.Mutex
	pending map[string]store.ComposerDraft
	timers  map[string]*time.Timer
	// keys remembers the key each thread's draft was saved under this session.
	keys map[string]string
}

func (c *Core) draftKey(p draftParams) (string, error) {
	if p.ConversationID == 0 && p.ThreadID == "" {
		return "", errors.New("thread_id or conversation_id is required")
	}
	if p.ConversationID == 0 {
		c.drafts.mu.Lock()
		k, ok := c.drafts.keys[p.ThreadID]
		c.drafts.mu.Unlock()
		if ok {
			return k, nil
		}
	}
	k, err := c.Store.DraftKey(c.ctx, p.ThreadID, p.ConversationID)
	if err != nil {
		return "", err
	}
	if p.ConversationID == 0 {
		c.drafts.mu.Lock()
		if c.drafts.keys == nil {
			c.drafts.keys = map[string]string{}
		}
		c.drafts.keys[p.ThreadID] = k
		c.drafts.mu.Unlock()
	}
	return k, nil
}

func (c *Core) getDraft(key string) (string, error) {
	draft, err := c.getComposerDraft(key)
	return draft.Text, err
}

func (c *Core) getComposerDraft(key string) (store.ComposerDraft, error) {
	c.drafts.mu.Lock()
	draft, ok := c.drafts.pending[key]
	c.drafts.mu.Unlock()
	if ok {
		return draft, nil
	}
	return c.Store.ComposerDraft(c.ctx, key)
}

// setComposerDraft records a draft. Empty text deletes it at once.
func (c *Core) setComposerDraft(key string, draft store.ComposerDraft) error {
	if err := draft.Validate(); err != nil {
		return err
	}
	c.emailDraftTouched(key) // email thread drafts also go to Gmail (email.md, Drafts)
	d := &c.drafts
	d.mu.Lock()
	if t := d.timers[key]; t != nil {
		t.Stop()
		delete(d.timers, key)
	}
	if draft.Text == "" {
		delete(d.pending, key)
		err := c.Store.SetComposerDraft(c.ctx, key, draft)
		d.mu.Unlock()
		if err == nil {
			c.publishHubChanged()
		}
		return err
	}
	if d.pending == nil {
		d.pending, d.timers = map[string]store.ComposerDraft{}, map[string]*time.Timer{}
	}
	d.pending[key] = draft
	d.timers[key] = time.AfterFunc(draftDelay, func() { c.flushDraft(key) })
	d.mu.Unlock()
	return nil
}

func (c *Core) flushDraft(key string) {
	d := &c.drafts
	d.mu.Lock()
	draft, ok := d.pending[key]
	delete(d.pending, key)
	delete(d.timers, key)
	if !ok {
		d.mu.Unlock()
		return
	}
	// Not c.ctx: a draft typed just before shutdown is still written.
	err := c.Store.SetComposerDraft(context.Background(), key, draft)
	d.mu.Unlock()
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to save draft")
		return
	}
	c.publishHubChanged()
}

// flushDrafts writes every pending draft now, at shutdown.
func (c *Core) flushDrafts() {
	d := &c.drafts
	d.mu.Lock()
	keys := make([]string, 0, len(d.pending))
	for k, t := range d.timers {
		t.Stop()
		keys = append(keys, k)
	}
	d.mu.Unlock()
	for _, k := range keys {
		c.flushDraft(k)
	}
}

// clearConversationDraft deletes a conversation's draft after a send (views.md "Drafts").
func (c *Core) clearConversationDraft(convID int64) {
	key, err := c.Store.ConversationKey(c.ctx, convID)
	if err == nil {
		err = c.setComposerDraft(key, store.ComposerDraft{})
	}
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to clear draft")
	}
}

type draftParams struct {
	ThreadID       string `json:"thread_id"`
	ConversationID int64  `json:"conversation_id"`
	store.ComposerDraft
}

// reminderParams snoozes a thread until DueTS (views.md "Reminders and snooze"). Older clients also
// send notify and archive; every snooze notifies and hides the thread, so they are ignored.
type reminderParams struct {
	threadParams
	DueTS int64 `json:"due_ts"`
}

// threadState is a thread's archive and reminder state, for the screens' thread menu.
type threadState struct {
	ThreadID string          `json:"thread_id"`
	Archived bool            `json:"archived"`
	Reminder *store.Reminder `json:"reminder,omitempty"`
	Labels   []int64         `json:"labels"`
}

func (c *Core) threadState(tid string) (*threadState, error) {
	st := &threadState{ThreadID: tid}
	// The read pool: a chat opening never queues behind writers waiting for the write gate
	// (architecture.md "The UI's reads").
	t, err := c.reads.GetThread(c.ctx, tid)
	if err != nil {
		return nil, err
	}
	if t != nil {
		st.Archived, st.Reminder, st.Labels = t.Archived, t.Reminder, t.Labels
	}
	if st.Labels == nil {
		st.Labels = []int64{}
	}
	return st, nil
}

// handleCurated answers the draft, archive, reminder and timer methods; ok is false for any other.
func (c *Core) handleCurated(method string, params json.RawMessage) (result any, ok bool, err error) {
	ctx := c.ctx
	ok = true
	switch method {
	case "draft.get", "draft.set":
		p, err := parse[draftParams](params)
		if err != nil {
			return nil, ok, err
		}
		key, err := c.draftKey(p)
		if err != nil {
			return nil, ok, err
		}
		if method == "draft.set" {
			return nil, ok, c.setComposerDraft(key, p.ComposerDraft)
		}
		draft, err := c.getComposerDraft(key)
		return draft, ok, err

	case "thread.state":
		p, err := parse[threadParams](params)
		if err != nil {
			return nil, ok, err
		}
		tid, err := c.resolveThread(p)
		if err != nil {
			return nil, ok, err
		}
		st, err := c.threadState(tid)
		return st, ok, err

	case "thread.archive", "thread.unarchive":
		p, err := parse[threadParams](params)
		if err != nil {
			return nil, ok, err
		}
		tid, err := c.resolveThread(p)
		if err != nil {
			return nil, ok, err
		}
		if method == "thread.archive" {
			err = c.Store.ArchiveThreadAt(ctx, tid, c.now().UnixMilli())
		} else {
			err = c.Store.UnarchiveThread(ctx, tid)
		}
		if err != nil {
			return nil, ok, err
		}
		c.publishHubChanged()
		st, err := c.threadState(tid)
		return st, ok, err

	case "reminder.set":
		p, err := parse[reminderParams](params)
		if err != nil {
			return nil, ok, err
		}
		tid, err := c.resolveThread(p.threadParams)
		if err != nil {
			return nil, ok, err
		}
		nowTS := c.now().UnixMilli()
		if p.DueTS <= nowTS {
			return nil, ok, errors.New("the snooze time is in the past")
		}
		if _, err = c.Store.ClearReminder(ctx, tid); err != nil {
			return nil, ok, err
		}
		if err = c.Store.SetReminderAt(ctx, tid, p.DueTS, true, true, nowTS); err != nil {
			return nil, ok, err
		}
		if err = c.Store.ArchiveThreadAt(ctx, tid, nowTS); err != nil {
			return nil, ok, err
		}
		c.remindersChanged()
		st, err := c.threadState(tid)
		return st, ok, err

	case "reminder.clear":
		p, err := parse[threadParams](params)
		if err != nil {
			return nil, ok, err
		}
		tid, err := c.resolveThread(p)
		if err != nil {
			return nil, ok, err
		}
		r, err := c.Store.ClearReminder(ctx, tid)
		if err != nil {
			return nil, ok, err
		}
		if r != nil && r.Archive && r.FiredTS == 0 {
			// Unsnooze: the thread was hidden only until the snooze.
			if err = c.Store.UnarchiveThread(ctx, tid); err != nil {
				return nil, ok, err
			}
		}
		c.remindersChanged()
		st, err := c.threadState(tid)
		return st, ok, err

	case "labels.list":
		labels, err := c.reads.ListLabels(ctx)
		return map[string]any{"labels": labels, "colors": store.LabelColors}, ok, err

	case "labels.create", "labels.update", "labels.delete":
		p, err := parse[struct {
			ID    int64  `json:"id"`
			Name  string `json:"name"`
			Color string `json:"color"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		var res any
		switch method {
		case "labels.create":
			res, err = c.Store.CreateLabel(ctx, p.Name, p.Color)
		case "labels.update":
			err = c.Store.UpdateLabel(ctx, p.ID, p.Name, p.Color)
		default:
			err = c.Store.DeleteLabel(ctx, p.ID)
		}
		if err != nil {
			return nil, ok, err
		}
		c.publishHubChanged()
		return res, ok, nil

	case "thread.set_labels":
		p, err := parse[struct {
			threadParams
			LabelIDs []int64 `json:"label_ids"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		tid, err := c.resolveThread(p.threadParams)
		if err != nil {
			return nil, ok, err
		}
		if err = c.Store.SetThreadLabels(ctx, tid, p.LabelIDs); err != nil {
			return nil, ok, err
		}
		c.publishHubChanged()
		st, err := c.threadState(tid)
		return st, ok, err

	case "timers.tick":
		c.mu.Lock()
		ready := c.ready
		c.mu.Unlock()
		if ready { // before that, the loop fires them once the UI listens
			started := time.Now()
			ran := c.runDue("alarm")
			trigger := wakepolicy.TriggerAlarm
			if len(ran) == 1 && ran[0] == "keepalive" {
				trigger = wakepolicy.TriggerKeepalive
			}
			c.recordWake(trigger, ran, started)
		}
		next, exact, err := c.nextWake()
		return map[string]any{"due_ts": next, "exact": exact}, ok, err

	case "timers.next":
		next, exact, err := c.nextWake()
		return map[string]any{"due_ts": next, "exact": exact}, ok, err
	}
	return nil, false, nil
}

// ---- the reminder timer ----

// remindersChanged wakes the timer loop and tells the UI and the platform's alarm.
func (c *Core) remindersChanged() {
	c.wakeReminderLoop()
	c.publishHubChanged()
	c.publishNextTimer()
}

// timerDue is one on-device schedule's next due time (0 for none). Exact schedules are work the
// user expects at its time, or a connection that drops without it; only they may wake a sleeping
// phone with the exact alarm. Polls run whenever the core is awake anyway: while the app is open,
// at a keepalive pass, or when the device wakes (architecture.md "Timers and wake-ups").
type timerDue struct {
	owner string
	due   int64
	exact bool
}

// timerDues lists every schedule the core keeps.
func (c *Core) timerDues() ([]timerDue, error) {
	snooze, err := c.Store.NextReminderDue(c.ctx)
	if err != nil {
		return nil, err
	}
	return []timerDue{
		{"snooze", snooze, true},
		// Send later (outbound.md).
		{"send_later", c.nextScheduledDue(), true},
		// Telegram, WhatsApp and Messenger drop a socket left idle while the CPU sleeps
		// (chat-networks.md "Telegram keepalive").
		{"keepalive", c.keepaliveDue(), true},
		// Profile summaries come due at schedule edges (chat-networks.md "Profiles and notifications").
		{"profile_edge", c.nextProfileEdge(), true},
		// Event starts move event threads in the hub; event reminders (calendar-meetings.md).
		{"calendar", c.nextCalendarDue(), true},
		// The mux assistant's scheduled follow-ups (mux-ai.md "Scheduled follow-ups").
		{"muxai_followup", c.nextMuxAIFollowupDue(), true},
		// Graph's 9:00 announcement, only on a day with something to announce (graph.md).
		{"graph", c.nextGraphDue(), true},
		// Tracking's check-in and leave-for-the-airport reminders (tracking.md).
		{"tracking_reminder", c.nextTrackingReminder(), true},
		// Polls: directory steps (directory.md "Scheduler"), GitHub's inbox (github.md "Sync") and
		// message requests (requests.md).
		{"directory", c.nextDirectoryDue(), false},
		{"account_history", c.nextAccountHistoryDue(), false},
		{"github", c.nextGitHubDue(), false},
		{"requests", c.nextRequestsDue(), false},
		// Sender-logo lookups (sender-logos.md "Lookups and caching").
		{"logos", c.nextLogosDue(), false},
		// Email signatures (email.md "Signatures").
		{"signatures", c.nextSigsDue(), false},
		// Tracking's live-update polls (tracking.md "Polling").
		{"tracking", c.nextTrackingPoll(), false},
		{"tracking_lookback", c.nextTrackingLookback(), false},
		// Android Live Updates' ticks (tracking.md "How it updates").
		{"tracking_live", c.nextLiveTick(), false},
	}, nil
}

// earliestDue is the earliest due time among the exact schedules (exact) or all of them, and its
// owner; 0 and "" when nothing is scheduled.
func earliestDue(dues []timerDue, exactOnly bool) (int64, string) {
	var next int64
	owner := ""
	for _, d := range dues {
		if d.due > 0 && (d.exact || !exactOnly) && (next == 0 || d.due < next) {
			next, owner = d.due, d.owner
		}
	}
	return next, owner
}

// nextTimerDue is when the platform must wake the core with its exact alarm: the earliest exact
// schedule. Polls never set it. 0 means nothing is scheduled.
func (c *Core) nextTimerDue() (int64, error) {
	dues, err := c.timerDues()
	if err != nil {
		return 0, err
	}
	next, owner := earliestDue(dues, true)
	if next > 0 {
		c.log.Debug().Str("owner", owner).Time("due", time.UnixMilli(next)).Msg("Next exact wake-up")
	}
	return next, nil
}

// nextWake is the alarm the platform should hold: its time and whether it must be exact
// (battery.md "Alarms on Android"). Exact schedules and a connection check under 5 minutes are
// exact. A longer check is not: it is requested at 4/7 of the interval after the last check, because
// Android may deliver an inexact alarm up to 75 % of its delay late, so it still lands by the
// check's due time. Counting from the last check keeps the time the same across re-arms. An exact
// schedule before the check's due time takes the alarm instead; its wake-up runs the check early.
func (c *Core) nextWake() (int64, bool, error) {
	dues, err := c.timerDues()
	if err != nil {
		return 0, false, err
	}
	var inexact int64
	for _, d := range dues {
		if d.owner == "keepalive" && d.due > 0 {
			if dec := c.wakeDecision(); !dec.Exact {
				inexact = dec.Connection().Milliseconds()
			}
		}
	}
	due, exact, owner := chooseWake(time.Now().UnixMilli(), dues, inexact)
	if due > 0 {
		c.log.Debug().Str("owner", owner).Bool("exact", exact).Time("due", time.UnixMilli(due)).Msg("Next wake-up")
	}
	return due, exact, nil
}

// chooseWake picks the alarm from the schedules at now: the earliest exact schedule, or, for a
// keepalive with an inexact interval (0: exact), an inexact alarm at 4/7 of the interval after the
// last check, unless an exact schedule falls before the keepalive's due time.
func chooseWake(now int64, dues []timerDue, inexactInterval int64) (int64, bool, string) {
	var others []timerDue
	var keepalive int64
	for _, d := range dues {
		if d.owner == "keepalive" {
			keepalive = d.due
		} else {
			others = append(others, d)
		}
	}
	if keepalive > 0 && inexactInterval > 0 {
		exactNext, owner := earliestDue(others, true)
		if exactNext == 0 || exactNext > keepalive {
			return max(now, keepalive-inexactInterval*3/7), false, "keepalive"
		}
		return exactNext, true, owner
	}
	due, owner := earliestDue(dues, true)
	return due, true, owner
}

// nextLoopDue is when the core's own timer loop next runs something, polls included. Its Go timer
// only runs while the CPU is awake, so a poll never wakes a sleeping phone. Polls the wake policy
// holds count from when they may run (battery.md "Polls").
func (c *Core) nextLoopDue() (int64, error) {
	dues, err := c.timerDues()
	if err != nil {
		return 0, err
	}
	if held := c.pollsHeldUntil(); held != 0 {
		kept := make([]timerDue, 0, len(dues))
		for _, d := range dues {
			if !d.exact {
				if held < 0 {
					continue
				}
				d.due = max(d.due, held)
			}
			kept = append(kept, d)
		}
		dues = kept
	}
	next, _ := earliestDue(dues, false)
	return next, nil
}

// publishNextTimer tells the platform when to wake the core next, so Android can set its alarm
// (apps.md "Reminders and alarms"). 0 means nothing is scheduled.
func (c *Core) publishNextTimer() {
	// Whatever moved the platform's alarm moves the timer loop's wait too.
	c.wakeReminderLoop()
	next, exact, err := c.nextWake()
	if err != nil {
		return
	}
	c.publish(map[string]any{"type": "timers.next", "due_ts": next, "exact": exact})
}

// runDue runs every schedule that is due and reports what ran, for the wake history. Polls run only
// when the wake policy allows a poll pass (battery.md "Polls").
func (c *Core) runDue(reason string) []string {
	var ran []string
	// A nearby grace that ran out while the CPU slept ends now.
	c.nearbyCheck()
	allowed := c.pollsAllowed()
	soon := time.Now().Add(5 * time.Second).UnixMilli()
	pollDue := false
	if dues, err := c.timerDues(); err == nil {
		for _, d := range dues {
			if d.owner == "keepalive" || d.due <= 0 || d.due > soon {
				continue
			}
			if !d.exact {
				pollDue = true
				if !allowed {
					continue
				}
			}
			ran = append(ran, d.owner)
		}
	}
	c.fireDueReminders()
	c.runScheduled(reason)
	// LocalSend and KDE Connect piggyback on this wake-up instead of keeping timers in the background.
	c.nearbyMaintain()
	if c.runKeepaliveIfDue(reason) {
		ran = append([]string{"keepalive"}, ran...)
	}
	if allowed {
		if pollDue {
			c.markPollPass()
		}
		c.runDirectory(reason)
		c.runAccountHistory()
		c.runGitHub(reason)
		c.pollRequests()
		c.runLogos()
		c.runSignatures()
		c.pollTracking()
		c.runTrackingLookback()
		c.runLiveTick()
	}
	c.fireProfileSummaries()
	c.fireTracking()
	c.fireCalendar()
	c.fireMuxAIFollowups()
	c.fireGraph(allowed)
	return ran
}

// reminderBackstop bounds one wait of the timer loop. The loop sleeps until the next schedule is
// due; the monotonic clock a Go timer runs on stops while the device sleeps, so every wake signal
// (device.state, app.visible, a change of a schedule) re-arms it, Android's exact alarm calls
// timers.tick at the due time, and this backstop catches a wake that sent no signal.
const reminderBackstop = 15 * time.Minute

// reminderWait is how long the timer loop sleeps at now with next (Unix ms, 0 for nothing) due.
func reminderWait(now time.Time, next int64) time.Duration {
	if next <= 0 {
		return reminderBackstop
	}
	return min(reminderBackstop, max(0, time.UnixMilli(next).Sub(now)))
}

// wakeReminderLoop makes the timer loop read the wall clock and its schedules again now.
func (c *Core) wakeReminderLoop() {
	select {
	case c.reminderWake <- struct{}{}:
	default:
	}
}

// reminderLoop fires reminders at their time: it waits for the next due schedule rather than
// polling (see reminderBackstop).
func (c *Core) reminderLoop() {
	defer c.peopleWG.Done()
	for {
		var next int64
		if n, err := c.nextLoopDue(); err == nil {
			next = n
		}
		timer := time.NewTimer(reminderWait(c.now(), next))
		select {
		case <-c.ctx.Done():
			timer.Stop()
			return
		case <-c.reminderWake:
			timer.Stop()
		case <-timer.C:
			started := time.Now()
			if ran := c.runDue("timer"); len(ran) > 0 {
				c.recordWake(wakepolicy.TriggerTimer, ran, started)
			}
		}
	}
}

// fireDueReminders fires every reminder that is due (views.md "Reminders and snooze"): the thread
// returns to the hub, marked, at the top; a reminder also posts a notification. Reminders that came
// due while the device was off fire on the first call after start.
func (c *Core) fireDueReminders() {
	c.reminderMu.Lock()
	defer c.reminderMu.Unlock()
	ts := c.now().UnixMilli()
	due, err := c.Store.DueReminders(c.ctx, ts)
	if err != nil || len(due) == 0 {
		if err != nil && c.ctx.Err() == nil {
			c.log.Warn().Err(err).Msg("Failed to read due reminders")
		}
		return
	}
	for _, r := range due {
		if err = c.fireReminder(r, ts); err != nil {
			c.log.Warn().Err(err).Msg("Failed to fire reminder")
		}
	}
	c.publishHubChanged()
	c.publishNextTimer()
}

func (c *Core) fireReminder(r *store.Reminder, ts int64) error {
	if r.ThreadID == "" {
		// The thread is not on this device (any more).
		return c.Store.DeleteReminder(c.ctx, r.Key)
	}
	t, err := c.Store.GetThread(c.ctx, r.ThreadID)
	if err != nil {
		return err
	}
	if t == nil {
		return c.Store.DeleteReminder(c.ctx, r.Key)
	}
	if r.Archive {
		if err = c.Store.UnarchiveThread(c.ctx, r.ThreadID); err != nil {
			return err
		}
	}
	if err = c.Store.MarkReminderFired(c.ctx, r.Key, ts); err != nil {
		return err
	}
	c.log.Info().Str("thread_id", r.ThreadID).Msg("Snooze fired")
	// Every snooze notifies (views.md "Reminders and snooze").
	evt := map[string]any{"type": "reminder.fired", "thread_id": r.ThreadID, "title": t.Title,
		"conversation_id": t.ConversationID, "kind": t.Kind, "network": t.PreviewNetwork, "avatar": t.Avatar}
	if conv, err := c.Store.GetConversation(c.ctx, t.ConversationID); err == nil {
		category := conversationNoticeCategory(conv)
		if conv != nil && (conv.Kind == "tracking" || conv.Network == "tracking") {
			category = c.trackingConversationNotice(c.ctx, conv.ID)
		}
		evt["category"], evt["notice_ts"] = category, r.DueTS
		evt["notify"] = c.noticeAllowed(c.ctx, category, r.DueTS)
	}
	if t.PersonID != nil {
		evt["person_id"] = *t.PersonID
	}
	if t.GroupID != 0 {
		evt["group_id"] = t.GroupID
	}
	c.publish(evt)
	return nil
}

// clearFiredReminder runs when the user reads a conversation (views.md "Reminders and snooze"). A
// fired snooze's mark goes. A pending snooze whose thread had a new message since it was set ends
// too: the user has seen the chat, so it does not fire later.
func (c *Core) clearFiredReminder(convID int64) {
	r, err := c.Store.ReminderOfConversation(c.ctx, convID)
	if err != nil || r == nil {
		return
	}
	if r.FiredTS == 0 {
		t, err := c.Store.GetThread(c.ctx, r.ThreadID)
		if err != nil || t == nil || t.LastActivityTS <= r.CreatedTS {
			return
		}
	}
	if err = c.Store.DeleteReminder(c.ctx, r.Key); err == nil {
		c.publishHubChanged()
		if r.FiredTS == 0 {
			c.remindersChanged()
		}
	}
}
