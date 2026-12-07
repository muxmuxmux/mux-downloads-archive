package api

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"most/core/sources/devicecalendar"
	"most/core/store"
)

// The phone calendar (calendar-meetings.md): the platform sends its calendar read, the core's timer
// surfaces events in the inbox at their surface time, and fires event reminders where the user
// turned them on.

// reminderLead is how far ahead of an event its reminders are looked for (a week's alert).
const reminderLead = 7 * 24 * time.Hour

func (c *Core) handleCalendar(method string, params json.RawMessage) (result any, ok bool, err error) {
	ctx := c.ctx
	switch method {
	case "calendar.delivery_estimates", "calendar.delivery_estimate":
		res, err := c.handleCalendarDeliveries(method, params)
		return res, true, err

	case "calendar.subscription_add", "calendar.subscription_update", "calendar.subscription_refresh",
		"calendar.subscription_remove", "calendar.subscription_occurrences":
		res, err := c.handleCalendarSubscription(method, params)
		return res, true, err

	case "calendar.direct_notice_record_save", "calendar.direct_notice_preview", "calendar.direct_notice_confirm",
		"calendar.direct_notice_get", "calendar.direct_notice_retry",
		"calendar.direct_notice_recheck", "calendar.direct_notice_cancel":
		res, err := c.handleCalendarDirectNotice(method, params)
		return res, true, err

	case "calendar.audience_review", "calendar.audience_validate", "calendar.audience_confirm":
		res, err := c.handleCalendarAudience(method, params)
		return res, true, err

	case "calendar.group_invite_candidates":
		req, err := parse[calendarGroupInviteParams](params)
		if err != nil {
			return nil, true, err
		}
		res, err := c.calendarGroupInviteCandidates(req)
		return res, true, err

	case "calendar.email_invites", "calendar.email_invite_for_event", "calendar.email_reply":
		res, err := c.handleEmailCalendar(method, params)
		return res, true, err

	case "calendar.device_sync":
		req, err := parse[devicecalendar.Request](params)
		if err != nil {
			return nil, true, err
		}
		if req.Network == "" {
			req.Network = devicecalendar.NetworkAndroid
		}
		if req.Network != devicecalendar.NetworkAndroid && req.Network != devicecalendar.NetworkMac {
			return nil, true, fmt.Errorf("unknown device calendar network %q", req.Network)
		}
		if err = c.Store.SetSourceStateJSON(ctx, req.Network, "calendars", req.Calendars); err != nil {
			return nil, true, err
		}
		res, err := devicecalendar.Sync(ctx, c.Store, &req)
		if err != nil {
			return nil, true, err
		}
		if req.Network == devicecalendar.NetworkAndroid && req.WindowEnd > req.WindowStart {
			if err := c.Store.SetSourceStateJSON(ctx, req.Network, "notice_sync_window", calendarNoticeSyncWindow{
				Start: req.WindowStart, End: req.WindowEnd, Observed: c.now().UnixMilli(),
			}); err != nil {
				return nil, true, err
			}
		}
		c.log.Info().Str("network", req.Network).Int("calendars", res.Calendars).Int("events", res.Events).
			Int("added", res.Added).Int("changed", res.Changed).Int("removed", res.Removed).Msg("Synced device calendar")
		for _, id := range res.Accounts {
			c.publishAccount(id)
		}
		if res.Added > 0 || res.Changed > 0 || res.Removed > 0 {
			c.markPeopleDirty()
			c.publishHubChanged()
			c.publish(map[string]any{"type": "calendar.changed"})
		}
		c.publish(map[string]any{"type": "calendar.workspace_changed"})
		c.calendarTimerChanged()
		return res, true, nil

	case "calendar.history_next":
		p, err := parse[struct {
			Network string `json:"network"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		network, err := deviceCalendarNetwork(p.Network)
		if err != nil {
			return nil, true, err
		}
		res, err := c.calendarHistoryNext(network)
		return res, true, err

	case "calendar.device_history":
		req, err := parse[devicecalendar.Request](params)
		if err != nil {
			return nil, true, err
		}
		if req.Network, err = deviceCalendarNetwork(req.Network); err != nil {
			return nil, true, err
		}
		res, err := c.calendarHistoryPage(&req)
		return res, true, err

	case "calendar.device_state":
		p, err := parse[struct {
			Network string `json:"network"`
			State   string `json:"state"` // "off" or "error"
			Message string `json:"message"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if p.Network == "" {
			p.Network = devicecalendar.NetworkAndroid
		}
		state, msg := devicecalendar.StateError, p.Message
		if p.State == "off" {
			state, msg = devicecalendar.StateAccessOff, "Calendar access off"
		}
		ids, err := devicecalendar.SetState(ctx, c.Store, p.Network, state, msg)
		for _, id := range ids {
			c.publishAccount(id)
		}
		return nil, true, err

	case "calendar.pending_reminders":
		res, err := c.pendingCalendarNotices()
		return res, true, err

	case "calendar.reminder_ack":
		p, err := parse[struct {
			Key string `json:"key"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		err = c.Store.SetPref(ctx, calendarNoticeScope, p.Key, "")
		return nil, true, err

	case "calendar.workspace", "calendar.workspace_visibility", "calendar.workspace_default":
		res, err := c.handleCalendarWorkspace(method, params)
		return res, true, err

	case "calendar.participant_chats":
		p, err := parse[struct {
			ProfileID string   `json:"profile_id"`
			Emails    []string `json:"emails"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if len(p.Emails) > 100 {
			return nil, true, fmt.Errorf("too many participant addresses")
		}
		if err := c.checkCompareProfile(ctx, p.ProfileID); err != nil {
			return nil, true, err
		}
		emails := make([]string, 0, len(p.Emails))
		for _, raw := range p.Emails {
			email := strings.ToLower(strings.TrimSpace(raw))
			if email != "" && calendarAudienceEmail(email) == email {
				emails = append(emails, email)
			}
		}
		chats, err := c.reads.CalendarParticipantChats(ctx, p.ProfileID, emails)
		if err != nil {
			return nil, true, err
		}
		if err := c.checkCompareProfile(ctx, p.ProfileID); err != nil {
			return nil, true, err
		}
		return chats, true, nil

	case "calendar.event_avatars":
		p, err := parse[struct {
			ItemID    int64  `json:"item_id"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		res, err := c.reads.CalendarEventAvatarMembers(ctx, p.ItemID, p.ProfileID)
		return res, true, err

	case "calendar.sources":
		res, err := c.calendarActivitySources(params)
		return res, true, err

	case "calendar.settings":
		res, err := c.calendarSettings()
		return res, true, err

	case "calendar.set_reminders":
		p, err := parse[struct {
			On bool `json:"on"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		value := "off"
		if p.On {
			value = "on"
		}
		if err = c.setReminderPref("reminders", value); err != nil {
			return nil, true, err
		}
		res, err := c.calendarSettings()
		return res, true, err

	case "calendar.enable_all_reminders":
		settings, err := c.calendarSettings()
		if err != nil {
			return nil, true, err
		}
		var off []string
		for _, calendar := range settings.Calendars {
			if calendar.On && !calendar.Notify {
				off = append(off, calendar.ID)
			}
		}
		if len(off) == 0 {
			return settings, true, nil
		}
		calendarFireMu.Lock()
		err = c.Store.EnableCalendarReminders(ctx, devicecalendar.PrefScope, off, strconv.FormatInt(time.Now().UnixMilli(), 10))
		calendarFireMu.Unlock()
		if err != nil {
			return nil, true, err
		}
		c.calendarTimerChanged()
		res, err := c.calendarSettings()
		return res, true, err

	case "calendar.set_calendar":
		// The platform syncs again after this, so the calendar's events come or go.
		p, err := parse[struct {
			ID string `json:"id"`
			On bool   `json:"on"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if p.ID == "" {
			return nil, true, fmt.Errorf("id is required")
		}
		value := "off"
		if p.On {
			value = "on"
		}
		if err = c.Store.SetPref(ctx, devicecalendar.PrefScope, "cal/"+p.ID, value); err != nil {
			return nil, true, err
		}
		res, err := c.calendarSettings()
		return res, true, err

	case "calendar.set_notify":
		// One calendar's event reminders: on or off whatever the global setting says.
		p, err := parse[struct {
			ID string `json:"id"`
			On bool   `json:"on"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if p.ID == "" {
			return nil, true, fmt.Errorf("id is required")
		}
		value := "off"
		if p.On {
			value = "on"
		}
		if err = c.setReminderPref("notify/"+p.ID, value); err != nil {
			return nil, true, err
		}
		res, err := c.calendarSettings()
		return res, true, err
	}
	return nil, false, nil
}

// CalendarChoice is one calendar on a calendar account's settings: whether it is read and whether
// its events remind.
type CalendarChoice struct {
	devicecalendar.Calendar
	On     bool `json:"on"`
	Notify bool `json:"notify"`
}

// setReminderPref changes a reminder setting. Reminders start from now: nothing that came due
// before is fired.
func (c *Core) setReminderPref(key, value string) error {
	if value == "on" {
		if err := c.Store.SetPref(c.ctx, devicecalendar.PrefScope, "reminded_until", strconv.FormatInt(time.Now().UnixMilli(), 10)); err != nil {
			return err
		}
	}
	if err := c.Store.SetPref(c.ctx, devicecalendar.PrefScope, key, value); err != nil {
		return err
	}
	c.calendarTimerChanged()
	return nil
}

// eventRemindersEnabled uses the default only when there is no saved global choice.
func eventRemindersEnabled(prefs map[string]string) bool {
	value := prefs["reminders"]
	return value == "" || value == "on"
}

// notifies reports whether a calendar's events remind: its own switch, else the global setting.
func notifies(prefs map[string]string, calendarID string) bool {
	switch prefs["notify/"+calendarID] {
	case "on":
		return true
	case "off":
		return false
	}
	return eventRemindersEnabled(prefs)
}

// CalendarSettings is the calendar settings on the Accounts screen.
type CalendarSettings struct {
	Reminders bool             `json:"reminders"`
	Calendars []CalendarChoice `json:"calendars"`
}

func (c *Core) calendarSettings() (*CalendarSettings, error) {
	prefs, err := c.Store.Prefs(c.ctx, devicecalendar.PrefScope)
	if err != nil {
		return nil, err
	}
	out := &CalendarSettings{Reminders: eventRemindersEnabled(prefs), Calendars: []CalendarChoice{}}
	for _, network := range []string{devicecalendar.NetworkAndroid, devicecalendar.NetworkMac} {
		var cals []devicecalendar.Calendar
		if _, err = c.Store.SourceStateJSON(c.ctx, network, "calendars", &cals); err != nil {
			return nil, err
		}
		for _, cal := range cals {
			out.Calendars = append(out.Calendars, CalendarChoice{Calendar: cal, On: devicecalendar.Included(cal, prefs), Notify: notifies(prefs, cal.ID)})
		}
	}
	return out, nil
}

// calendarTimerChanged re-arms the timer after events or the reminder setting changed.
func (c *Core) calendarTimerChanged() {
	select {
	case c.reminderWake <- struct{}{}:
	default:
	}
	c.publishNextTimer()
}

// calendarRemindersOn reports whether any event can remind (globally or for one calendar), the
// settings, and the time up to which reminders have fired.
func (c *Core) calendarRemindersOn() (bool, map[string]string, int64) {
	prefs, err := c.Store.Prefs(c.ctx, devicecalendar.PrefScope)
	if err != nil {
		return false, nil, 0
	}
	on := eventRemindersEnabled(prefs)
	for k, v := range prefs {
		if v == "on" && len(k) > len("notify/") && k[:len("notify/")] == "notify/" {
			on = true
		}
	}
	until, _ := strconv.ParseInt(prefs["reminded_until"], 10, 64)
	return on, prefs, until
}

// eventReminder is one alert of an event instance, with its due time.
type eventReminder struct {
	entry   *store.EventEntry
	payload devicecalendar.Payload
	minutes int
	due     int64
}

// eventReminders lists the alerts due after since of the events that start in [since, startTo).
func (c *Core) eventReminders(prefs map[string]string, since, startTo int64) ([]eventReminder, error) {
	entries, err := c.Store.EventsBetween(c.ctx, since, startTo, -1)
	if err != nil {
		return nil, err
	}
	var out []eventReminder
	for _, e := range entries {
		var p devicecalendar.Payload
		if json.Unmarshal(e.Item.Payload, &p) != nil || p.Cancelled || p.SelfStatus == "declined" || !notifies(prefs, p.CalendarID) {
			continue
		}
		for _, m := range p.Reminders {
			if m < 0 {
				continue
			}
			due := e.Item.TS - int64(m)*60_000
			if due > since {
				out = append(out, eventReminder{entry: e, payload: p, minutes: m, due: due})
			}
		}
	}
	return out, nil
}

// nextCalendarDue is when the calendar next needs the core awake: the next surface time (an event
// enters the inbox) or the next event reminder. 0 means never.
func (c *Core) nextCalendarDue() int64 {
	now := time.Now().UnixMilli()
	next, err := c.Store.NextEventSurface(c.ctx, now)
	if err != nil {
		return 0
	}
	if on, prefs, until := c.calendarRemindersOn(); on {
		if until <= 0 {
			until = now
		}
		if rs, err := c.eventReminders(prefs, until, now+int64(reminderLead/time.Millisecond)); err == nil {
			for _, r := range rs {
				if next == 0 || r.due < next {
					next = r.due
				}
			}
		}
	}
	return next
}

var calendarFireMu sync.Mutex

// fireCalendar surfaces event threads whose surface time has come and fires due event reminders
// (calendar-meetings.md "Event reminders"). A reminder missed while the phone was off fires once,
// while its event has not ended.
func (c *Core) fireCalendar() {
	// The timer loop and the platform's alarm may both call this; one at a time fires each once.
	calendarFireMu.Lock()
	defer calendarFireMu.Unlock()
	now := time.Now().UnixMilli()
	if n, err := c.Store.RefreshEventActivity(c.ctx, now); err != nil {
		if c.ctx.Err() == nil {
			c.log.Warn().Err(err).Msg("Failed to refresh event threads")
		}
	} else if n > 0 {
		c.publishHubChanged()
		c.publish(map[string]any{"type": "calendar.changed"})
	}
	on, prefs, until := c.calendarRemindersOn()
	if !on {
		return
	}
	if until <= 0 {
		until = now
	}
	rs, err := c.eventReminders(prefs, until, now+int64(reminderLead/time.Millisecond))
	if err != nil {
		return
	}
	for _, r := range rs {
		if r.due > now {
			continue
		}
		item := r.entry.Item
		notice := calendarNotice{item.ID, item.TS, r.minutes}
		event, err := c.calendarNoticeEvent(item, &r.payload, notice, now)
		if err != nil {
			c.log.Warn().Err(err).Msg("Failed to evaluate event reminder delivery")
			return
		}
		if event == nil {
			continue
		}
		raw, err := json.Marshal(notice)
		if err != nil {
			return
		}
		if err = c.Store.SetPref(c.ctx, calendarNoticeScope, notice.key(), string(raw)); err != nil {
			c.log.Warn().Err(err).Msg("Failed to save pending event reminder")
			return
		}
		if r.entry.ThreadPersonID != nil {
			event["person_id"] = *r.entry.ThreadPersonID
		}
		c.log.Info().Int64("item_id", item.ID).Int("minutes", r.minutes).Msg("Event reminder fired")
		c.publish(event)
	}
	if err = c.Store.SetPref(c.ctx, devicecalendar.PrefScope, "reminded_until", strconv.FormatInt(now, 10)); err != nil {
		c.log.Warn().Err(err).Msg("Failed to keep the event reminder mark")
	}
}
