package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"most/core/muxai"
)

// TestMuxAIAttachmentsThroughTheCore covers the composer's attachments in the mux assistant chat
// (mux-ai.md "Attachments"): the features offer photos, files and a location; an attachment
// without a caption starts no turn; an unreadable file gets a visible note; a caption starts a
// turn whose request carries the image part and the file's text. All files are synthetic.
func TestMuxAIAttachmentsThroughTheCore(t *testing.T) {
	c, _ := newBareCore(t)
	script := &muxAIScript{}
	srv := httptest.NewServer(http.HandlerFunc(script.serve))
	defer srv.Close()
	var opened struct {
		ConversationID int64 `json:"conversation_id"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.open", nil), &opened)
	conv := opened.ConversationID
	call(t, c, "muxai.add_endpoint", map[string]string{"label": "Test", "base_url": srv.URL + "/v1", "model": "test-model", "key": "sk-test"})

	f, err := c.features(conv)
	if err != nil {
		t.Fatal(err)
	}
	if f.Media == nil || f.Media.Kinds["image"] == nil || f.Media.Kinds["file"] == nil || !f.Media.Location ||
		f.Media.Kinds["voice"] != nil || f.Media.LiveLocation {
		t.Fatalf("media %+v", f.Media)
	}

	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	png := []byte("\x89PNG\r\n\x1a\nsynthetic")
	call(t, c, "channel.send_media", map[string]any{"conversation_id": conv, "kind": "image",
		"path": write("photo.png", png), "mime": "image/png", "name": "photo.png", "width": 4, "height": 3})
	call(t, c, "channel.send_media", map[string]any{"conversation_id": conv, "kind": "file",
		"path": write("clip.mp4", []byte("synthetic-video")), "mime": "video/mp4", "name": "clip.mp4"})
	call(t, c, "channel.send_location", map[string]any{"conversation_id": conv, "lat": 45.4215, "lng": -75.6972,
		"name": "Office", "accuracy_m": 9})

	items := muxAIItems(t, c)
	if len(items) != 4 {
		t.Fatalf("items %+v", items)
	}
	if a := items[0].Attachment; a == nil || items[0].Trust != muxai.TrustQuotedData || a.Kind != "image" || a.Blob == "" || a.Width != 4 {
		t.Fatalf("image %+v", items[0])
	}
	if items[2].Kind != muxai.KindCard || items[2].Text != "This model can't read video files" ||
		!strings.Contains(string(items[2].Result), `"attachment_note"`) {
		t.Fatalf("note %+v", items[2])
	}
	if l := items[3].Attachment; l == nil || l.Location == nil || l.Location.AccuracyM != 9 || l.Location.Label != "Office" {
		t.Fatalf("location %+v", items[3])
	}
	stored, err := c.Store.ConversationItems(c.ctx, conv)
	if err != nil {
		t.Fatal(err)
	}
	var sawImage, sawLocation bool
	for _, it := range stored {
		var p map[string]any
		_ = json.Unmarshal(it.Payload, &p)
		switch p["msgtype"] {
		case "m.image":
			sawImage = it.BlobRef != "" && strings.HasPrefix(p["url"].(string), "mxc://") && it.FromMe
		case "m.location":
			sawLocation = p["geo_uri"] == "geo:45.421500,-75.697200" && p["body"] == "Office"
		}
	}
	if !sawImage || !sawLocation {
		t.Fatalf("timeline image %v location %v", sawImage, sawLocation)
	}
	if len(script.bodies) != 0 {
		t.Fatal("an attachment without a caption started a turn")
	}

	// A caption is the instruction: it starts a turn that carries the attachments.
	script.replies = append(script.replies, sseText("test-model", "A photo, a note and an office."))
	call(t, c, "channel.send_media", map[string]any{"conversation_id": conv, "kind": "file",
		"path": write("notes.md", []byte("# Notes\nBring the blue folder.")), "mime": "text/markdown", "name": "notes.md",
		"caption": "What did I attach?", "profile_id": "everything"})
	until(t, "the reply", func() bool {
		items := muxAIItems(t, c)
		return items[len(items)-1].Kind == muxai.KindAssistant
	})
	items = muxAIItems(t, c)
	if u := items[len(items)-2]; u.Trust != muxai.TrustUserInstruction || u.Text != "What did I attach?" {
		t.Fatalf("caption %+v", u)
	}
	body := script.bodies[0]
	for _, want := range []string{
		`"type":"image_url"`, "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		"Bring the blue folder", `\"lat\":45.4215`, `\"readable\":false`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("request lacks %s:\n%s", want, body)
		}
	}
}
