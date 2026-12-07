package api

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"most/core/muxai"
	"most/core/replies"
	"most/core/store"
)

// Suggested replies (suggested-replies.md): the settings, the learned reply bank kept current as
// the user sends, its backfill and Rebuild, and the suggestions for a chat or a notification.
// Nothing here sends: a suggestion goes out only through the user's own send.

const repliesScope = "replies"

// replyBackfill is how far back the backfill and Rebuild read.
const replyBackfill = 2 * 365 * 24 * time.Hour

// replyEngine holds the bank in memory, loaded on first use.
type replyEngine struct {
	mu    sync.Mutex
	bank  *replies.Bank
	model *replies.Model
	// running is set while a backfill or Rebuild scans; sent messages that arrive meanwhile wait in
	// pending and are counted after it.
	running bool
	pending []*store.Item
	scanned int
	total   int
}

type replySettings struct {
	System        bool `json:"system"`
	Learned       bool `json:"learned"`
	Chats         bool `json:"chats"`
	Notifications bool `json:"notifications"`
	Candidates    int  `json:"candidates"`
	// Show is the most chips at once: fixed (replies.MaxShow), not a setting.
	Show         int `json:"-"`
	HalfLifeDays int `json:"half_life_days"`
	// MinConfidence is the threshold in percent: a suggestion shows only when at least this sure.
	MinConfidence int `json:"min_confidence"`
	// ModelVersion is the version the bank was last built with; an older one is rebuilt at start.
	ModelVersion int `json:"-"`
	// BuiltTS is when the backfill or the last Rebuild finished (ms), 0 for never.
	BuiltTS int64 `json:"built_ts"`
	// LanguageModel asks for the language model (suggested-replies.md "Language model"), off by
	// default; VectorModel names the embedder the stored vectors came from.
	LanguageModel bool   `json:"language_model"`
	VectorModel   string `json:"-"`
}

func (s replySettings) halfLife() time.Duration {
	return time.Duration(s.HalfLifeDays) * 24 * time.Hour
}

// replyModelVersion is the bank's layout; a bank built by an older one is rebuilt at start
// (version 2 added the baseline of answered messages, most_reply_context; version 3 the similar
// messages' vectors, most_reply_vector).
const replyModelVersion = 3

// options are the ranker's options from the settings; all also answers hidden candidates.
func (s replySettings) options(all bool) replies.Options {
	return replies.Options{N: s.Candidates, Show: s.Show, MinConfidence: float64(s.MinConfidence) / 100,
		MinSupport: replies.DefaultMinSupport, All: all, Blend: replies.DefaultBlend}
}

// replyBankStale reports whether the bank needs a backfill: never built, built by an older model,
// or its vectors made by another embedder than the one in use.
func (c *Core) replyBankStale(s replySettings) bool {
	return s.BuiltTS == 0 || s.ModelVersion < replyModelVersion || s.VectorModel != c.replyEmbedder().Name()
}

// maybeBackfillReplies runs the backfill at start when learned suggestions are on and the bank is
// missing or old (suggested-replies.md "Backfill and Rebuild"). The scan runs on its own goroutine.
func (c *Core) maybeBackfillReplies() {
	// A language model downloaded before is loaded first, so the check below sees the embedder
	// the stored vectors came from.
	if s := c.replySettings(c.ctx); s.Learned && s.LanguageModel {
		if path := filepath.Join(c.lmDir(), replyLM.file); fileExists(path) {
			if err := c.loadLM(path); err != nil {
				c.log.Warn().Err(err).Msg("Reply language model: loading failed")
			}
		}
	}
	if s := c.replySettings(c.ctx); s.Learned && c.replyBankStale(s) {
		c.startReplyRebuild()
	}
	c.syncLanguageModel()
}

