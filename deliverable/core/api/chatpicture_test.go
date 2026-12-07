package api

import (
	"bytes"
	"context"
	"testing"
	"time"

	trk "most/core/tracking"
)

// TestAChatShowsItsHubPicture (shopping.md "Chat pictures"): conversation.get gives a tracking
// chat the picture its hub row shows, its product pictures, and a photo the user chose for it wins.
func TestAChatShowsItsHubPicture(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	conv := addTracking(t, c, "📦 Example Shop: Wool socks", trk.Details{Kind: trk.KindDelivery, Status: trk.StageShipped, Store: "Example Shop"},
		time.Now(), false)
	_ = c.Store.SetConversationAvatar(ctx, conv, "mxc://most.local/mosaic1")
	if r := call(t, c, "conversation.get", map[string]any{"conversation_id": conv}); !bytes.Contains(r, []byte(`"avatar":"mxc://most.local/mosaic1"`)) {
		t.Fatalf("the product pictures: %s", r)
	}
	cv, _ := c.Store.GetConversation(ctx, conv)
	if err := c.Store.SetPref(ctx, "conv:"+cv.NativeID, "photo", `{"blob":"mxc://most.local/chosen1"}`); err != nil {
		t.Fatal(err)
	}
	if r := call(t, c, "conversation.get", map[string]any{"conversation_id": conv}); !bytes.Contains(r, []byte(`"avatar":"mxc://most.local/chosen1"`)) {
		t.Fatalf("the chosen photo wins: %s", r)
	}
}
