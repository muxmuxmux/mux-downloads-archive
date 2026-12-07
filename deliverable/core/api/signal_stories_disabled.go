//go:build no_signal

package api

import (
	"context"

	"maunium.net/go/mautrix/bridgev2"

	"most/core/graph"
	"most/core/localmx"
	"most/core/networks"
)

func configureSignalStories(context.Context, bridgev2.NetworkConnector, *localmx.Connector) {}

func (c *Core) markSignalStorySeen(*graph.SeenTarget, networks.StoryReceiptPermit) networks.WhatsAppStoryReceipt {
	return networks.WhatsAppReceiptUnavailable
}
