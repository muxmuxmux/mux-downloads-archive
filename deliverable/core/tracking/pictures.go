package tracking

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	_ "image/gif" // the formats shops send product pictures in
	_ "image/jpeg"
	"image/png"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Product pictures (shopping.md "Chat pictures"): an order's, a parcel's or a listing's chat shows
// the product pictures of its emails. Only the item rows' pictures count, never logos, spacers,
// banners or tracking pixels; a remote picture is fetched only from the email's own image hosts,
// with its query dropped.

// MaxPictures is how many item pictures a chat keeps: a 2×2 mosaic at most.
const MaxPictures = 4

// PicturePixels is a chat picture's side.
const PicturePixels = 192

// ImageRef is one product picture of an email: an embedded part (CID) or a remote URL, already
// cleaned to what may be fetched.
type ImageRef struct {
	CID string `json:"cid,omitempty"`
	URL string `json:"url,omitempty"`
	Alt string `json:"alt,omitempty"`
}

// imageHosts are the image hosts of the known stores besides their own domains: a registrable
// domain or an exact host ([unverified]: from the stores' emails as commonly seen).
var imageHosts = map[string][]string{
	"amazon":       {"media-amazon.com", "ssl-images-amazon.com", "images-amazon.com"},
	"walmart":      {"walmartimages.com", "walmartimages.ca"},
	"costco":       {"costco-static.com"},
	"bestbuy":      {"bbystatic.com"},
	"target":       {"target.scene7.com"},
	"ebay":         {"ebayimg.com"},
	"etsy":         {"etsystatic.com"},
	"aliexpress":   {"alicdn.com"},
	"temu":         {"kwcdn.com"},
	"shein":        {"ltwebstatic.com"},
	"vinted":       {"vinted.net"},
	"shopify":      {"cdn.shopify.com"},
	"instacart":    {"instacartassets.com"},
	"doordash":     {"cdn.doordash.com"},
	"ubereats":     {"cdn.uber.com"},
	"canadiantire": {"canadiantire.ca"},
	"wayfair":      {"wfcdn.com"},
}

