package tracking

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// A fictional shop email: a logo, a banner, a spacer, a tracking pixel and social icons around two
// item rows, one picture remote with a per-recipient query, one embedded.
const pictureEmail = `<html><body>
<table><tr><td><img src="https://www.amazon.ca/logo.png" alt="Amazon.ca" width="120" height="40"></td></tr></table>
<img src="https://m.media-amazon.com/images/G/15/banner_holiday.jpg" width="640" height="200" alt="">
<img src="https://www.amazon.ca/gp/r.html?o=1" width="1" height="1">
<img src="https://m.media-amazon.com/images/spacer.gif" width="1" height="1">
<table>
<tr><td><img src="https://m.media-amazon.com/images/I/71Wool.jpg?uid=alice%40example.com&amp;r=7" width="100" height="100"></td>
    <td>Wool Socks<br>Quantity: 2<br>CA$31.98</td></tr>
<tr><td><img src="cid:item2@example.com" width="100" height="100"></td><td>Travel Mug<br>CA$18.00</td></tr>
<tr><td><img src="https://tracker.example.net/p/thumb.jpg" width="100" height="100"></td><td>Pocket Knife<br>CA$9.00</td></tr>
</table>
<a href="https://facebook.com/x"><img src="https://m.media-amazon.com/images/G/15/social/facebook.png" width="24" height="24"></a>
</body></html>`

func TestProductImagesPickTheItemRows(t *testing.T) {
	in := Input{HTML: pictureEmail, From: "auto-confirm@amazon.ca", Domain: "amazon.ca"}
	got := ProductImages(&in, []string{"Wool Socks", "Travel Mug"}, []string{"alice@example.com"})
	if len(got) != 2 {
		t.Fatalf("two item pictures: %+v", got)
	}
	// The query is dropped: it named the recipient.
	if got[0].URL != "https://m.media-amazon.com/images/I/71Wool.jpg" || got[1].CID != "item2@example.com" {
		t.Fatalf("pictures: %+v", got)
	}
}

func TestPictureAddresses(t *testing.T) {
	for _, c := range []struct {
		src  string
		ok   bool
		want string
	}{
		{"https://cdn.shop.example.com/products/mug.jpg?v=12", true, "https://cdn.shop.example.com/products/mug.jpg"},
		{"http://cdn.shop.example.com/products/mug.jpg", false, ""},
		{"https://images.other.example.org/mug.jpg", false, ""},
		{"https://cdn.shop.example.com/u/alice%40example.com/mug.jpg", false, ""},
		{"https://cdn.shop.example.com/o/aGVsbG8taGVsbG8taGVsbG8taGVsbG8taGVsbG8taGVsbG8/mug.jpg", false, ""},
		{"https://cdn.shopify.com/s/files/1/0000/0001/products/mug.jpg?v=3", true, "https://cdn.shopify.com/s/files/1/0000/0001/products/mug.jpg"},
	} {
		ref, ok := cleanImage(c.src, "shop.example.com", "shopify", []string{"alice@example.com"})
		if ok != c.ok || ref.URL != c.want {
			t.Errorf("%s: %v %q", c.src, ok, ref.URL)
		}
	}
	// A known store's email reads pictures from any of the store's own domains.
	if ref, ok := cleanImage("https://assets.costco.com/images/mug.jpg?w=100", "orders.costco.ca", "costco", nil); !ok ||
		ref.URL != "https://assets.costco.com/images/mug.jpg?w=100" {
		t.Fatalf("costco.com for a costco.ca email: %v %q", ok, ref.URL)
	}
	if _, ok := cleanImage("https://assets.example.com/images/mug.jpg", "orders.costco.ca", "costco", nil); ok {
		t.Fatal("another domain is not the store's")
	}
	// Another shop's email never reads Shopify's CDN unless it is a Shopify email.
	if _, ok := cleanImage("https://cdn.shopify.com/s/files/1/mug.jpg", "shop.example.com", "", nil); ok {
		t.Fatal("not this email's host")
	}
}

// A fictional Costco-style email: icons and a header on its own order CDN, an open pixel, a banner
// from its API host, and the one item's picture on the store's other country domain, in the item's
// row with its alt text.
func TestAStoresPictureOnItsOtherDomain(t *testing.T) {
	html := `<table><tr><td><img src="https://cdn.orders.costco.ca/logo-header.png" width="135" alt="Costco"></td></tr>
	<tr><td><img src="https://cdn.orders.costco.ca/truck.png" width="32" height="32" alt="Shipped"></td><td>Shipped</td></tr>
	<tr><td><img src="https://ecom-api.costco.com/promo.png?c=1" width="250" height="20"></td></tr>
	<tr><td><img src="https://gdx-assets.costco.com/is/image/example/1001234?wid=100" width="100" alt="Example Patio Chair, 2-pack"></td>
	<td>Example Patio Chair, 2-pack<br>Item 1001234<br>Qty 1<br>$199.99</td></tr></table>
	<img src="https://data.orders.costco.ca/open?u=abc" width="1" height="1">`
	in := Input{HTML: html, From: "costco@orders.costco.ca", Domain: "orders.costco.ca"}
	got := ProductImages(&in, []string{"Example Patio Chair, 2-pack"}, nil)
	if len(got) != 1 || got[0].URL != "https://gdx-assets.costco.com/is/image/example/1001234?wid=100" {
		t.Fatalf("the item's picture: %+v", got)
	}
}

