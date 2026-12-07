//go:build !no_telegram

package networks

import (
	"testing"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
)

func TestTelegramPresenceIsOnlineOnlyForOnlineStatus(t *testing.T) {
	expires := int(time.Unix(1_800_000_300, 0).Unix())
	evt, ok := telegramPresence(&tg.Updates{Updates: []tg.UpdateClass{
		&tg.UpdateUserStatus{UserID: 101, Status: &tg.UserStatusOnline{Expires: expires}},
		&tg.UpdateUserStatus{UserID: 102, Status: &tg.UserStatusOffline{WasOnline: expires}},
		&tg.UpdateUserStatus{UserID: 103, Status: &tg.UserStatusRecently{}},
		&tg.UpdateUserStatus{UserID: 104, Status: &tg.UserStatusEmpty{}},
		&tg.UpdateNewMessage{},
	}})
	if !ok || evt.Network != "telegram" || len(evt.Contacts) != 4 {
		t.Fatalf("event = %+v", evt)
	}
	if c := evt.Contacts[0]; c.NativeID != "101" || !c.Online || c.Expires.Unix() != int64(expires) {
		t.Fatalf("online contact = %+v", c)
	}
	for _, c := range evt.Contacts[1:] {
		if c.Online {
			t.Fatalf("%s counted as online", c.NativeID)
		}
	}
	if _, ok := telegramPresence(&tg.UpdateShort{Update: &tg.UpdateNewMessage{}}); ok {
		t.Fatal("a batch without status updates produced presence")
	}
}

func TestTelegramPresenceSeedsFromUsersInTheBatch(t *testing.T) {
	expires := 1_800_000_300
	evt, ok := telegramPresence(&tg.UpdatesCombined{
		Users: []tg.UserClass{
			&tg.User{ID: 201, Status: &tg.UserStatusOnline{Expires: expires}},
			&tg.User{ID: 202, Status: &tg.UserStatusLastWeek{}},
			&tg.User{ID: 203}, // no status: says nothing
			&tg.User{ID: 204, Min: true, Status: &tg.UserStatusOnline{Expires: expires}},  // min user
			&tg.User{ID: 205, Self: true, Status: &tg.UserStatusOnline{Expires: expires}}, // the user
			&tg.UserEmpty{ID: 206},
			&tg.User{ID: 207, Status: &tg.UserStatusOnline{Expires: expires}},
		},
		Updates: []tg.UpdateClass{&tg.UpdateUserStatus{UserID: 207, Status: &tg.UserStatusOffline{}}},
	})
	if !ok || len(evt.Contacts) != 4 {
		t.Fatalf("event = %+v", evt)
	}
	want := []struct {
		id     string
		online bool
	}{{"201", true}, {"202", false}, {"207", true}, {"207", false}}
	for i, w := range want {
		if c := evt.Contacts[i]; c.NativeID != w.id || c.Online != w.online {
			t.Fatalf("contact %d = %+v, want %+v", i, c, w)
		}
	}
	if !evt.Contacts[0].Expires.Equal(time.Unix(int64(expires), 0)) {
		t.Fatalf("expiry = %v", evt.Contacts[0].Expires)
	}
}
