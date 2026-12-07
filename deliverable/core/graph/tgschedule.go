package graph

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// When Graph may next call Telegram (graph.md "Telegram stories and birthdays"). Kept in graph.db,
// so a restart never causes a call: each fetch has its spacing from the last attempt, and a
// FLOOD_WAIT from Telegram stops every Graph call to Telegram until it has passed, with a margin.

// Telegram fetch kinds.
const (
	TGFetchStories   = "stories"
	TGFetchBirthdays = "birthdays"
)

// TelegramSpacing is the least time between two fetches of one kind for one account.
var TelegramSpacing = map[string]time.Duration{TGFetchStories: 45 * time.Minute, TGFetchBirthdays: 7 * time.Hour}

// FloodMargin multiplies Telegram's asked wait, so the next call comes well after it.
const FloodMargin = 1.5

// TelegramFirstDelay is how long after Graph first sees an account (a fresh install, or an install
// updated from before the schedule was kept) its first fetch of a kind waits: never at start.
const TelegramFirstDelay = time.Hour

func tgKey(kind, account string) string { return "tg/next/" + kind + "/" + account }

const tgFloodKey = "tg/flood_until"

func (g *Graph) metaTime(ctx context.Context, key string) time.Time {
	db, err := g.conn(false)
	if err != nil {
		return time.Time{}
	}
	v, _ := metaGet(ctx, db, key)
	ms, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

func (g *Graph) setMetaTime(ctx context.Context, key string, t time.Time) error {
	db, err := g.conn(false)
	if err != nil {
		return err
	}
	return metaSet(ctx, db, key, strconv.FormatInt(t.UnixMilli(), 10))
}

// TelegramFloodUntil is when Telegram's last FLOOD_WAIT (with the margin) ends; zero for none.
func (g *Graph) TelegramFloodUntil(ctx context.Context) time.Time { return g.metaTime(ctx, tgFloodKey) }

// TelegramDue reports whether a fetch may run now: past its spacing since the last attempt and past
// any flood wait. It never says yes just because the app started.
func (g *Graph) TelegramDue(ctx context.Context, kind, account string) bool {
	now := g.now()
	if now.Before(g.TelegramFloodUntil(ctx)) {
		return false
	}
	next := g.metaTime(ctx, tgKey(kind, account))
	if next.IsZero() {
		// First sight: schedule the first fetch an hour out rather than calling at start.
		_ = g.setMetaTime(ctx, tgKey(kind, account), now.Add(TelegramFirstDelay))
		return false
	}
	return !now.Before(next)
}

// TelegramNext is when a fetch is next allowed, counting any flood wait; zero when it is due now.
func (g *Graph) TelegramNext(ctx context.Context, kind, account string) time.Time {
	next := g.metaTime(ctx, tgKey(kind, account))
	if f := g.TelegramFloodUntil(ctx); f.After(next) {
		next = f
	}
	if !next.After(g.now()) {
		return time.Time{}
	}
	return next
}

// TelegramStarted records an attempt before it is made, so a crash or a restart mid-fetch does not
// fetch again before the spacing.
func (g *Graph) TelegramStarted(ctx context.Context, kind, account string) error {
	return g.setMetaTime(ctx, tgKey(kind, account), g.now().Add(TelegramSpacing[kind]))
}

// TelegramFlood records a FLOOD_WAIT of [wait]: no Graph call to Telegram until wait × 1.5 from now
// (never earlier than an existing one). It returns the new "not before" time.
func (g *Graph) TelegramFlood(ctx context.Context, wait time.Duration) (time.Time, error) {
	until := g.now().Add(time.Duration(float64(wait) * FloodMargin))
	if cur := g.TelegramFloodUntil(ctx); cur.After(until) {
		return cur, nil
	}
	return until, g.setMetaTime(ctx, tgFloodKey, until)
}

// KnownTelegramStories are the stories of an account already stored with their media, keyed
// "<user>:<story>", so a poll does not download them again.
func (g *Graph) KnownTelegramStories(ctx context.Context, account string) map[string]bool {
	out := map[string]bool{}
	db, err := g.conn(true)
	if err != nil {
		return out
	}
	rows, err := db.QueryContext(ctx, `SELECT source_ref FROM g_observation WHERE source = ? AND account_id = ?
   AND COALESCE(json_extract(raw, '$.blob'), '') <> ''`, SourceTGStories, account)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var ref string
		if rows.Scan(&ref) == nil {
			parts := strings.Split(ref, ":")
			if len(parts) >= 4 {
				out[parts[len(parts)-2]+":"+parts[len(parts)-1]] = true
			}
		}
	}
	return out
}
