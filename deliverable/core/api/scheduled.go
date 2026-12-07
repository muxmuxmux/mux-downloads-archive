package api

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"most/core/store"
)

// Send later on the device (outbound.md). The core keeps the queue and sends each message at its
// due time; the app wakes the core for it with an exact alarm, and every start sends what is due.

const (
	// lateAfter marks a message sent this long after its time as sent late.
	lateAfter = 2 * time.Minute
	// retryFor keeps retrying a message that could not be sent, for example while its network is
	// still connecting after a start.
	retryFor   = time.Hour
	retryDelay = time.Minute
	// keepDone is how long sent, failed and cancelled messages stay in the Scheduled list.
	keepDone = 7 * 24 * time.Hour
)

type scheduler struct {
	mu      sync.Mutex
	retryAt time.Time
	running sync.Mutex
}

func (c *Core) scheduleAdd(convID int64, text, replyTo, original string, dueTS int64) (*store.ScheduledSend, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("empty message")
	}
	if dueTS <= 0 {
		return nil, errors.New("pick a time to send it")
	}
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return nil, err
	} else if conv == nil {
		return nil, errors.New("no such conversation")
	}
	m, err := c.Store.AddScheduled(c.ctx, convID, text, replyTo, strings.TrimSpace(original), dueTS)
	if err != nil {
		return nil, err
	}
	c.log.Info().Int64("scheduled_id", m.ID).Int64("conversation_id", convID).Time("due", time.UnixMilli(dueTS)).Msg("Scheduled a message")
	c.scheduledChanged(convID)
	return m, nil
}

func (c *Core) scheduleUpdate(id int64, text string, dueTS int64) (*store.ScheduledSend, error) {
	text = strings.TrimSpace(text)
	if text == "" || dueTS <= 0 {
		return nil, errors.New("a scheduled message needs text and a time")
	}
	if err := c.Store.UpdateScheduled(c.ctx, id, text, dueTS); err != nil {
		return nil, err
	}
	m, err := c.Store.GetScheduled(c.ctx, id)
	if err != nil || m == nil {
		return m, err
	}
	c.scheduledChanged(m.ConversationID)
	return m, nil
}

func (c *Core) scheduleCancel(id int64) error {
	if err := c.Store.CancelScheduled(c.ctx, id); err != nil {
		return err
	}
	var convIDs []int64
	if m, _ := c.Store.GetScheduled(c.ctx, id); m != nil {
		convIDs = append(convIDs, m.ConversationID)
	}
	c.scheduledChanged(convIDs...)
	return nil
}

// scheduleSendNow sends a pending or failed message now; failed ones are sent again only this way,
// on the user's tap.
func (c *Core) scheduleSendNow(id int64) (*store.ScheduledSend, error) {
	scheduled, err := c.Store.GetScheduled(c.ctx, id)
	if err != nil {
		return nil, err
	}
	if scheduled != nil && scheduled.Status == "failed" && scheduled.ItemID != nil {
		item, err := c.retryChatSend(scheduled.ConversationID, *scheduled.ItemID, "", 0)
		if err != nil {
			return nil, err
		}
		if item.SendStatus == "sent" {
			if err := c.Store.FinishScheduled(c.ctx, id, "sent_late", "", scheduled.ItemID); err != nil {
				return nil, err
			}
			c.scheduledChanged(scheduled.ConversationID)
			return c.Store.GetScheduled(c.ctx, id)
		}
		return scheduled, nil
	}
	if err := c.Store.RescheduleScheduled(c.ctx, id, c.now().UnixMilli()); err != nil {
		return nil, err
	}
	c.runScheduled("send_now")
	return c.Store.GetScheduled(c.ctx, id)
}

// scheduleList lists the hub's Send later messages; given conversations, only their pending and
// sending ones, soonest first (views.md "Pending scheduled messages").
func (c *Core) scheduleList(convIDs ...int64) ([]*store.ScheduledSend, error) {
	if len(convIDs) > 0 {
		return c.Store.PendingScheduledOf(c.ctx, convIDs)
	}
	return c.Store.ListScheduled(c.ctx, c.now().Add(-keepDone).UnixMilli())
}

func (c *Core) scopedScheduledList(profileID string, convIDs ...int64) ([]*store.ScheduledSend, error) {
	rows, err := c.scheduleList(convIDs...)
	if err != nil || len(rows) == 0 || profileID == "" || profileID == store.EverythingProfile {
		return rows, err
	}
	membership, err := c.reads.LoadMembership(c.ctx)
	if err != nil {
		return nil, err
	}
	visible := make(map[int64]bool)
	scoped := rows[:0]
	for _, row := range rows {
		inProfile, checked := visible[row.ConversationID]
		if !checked {
			conv, err := c.Store.ConversationLite(c.ctx, row.ConversationID)
			if err != nil {
				return nil, err
			}
			inProfile = conv != nil && membership.In(conv, profileID)
			visible[row.ConversationID] = inProfile
		}
		if inProfile {
			scoped = append(scoped, row)
		}
	}
	return scoped, nil
}

type scheduledEntry struct {
	Send *store.ScheduledSend `json:"send"`
	Item *scheduledItemAnchor `json:"item,omitempty"`
}

