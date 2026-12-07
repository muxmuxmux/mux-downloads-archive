//go:build !no_telegram

package networks

import (
	"testing"

	"go.mau.fi/mautrix-telegram/pkg/connector/ids"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
)

func TestTelegramStoryAuthorScope(t *testing.T) {
	loginID := ids.MakeUserLoginID(42)
	cases := []struct {
		name string
		peer tg.PeerClass
		want bool
	}{
		{"contact", &tg.PeerUser{UserID: 43}, true},
		{"self", &tg.PeerUser{UserID: 42}, false},
		{"invalid user", &tg.PeerUser{}, false},
		{"channel or supergroup", &tg.PeerChannel{ChannelID: 43}, false},
		{"basic group", &tg.PeerChat{ChatID: 43}, false},
		{"missing peer", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			author, ok := telegramStoryAuthor(loginID, tc.peer)
			if ok != tc.want || (author != nil) != tc.want {
				t.Fatalf("author = %v, eligible = %t", author, ok)
			}
		})
	}
}
