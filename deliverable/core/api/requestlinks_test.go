package api

import (
	"testing"

	"most/core/store"
)

// TestRequestLinks checks Open in app (requests.md "Open in app"): each network's link to the exact
// thread or person, from the IDs most holds, and no link where nothing identifies them.
func TestRequestLinks(t *testing.T) {
	cases := []struct {
		network, portal string
		peer            store.Peer
		want            string
	}{
		{"messenger", "100000000000001", store.Peer{NativeID: "100000000000001"}, "https://www.messenger.com/t/100000000000001"},
		{"messenger", "100000000000001@msgr", store.Peer{NativeID: "100000000000002"}, "https://m.me/100000000000002"},
		{"messenger", "x@msgr", store.Peer{NativeID: "lid-1"}, ""},
		{"instagram", "3400000000000001", store.Peer{NativeID: "17840000", Handle: "initech.design"}, "https://ig.me/m/initech.design"},
		{"instagram", "3400000000000001", store.Peer{NativeID: "17840000"}, "https://www.instagram.com/direct/t/3400000000000001/"},
		{"linkedin", "urn:li:msg_conversation:(urn:li:fsd_profile:ACoAAself,2-dGhyZWFk==)", store.Peer{NativeID: "ACoAApeer"},
			"https://www.linkedin.com/messaging/thread/2-dGhyZWFk==/"},
		{"linkedin", "urn:li:other", store.Peer{NativeID: "ACoAApeer"}, "https://www.linkedin.com/in/ACoAApeer/"},
		{"x", "1000-2000", store.Peer{}, "https://x.com/messages/1000-2000"},
		{"discord", "1200000000000000000", store.Peer{}, "https://discord.com/channels/@me/1200000000000000000"},
		// A Reddit chat keeps the link its request had once it is accepted.
		{"reddit", "!room1:reddit.com", store.Peer{NativeID: "t2_peer"}, "https://chat.reddit.com/room/%21room1:reddit.com"},
		{"reddit", "not-a-room", store.Peer{}, ""},
		{"signal", "00000000-0000-0000-0000-000000000001", store.Peer{NativeID: "00000000-0000-0000-0000-000000000001"}, ""},
		{"whatsapp", "15550001111@s.whatsapp.net", store.Peer{NativeID: "15550001111"}, "https://wa.me/15550001111"},
		{"whatsapp", "1@lid", store.Peer{NativeID: "lid-1", Phone: "+15550002222"}, "https://wa.me/15550002222"},
		{"whatsapp", "1@lid", store.Peer{NativeID: "lid-1"}, ""},
		{"telegram", "user:42", store.Peer{NativeID: "42", Handle: "initech_bot"}, "https://t.me/initech_bot"},
		{"telegram", "user:42", store.Peer{NativeID: "42"}, "tg://user?id=42"},
		{"telegram", "user:42", store.Peer{NativeID: "42", Handle: "bad/handle"}, "tg://user?id=42"},
	}
	for _, tc := range cases {
		if got := requestLink(tc.network, tc.portal, tc.peer); got != tc.want {
			t.Errorf("%s %q %+v: link = %q, want %q", tc.network, tc.portal, tc.peer, got, tc.want)
		}
	}
}

// TestGmailThreadLink checks Open in app for a Gmail thread (views.md "Open in app"): the
// X-GM-THRID in hex under the account's address, and no link for a References-keyed thread.
func TestGmailThreadLink(t *testing.T) {
	if got, want := gmailThreadLink("a@example.com", "gmail:a@example.com/thread/1700000000000000001"),
		"https://mail.google.com/mail/u/a@example.com/#all/17979cfe362a0001"; got != want {
		t.Errorf("link = %q, want %q", got, want)
	}
	for _, native := range []string{"gmail:a/thread/ref-abc", "gmail:a/other/1", ""} {
		if got := gmailThreadLink("a@example.com", native); got != "" {
			t.Errorf("%q: link = %q, want none", native, got)
		}
	}
	if got := gmailThreadLink("", "gmail:a/thread/1"); got != "" {
		t.Errorf("no address: link = %q", got)
	}
}
