package api

import (
	"context"

	"most/core/replies"
	"most/core/store"
)

const personReplySample = 30

// personReplyWeights counts only the most recent eligible settled outgoing texts.
func personReplyWeights(rows []store.PersonReplyMessage) map[string]int {
	counts := map[string]int{}
	eligible := 0
	for _, row := range rows {
		if !row.FromMe || !row.Settled || row.MsgType != "m.text" || !replies.Eligible(row.Text) {
			continue
		}
		counts[replies.Canonical(replies.Key(row.Text))]++
		eligible++
		if eligible == personReplySample {
			return counts
		}
	}
	return nil
}

func (c *Core) suggestForPerson(ctx context.Context, s replySettings, personID int64, profileID string) ([]replies.Suggestion, string, error) {
	empty := []replies.Suggestion{}
	if !s.Chats {
		return empty, "", nil
	}
	now := c.now()
	rows, err := c.Store.PersonReplyHistory(ctx, personID, profileID, now.Add(-replyBackfill).UnixMilli(), now.UnixMilli()+60_000)
	if err != nil || len(rows) == 0 || rows[0].FromMe {
		return empty, "", err
	}
	recent := make([]store.SentMessage, 0, min(30, len(rows)))
	for _, row := range rows[:min(30, len(rows))] {
		recent = append(recent, row.SentMessage)
	}
	in, rankContext, ok := replies.Latest(msgsOf(recent), "", c.location())
	if !ok {
		return empty, "", nil
	}
	options := s.options(false)
	options.PersonalUses = personReplyWeights(rows)
	c.replies.mu.Lock()
	model, err := c.modelLocked(ctx, s)
	if err != nil {
		c.replies.mu.Unlock()
		return empty, "", err
	}
	out := model.Rank(in, rankContext, now, options)
	c.replies.mu.Unlock()
	if conv, err := c.Store.GetConversation(ctx, rows[0].ConversationID); err != nil {
		return empty, "", err
	} else if muxAIConversation(conv) {
		out = readOnlyInstructions(out)
	}
	if len(out) == 0 {
		return empty, in.Lang, nil
	}
	if err := c.Store.NoteReplyShown(ctx, in.NativeID, "chat", now); err != nil {
		c.log.Debug().Err(err).Msg("Reply bank: noting a shown suggestion failed")
	}
	return out, in.Lang, nil
}