var (
	// notProductRe names what is no product picture, in an image's address, alt text, class or id.
	notProductRe = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:logos?|banners?|spacers?|pixels?|track(?:ing|er)?|beacons?|open|icons?|social|facebook|twitter|instagram|pinterest|youtube|tiktok|linkedin|header|footer|badges?|stars?|ratings?|arrows?|buttons?|app-?store|google-?play|divider|separator|hero|promos?|survey|qr|blank|transparent|clear)(?:[^a-z]|$)|(?:^|[/_.-])ads?(?:[/_.-]|$)`)
	priceRe      = regexp.MustCompile(`(?:[$€£]|CA\$|US\$|C \$)\s?\d|\d[.,]\d{2}\s?(?:\$|€|CAD|USD|EUR)|\b(?:qty|quantity)\b|×\s?\d`)
	longTokenRe  = regexp.MustCompile(`[A-Za-z0-9_\-]{40,}`)
	pxRe         = regexp.MustCompile(`(?i)(?:^|;)\s*(width|height)\s*:\s*(\d+)\s*px`)
)

// ProductImages are an email's product pictures, in order, at most MaxPictures: the schema.org
// items' images first, then the pictures in the item rows (next to an item's name or a price).
// items are the order's item names; recipients the addresses the email was sent to, which a
// picture's address must never carry.
func ProductImages(in *Input, items []string, recipients []string) []ImageRef {
	if in.HTML == "" {
		return nil
	}
	domain := strings.ToLower(in.Domain)
	if domain == "" {
		_, domain, _ = strings.Cut(strings.ToLower(in.From), "@")
	}
	store := ""
	if s := shopOfDomain(domain); s != nil {
		store = s.Key
	} else if domainIs(domain, "uber.com") {
		store = "ubereats"
	} else if shopifyRe.MatchString(in.HTML) {
		store = "shopify"
	}
	var out []ImageRef
	seen := map[string]bool{}
	add := func(src, alt string) {
		if len(out) >= MaxPictures {
			return
		}
		ref, ok := cleanImage(src, domain, store, recipients)
		if !ok || seen[ref.CID+ref.URL] {
			return
		}
		seen[ref.CID+ref.URL] = true
		ref.Alt = alt
		out = append(out, ref)
	}
	for _, m := range Markup(in.HTML) {
		for _, of := range append(objs(m, "acceptedOffer"), objs(m, "orderedItem")...) {
			item := of
			if io := objs(of, "itemOffered"); len(io) > 0 {
				item = io[0]
			}
			if src := imageOf(item); src != "" {
				add(src, str(item, "name"))
			}
		}
	}
	doc, err := html.Parse(strings.NewReader(in.HTML))
	if err != nil {
		return out
	}
	names := make([]string, 0, len(items))
	for _, it := range items {
		if n := strings.ToLower(strings.TrimSpace(it)); len([]rune(n)) >= 4 {
			names = append(names, n)
		}
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.DataAtom == atom.Img {
			if src, alt, ok := productImg(n, names); ok {
				add(src, alt)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}

// itemRow is the text around a picture: of its nearest enclosing element with some text (the
// picture's own cell often holds only the picture, its row or the next one up the item's name and
// price). Too long is a layout block holding the whole email, never an item row.
func itemRow(n *html.Node) (string, bool) {
	for p, i := n.Parent, 0; p != nil && i < 8; p, i = p.Parent, i+1 {
		if p.Type != html.ElementNode || p.DataAtom == atom.A || p.DataAtom == atom.Span {
			continue
		}
		text := strings.TrimSpace(rowText(p, 600))
		if len([]rune(text)) < 3 {
			continue
		}
		return strings.ToLower(text), len(text) < 600
	}
	return "", false
}

// productImg reports whether an img is an item's picture: no logo, spacer, banner or pixel, of a
// thumbnail's size, with an item's name in its alt text or its row, or a price in its row.
func productImg(n *html.Node, names []string) (src, alt string, ok bool) {
	src = strings.TrimSpace(attr(n, "src"))
	alt = strings.TrimSpace(attr(n, "alt"))
	if src == "" || notProductRe.MatchString(src+" "+alt+" "+attr(n, "class")+" "+attr(n, "id")) {
		return "", "", false
	}
	w, h := imgSize(n)
	if w > 0 && w < 48 || h > 0 && h < 48 || w > 600 || h > 600 {
		return "", "", false // a spacer, an icon or a pixel; or a banner across the email
	}
	la := strings.ToLower(alt)
	for _, nm := range names {
		if la != "" && (strings.Contains(la, nm) || len(la) >= 4 && strings.Contains(nm, la)) {
			return src, alt, true
		}
	}
	text, ok := itemRow(n)
	if !ok {
		return "", "", false
	}
	for _, nm := range names {
		if strings.Contains(text, nm) {
			return src, alt, true
		}
	}
	if priceRe.MatchString(text) && strings.TrimSpace(text) != "" {
		return src, alt, true
	}
	return "", "", false
}

func imgSize(n *html.Node) (w, h int) {
	w, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(attr(n, "width")), "px"))
	h, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(attr(n, "height")), "px"))
	for _, m := range pxRe.FindAllStringSubmatch(attr(n, "style"), -1) {
		v, _ := strconv.Atoi(m[2])
		if strings.EqualFold(m[1], "width") && w == 0 {
			w = v
		} else if strings.EqualFold(m[1], "height") && h == 0 {
			h = v
		}
	}
	return w, h
}

// rowText is a node's text, up to max bytes.
func rowText(n *html.Node, max int) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if b.Len() >= max {
			return
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteByte(' ')
		}
		if n.Type == html.ElementNode && (n.DataAtom == atom.Script || n.DataAtom == atom.Style) {
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func imageOf(m map[string]any) string {
	switch v := m["image"].(type) {
	case string:
		return v
	case []any:
		for _, e := range v {
			if s, ok := e.(string); ok {
				return s
			}
			if o, ok := e.(map[string]any); ok {
				return str(o, "url", "contentUrl")
			}
		}
	case map[string]any:
		return str(v, "url", "contentUrl")
	}
	return ""
}

// cleanImage is a picture as it may be read: an embedded part, or an https address on the email's
// own image hosts with its query and fragment dropped. An address carrying a recipient, or a long
// opaque token (a per-recipient tracking path), is never fetched.
func cleanImage(src, domain, store string, recipients []string) (ImageRef, bool) {
	if cid, ok := strings.CutPrefix(src, "cid:"); ok {
		cid = strings.Trim(strings.TrimSpace(cid), "<>")
		return ImageRef{CID: cid}, cid != ""
	}
	u, err := url.Parse(src)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ImageRef{}, false
	}
	host := strings.ToLower(u.Hostname())
	own := ownDomain(host, domain)
	if !own && !imageHostOf(host, domain, store) {
		return ImageRef{}, false
	}
	path, _ := url.PathUnescape(u.EscapedPath())
	lp := strings.ToLower(path)
	for _, r := range recipients {
		r = strings.ToLower(strings.TrimSpace(r))
		local, _, _ := strings.Cut(r, "@")
		if r != "" && strings.Contains(lp, r) || len(local) >= 4 && strings.Contains(lp, local) {
			return ImageRef{}, false
		}
	}
	if own && longTokenRe.MatchString(path) {
		// On the sender's own servers a long opaque path may name the recipient; a store's image
		// CDN names its files that way.
		return ImageRef{}, false
	}
	query := ""
	if store != "" || shopOfDomain(domain) != nil {
		query = imageParams(u.Query(), recipients)
	}
	u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = query, "", "", false
	return ImageRef{URL: u.String()}, true
}

// imageParamNames are the size and format parameters an image CDN may need to serve a picture.
var imageParamNames = map[string]bool{"w": true, "h": true, "width": true, "height": true, "wid": true, "hei": true,
	"size": true, "fmt": true, "format": true, "auto": true, "fit": true, "q": true, "quality": true, "qlt": true,
	"dpr": true, "crop": true, "resize": true, "canvas": true}

var imageParamValueRe = regexp.MustCompile(`^[A-Za-z0-9.,:_x-]{1,16}$`)

// imageParams keeps, of a known store's picture address, only its size and format parameters with
// short plain values: never one naming a recipient, and never a token.
func imageParams(q url.Values, recipients []string) string {
	keep := url.Values{}
	for k, vs := range q {
		if !imageParamNames[strings.ToLower(k)] || len(vs) != 1 {
			continue
		}
		v := vs[0]
		if !imageParamValueRe.MatchString(v) || len(v) >= 12 && hexish(v) {
			continue
		}
		named := false
		for _, r := range recipients {
			local, _, _ := strings.Cut(strings.ToLower(r), "@")
			if len(local) >= 3 && strings.Contains(strings.ToLower(v), local) {
				named = true
			}
		}
		if !named {
			keep.Set(k, v)
		}
	}
	return keep.Encode()
}

// hexish reports whether a value is mostly hex digits, as a token is.
func hexish(v string) bool {
	n := 0
	for _, r := range strings.ToLower(v) {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'f' {
			n++
		}
	}
	return n*10 >= len(v)*9
}

// ownDomain reports whether a host is the sender's own: its registrable domain, or, for a known
// store, any of the store's domains (a costco.ca email shows pictures from costco.com).
func ownDomain(host, domain string) bool {
	if domain == "" {
		return false
	}
	rh := RegistrableDomain(host)
	if rh == RegistrableDomain(domain) {
		return true
	}
	if s := shopOfDomain(domain); s != nil {
		for _, d := range s.Domains {
			if rh == d {
				return true
			}
		}
	}
	return false
}

// imageHostOf reports whether a host is the email's own: the sender's domain, or its store's
// image hosts.
func imageHostOf(host, domain, store string) bool {
	if ownDomain(host, domain) {
		return true
	}
	hosts := imageHosts[store]
	if domain != "" {
		hosts = append(append([]string{}, hosts...), imageHosts[domainLabel(domain)]...)
	}
	for _, h := range hosts {
		if host == h || strings.Count(h, ".") == 1 && domainIs(host, h) {
			return true
		}
	}
	return false
}

// SniffImage names a picture's format by its first bytes, whatever its content type says: png,
// jpeg, gif, webp, avif, heic, svg, or "" for none of them.
func SniffImage(d []byte) string {
	switch {
	case len(d) >= 8 && string(d[:8]) == "\x89PNG\r\n\x1a\n":
		return "png"
	case len(d) >= 3 && d[0] == 0xFF && d[1] == 0xD8 && d[2] == 0xFF:
		return "jpeg"
	case len(d) >= 6 && (string(d[:6]) == "GIF87a" || string(d[:6]) == "GIF89a"):
		return "gif"
	case len(d) >= 12 && string(d[:4]) == "RIFF" && string(d[8:12]) == "WEBP":
		return "webp"
	case len(d) >= 12 && string(d[4:8]) == "ftyp":
		switch brand := string(d[8:12]); brand {
		case "avif", "avis":
			return "avif"
		case "heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1":
			return "heic"
		}
	}
	head := strings.TrimSpace(strings.ToLower(string(d[:min(len(d), 256)])))
	if strings.HasPrefix(head, "<svg") || strings.HasPrefix(head, "<?xml") && strings.Contains(head, "<svg") {
		return "svg"
	}
	return ""
}

// PlatformOnly reports whether a picture is one the core cannot read but the phone can: AVIF
// (Android 12 and later) and HEIC (Android 9 and later). It is kept as it is and shown alone.
func PlatformOnly(d []byte) bool {
	f := SniffImage(d)
	return f == "avif" || f == "heic"
}

// ErrNoPicture is a picture that could not be read.
var ErrNoPicture = errors.New("not a picture")

// Picture makes a chat picture of up to four product pictures: one fills the square; two split it;
// three are one half and two quarters; four are a 2×2 mosaic. Pictures that cannot be read or are
// too small are left out; none is ErrNoPicture.
func Picture(datas [][]byte) ([]byte, error) {
	var imgs []image.Image
	for _, d := range datas {
		if len(imgs) == MaxPictures {
			break
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(d))
		if err != nil || cfg.Width < 32 || cfg.Height < 32 || cfg.Width*cfg.Height > 4096*4096 {
			continue
		}
		if img, _, err := image.Decode(bytes.NewReader(d)); err == nil {
			imgs = append(imgs, img)
		}
	}
	if len(imgs) == 0 {
		return nil, ErrNoPicture
	}
	const s = PicturePixels
	dst := image.NewRGBA(image.Rect(0, 0, s, s))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	var cells []image.Rectangle
	switch len(imgs) {
	case 1:
		cells = []image.Rectangle{image.Rect(0, 0, s, s)}
	case 2:
		cells = []image.Rectangle{image.Rect(0, 0, s/2-1, s), image.Rect(s/2+1, 0, s, s)}
	case 3:
		cells = []image.Rectangle{image.Rect(0, 0, s/2-1, s), image.Rect(s/2+1, 0, s, s/2-1), image.Rect(s/2+1, s/2+1, s, s)}
	default:
		cells = []image.Rectangle{image.Rect(0, 0, s/2-1, s/2-1), image.Rect(s/2+1, 0, s, s/2-1),
			image.Rect(0, s/2+1, s/2-1, s), image.Rect(s/2+1, s/2+1, s, s)}
	}
	for i, c := range cells {
		draw.CatmullRom.Scale(dst, c, imgs[i], coverCrop(imgs[i].Bounds(), c), draw.Over, nil)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// coverCrop is the centred part of src with the cell's aspect ratio, so the picture fills it.
func coverCrop(src, cell image.Rectangle) image.Rectangle {
	sw, sh, cw, ch := src.Dx(), src.Dy(), cell.Dx(), cell.Dy()
	if sw*ch > sh*cw {
		w := sh * cw / ch
		x := src.Min.X + (sw-w)/2
		return image.Rect(x, src.Min.Y, x+w, src.Max.Y)
	}
	h := sw * ch / cw
	y := src.Min.Y + (sh-h)/2
	return image.Rect(src.Min.X, y, src.Max.X, y+h)
}
