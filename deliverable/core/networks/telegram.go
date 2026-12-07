//go:build !no_telegram

package networks

import (
	"context"
	"fmt"
	"reflect"
	"time"
	"unsafe"

	telegram "go.mau.fi/mautrix-telegram/pkg/connector"
	"go.mau.fi/mautrix-telegram/pkg/connector/ids"
	gotd "go.mau.fi/mautrix-telegram/pkg/gotd/telegram"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

func init() {
	register(&Network{ID: "telegram", DisplayName: "Telegram", New: newTelegram, NeedsConfig: telegramNeeds, Wake: wakeTelegram, FetchProfileAbout: telegramFetchBio, FetchChatLook: telegramFetchDMLook,
		CanMentionUser: telegramCanMentionUser, Recommended: "qr", RecommendReason: "Most reliable; no code by SMS"})
}

func telegramCanMentionUser(ctx context.Context, client bridgev2.NetworkAPI, target networkid.UserID) bool {
	tc, ok := client.(*telegram.TelegramClient)
	if !ok || tc.ScopedStore == nil {
		return false
	}
	peerType, userID, err := ids.ParseUserID(target)
	if err != nil || peerType != ids.PeerTypeUser || userID <= 0 {
		return false
	}
	hash, err := tc.ScopedStore.GetAccessHash(ctx, peerType, userID)
	return err == nil && hash != 0
}

// Telegram keepalive (chat-networks.md, "Telegram keepalive"). gotd's own ping loop sends
// ping_delay_disconnect, which makes Telegram close the socket interval + timeout seconds after the
// last one; gotd's timer stops while the phone's CPU sleeps, so any such deadline is missed. The
// interval is therefore so long that gotd never sends it, and most keeps the connection alive
// itself with a plain ping on every wake-up (wakeTelegram), under Telegram's ~115 s idle timeout.
const (
	TelegramPingInterval = 10 * 365 * 24 * 60 * 60 // ten years: effectively never
	TelegramPingTimeout  = 30
)

func telegramNeeds(s *Settings) string {
	if s == nil || s.Telegram.APIID == 0 || s.Telegram.APIHash == "" {
		return "telegram_api_keys"
	}
	return ""
}

func newTelegram(s *Settings) (bridgev2.NetworkConnector, error) {
	if telegramNeeds(s) != "" {
		return nil, fmt.Errorf("telegram needs your own api_id and api_hash from my.telegram.org")
	}
	connector := &telegram.TelegramConnector{}
	tg, err := loadDefaults[telegram.TelegramConfig](connector)
	if err != nil {
		return nil, err
	}
	tg.APIID, tg.APIHash = s.Telegram.APIID, s.Telegram.APIHash
	// gotd sends ping_delay_disconnect with disconnect_delay = interval + timeout, and Telegram closes
	// the socket that long after the last ping. While the phone's CPU sleeps, gotd's ping timer does
	// not run, so the default 30 s + 10 s dropped the connection 40 s into every sleep. A 5-minute
	// delay keeps an idle connection through ordinary sleeps (chat-networks.md, "Telegram keepalive").
	tg.Ping.IntervalSeconds, tg.Ping.TimeoutSeconds = TelegramPingInterval, TelegramPingTimeout
	// Telegram > Settings > Devices shows this name.
	tg.DeviceInfo.DeviceModel = deviceName(s)
	tg.Sync.UpdateLimit, tg.Sync.CreateLimit = 100, 100
	tg.Sync.DirectChats = true
	tg.MemberList.MaxInitialSync = 20
	tg.ContactNames, tg.ContactAvatars = true, true
	tg.AnimatedSticker.Target = "disable"
	tg.AlwaysTombstoneOnSupergroupMigration = true
	tg.SavedMessagesAvatar = ""
	if err = tg.PostProcess(); err != nil {
		return nil, err
	}
	if err = connector.ValidateConfig(); err != nil {
		return nil, err
	}
	connector.ChatLookObserver = telegramLookObserver(s)
	// A ringing call answered in another session or ended stops ringing (chat-networks.md
	// "Incoming calls"); its record still comes from the service message.
	connector.CallUpdates = func(_ context.Context, login *bridgev2.UserLogin, callID, state string) {
		emitCall(CallEvent{Network: "telegram", Login: login, Kind: state, CallID: callID, TS: time.Now()})
	}
	return &tgConnector{TelegramConnector: connector, presence: s.ContactPresence}, nil
}

// gotdClient returns the gotd client inside the connector's TelegramClient. The field is unexported
// and the connector offers no ping, so it is read by reflection; TestTelegramClientField guards it
// against an upstream rename. Upstream code is not changed.
func gotdClient(tc *telegram.TelegramClient) *gotd.Client {
	if tc == nil {
		return nil
	}
	f := reflect.ValueOf(tc).Elem().FieldByName("client")
	if !f.IsValid() || f.Type() != reflect.TypeOf((*gotd.Client)(nil)) {
		return nil
	}
	return reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Interface().(*gotd.Client)
}

// telegramPingWait is how long a wake-up ping may go unanswered before the check reports it.
const telegramPingWait = 8 * time.Second

// wakeTelegram sends one plain MTProto ping on the login's current gotd client, re-read from the
// connector each time, which counts as activity for Telegram's idle timeout without setting a
// disconnect deadline. It never restarts anything; an unanswered ping is reported to the core.
func wakeTelegram(ctx context.Context, login *bridgev2.UserLogin) WakeResult {
	tc, ok := login.Client.(*telegram.TelegramClient)
	if !ok || !tc.IsLoggedIn() {
		return WakeResult{}
	}
	cli := gotdClient(tc)
	if cli == nil {
		return WakeResult{}
	}
	pingCtx, cancel := context.WithTimeout(ctx, telegramPingWait)
	err := cli.Ping(pingCtx)
	cancel()
	if err == nil || ctx.Err() != nil {
		// Answered, or the whole check ran out of time (the phone went back to sleep): try next time.
		return WakeResult{Checked: true}
	}
	return WakeResult{Checked: true, Unanswered: true}
}
