//go:build no_instagram

package api

import (
	"context"
	"errors"
	"most/core/graph"
	"most/core/networks"
)

var errInstagramStoriesUnavailable = errors.New("Instagram Stories is unavailable")

func (c *Core) pollGraphInstagram(bool) {}
func (c *Core) refreshInstagramStories(context.Context, bool) error {
	return errInstagramStoriesUnavailable
}
func (c *Core) loadInstagramStory(context.Context, int64, string, map[string]bool) error {
	return errInstagramStoriesUnavailable
}

func (c *Core) markInstagramStorySeen(*graph.SeenTarget, networks.StoryReceiptPermit) networks.WhatsAppStoryReceipt {
	return networks.WhatsAppReceiptUnavailable
}

func (c *Core) requestInstagramStoryRefresh() {}
