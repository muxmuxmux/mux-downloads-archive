package localmx

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"os"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
)

func TestProfileRefreshProjectsAndRepairsConnectorAvatar(t *testing.T) {
	fb := startFakeBridge(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ghost, err := fb.br.GetGhostByID(ctx, "avatar-fixture")
	if err != nil {
		t.Fatal(err)
	}
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatal(err)
	}
	gets := 0
	info := &bridgev2.UserInfo{Avatar: &bridgev2.Avatar{ID: "provider-supplied", Get: func(ctx context.Context) ([]byte, error) {
		gets++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("avatar escaped the refresh deadline")
		}
		return photo.Bytes(), ctx.Err()
	}}}
	fb.mx.ApplyProfileRefresh(ctx, ghost, info)
	uri := ghost.AvatarMXC
	assertLocal := func(wantFetches int) {
		t.Helper()
		identity, err := fb.st.IdentityByMXID(ctx, string(fb.mx.FormatGhostMXID(ghost.ID)))
		if err != nil || identity == nil || identity.Avatar != string(uri) || !fb.mx.Blobs.HasLocalAvatar(string(uri)) || gets != wantFetches {
			t.Fatalf("avatar projection after %d fetches: %+v %v", gets, identity, err)
		}
	}
	assertLocal(1)
	identity, err := fb.st.IdentityByMXID(ctx, string(fb.mx.FormatGhostMXID(ghost.ID)))
	if err != nil {
		t.Fatal(err)
	}
	if err = fb.st.SetIdentityAvatar(ctx, identity.ID, ""); err != nil {
		t.Fatal(err)
	}
	fb.mx.ApplyProfileRefresh(ctx, ghost, info)
	assertLocal(1)
	path, err := fb.mx.Blobs.PathFor(uri)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	fb.mx.ApplyProfileRefresh(ctx, ghost, info)
	assertLocal(2)
}