// scheduledItemAnchor identifies a timeline row. The normal timeline read applies message edits.
type scheduledItemAnchor struct {
	ID             int64 `json:"id"`
	ConversationID int64 `json:"conversation_id"`
	TS             int64 `json:"ts"`
}

func (c *Core) scheduledEntry(ctx context.Context, conversationID, id int64) (*scheduledEntry, error) {
	row, err := c.Store.GetScheduled(ctx, id)
	if err != nil || row == nil || row.ConversationID != conversationID {
		return nil, err
	}
	entry := &scheduledEntry{Send: row}
	if row.ItemID == nil || *row.ItemID <= 0 || (row.Status != "sent" && row.Status != "sent_late") {
		return entry, nil
	}
	item, err := c.Store.GetItem(ctx, *row.ItemID)
	if err != nil {
		return nil, err
	}
	if item != nil && item.ConversationID == conversationID && !item.Redacted {
		entry.Item = &scheduledItemAnchor{ID: item.ID, ConversationID: item.ConversationID, TS: item.TS}
	}
	return entry, nil
}

// runScheduled sends everything due now. It returns how many went out.
func (c *Core) runScheduled(reason string) int {
	c.sched.running.Lock()
	defer c.sched.running.Unlock()
	c.sched.mu.Lock()
	retriesDue := !c.now().Before(c.sched.retryAt)
	c.sched.mu.Unlock()
	due, err := c.Store.ClaimDueScheduled(c.ctx, c.now().UnixMilli(), retriesDue)
	if err != nil {
		c.log.Err(err).Msg("Failed to read due scheduled messages")
		return 0
	}
	send := c.sendText
	if c.cfg.SendScheduled != nil {
		send = c.cfg.SendScheduled
	}
	sent, retry := 0, false
	for _, m := range due {
		it, err := send(m.ConversationID, m.Text, m.ReplyTo)
		late := c.now().Sub(time.UnixMilli(m.DueTS))
		log := c.log.With().Int64("scheduled_id", m.ID).Str("reason", reason).Dur("late", late).Logger()
		if err != nil {
			status := "failed"
			if late < retryFor {
				status, retry = "pending", true
			}
			log.Warn().Err(err).Str("status", status).Msg("Scheduled message not sent")
			_ = c.Store.FinishScheduled(c.ctx, m.ID, status, err.Error(), nil)
			continue
		}
		if it != nil && (it.SendStatus == "failed" || it.SendStatus == "uncertain") {
			// A durable attempt now owns the delivery outcome and any safe retry.
			_ = c.Store.FinishScheduled(c.ctx, m.ID, "failed", it.SendError, &it.ID)
			continue
		}
		status := "sent"
		if late > lateAfter {
			status = "sent_late"
		}
		var itemID *int64
		if it != nil {
			itemID = &it.ID
		}
		if err = c.Store.FinishScheduled(c.ctx, m.ID, status, "", itemID); err != nil {
			log.Err(err).Msg("Failed to record a sent scheduled message")
		}
		log.Info().Str("status", status).Msg("Sent a scheduled message")
		sent++
	}
	c.sched.mu.Lock()
	if retry {
		c.sched.retryAt = c.now().Add(retryDelay)
	} else if retriesDue {
		c.sched.retryAt = time.Time{}
	}
	c.sched.mu.Unlock()
	if len(due) > 0 {
		convIDs := make([]int64, 0, len(due))
		for _, m := range due {
			convIDs = append(convIDs, m.ConversationID)
		}
		c.scheduledChanged(convIDs...)
	}
	return sent
}

// nextScheduledDue is when the core next needs to run: the earliest due time, but not before a
// pending retry.
func (c *Core) nextScheduledDue() int64 {
	next, err := c.Store.NextScheduledDue(c.ctx)
	if err != nil || next == 0 {
		return 0
	}
	c.sched.mu.Lock()
	retryAt := c.sched.retryAt
	c.sched.mu.Unlock()
	if r := retryAt.UnixMilli(); !retryAt.IsZero() && next < r {
		next = r
	}
	return next
}

// scheduledChanged wakes the shared timer loop, tells the platform its next wake-up time (the
// Android alarm), and tells the UI which conversations' queues changed (none named: any may have).
func (c *Core) scheduledChanged(convIDs ...int64) {
	select {
	case c.reminderWake <- struct{}{}:
	default:
	}
	c.publishNextTimer()
	ev := map[string]any{"type": "scheduled.changed", "next_due_ts": c.nextScheduledDue()}
	if len(convIDs) > 0 {
		ev["conversation_ids"] = convIDs
	}
	c.publish(ev)
}

// startScheduled runs once the networks have started: it fails messages a crash left half sent and
// sends everything due.
func (c *Core) startScheduled() {
	// The timer loop may already be sending what is due; only a message no run of this core holds
	// is left from the last one.
	c.sched.running.Lock()
	err := c.Store.FailStuckScheduled(c.ctx)
	c.sched.running.Unlock()
	if err != nil {
		c.log.Err(err).Msg("Failed to check interrupted scheduled messages")
	}
	if n := c.runScheduled("start"); n > 0 {
		c.log.Info().Int("sent", n).Msg("Sent scheduled messages that were due")
	}
	c.scheduledChanged()
}
