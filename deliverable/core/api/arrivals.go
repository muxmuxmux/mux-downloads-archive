package api

import (
	"encoding/json"
	"fmt"

	"most/core/sources/arrivals"
)

// Quick Share arrivals (nearby-share.md): the platform lists the granted folder and passes Quick
// Share's own notifications here.

func (c *Core) handleArrivals(method string, params json.RawMessage) (result any, ok bool, err error) {
	ok = true
	switch method {
	case "arrivals.sync":
		p, err := parse[struct {
			Files    []arrivals.File `json:"files"`
			Hints    []arrivals.Hint `json:"hints"`
			Complete bool            `json:"complete"`
			Names    bool            `json:"names"` // notification access is on
		}](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := arrivals.Sync(c.ctx, arrivals.Options{Store: c.Store, Sink: (*sink)(c), Names: p.Names}, p.Files, p.Hints, p.Complete)
		if err != nil {
			return nil, ok, err
		}
		// Counts only: file names, device names and notification text are never logged.
		c.log.Info().Str("network", arrivals.Network).Int("files", len(p.Files)).Int("hints", len(p.Hints)).
			Int("added", res.Added).Int("removed", res.Removed).Int("deferred", res.Deferred).Msg("Synced Quick Share arrivals")
		if res.Added > 0 || res.Removed > 0 {
			c.markPeopleDirty()
			c.publish(map[string]any{"type": "hub.changed"})
		}
		c.publishAccount(arrivals.AccountID)
		return res, ok, nil

	case "arrivals.set_state":
		p, err := parse[struct {
			State   string `json:"state"` // "off" or "error"
			Message string `json:"message"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		state, msg := "UNKNOWN_ERROR", p.Message
		switch p.State {
		case "off":
			state, msg = "ACCESS_OFF", "Folder access off"
		case "error":
		default:
			return nil, ok, fmt.Errorf("unknown arrivals state %q", p.State)
		}
		if err = arrivals.SetState(c.ctx, c.Store, state, msg); err != nil {
			return nil, ok, err
		}
		c.publishAccount(arrivals.AccountID)
		return nil, ok, nil
	}
	return nil, false, nil
}
