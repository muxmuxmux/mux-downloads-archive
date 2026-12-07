//go:build !no_signal

package api

import (
	"context"
	"time"

	"github.com/google/uuid"
	signal "go.mau.fi/mautrix-signal/pkg/connector"
	"go.mau.fi/mautrix-signal/pkg/libsignalgo"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/events"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/protobuf/signalpb"
	"maunium.net/go/mautrix/bridgev2"

	"most/core/graph"
	"most/core/localmx"
	"most/core/networks"
)

func configureSignalStories(ctx context.Context, connector bridgev2.NetworkConnector, mx *localmx.Connector) {
	if receiver, ok := connector.(interface {
		SetSignalStoryHandler(func(*signal.SignalClient, *events.Story) bool)
	}); ok {
		receiver.SetSignalStoryHandler(func(client *signal.SignalClient, story *events.Story) bool {
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			if err := mx.ReceiveSignalStory(ctx, client, story); err != nil {
				mx.Log.Warn().Msg("Signal story ingestion failed")
				return false
			}
			return true
		})
	}
}

func (c *Core) markSignalStorySeen(target *graph.SeenTarget, permit networks.StoryReceiptPermit) networks.WhatsAppStoryReceipt {
	ctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
	defer cancel()
	account, err := c.Store.GetAccount(ctx, target.AccountID)
	if err != nil || account == nil || account.Network != "signal" {
		return networks.WhatsAppReceiptUnavailable
	}
	login, err := c.bridgeLogin(account)
	if err != nil {
		return networks.WhatsAppReceiptDisconnected
	}
	client, ok := login.Client.(*signal.SignalClient)
	if !ok || client.Client == nil || !client.Client.IsConnected() {
		return networks.WhatsAppReceiptDisconnected
	}
	author, err := uuid.Parse(target.SignalAuthor)
	if err != nil || author == uuid.Nil || author == client.Client.Store.ACI || target.SignalTimestamp <= 0 {
		return networks.WhatsAppReceiptUnavailable
	}
	blocked, err := client.Client.Store.RecipientStore.IsBlocked(ctx, author)
	if err != nil || blocked || !signalStoryReceiptsEnabled(client.Client.Store.DeviceData.AccountRecord) {
		return networks.WhatsAppReceiptWithheld
	}
	if !permit() || !signalStoryReceiptsEnabled(client.Client.Store.DeviceData.AccountRecord) {
		return networks.WhatsAppReceiptWithheld
	}
	result := client.Client.SendMessage(ctx, libsignalgo.NewACIServiceID(author), &signalpb.Content{
		Content: &signalpb.Content_ReceiptMessage{
			ReceiptMessage: &signalpb.ReceiptMessage{
				Type: signalpb.ReceiptMessage_VIEWED.Enum(), Timestamp: []uint64{uint64(target.SignalTimestamp)},
			},
		},
	})
	if result.WasSuccessful {
		return networks.WhatsAppReceiptSubmitted
	}
	return networks.WhatsAppReceiptUnconfirmed
}

func signalStoryReceiptsEnabled(record *signalpb.AccountRecord) bool {
	return !record.GetStoriesDisabled() && record.GetStoryViewReceiptsEnabled() == signalpb.OptionalBool_ENABLED && record.GetReadReceipts()
}