// A known store's image host keeps only the size and format parameters a picture needs; a
// recipient, a token or anything else goes, and another sender's address keeps none.
func TestImageParameters(t *testing.T) {
	for _, c := range []struct{ src, domain, want string }{
		{"https://bfasset.costco-static.com/example/at/abc/mug?auto=webp&canvas=1:1&fit=bounds&format=jpg&height=200&width=200&utm_source=email",
			"orders.costco.ca", "https://bfasset.costco-static.com/example/at/abc/mug?auto=webp&canvas=1%3A1&fit=bounds&format=jpg&height=200&width=200"},
		{"https://bfasset.costco-static.com/example/mug.jpg?width=200&u=alice&sig=9f8e7d6c5b4a39281706f5e4d3c2b1a0",
			"orders.costco.ca", "https://bfasset.costco-static.com/example/mug.jpg?width=200"},
		{"https://bfasset.costco-static.com/example/mug.jpg?w=alice200", "orders.costco.ca", "https://bfasset.costco-static.com/example/mug.jpg"},
		{"https://bfasset.costco-static.com/example/mug.jpg?q=a1b2c3d4e5f60718", "orders.costco.ca", "https://bfasset.costco-static.com/example/mug.jpg"},
		{"https://img.shop.example.com/mug.jpg?width=200", "shop.example.com", "https://img.shop.example.com/mug.jpg"},
	} {
		store := ""
		if s := shopOfDomain(c.domain); s != nil {
			store = s.Key
		}
		ref, ok := cleanImage(c.src, c.domain, store, []string{"alice@example.com"})
		if !ok || ref.URL != c.want {
			t.Errorf("%s: %v %q", c.src, ok, ref.URL)
		}
	}
}

func TestMarkupImagesComeFirst(t *testing.T) {
	html := `<script type="application/ld+json">{"@context":"http://schema.org","@type":"Order","orderNumber":"1001",
		"acceptedOffer":{"@type":"Offer","itemOffered":{"@type":"Product","name":"Ground Coffee","image":"https://shop.example.com/img/coffee.jpg"}}}</script>
		<img src="https://shop.example.com/logo.png" width="200" height="60">`
	got := ProductImages(&Input{HTML: html, Domain: "shop.example.com"}, nil, nil)
	if len(got) != 1 || got[0].URL != "https://shop.example.com/img/coffee.jpg" || got[0].Alt != "Ground Coffee" {
		t.Fatalf("markup: %+v", got)
	}
}

func solid(t *testing.T, c color.Color, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func TestPictureMosaic(t *testing.T) {
	red, blue := solid(t, color.RGBA{255, 0, 0, 255}, 100, 60), solid(t, color.RGBA{0, 0, 255, 255}, 80, 80)
	at := func(pic []byte, x, y int) color.RGBA {
		img, err := png.Decode(bytes.NewReader(pic))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != PicturePixels {
			t.Fatalf("size %v", img.Bounds())
		}
		r, g, b, _ := img.At(x, y).RGBA()
		return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 255}
	}
	one, err := Picture([][]byte{red})
	if err != nil || at(one, 10, 10).R != 255 || at(one, 180, 180).R != 255 {
		t.Fatalf("one fills the square: %v", err)
	}
	two, _ := Picture([][]byte{red, blue})
	if at(two, 20, 100).R != 255 || at(two, 170, 100).B != 255 {
		t.Fatal("two split it")
	}
	four, _ := Picture([][]byte{red, blue, blue, red})
	if at(four, 20, 20).R != 255 || at(four, 170, 20).B != 255 || at(four, 20, 170).B != 255 || at(four, 170, 170).R != 255 {
		t.Fatal("a 2×2 mosaic")
	}
	if _, err := Picture([][]byte{[]byte("not a picture"), solid(t, color.White, 8, 8)}); err != ErrNoPicture {
		t.Fatal("unreadable and tiny pictures are left out")
	}
}

func TestSniffImage(t *testing.T) {
	ftyp := func(brand string) []byte {
		return append([]byte{0, 0, 0, 0x1c, 'f', 't', 'y', 'p'}, []byte(brand+"\x00\x00\x00\x00")...)
	}
	for want, d := range map[string][]byte{
		"png":  solid(t, color.White, 40, 40),
		"jpeg": {0xFF, 0xD8, 0xFF, 0xE0, 0, 0x10},
		"gif":  []byte("GIF89a\x01\x00"),
		"webp": []byte("RIFF\x24\x00\x00\x00WEBPVP8 "),
		"avif": ftyp("avif"),
		"heic": ftyp("heic"),
		"svg":  []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`),
		"":     []byte("<html>not found</html>"),
	} {
		if got := SniffImage(d); got != want {
			t.Errorf("%q: got %q", want, got)
		}
	}
	if !PlatformOnly(ftyp("avif")) || !PlatformOnly(ftyp("heic")) || PlatformOnly(solid(t, color.White, 40, 40)) {
		t.Fatal("AVIF and HEIC are the phone's to read")
	}
}
