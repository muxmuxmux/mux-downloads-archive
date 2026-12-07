package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"most/core/muxrules"
)

// The mux assistant's Background AI setting (mux-ai.md "Background AI setting"): Off, With limits
// or No limits, stored in the Store's meta. Rules and scheduled follow-ups read it on every
// evaluation and run, so a change applies to the next run. The background send limits
// (approval_limit.go) are not part of it and apply in every mode.

const muxAIBackgroundMeta = "muxai.background"

// muxAIBackground is the stored setting, or With limits at the defaults when none is stored.
func (c *Core) muxAIBackground(ctx context.Context) muxrules.Background {
	raw, err := c.Store.Meta(ctx, muxAIBackgroundMeta)
	if err != nil {
		return muxrules.DefaultBackground()
	}
	return muxrules.ParseStoredBackground(raw)
}

// setMuxAIBackground validates and saves the setting, and tells the app.
func (c *Core) setMuxAIBackground(ctx context.Context, b muxrules.Background) error {
	if err := b.Validate(); err != nil {
		return err
	}
	raw, _ := json.Marshal(b)
	if err := c.Store.SetMeta(ctx, muxAIBackgroundMeta, string(raw)); err != nil {
		return err
	}
	c.publish(map[string]any{"type": "muxai.background.changed", "mode": b.Mode, "limits": b.Limits})
	return nil
}

// muxAIBackgroundView is what muxai.background.get and .set return (core-api.md "Background AI").
type muxAIBackgroundView struct {
	Mode     muxrules.Mode             `json:"mode"`
	Limits   muxrules.BackgroundLimits `json:"limits"`
	Defaults muxrules.BackgroundLimits `json:"defaults"`
	Maximums muxrules.BackgroundLimits `json:"maximums"`
	Run      muxrules.RunBounds        `json:"run"`
	Usage    muxrules.Usage            `json:"usage"`
}

func (c *Core) muxAIBackgroundView(ctx context.Context) (muxAIBackgroundView, error) {
	b := c.muxAIBackground(ctx)
	v := muxAIBackgroundView{Mode: b.Mode, Limits: b.Limits, Defaults: muxrules.DefaultLimits,
		Maximums: muxrules.LimitMaximums, Run: b.Run()}
	svc, err := c.muxAIRules()
	if err != nil {
		return v, err
	}
	v.Usage, err = svc.Usage(ctx)
	return v, err
}

// handleMuxAIBackground answers muxai.background.get and muxai.background.set.
func (c *Core) handleMuxAIBackground(method string, raw json.RawMessage) (any, error) {
	switch method {
	case "muxai.background.get":
		return c.muxAIBackgroundView(c.ctx)
	case "muxai.background.set":
		p, err := parse[struct {
			Mode   muxrules.Mode   `json:"mode"`
			Limits json.RawMessage `json:"limits"`
		}](raw)
		if err != nil {
			return nil, err
		}
		req, _ := json.Marshal(map[string]any{"mode": p.Mode, "limits": p.Limits})
		b, err := muxrules.DecodeBackground(req, c.muxAIBackground(c.ctx))
		var ve *muxrules.ValidationError
		if errors.As(err, &ve) {
			return nil, errors.New(ve.Msg)
		}
		if err != nil {
			return nil, err
		}
		if err := c.setMuxAIBackground(c.ctx, b); err != nil {
			return nil, err
		}
		return c.muxAIBackgroundView(c.ctx)
	}
	return nil, fmt.Errorf("unknown method %s", method)
}
