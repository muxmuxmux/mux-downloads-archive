package toolbroker

import "testing"

func TestGrantConversationsBindChanges(t *testing.T) {
	free := Grant{}
	if !free.ConversationsAllowed(nil) || !free.ConversationsAllowed([]string{"1"}) {
		t.Fatal("an unbound grant restricted conversations")
	}
	g := Grant{Conversations: []string{"7"}}
	for convs, want := range map[string]bool{"7": true, "8": false, "": false} {
		var list []string
		if convs != "" {
			list = []string{convs}
		}
		if g.ConversationsAllowed(list) != want {
			t.Errorf("ConversationsAllowed(%v) != %v", list, want)
		}
	}
	if g.ConversationsAllowed([]string{"7", "8"}) {
		t.Error("a change reaching another chat too was allowed")
	}
}
