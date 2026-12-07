package api

import (
	"reflect"
	"testing"

	"most/core/people"
	"most/core/store"
)

// TestChatCapsAcrossAccounts: a network's new-chat capabilities merge every logged-in account's
// (views.md "New conversation"), not only the first one's.
func TestChatCapsAcrossAccounts(t *testing.T) {
	caps := &NetworkChatCaps{Network: "telegram", DisplayName: "Telegram"}
	mergeChatCaps(caps, []AccountChatCaps{
		{AccountID: "telegram:1"},
		{AccountID: "telegram:2", StartChat: true},
		{AccountID: "telegram:3", StartChat: true, CreateGroup: true},
	})
	if !caps.StartChat || !caps.CreateGroup || caps.AccountID != "telegram:2" || caps.StartReason != "" || len(caps.Accounts) != 3 {
		t.Errorf("merged: %+v", caps)
	}

	none := &NetworkChatCaps{Network: "reddit", DisplayName: "Reddit"}
	mergeChatCaps(none, []AccountChatCaps{{AccountID: "reddit:a"}, {AccountID: "reddit:b"}})
	if none.StartChat || none.AccountID != "reddit:a" || none.StartReason == "" {
		t.Errorf("no account can start: %+v", none)
	}

	// Each account that can start a chat is offered, those that already know the person first.
	ii := &people.IdentityInfo{Sources: []*store.IdentitySource{{AccountID: "telegram:3", Origin: store.OriginChat}}}
	if got := startAccounts(caps, ii); !reflect.DeepEqual(got, []string{"telegram:3", "telegram:2"}) {
		t.Errorf("start accounts: %v", got)
	}
}
