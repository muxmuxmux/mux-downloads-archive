package api

import (
	"encoding/json"
	"strings"

	"most/core/store"
)

// handleItemTexts serves item texts and preferences (core-api.md). The engines that produce the
// texts run in the platform UI; the core only stores their results, so it never sees a model.
func (c *Core) handleItemTexts(method string, params json.RawMessage) (result any, ok bool, err error) {
	ctx := c.ctx
	ok = true
	switch method {
	case "item.texts":
		p, err := parse[struct {
			ItemIDs []int64 `json:"item_ids"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		texts, err := c.Store.ItemTexts(ctx, p.ItemIDs)
		return texts, ok, err

	case "item.text.put":
		p, err := parse[store.ItemText](params)
		if err != nil {
			return nil, ok, err
		}
		p.Text = strings.TrimSpace(p.Text)
		convID, err := c.Store.PutItemText(ctx, &p)
		if err != nil {
			return nil, ok, err
		}
		c.publishItemText(convID, p.ItemID, p.Kind)
		return &p, ok, nil

	case "item.text.delete":
		p, err := parse[struct {
			ItemID int64  `json:"item_id"`
			Kind   string `json:"kind"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		convID, err := c.Store.DeleteItemText(ctx, p.ItemID, p.Kind)
		if err != nil {
			return nil, ok, err
		}
		c.publishItemText(convID, p.ItemID, p.Kind)
		return nil, ok, nil

	case "prefs.get":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		scope, err := c.reads.ConversationScope(ctx, p.ConversationID)
		if err != nil {
			return nil, ok, err
		}
		prefs, err := c.reads.Prefs(ctx, scope)
		return prefs, ok, err

	case "prefs.set":
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			Key            string `json:"key"`
			Value          string `json:"value"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		scope, err := c.Store.ConversationScope(ctx, p.ConversationID)
		if err != nil {
			return nil, ok, err
		}
		if err = c.Store.SetPref(ctx, scope, p.Key, p.Value); err != nil {
			return nil, ok, err
		}
		c.publish(map[string]any{"type": "prefs.changed", "conversation_id": p.ConversationID, "key": p.Key, "value": p.Value})
		return nil, ok, nil
	}
	return nil, false, nil
}

func (c *Core) publishItemText(convID, itemID int64, kind string) {
	c.publish(map[string]any{"type": "item.text_changed", "conversation_id": convID, "item_id": itemID, "kind": kind})
}
