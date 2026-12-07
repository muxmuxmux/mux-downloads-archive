package api

import (
	"encoding/json"
	"strconv"
	"sync"
	"time"

	tb "most/core/toolbroker"
)

// Limits on sends a background turn makes without the user's tap (mux-ai.md "Sending from
// background turns"). They bound a runaway rule or follow-up; interactive turns and MCP clients
// never send without a tap on these terms, so they are not counted.
const (
	autoSendChatGap = 10 * time.Minute // one send per chat in this window
	autoSendPerDay  = 20               // across all chats in a rolling day
	// WhatsApp and Messenger keep human-like use (safety.md "Rules", outbound.md "Ban safety"):
	// sends on each are spaced and capped more tightly than elsewhere.
	autoSendMetaGap    = 2 * time.Minute
	autoSendMetaPerDay = 10
)

var autoSendMetaNetworks = map[string]bool{"whatsapp": true, "messenger": true, "facebook": true}

// autoSendLimitsKey is the Store meta key that keeps the send times across Core restarts, so
// process death or an app update never resets the limits. It is device-local state.
const autoSendLimitsKey = "muxai_background_send_times"

// autoSendLimiter remembers background sends that ran without a tap, by key: "day" for every
// send, "chat:<id>" per chat and "net:<network>" per Meta network. Times are Unix milliseconds,
// pruned to the last day.
type autoSendLimiter struct {
	mu     sync.Mutex
	loaded bool
	times  map[string][]int64
}

// take records one send to every chat in chats if none breaks a limit and the record is saved;
// otherwise it records nothing and returns why, with the time the next send may run.
func (l *autoSendLimiter) take(now time.Time, chats, nets []string, load func() (string, error), save func(string) error) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.loaded {
		raw, err := load()
		if err != nil {
			return "the background send limits could not be read"
		}
		l.times = map[string][]int64{}
		if raw != "" {
			_ = json.Unmarshal([]byte(raw), &l.times)
		}
		l.loaded = true
	}
	nowMS := now.UnixMilli()
	for k, ts := range l.times {
		keep := ts[:0]
		for _, t := range ts {
			if nowMS-t < (24 * time.Hour).Milliseconds() {
				keep = append(keep, t)
			}
		}
		if len(keep) == 0 {
			delete(l.times, k)
		} else {
			l.times[k] = keep
		}
	}
	if len(chats) > autoSendPerDay {
		return "one background send cannot reach more than " + strconv.Itoa(autoSendPerDay) + " chats"
	}
	var next int64
	why := ""
	later := func(t int64, reason string) {
		if t > next {
			next, why = t, reason
		}
	}
	day := l.times["day"]
	if over := len(day) + len(chats) - autoSendPerDay; over > 0 {
		later(day[over-1]+(24*time.Hour).Milliseconds(), "the daily limit of 20 background sends is reached")
	}
	for _, c := range chats {
		if ts := l.times["chat:"+c]; len(ts) > 0 && nowMS-ts[len(ts)-1] < autoSendChatGap.Milliseconds() {
			later(ts[len(ts)-1]+autoSendChatGap.Milliseconds(), "a background send already reached this chat in the last 10 minutes")
		}
	}
	metaSends := map[string]int{}
	for _, n := range nets {
		if autoSendMetaNetworks[n] {
			metaSends[n] += len(chats)
		}
	}
	for n, adding := range metaSends {
		ts := l.times["net:"+n]
		if len(ts) > 0 && nowMS-ts[len(ts)-1] < autoSendMetaGap.Milliseconds() {
			later(ts[len(ts)-1]+autoSendMetaGap.Milliseconds(), "background sends on "+networkTitle(n)+" are spaced 2 minutes apart")
		}
		if over := len(ts) + adding - autoSendMetaPerDay; over > 0 {
			if over > len(ts) {
				return "one background send cannot reach more than " + strconv.Itoa(autoSendMetaPerDay) + " " + networkTitle(n) + " chats"
			}
			later(ts[over-1]+(24*time.Hour).Milliseconds(), "the daily limit of 10 background sends on "+networkTitle(n)+" is reached")
		}
	}
	if why != "" {
		return why + "; next allowed at " + time.UnixMilli(next).UTC().Format(time.RFC3339)
	}
	add := func(k string) { l.times[k] = append(l.times[k], nowMS) }
	for _, c := range chats {
		add("chat:" + c)
		add("day")
	}
	for n, adding := range metaSends {
		for range adding {
			add("net:" + n)
		}
	}
	raw, _ := json.Marshal(l.times)
	if err := save(string(raw)); err != nil {
		// Without a saved record a restart could forget this send, so it does not run.
		l.loaded = false
		return "the background send limits could not be saved"
	}
	return ""
}

// autoLimit is the broker's AutoLimit hook. It limits background sends only; the broker refuses
// one over a limit as rate_limited and the run reports it, never retrying.
func (c *Core) autoLimit(src tb.Source, _ string, group tb.Group, rv *tb.Review) string {
	if src != tb.SourceMuxAIBackground || group != tb.GroupSend {
		return ""
	}
	chats := rv.Conversations
	if len(chats) == 0 {
		chats = []string{"new:" + rv.Summary}
	}
	load := func() (string, error) { return c.Store.Meta(c.ctx, autoSendLimitsKey) }
	save := func(raw string) error { return c.Store.SetMeta(c.ctx, autoSendLimitsKey, raw) }
	return c.autoSends.take(c.now(), chats, rv.Networks, load, save)
}
