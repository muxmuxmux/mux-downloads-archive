//go:build !no_telegram

package networks

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	telegram "go.mau.fi/mautrix-telegram/pkg/connector"
	"go.mau.fi/mautrix-telegram/pkg/connector/ids"
	tgstore "go.mau.fi/mautrix-telegram/pkg/connector/store"
	gotd "go.mau.fi/mautrix-telegram/pkg/gotd/telegram"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
)

// TestTelegramKeepalive checks that gotd's own ping loop never sends ping_delay_disconnect, which
// would make Telegram close the socket while the phone sleeps (chat-networks.md, "Telegram keepalive").
func TestTelegramKeepalive(t *testing.T) {
	s := &Settings{}
	s.Telegram.APIID, s.Telegram.APIHash = 12345, "0123456789abcdef0123456789abcdef"
	conn, err := newTelegram(s)
	if err != nil {
		t.Fatal(err)
	}
	cfg := conn.(*tgConnector).Config
	if cfg.Ping.IntervalSeconds < 365*24*60*60 {
		t.Fatalf("gotd pings every %d s; it must effectively never send ping_delay_disconnect", cfg.Ping.IntervalSeconds)
	}
	// disconnect_delay is an MTProto int: interval + timeout must fit in 32 bits.
	if delay := cfg.Ping.IntervalSeconds + cfg.Ping.TimeoutSeconds; delay > 1<<31-1 {
		t.Fatalf("disconnect_delay %d overflows", delay)
	}
}

func TestTelegramMentionRequiresExactScopedUserAccessHash(t *testing.T) {
	ctx := context.Background()
	db, err := dbutil.NewFromConfig("most", dbutil.Config{PoolConfig: dbutil.PoolConfig{
		Type: "sqlite3-fk-wal", URI: "file:" + filepath.Join(t.TempDir(), "mention.db"),
	}}, dbutil.NoopLogger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(ctx, `CREATE TABLE telegram_access_hash (
		user_id BIGINT NOT NULL, entity_type TEXT NOT NULL, entity_id BIGINT NOT NULL,
		access_hash BIGINT NOT NULL, PRIMARY KEY (user_id, entity_type, entity_id))`); err != nil {
		t.Fatal(err)
	}
	container := tgstore.NewStore(db, dbutil.NoopLogger)
	sender := container.GetScopedStore(100)
	other := container.GetScopedStore(101)
	client := &telegram.TelegramClient{ScopedStore: sender}
	const peer = 200
	if err := other.SetAccessHash(ctx, ids.PeerTypeUser, peer, 123); err != nil {
		t.Fatal(err)
	}
	if telegramCanMentionUser(ctx, client, ids.MakeUserID(peer)) {
		t.Fatal("other account's access hash made the user mentionable")
	}
	if err := sender.SetAccessHash(ctx, ids.PeerTypeUser, peer, 321); err != nil {
		t.Fatal(err)
	}
	if !telegramCanMentionUser(ctx, client, ids.MakeUserID(peer)) || telegramCanMentionUser(ctx, client, ids.MakeChannelUserID(peer)) {
		t.Fatal("a valid user was rejected or a channel was offered as a person")
	}
}

// TestTelegramClientField guards the reflection in gotdClient against an upstream rename.
func TestTelegramClientField(t *testing.T) {
	f, ok := reflect.TypeOf(telegram.TelegramClient{}).FieldByName("client")
	if !ok || f.Type != reflect.TypeOf((*gotd.Client)(nil)) {
		t.Fatalf("TelegramClient.client is %v (found %v); update gotdClient", f.Type, ok)
	}
	if gotdClient(&telegram.TelegramClient{}) != nil {
		t.Fatal("a client without a gotd client should give nil")
	}
}
