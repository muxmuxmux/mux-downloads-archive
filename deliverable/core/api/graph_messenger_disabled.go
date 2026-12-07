//go:build no_messenger

package api

import (
	"context"
	"errors"
	"most/core/graph"
	"most/core/networks"
)

func (c *Core) pollGraphMessenger(bool) {}

func (c *Core) requestMessengerStoryRefresh() {}

func (c *Core) loadMessengerStory(context.Context, int64, string, map[string]bool) error {
	return errors.New("Messenger Stories is unavailable in this build")
}

func (c *Core) markMessengerStorySeen(*graph.SeenTarget, networks.StoryReceiptPermit) networks.WhatsAppStoryReceipt {
	return networks.WhatsAppReceiptUnavailable
}