func (c *Core) replySettings(ctx context.Context) replySettings {
	s := replySettings{System: true, Chats: true, Notifications: true, Candidates: replies.DefaultCandidates,
		Show: replies.MaxShow, HalfLifeDays: replies.DefaultHalfLifeDays, MinConfidence: replies.DefaultMinConfidence}
	prefs, err := c.Store.Prefs(ctx, repliesScope)
	if err != nil {
		return s
	}
	s.System = prefs["system"] != "0"
	// On by default, on a new install and wherever the user never turned it off.
	s.Learned = prefs["learned"] != "0"
	s.Chats = prefs["chats"] != "0"
	s.Notifications = prefs["notifications"] != "0"
	if n, err := strconv.Atoi(prefs["candidates"]); err == nil && (n == 10 || n == 20 || n == 30) {
		s.Candidates = n
	}
	if n, err := strconv.Atoi(prefs["half_life_days"]); err == nil && n >= 7 && n <= 365 {
		s.HalfLifeDays = n
	}
	if n, err := strconv.Atoi(prefs["min_confidence"]); err == nil && n >= 5 && n <= 80 {
		s.MinConfidence = n
	}
	s.BuiltTS, _ = strconv.ParseInt(prefs["built_ts"], 10, 64)
	s.ModelVersion, _ = strconv.Atoi(prefs["model_version"])
	s.LanguageModel = prefs["language_model"] == "1"
	s.VectorModel = prefs["vector_model"]
	if s.VectorModel == "" && s.ModelVersion >= 3 {
		// Built before the name was kept: the lexical vectors.
		s.VectorModel = replies.Lexical{}.Name()
	}
	return s
}

type replySetParams struct {
	System        *bool `json:"system"`
	Learned       *bool `json:"learned"`
	Chats         *bool `json:"chats"`
	Notifications *bool `json:"notifications"`
	Candidates    *int  `json:"candidates"`
	HalfLifeDays  *int  `json:"half_life_days"`
	MinConfidence *int  `json:"min_confidence"`
	LanguageModel *bool `json:"language_model"`
}

