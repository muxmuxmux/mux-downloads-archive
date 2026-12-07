//go:build !no_discord

package networks

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/coder/websocket"
)

type localDiscordREST struct{ target *url.URL }

func (transport localDiscordREST) RoundTrip(request *http.Request) (*http.Response, error) {
	local := request.Clone(request.Context())
	local.URL.Scheme, local.URL.Host = transport.target.Scheme, transport.target.Host
	local.Host = transport.target.Host
	return http.DefaultTransport.RoundTrip(local)
}

func TestDiscordFriendPresenceThroughGateway(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	frames := []string{
		`{"op":0,"s":1,"t":"READY","d":{"session_id":"fixture","user":{"id":"1"},"relationships":[{"id":"2","type":1}],"presences":[{"user":{"id":"2"},"status":"idle","activities":[{"type":4,"state":"Reading","emoji":{"name":"📚"},"expires_at":1893456000000}]}]}}`,
		`{"op":0,"s":2,"t":"READY_SUPPLEMENTAL","d":{"merged_presences":{"friends":[{"user_id":"2","status":"online","activities":[{"type":0,"name":"Chess"}]}]}}}`,
		`{"op":0,"s":3,"t":"PRESENCE_UPDATE","d":{"guild_id":"30","user":{"id":"2"},"status":"online","activities":[{"type":1,"name":"Guild only"}]}}`,
		`{"op":0,"s":4,"t":"PRESENCE_UPDATE","d":{"user":{"id":"7"},"status":"online","activities":[{"type":0,"name":"Stranger only"}]}}`,
		`{"op":0,"s":5,"t":"RELATIONSHIP_ADD","d":{"id":"3","type":1,"presence":{"status":"online","activities":[{"type":2,"name":"Music","details":"Song"}]}}}`,
		`{"op":0,"s":6,"t":"MESSAGE_CREATE","d":{"id":"22","channel_id":"11"}}`,
		`{"op":0,"s":7,"t":"PRESENCE_UPDATE","d":{"user":{"id":"2"},"status":"dnd","activities":[{"type":1,"name":"Chess final"}]}}`,
		`{"op":0,"s":8,"t":"RELATIONSHIP_REMOVE","d":{"id":"2","type":1}}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/socket/" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"url":"ws://%s/socket"}`, r.Host)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"discord.com"}})
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		if err = ws.Write(ctx, websocket.MessageText, []byte(`{"op":10,"d":{"heartbeat_interval":60000}}`)); err != nil {
			t.Error(err)
			return
		}
		if _, _, err = ws.Read(ctx); err != nil {
			t.Error(err)
			return
		}
		for _, frame := range frames {
			if err = ws.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
				t.Error(err)
				return
			}
		}
		for {
			if _, _, err = ws.Read(ctx); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	session, err := discordgo.New("fixture")
	if err != nil {
		t.Fatal(err)
	}
	session.Client = &http.Client{Transport: localDiscordREST{target: target}, Timeout: 5 * time.Second}
	session.GatewayDialTimeout = 5 * time.Second
	session.ShouldReconnectOnError = false
	type received struct {
		user   string
		status discordPresenceValue
	}
	observed := make(chan received, 16)
	feed := discordPresenceFeed{publish: func(user string, status discordPresenceValue) {
		observed <- received{user, status}
	}}
	session.DispatchObserver = feed.observe
	session.DisconnectObserver = feed.disconnect
	session.EventHandler = func(event any) {
		if _, ok := event.(*discordgo.MessageCreate); ok {
			observed <- received{user: "chat callback"}
		}
	}
	if err = session.Open(); err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	want := []received{
		{"2", discordPresenceValue{Custom: "📚 Reading", Presence: "Idle", Expires: time.UnixMilli(1893456000000)}},
		{"2", discordPresenceValue{Presence: "Online", Activity: "Playing Chess"}},
		{"3", discordPresenceValue{Presence: "Online", Activity: "Listening to Song"}},
		{user: "chat callback"},
		{"2", discordPresenceValue{Presence: "Do not disturb", Activity: "Streaming Chess final"}},
		{user: "2"},
	}
	for i, expected := range want {
		select {
		case got := <-observed:
			if got != expected {
				t.Fatalf("event %d: got %+v, want %+v", i, got, expected)
			}
		case <-ctx.Done():
			t.Fatalf("event %d: %v", i, ctx.Err())
		}
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-observed:
		if got != (received{user: "3"}) {
			t.Fatalf("disconnect: got %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("missing disconnect clear")
	}
}
