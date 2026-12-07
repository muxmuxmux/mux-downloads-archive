package api

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"
	"time"

	"most/core/logos"
	"most/core/store"
)

func TestReframeCachedLogosKeepsVerificationAndCacheAge(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	makeBlob := func(src image.Image) string {
		t.Helper()
		var data bytes.Buffer
		if err := png.Encode(&data, src); err != nil {
			t.Fatal(err)
		}
		key, err := c.blobs.Put(data.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		return string(c.blobs.URI(key))
	}
	brand := image.NewRGBA(image.Rect(0, 0, 100, 100))
	draw.Draw(brand, image.Rect(8, 88, 92, 97), image.NewUniform(color.RGBA{R: 230, G: 135, A: 255}),
		image.Point{}, draw.Src)
	old := makeBlob(brand)
	solid := image.NewRGBA(brand.Bounds())
	draw.Draw(solid, solid.Bounds(), image.NewUniform(color.RGBA{R: 20, G: 80, A: 255}), image.Point{}, draw.Src)
	tile := makeBlob(solid)
	due := time.Now().UnixMilli()
	for _, row := range []*store.SenderLogo{
		{OrgDomain: "clipped.example", Kind: store.LogoBIMI, Status: store.LogoOK, Verified: true, Blob: old,
			CheckedTS: due, Detail: "https://clipped.example/logo.svg"},
		{OrgDomain: "solid.example", Kind: store.LogoFavicon, Status: store.LogoOK, Blob: tile, CheckedTS: due},
	} {
		if err := c.Store.SetSenderLogo(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	if !c.reframeCachedLogos(ctx) {
		t.Fatal("cached clipped logo was not reframed")
	}
	got, err := c.Store.SenderLogo(ctx, "clipped.example", store.LogoBIMI)
	if err != nil || got == nil || !got.Verified || got.Blob == old || got.CheckedTS != due ||
		got.Status != store.LogoOK || got.Detail != "https://clipped.example/logo.svg" {
		t.Fatalf("unexpected reframed logo: %+v, %v", got, err)
	}
	raw, err := c.readPicture(got.Blob)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := logos.ReframeCachedLogoPNG(raw); err != nil || len(again) != 0 {
		t.Fatal("the corrected frame is not stable")
	}
	unchanged, err := c.Store.SenderLogo(ctx, "solid.example", store.LogoFavicon)
	if err != nil || unchanged == nil || unchanged.Blob != tile || unchanged.CheckedTS != due {
		t.Fatalf("changed an opaque tile: %+v, %v", unchanged, err)
	}
	if c.reframeCachedLogos(ctx) {
		t.Fatal("cached frame correction was repeated")
	}
}