func onOff(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func (c *Core) setReplySettings(ctx context.Context, p replySetParams) (replySettings, error) {
	before := c.replySettings(ctx)
	set := map[string]string{}
	if p.System != nil {
		set["system"] = onOff(*p.System)
	}
	if p.Learned != nil {
		set["learned"] = onOff(*p.Learned)
	}
	if p.Chats != nil {
		set["chats"] = onOff(*p.Chats)
	}
	if p.Notifications != nil {
		set["notifications"] = onOff(*p.Notifications)
	}
	if p.LanguageModel != nil {
		set["language_model"] = onOff(*p.LanguageModel)
	}
	if p.Candidates != nil {
		if n := *p.Candidates; n != 10 && n != 20 && n != 30 {
			return before, errors.New("candidates must be 10, 20 or 30")
		}
		set["candidates"] = strconv.Itoa(*p.Candidates)
	}
	if p.HalfLifeDays != nil {
		if n := *p.HalfLifeDays; n < 7 || n > 365 {
			return before, errors.New("the half-life must be from 7 to 365 days")
		}
		set["half_life_days"] = strconv.Itoa(*p.HalfLifeDays)
	}
	if p.MinConfidence != nil {
		if n := *p.MinConfidence; n < 5 || n > 80 {
			return before, errors.New("the confidence threshold must be from 5 to 80 %")
		}
		set["min_confidence"] = strconv.Itoa(*p.MinConfidence)
	}
	for k, v := range set {
		if err := c.Store.SetPref(ctx, repliesScope, k, v); err != nil {
			return before, err
		}
	}
	after := c.replySettings(ctx)
	if after.HalfLifeDays != before.HalfLifeDays {
		c.replies.mu.Lock()
		if b := c.replies.bank; b != nil {
			b.Recompute(after.halfLife())
			c.replies.model = nil
			if err := c.Store.SaveReplyGroups(ctx, b, nil, nil); err != nil {
				c.log.Warn().Err(err).Msg("Reply bank: saving the recomputed scores failed")
			}
		}
		c.replies.mu.Unlock()
	}
	// Open chats follow the switches (the chip row).
	c.publish(map[string]any{"type": "replies.changed"})
	// The first time learned suggestions are on, the backfill reads the stored sent messages.
	if after.Learned && !before.Learned && c.replyBankStale(after) {
		c.startReplyRebuild()
	}
	if after.Learned != before.Learned || after.LanguageModel != before.LanguageModel {
		c.syncLanguageModel()
	}
	return after, nil
}

// bankLocked answers the bank, loading it on first use. The caller holds c.replies.mu.
func (c *Core) bankLocked(ctx context.Context, s replySettings) (*replies.Bank, error) {
	if c.replies.bank == nil {
		b, err := c.Store.LoadReplyBank(ctx, s.halfLife(), c.replyEmbedder())
		if err != nil {
			return nil, err
		}
		c.replies.bank = b
		c.replies.model = nil
	}
	return c.replies.bank, nil
}

func (c *Core) modelLocked(ctx context.Context, s replySettings) (*replies.Model, error) {
	b, err := c.bankLocked(ctx, s)
	if err != nil {
		return nil, err
	}
	if c.replies.model == nil {
		c.replies.model = b.Model()
	}
	return c.replies.model, nil
}

// msgsOf turns stored messages, newest first, into the bank's messages, oldest first.
func msgsOf(rows []store.SentMessage) []replies.Msg {
	out := make([]replies.Msg, len(rows))
	for i, r := range rows {
		out[len(rows)-1-i] = msgOf(r)
	}
	return out
}

func msgOf(r store.SentMessage) replies.Msg {
	return replies.Msg{NativeID: r.NativeID, FromMe: r.FromMe, TS: time.UnixMilli(r.TS), Text: r.Text, MsgType: r.MsgType, Reaction: r.Reaction}
}

// noteSentItem counts one message the user sent into the bank, live (suggested-replies.md
// "Eligibility and fading"). It does nothing while learned suggestions are off.
func (c *Core) noteSentItem(it *store.Item) {
	if !it.FromMe || it.Kind != "message" || it.RelationType != "" || it.SendStatus == "failed" {
		return
	}
	ctx := c.ctx
	s := c.replySettings(ctx)
	if !s.Learned {
		return
	}
	c.replies.mu.Lock()
	if c.replies.running {
		c.replies.pending = append(c.replies.pending, it)
		c.replies.mu.Unlock()
		return
	}
	changed, err := c.addSentLocked(ctx, s, it)
	c.replies.mu.Unlock()
	if err != nil {
		c.log.Warn().Err(err).Msg("Reply bank: counting a sent message failed")
	} else if changed {
		c.publish(map[string]any{"type": "replies.changed"})
	}
}

// addSentLocked counts one sent message; it answers whether the bank changed. The caller holds
// c.replies.mu.
func (c *Core) addSentLocked(ctx context.Context, s replySettings, it *store.Item) (bool, error) {
	b, err := c.bankLocked(ctx, s)
	if err != nil {
		return false, err
	}
	if _, done := b.Uses[it.NativeID]; done {
		return false, nil
	}
	rows, err := c.Store.RecentChatMessages(ctx, it.ConversationID, it.TS, 30)
	if err != nil {
		return false, err
	}
	key, err := c.Store.ConversationKey(ctx, it.ConversationID)
	if err != nil {
		return false, err
	}
	var g *replies.BankGroup
	for _, sent := range replies.Walk(msgsOf(rows), key, c.location()) {
		if sent.NativeID == it.NativeID {
			g = b.Add(sent)
		}
	}
	if g == nil {
		return false, nil
	}
	c.replies.model = nil
	return true, c.Store.SaveReplyGroups(ctx, b, []string{it.NativeID}, nil)
}

// startReplyRebuild scans the stored messages of the last two years into a fresh bank, off the
// caller's goroutine, keeping pinned and deleted groups.
func (c *Core) startReplyRebuild() bool {
	c.replies.mu.Lock()
	if c.replies.running {
		c.replies.mu.Unlock()
		return false
	}
	c.replies.running, c.replies.scanned, c.replies.total = true, 0, 0
	c.replies.mu.Unlock()
	// Shutdown waits for it, so it never writes to a closed store.
	c.peopleWG.Add(1)
	go func() {
		defer c.peopleWG.Done()
		start := time.Now()
		n, groups, err := c.rebuildReplies(c.ctx)
		if err != nil {
			c.log.Warn().Err(err).Msg("Reply bank: rebuild failed")
		} else {
			c.log.Info().Int("scanned", n).Int("groups", groups).Dur("took", time.Since(start)).Msg("Reply bank rebuilt")
		}
		c.replies.mu.Lock()
		c.replies.running = false
		pending := c.replies.pending
		c.replies.pending = nil
		s := c.replySettings(c.ctx)
		for _, it := range pending {
			_, _ = c.addSentLocked(c.ctx, s, it)
		}
		scanned, total := c.replies.scanned, c.replies.total
		c.replies.mu.Unlock()
		// The embedder changed while it ran (the language model became ready, say): once more.
		if s := c.replySettings(c.ctx); err == nil && s.Learned && c.replyBankStale(s) {
			defer c.startReplyRebuild()
		}
		evt := map[string]any{"type": "replies.progress", "running": false, "scanned": scanned, "total": total}
		if err != nil {
			evt["error"] = err.Error()
		}
		c.publish(evt)
		c.publish(map[string]any{"type": "replies.changed"})
	}()
	return true
}

// BuildReplyBank reads the stored chat messages since a time into bank, conversation by
// conversation, and answers how many messages it read. progress, when set, hears every 2,000.
func BuildReplyBank(ctx context.Context, st *store.Store, bank *replies.Bank, since time.Time, loc *time.Location,
	progress func(scanned int)) (int, error) {
	keys, err := st.ConversationKeys(ctx)
	if err != nil {
		return 0, err
	}
	scanned := 0
	var conv int64 = -1
	var msgs []replies.Msg
	flush := func() {
		if len(msgs) == 0 {
			return
		}
		for _, s := range replies.Walk(msgs, keys[conv], loc) {
			bank.Add(s)
		}
		msgs = msgs[:0]
	}
	err = st.ScanChatMessages(ctx, since.UnixMilli(), func(m store.SentMessage) error {
		if m.ConversationID != conv {
			flush()
			conv = m.ConversationID
		}
		msgs = append(msgs, msgOf(m))
		scanned++
		if progress != nil && scanned%2000 == 0 {
			progress(scanned)
		}
		return ctx.Err()
	})
	if err != nil {
		return scanned, err
	}
	flush()
	return scanned, nil
}

func (c *Core) rebuildReplies(ctx context.Context) (int, int, error) {
	s := c.replySettings(ctx)
	c.replies.mu.Lock()
	old, err := c.bankLocked(ctx, s)
	var fresh *replies.Bank
	// The vectors come from the embedder in use now (suggested-replies.md "Language model").
	emb := c.replyEmbedder()
	if err == nil {
		fresh = old.Curated()
		fresh.Similar = replies.NewSimilarWith(emb)
	}
	c.replies.mu.Unlock()
	if err != nil {
		return 0, 0, err
	}
	since := c.now().Add(-replyBackfill)
	total, err := c.Store.ReplyScanCount(ctx, since.UnixMilli())
	if err != nil {
		return 0, 0, err
	}
	c.replies.mu.Lock()
	c.replies.total = total
	c.replies.mu.Unlock()
	c.publish(map[string]any{"type": "replies.progress", "running": true, "scanned": 0, "total": total})
	n, err := BuildReplyBank(ctx, c.Store, fresh, since, c.location(), func(scanned int) {
		c.replies.mu.Lock()
		c.replies.scanned = scanned
		c.replies.mu.Unlock()
		c.publish(map[string]any{"type": "replies.progress", "running": true, "scanned": scanned, "total": total})
	})
	if err != nil {
		return n, 0, err
	}
	// Groups keep their IDs across rebuilds, so the Settings page's rows stay put.
	for _, g := range fresh.Groups {
		if g.ID == 0 {
			if o := old.Groups[g.Norm]; o != nil {
				g.ID = o.ID
			}
		}
	}
	c.replies.mu.Lock()
	defer c.replies.mu.Unlock()
	if err = c.Store.ReplaceReplyBank(ctx, fresh); err != nil {
		return n, 0, err
	}
	c.replies.bank, c.replies.model = fresh, nil
	c.replies.scanned = n
	if err = c.Store.SetPref(ctx, repliesScope, "vector_model", emb.Name()); err != nil {
		return n, len(fresh.Groups), err
	}
	if err = c.Store.SetPref(ctx, repliesScope, "model_version", strconv.Itoa(replyModelVersion)); err != nil {
		return n, len(fresh.Groups), err
	}
	if err = c.Store.SetPref(ctx, repliesScope, "built_ts", strconv.FormatInt(c.now().UnixMilli(), 10)); err != nil {
		return n, len(fresh.Groups), err
	}
	return n, len(fresh.Groups), nil
}

// suggestForConversation ranks the suggestions for a conversation's latest message from someone
// else; none when the latest message is the user's. When any show, the message is noted as shown on
// surface ("chat" or "notification"; suggested-replies.md "Shown this week").
func (c *Core) suggestForConversation(ctx context.Context, s replySettings, convID int64, surface string) ([]replies.Suggestion, string, error) {
	out, in, err := c.rankConversation(ctx, s, convID)
	if err == nil && len(out) > 0 && surface != "" {
		if nerr := c.Store.NoteReplyShown(ctx, in.NativeID, surface, c.now()); nerr != nil {
			c.log.Debug().Err(nerr).Msg("Reply bank: noting a shown suggestion failed")
		}
	}
	return out, in.Lang, err
}

func (c *Core) rankConversation(ctx context.Context, s replySettings, convID int64) ([]replies.Suggestion, replies.Incoming, error) {
	var none replies.Incoming
	rows, err := c.Store.RecentChatMessages(ctx, convID, c.now().UnixMilli()+60_000, 30)
	if err != nil {
		return nil, none, err
	}
	key, err := c.Store.ConversationKey(ctx, convID)
	if err != nil {
		return nil, none, err
	}
	in, rctx, ok := replies.Latest(msgsOf(rows), key, c.location())
	if !ok {
		return []replies.Suggestion{}, in, nil
	}
	c.replies.mu.Lock()
	defer c.replies.mu.Unlock()
	m, err := c.modelLocked(ctx, s)
	if err != nil {
		return nil, none, err
	}
	out := m.Rank(in, rctx, c.now(), s.options(false))
	if conv, err := c.Store.GetConversation(ctx, convID); err != nil {
		return nil, none, err
	} else if muxAIConversation(conv) {
		out = readOnlyInstructions(out)
	}
	if out == nil {
		out = []replies.Suggestion{}
	}
	return out, in, nil
}

// readOnlyInstructions keeps the suggestions that would start a read-only mux assistant turn. A
// tapped reply there is a trusted instruction whose words set the turn's action intent, while the
// ranking reads the assistant's reply, which can quote untrusted data. So a phrase with any action
// word ("send", "forward", "schedule"…) is never offered in that chat (mux-ai.md
// "Prompt-injection safety").
func readOnlyInstructions(in []replies.Suggestion) []replies.Suggestion {
	out := make([]replies.Suggestion, 0, len(in))
	for _, s := range in {
		if muxai.DeriveIntent(s.Text).Empty() {
			out = append(out, s)
		}
	}
	return out
}

// notificationReplies adds the reply fields to an item.added event that notifies (chat-networks.md
// "Notifications"): whether the system may suggest, the learned suggestions and the Reply action's
// Incognito note.
func (c *Core) notificationReplies(ctx context.Context, conv *store.Conversation, evt map[string]any) {
	s := c.replySettings(ctx)
	evt["system_replies"] = s.System
	evt["reply_note"] = c.replyNote(conv)
	if !s.Learned || !s.Notifications || conv.Kind == "email_thread" || isEmailNetwork(conv.Network) || conv.Network == "github" {
		return
	}
	start := time.Now()
	sugg, _, err := c.suggestForConversation(ctx, s, conv.ID, "notification")
	if err != nil {
		c.log.Debug().Err(err).Msg("Reply suggestions failed")
		return
	}
	texts := make([]string, len(sugg))
	for i, x := range sugg {
		texts[i] = x.Text
	}
	evt["replies"] = texts
	c.log.Debug().Int("count", len(texts)).Dur("took", time.Since(start)).Msg("Reply suggestions for a notification")
}

// replyNote labels the read action released by a confirmed post while in Incognito.
func (c *Core) replyNote(conv *store.Conversation) string {
	if !store.IncognitoEligible(conv) || c.receiptsDisabled() || c.chatMode(conv) != ModeNever {
		return ""
	}
	if f, err := c.features(conv.ID); err == nil && f.ReadReceipts {
		return "sends a read receipt"
	}
	return ""
}

type replyGroupView struct {
	ID       int64              `json:"id"`
	Text     string             `json:"text"`
	Intent   string             `json:"intent"`
	Lang     string             `json:"lang"`
	Uses     int                `json:"uses"`
	LastTS   int64              `json:"last_ts"`
	Score    float64            `json:"score"`
	Pinned   bool               `json:"pinned"`
	Deleted  bool               `json:"deleted"`
	State    string             `json:"state"`
	Variants []replyVariantView `json:"variants"`
}

type replyVariantView struct {
	Text string `json:"text"`
	Uses int    `json:"uses"`
}

func msOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func viewOf(m *replies.Model, b *replies.Bank, g *replies.Group, now time.Time) replyGroupView {
	v := replyGroupView{ID: g.ID, Text: g.Text, Intent: g.Intent, Lang: g.Lang, Uses: g.Uses, LastTS: msOrZero(g.LastTS),
		Score: float64(int(replies.Decay(g.Score, g.ScoreTS, now, m.HalfLife)*100)) / 100, Pinned: g.Pinned, Deleted: g.Suppressed,
		State: m.StateOf(g, now), Variants: []replyVariantView{}}
	if bg := b.Groups[g.Norm]; bg != nil {
		for t, x := range bg.Variants {
			v.Variants = append(v.Variants, replyVariantView{t, x.Uses})
		}
		sort.Slice(v.Variants, func(i, j int) bool {
			if v.Variants[i].Uses != v.Variants[j].Uses {
				return v.Variants[i].Uses > v.Variants[j].Uses
			}
			return v.Variants[i].Text < v.Variants[j].Text
		})
	}
	return v
}

func (c *Core) replyList(ctx context.Context, all bool) ([]replyGroupView, error) {
	s := c.replySettings(ctx)
	c.replies.mu.Lock()
	defer c.replies.mu.Unlock()
	m, err := c.modelLocked(ctx, s)
	if err != nil {
		return nil, err
	}
	b := c.replies.bank
	now := c.now()
	out := []replyGroupView{}
	if !all {
		for _, g := range m.Candidates(now, s.Candidates) {
			out = append(out, viewOf(m, b, g, now))
		}
		return out, nil
	}
	for _, g := range m.Groups {
		out = append(out, viewOf(m, b, g, now))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].Uses != out[j].Uses {
			return out[i].Uses > out[j].Uses
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (c *Core) replyStatus(ctx context.Context) map[string]any {
	s := c.replySettings(ctx)
	c.replies.mu.Lock()
	defer c.replies.mu.Unlock()
	out := map[string]any{"settings": s, "running": c.replies.running, "scanned": c.replies.scanned, "total": c.replies.total,
		"built_ts": s.BuiltTS}
	if m, err := c.modelLocked(ctx, s); err == nil {
		now := c.now()
		counts := map[string]int{}
		for _, g := range m.Groups {
			counts[m.StateOf(g, now)]++
		}
		out["groups"] = len(m.Groups)
		out["candidates"] = len(m.Candidates(now, s.Candidates)) - counts[replies.StatePinned]
		out["eligible"] = counts[replies.StateCandidate]
		out["pinned"] = counts[replies.StatePinned]
		out["deleted"] = counts[replies.StateDeleted]
		out["learned_from"] = len(c.replies.bank.Uses)
	}
	// What the Settings page shows to prove it works (suggested-replies.md "Settings").
	if by, err := c.Store.ReplyUsesByNetwork(ctx); err == nil {
		out["learned_by_network"] = by
	}
	out["language_model"] = c.lmStatus()
	if n, err := c.Store.ReplyShownSince(ctx, c.now().Add(-7*24*time.Hour)); err == nil {
		out["shown_week"] = n
	}
	return out
}

// editBank applies one curation to the bank and saves it.
func (c *Core) editBank(ctx context.Context, fn func(b *replies.Bank) (gone []int64, err error)) error {
	s := c.replySettings(ctx)
	c.replies.mu.Lock()
	if c.replies.running {
		c.replies.mu.Unlock()
		return errors.New("a rebuild is running; try again when it is done")
	}
	b, err := c.bankLocked(ctx, s)
	if err != nil {
		c.replies.mu.Unlock()
		return err
	}
	gone, err := fn(b)
	if err == nil {
		err = c.Store.SaveReplyGroups(ctx, b, nil, gone)
	}
	c.replies.model = nil
	c.replies.mu.Unlock()
	if err == nil {
		c.publish(map[string]any{"type": "replies.changed"})
	}
	return err
}

var errNoReplyGroup = errors.New("no such phrase")

func (c *Core) handleReplies(method string, params json.RawMessage) (result any, ok bool, err error) {
	ctx := c.ctx
	type groupParams struct {
		GroupID   int64  `json:"group_id"`
		Text      string `json:"text"`
		All       bool   `json:"all"`
		ConvID    int64  `json:"conversation_id"`
		PersonID  int64  `json:"person_id"`
		ProfileID string `json:"profile_id"`
	}
	ok = true
	switch method {
	case "replies.settings":
		return c.replySettings(ctx), ok, nil
	case "replies.set":
		p, err := parse[replySetParams](params)
		if err != nil {
			return nil, ok, err
		}
		s, err := c.setReplySettings(ctx, p)
		return s, ok, err
	case "replies.examples":
		p, err := parse[struct {
			Limit int `json:"limit"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		ex, err := c.replyExamples(ctx, p.Limit)
		return ex, ok, err
	case "replies.status":
		return c.replyStatus(ctx), ok, nil
	case "replies.list":
		p, err := parse[groupParams](params)
		if err != nil {
			return nil, ok, err
		}
		l, err := c.replyList(ctx, p.All)
		return l, ok, err
	case "replies.suggest":
		p, err := parse[groupParams](params)
		if err != nil {
			return nil, ok, err
		}
		s := c.replySettings(ctx)
		empty := map[string]any{"suggestions": []replies.Suggestion{}, "lang": ""}
		if !s.Learned {
			return empty, ok, nil
		}
		if p.PersonID != 0 {
			sugg, lang, err := c.suggestForPerson(ctx, s, p.PersonID, p.ProfileID)
			return map[string]any{"suggestions": sugg, "lang": lang}, ok, err
		}
		if p.ConvID != 0 {
			sugg, lang, err := c.suggestForConversation(ctx, s, p.ConvID, "chat")
			if err != nil {
				return nil, ok, err
			}
			return map[string]any{"suggestions": sugg, "lang": lang}, ok, nil
		}
		in := replies.Incoming{Text: p.Text, MsgType: "m.text", TS: c.now().In(c.location()), Lang: replies.DetectLang(p.Text)}
		c.replies.mu.Lock()
		m, err := c.modelLocked(ctx, s)
		var sugg []replies.Suggestion
		if err == nil {
			sugg = m.Rank(in, replies.Context{}, c.now(), s.options(true))
		}
		c.replies.mu.Unlock()
		if err != nil {
			return nil, ok, err
		}
		if sugg == nil {
			sugg = []replies.Suggestion{}
		}
		return map[string]any{"suggestions": sugg, "lang": in.Lang}, ok, nil
	case "replies.pin", "replies.unpin", "replies.edit_pin", "replies.delete", "replies.restore":
		p, err := parse[groupParams](params)
		if err != nil {
			return nil, ok, err
		}
		err = c.editBank(ctx, func(b *replies.Bank) ([]int64, error) {
			var g *replies.BankGroup
			if p.GroupID != 0 {
				if g = b.ByID(p.GroupID); g == nil {
					return nil, errNoReplyGroup
				}
			}
			switch method {
			case "replies.pin":
				if g != nil {
					text := g.PinText
					if text == "" {
						text = g.Text
					}
					_, err := b.Pin(text)
					return nil, err
				}
				_, err := b.Pin(p.Text)
				return nil, err
			case "replies.edit_pin":
				if g == nil {
					return nil, errNoReplyGroup
				}
				var gone []int64
				if b.Unpin(g) && g.ID != 0 {
					gone = append(gone, g.ID)
				}
				_, err := b.Pin(p.Text)
				return gone, err
			}
			if g == nil {
				return nil, errNoReplyGroup
			}
			switch method {
			case "replies.unpin":
				if b.Unpin(g) && g.ID != 0 {
					return []int64{g.ID}, nil
				}
			case "replies.delete":
				b.SetSuppressed(g, true)
			case "replies.restore":
				b.SetSuppressed(g, false)
			}
			return nil, nil
		})
		return nil, ok, err
	case "replies.rebuild":
		return map[string]any{"started": c.startReplyRebuild()}, ok, nil
	case "replies.clear":
		c.replies.mu.Lock()
		if c.replies.running {
			c.replies.mu.Unlock()
			return nil, ok, errors.New("a rebuild is running; clear it when it is done")
		}
		err := c.Store.ClearReplyBank(ctx)
		if err == nil {
			c.replies.bank, c.replies.model = nil, nil
			err = c.Store.SetPref(ctx, repliesScope, "built_ts", "")
		}
		c.replies.mu.Unlock()
		if err == nil {
			c.publish(map[string]any{"type": "replies.changed"})
		}
		return nil, ok, err
	}
	return nil, false, nil
}
