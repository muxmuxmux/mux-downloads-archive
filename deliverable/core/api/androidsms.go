package api

import (
	"context"
	"encoding/json"

	"most/core/sources/androidsms"
)

func (c *Core) handleAndroidSMS(method string, raw json.RawMessage) (any, error) {
	ctx := c.ctx
	c.smsMu.Lock()
	defer c.smsMu.Unlock()

	switch method {
	case "sms.status":
		return androidsms.State(ctx, c.Store)
	case "sms.access":
		p, err := parse[struct {
			Grant         bool `json:"granted"`
			Enable        bool `json:"enable"`
			ProviderError bool `json:"provider_error"`
		}](raw)
		if err != nil {
			return nil, err
		}
		if p.Enable && p.Grant {
			if err = androidsms.Enable(ctx, c.Store); err != nil {
				return nil, err
			}
		}
		status, changed, err := androidsms.RefreshAccess(ctx, c.Store, p.Grant, p.ProviderError)
		if err == nil && changed {
			c.publishAccount(androidsms.AccountID)
		}
		return status, err
	case "sms.sync":
		p, err := parse[struct {
			Region string               `json:"region"`
			Rows   []androidsms.Row     `json:"rows"`
			Scan   *androidsms.ScanPage `json:"scan,omitempty"`
		}](raw)
		if err != nil {
			return nil, err
		}
		status, items, err := androidsms.SyncProvider(ctx, c.Store, p.Region, p.Rows, p.Scan)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			c.reconcileSMSOverlap(ctx, item.NativeID)
			if item, err := c.Store.ItemByNativeID(ctx, item.NativeID); err == nil && item != nil {
				(*sink)(c).ItemAdded(ctx, item, false)
			}
		}
		if len(items) > 0 {
			c.markPeopleDirty()
			c.publish(map[string]any{"type": "hub.changed"})
		}
		return status, nil
	}
	return nil, nil
}

func (c *Core) reconcileSMSOverlap(ctx context.Context, nativeID string) {
	conversation, err := androidsms.ReconcileOverlap(ctx, c.Store, nativeID)
	if err != nil {
		c.log.Debug().Msg("Could not compare a Phone SMS copy")
	} else if conversation != 0 {
		c.publish(map[string]any{"type": "item.changed", "conversation_id": conversation})
		c.publish(map[string]any{"type": "hub.changed"})
	}
}

func (c *Core) reconcileGoogleMessagesItem(ctx context.Context, nativeID string) {
	c.smsMu.Lock()
	defer c.smsMu.Unlock()
	c.reconcileSMSOverlap(ctx, nativeID)
}
