package api

import (
	"context"
	"maps"
	"time"
)

func (c *Core) discoveryHidden(ctx context.Context) map[int64]bool {
	if c.graph == nil {
		return nil
	}
	return c.graph.DiscoveryHidden(ctx)
}

func (c *Core) markDiscoveryDirty() {
	select {
	case c.discoveryDirty <- struct{}{}:
	default:
	}
}

func (c *Core) publishPeopleSuggestions(excluded map[int64]bool) {
	count := len(c.people.Suggestions(excluded))
	if groups, err := c.groupSuggestionSnapshot("", excluded); err == nil {
		count += len(groups.views)
	}
	c.publish(map[string]any{
		"type":        "people.changed",
		"suggestions": count,
	})
}

// Only refresh open screens when eligibility actually changes. Reads still evaluate current
// evidence directly, so they do not depend on this event or on Graph's visual cache.
func (c *Core) discoveryLoop() {
	defer c.peopleWG.Done()
	last := c.discoveryHidden(c.ctx)
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.discoveryDirty:
			// Batch changes from chat history and the call-log import without endlessly debouncing.
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-c.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		case <-ticker.C:
		}
		current := c.discoveryHidden(c.ctx)
		if !maps.Equal(last, current) {
			last = current
			if c.graph != nil {
				c.graph.MainChanged()
			}
			c.markPeopleDirty()
			c.publishPeopleSuggestions(current)
			c.publish(map[string]any{"type": "graph.changed"})
			c.publish(map[string]any{"type": "discovery.changed"})
		}
	}
}
