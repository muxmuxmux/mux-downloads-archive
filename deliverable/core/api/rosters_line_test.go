//go:build !no_line

package api

import (
	"errors"
	"fmt"
	"testing"

	"github.com/beeper/line/pkg/line"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
)

// A LINE group's members become a complete roster without the user; invitees are not members, and
// a group of more than 50 keeps only its count.
func TestLineRosterGroup(t *testing.T) {
	var got []networkid.UserID
	ensure := func(u networkid.UserID, _ string) (int64, error) {
		got = append(got, u)
		return int64(len(got)), nil
	}
	chat := line.Chat{ChatMid: "c100", ChatName: "Hiking", Extra: line.ChatExtra{GroupExtra: &line.GroupExtra{
		MemberMids:  line.FlexibleMidMap{"uself": true, "ualice": true, "ubob": true},
		InviteeMids: line.FlexibleMidMap{"ucarol": true},
	}}}
	g, err := lineRosterGroup(chat, "uself", ensure)
	if err != nil {
		t.Fatal(err)
	}
	if g.NativeID != "c100" || g.Title != "Hiking" || g.Size != 3 || !g.Complete || len(g.Members) != 2 || got[0] != "ualice" {
		t.Fatalf("group %+v members %v", g, got)
	}
	big := line.FlexibleMidMap{}
	for i := 0; i < 50; i++ {
		big[fmt.Sprintf("u%03d", i)] = true
	}
	large, _ := lineRosterGroup(line.Chat{ChatMid: "c200", Extra: line.ChatExtra{GroupExtra: &line.GroupExtra{MemberMids: big}}}, "uself", ensure)
	if large.Complete || large.Size != 51 || len(large.Members) != 0 {
		t.Fatalf("large %+v", large)
	}
	if none, _ := lineRosterGroup(line.Chat{ChatMid: "c300"}, "uself", ensure); none.NativeID != "" {
		t.Fatalf("a chat without group data was recorded: %+v", none)
	}
}

func TestLineRosterKeepsPendingGroupsOnAuthErrors(t *testing.T) {
	for _, message := range []string{
		`API error 400: {"code":10051,"message":"RESPONSE_ERROR","data":{"name":"TalkException","code":119,"reason":"Access token refresh required"}}`,
		`API error 400: {"code":10051,"message":"RESPONSE_ERROR","data":{"name":"TalkException","code":8,"reason":"V3_TOKEN_CLIENT_LOGGED_OUT"}}`,
		`API error 403`,
	} {
		err := lineRosterError(errors.New(message))
		if !errors.Is(err, directory.ErrAuth) || !stopsRun(directory.Classify(err)) {
			t.Errorf("LINE authentication failure would advance the roster cursor: %v", err)
		}
	}
	missing := errors.New("getChats failed: not a member")
	if err := lineRosterError(missing); err != missing || stopsRun(directory.Classify(err)) {
		t.Fatalf("missing group would stop roster: %v", err)
	}
}
