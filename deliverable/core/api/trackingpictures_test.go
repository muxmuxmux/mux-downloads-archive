package api

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"sync"
	"testing"
	"time"

	srctracking "most/core/sources/tracking"
	"most/core/store"
	trk "most/core/tracking"
)

// TestLoadOnceFetchesAnOrdersPictures (shopping.md "Chat pictures"): with product pictures off, an
// email's "Load once" lets its order chat fetch its remote product pictures, at once; another
// email's stay unfetched.
func TestLoadOnceFetchesAnOrdersPictures(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	if c.tracking == nil {
		t.Fatal("no Tracking engine")
	}
	_ = c.Store.UpsertAccount(ctx, &store.Account{ID: "gmail:alice@example.com", Kind: "email", Network: "gmail", LoginID: "alice@example.com"})
	email := func(native string) int64 {
		conv, _, err := c.Store.EnsureConversation(ctx, "gmail:thread-"+native, "gmail:alice@example.com", "email_thread")
		if err != nil {
			t.Fatal(err)
		}
		it := &store.Item{AccountID: "gmail:alice@example.com", ConversationID: conv, Kind: "email", NativeID: native,
			TS: time.Now().UnixMilli(), Summary: "Order #1001 confirmed", Payload: []byte(`{"subject":"Order #1001 confirmed"}`)}
		if _, err = c.Store.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	shown := email("<m1@example.com>")
	email("<m2@example.com>") // never loaded
	conv := addTracking(t, c, "🛍️ Example Shop: Travel mug", trk.Details{Kind: trk.KindOrder, Status: trk.StageOrdered, Store: "Example Shop",
		Order: "1001"}, time.Now(), false)
	var row int64
	_ = c.Store.DB.QueryRow(`SELECT id FROM most_tracking WHERE conversation_id = ?`, conv).Scan(&row)
	// The order's two remote pictures, one from each email, not read yet.
	if err := c.Store.SetSourceStateJSON(ctx, srctracking.AccountID, fmt.Sprintf("pics/%d", row), map[string]any{
		"pics": []map[string]any{
			{"url": "https://shop.example.com/img/mug.jpg", "source": "<m1@example.com>"},
			{"url": "https://shop.example.com/img/other.jpg", "source": "<m2@example.com>"},
		}}); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	img.Set(0, 0, color.Black)
	var pic bytes.Buffer
	_ = png.Encode(&pic, img)
	var mu sync.Mutex
	var asked []string
	c.pictureGet = func(_ context.Context, u string) ([]byte, error) {
		mu.Lock()
		asked = append(asked, u)
		mu.Unlock()
		return pic.Bytes(), nil
	}
	// Off and not loaded: nothing is fetched.
	c.fetchTrackingPictures(ctx)
	if len(asked) != 0 {
		t.Fatalf("fetched without permission: %v", asked)
	}
	if r := call(t, c, "email.remote_images_once", map[string]any{"item_ids": []int64{shown}}); !bytes.Contains(r, []byte(`"marked":1`)) {
		t.Fatalf("email.remote_images_once: %s", r)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		cv, _ := c.Store.GetConversation(ctx, conv)
		mu.Lock()
		n := len(asked)
		mu.Unlock()
		if cv != nil && cv.Avatar != "" && n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the order chat did not get its picture: %v", asked)
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if asked[0] != "https://shop.example.com/img/mug.jpg" {
		t.Fatalf("fetched %v: only the loaded email's picture", asked)
	}
	if !c.picturesAllowed(ctx, "<m1@example.com>") || c.picturesAllowed(ctx, "<m2@example.com>") {
		t.Fatal("the once-flag is per email")
	}
}
