//go:build goolm

package matrix

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

func TestMatrixProfileStatusUsesPassiveAccountSync(t *testing.T) {
	var requests atomic.Int32
	peer := "@alice:example.test"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var filter struct {
			Presence struct {
				Types []string `json:"types"`
			} `json:"presence"`
		}
		if r.Method != http.MethodGet || r.URL.Path != "/_matrix/client/v3/sync" || q.Get("set_presence") != "offline" ||
			json.Unmarshal([]byte(q.Get("filter")), &filter) != nil || !slices.Equal(filter.Presence.Types, []string{"m.presence"}) {
			t.Errorf("unexpected Matrix status request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var text string
		switch r.Header.Get("Authorization") {
		case "Bearer fixture-a":
			text = "Status visible to A"
		case "Bearer fixture-b":
			text = "Status visible to B"
		default:
			t.Error("unexpected Matrix login")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		requests.Add(1)
		fmt.Fprintf(w, `{"next_batch":"fixture","presence":{"events":[
			{"type":"m.presence","sender":"@owner:example.test","content":{"presence":"online","status_msg":"Own status"}},
			{"type":"m.presence","sender":"invalid","content":{"presence":"online","status_msg":"Invalid identity"}},
			{"type":"m.presence","sender":"%s","content":{"presence":"online","status_msg":"Prior delta"}},
			{"type":"m.presence","sender":"%s","content":{"presence":"online","status_msg":%q,"last_active_ago":93}},
			{"type":"m.presence","sender":"%s","content":{"status_msg":"Invalid presence"}},
			{"type":"m.presence","sender":"@bob:example.test","content":{"presence":"offline","currently_active":false}}
		]}}`, peer, peer, text, peer)
	}))
	defer server.Close()

	type observation struct {
		login networkid.UserLoginID
		peer  networkid.UserID
		text  string
	}
	var got []observation
	online := map[networkid.UserID]bool{}
	connector := New("", nil)
	connector.OnProfileStatus = func(login *bridgev2.UserLogin, peer networkid.UserID, text string) {
		got = append(got, observation{login.ID, peer, text})
	}
	connector.OnPresence = func(login *bridgev2.UserLogin, peer networkid.UserID, on bool) {
		if peer == "@owner:example.test" {
			t.Error("own presence passed on as a contact's")
		}
		online[peer] = on
	}
	for _, token := range []string{"fixture-a", "fixture-b"} {
		login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: networkid.UserLoginID(token), Metadata: &UserLoginMetadata{
			UserID: "@owner:example.test", AccessToken: token, HomeserverURL: server.URL, NextBatch: "fixture",
		}}}
		client := newClient(connector, login)
		if err := client.syncOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if requests.Load() != 2 || len(got) != 4 {
		t.Fatalf("expected two exact sync requests and four valid observations, got %d and %v", requests.Load(), got)
	}
	if len(online) != 2 || !online[networkid.UserID(peer)] || online["@bob:example.test"] {
		t.Fatalf("contact presence = %v", online)
	}
	for _, want := range []observation{
		{"fixture-a", networkid.UserID(peer), "Status visible to A"}, {"fixture-a", "@bob:example.test", ""},
		{"fixture-b", networkid.UserID(peer), "Status visible to B"}, {"fixture-b", "@bob:example.test", ""},
	} {
		if !slices.Contains(got, want) {
			t.Fatalf("missing scoped status: %v", want)
		}
	}
}
