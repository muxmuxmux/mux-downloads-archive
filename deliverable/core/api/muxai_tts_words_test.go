package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"most/core/muxai"
)

// The ways people ask to hear a reply reach the phone's speech tool with no note or card
// (a live report: "Speak the poem aloud" was refused).
func TestMuxAISpeaksWhenAskedInEverydayWords(t *testing.T) {
	for _, text := range []string{"Read aloud: Hello Alice", "Speak the poem aloud", "read that out loud", "can you read it to me"} {
		c, events := newBareCore(t)
		script := &muxAIScript{}
		srv := httptest.NewServer(http.HandlerFunc(script.serve))
		var opened struct {
			ConversationID int64 `json:"conversation_id"`
		}
		_ = json.Unmarshal(call(t, c, "muxai.open", nil), &opened)
		call(t, c, "muxai.add_endpoint", map[string]string{"label": "ExampleAI", "base_url": srv.URL + "/v1", "model": "example-1", "key": "sk-test"})
		call(t, c, "phonetools.host.capabilities", map[string]any{"tools": []string{"phone.tts.speak", "phone.location.current", "phone.clipboard.read"}})
		call(t, c, "phonetools.host.state", map[string]any{"visible": true, "unlocked": true})
		script.replies = append(script.replies, sseCall("example-1", "c1", "phone__tts__speak", `{"text":"Roses are red"}`), sseText("example-1", "Done."))
		call(t, c, "channel.send", map[string]any{"conversation_id": opened.ConversationID, "text": text, "profile_id": "everything"})
		until(t, "reply or request", func() bool {
			for _, e := range events() {
				if e["type"] == "phone.request" {
					return true
				}
			}
			items := muxAIItems(t, c)
			return items[len(items)-1].Kind == muxai.KindAssistant
		})
		got := "refused"
		for _, e := range events() {
			if e["type"] == "phone.request" {
				got = "requested"
			}
		}
		if got != "requested" {
			t.Errorf("%q: the speech tool was refused", text)
		}
		srv.Close()
	}
}
