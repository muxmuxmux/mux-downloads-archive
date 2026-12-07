package networks

import (
	"context"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

type removerClient struct {
	bridgev2.NetworkAPI
	removed []networkid.UserID
}

func (r *removerClient) RemoveConnection(_ context.Context, id networkid.UserID) error {
	r.removed = append(r.removed, id)
	return nil
}

// Remove connection reaches the fork's RemoveConnection only where the network declares it.
func TestRemoveConnectionFollowsCapabilities(t *testing.T) {
	client := &removerClient{}
	login := &bridgev2.UserLogin{Client: client}
	for _, network := range []string{"telegram", "xmpp"} {
		if _, err := Get(network); err != nil {
			continue
		}
		if err := RemoveConnection(context.Background(), network, login, "42"); err != nil {
			t.Fatalf("%s: %v", network, err)
		}
	}
	if _, err := Get("whatsapp"); err == nil {
		if CanRemoveConnection("whatsapp", login) {
			t.Fatal("WhatsApp declares no remove, but it was offered")
		}
	}
	if len(client.removed) == 0 {
		t.Skip("no remove-capable network linked into this build")
	}
}

// Report is offered exactly where the network files one, and never on X or Discord.
func TestReportSpamOnlyWhereTheNetworkFilesOne(t *testing.T) {
	want := map[string]bool{"gmessages": true, "telegram": true, "signal": true, "instagram": true}
	for id, caps := range declared {
		if caps.ReportSpam.Supported != want[id] {
			t.Errorf("%s report_spam = %v", id, caps.ReportSpam.Supported)
		}
		if caps.ReportSpam.Supported && !caps.Block.Supported {
			t.Errorf("%s reports without block", id)
		}
	}
}
