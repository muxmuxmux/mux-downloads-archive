package api

import (
	"context"

	"most/core/replies"
	"most/core/store"
)

// replyExample is one of Settings' live examples: a recent chat whose latest message is someone
// else's, and every candidate the model would consider for it with its confidence.
type replyExample struct {
	ConversationID int64                `json:"conversation_id"`
	Network        string               `json:"network"`
	Title          string               `json:"title"`
	Text           string               `json:"text"`
	Candidates     []replies.Suggestion `json:"candidates"`
}

// replyExamples answers up to limit (default 10) recent chats whose latest message is someone
// else's, the newest of each network first, then the newest of the rest, for Settings' live
// examples (suggested-replies.md "Settings → Suggested replies"). The candidates are ranked with
// no threshold, so the page applies its slider without asking again. Nothing here is logged.
func (c *Core) replyExamples(ctx context.Context, limit int) ([]replyExample, error) {
	if limit <= 0 || limit > 20 {
		limit = 10
	}
	out := []replyExample{}
	s := c.replySettings(ctx)
	if !s.Learned {
		return out, nil
	}
	rows, err := c.Store.DB.QueryContext(ctx, `SELECT id FROM most_conversation WHERE kind NOT IN ('email_thread', 'event')
		ORDER BY last_activity_ts DESC LIMIT 300`)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	type found struct {
		conv *store.Conversation
		in   replies.Incoming
		ctx  replies.Context
	}
	var all []found
	for _, id := range ids {
		if len(all) >= limit*4 {
			break
		}
		conv, err := c.Store.GetConversation(ctx, id)
		if err != nil || conv == nil || isEmailNetwork(conv.Network) || conv.Network == "github" || conv.Network == "quickshare" {
			continue
		}
		recent, err := c.Store.RecentChatMessages(ctx, id, c.now().UnixMilli()+60_000, 30)
		if err != nil || len(recent) == 0 {
			continue
		}
		key, err := c.Store.ConversationKey(ctx, id)
		if err != nil {
			continue
		}
		in, rctx, ok := replies.Latest(msgsOf(recent), key, c.location())
		if !ok || (in.Text == "" && !in.Reaction) {
			continue
		}
		all = append(all, found{conv, in, rctx})
	}
	// The newest chat of each network first, then the newest of the rest, in order of recency.
	var picked []found
	used := map[int64]bool{}
	seen := map[string]bool{}
	for _, f := range all {
		if len(picked) < limit && !seen[f.conv.Network] {
			seen[f.conv.Network], used[f.conv.ID] = true, true
			picked = append(picked, f)
		}
	}
	for _, f := range all {
		if len(picked) < limit && !used[f.conv.ID] {
			used[f.conv.ID] = true
			picked = append(picked, f)
		}
	}
	opt := s.options(true)
	opt.MinConfidence, opt.Show = 0, 10
	c.replies.mu.Lock()
	defer c.replies.mu.Unlock()
	m, err := c.modelLocked(ctx, s)
	if err != nil {
		return nil, err
	}
	for _, f := range picked {
		cands := m.Rank(f.in, f.ctx, c.now(), opt)
		if cands == nil {
			cands = []replies.Suggestion{}
		}
		text := f.in.Text
		if r := []rune(text); len(r) > 200 {
			text = string(r[:200])
		}
		out = append(out, replyExample{ConversationID: f.conv.ID, Network: f.conv.Network, Title: f.conv.Title, Text: text, Candidates: cands})
	}
	return out, nil
}
