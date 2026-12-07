package logos

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"regexp"
	"strings"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
)

// SVG Tiny PS checking and rasterising (sender-logos.md "Rendering the SVG"). The core draws the
// logo itself, so the app only ever sees a PNG.

// MaxSVGBytes is the largest logo accepted, BIMI's limit for SVG Tiny PS.
const MaxSVGBytes = 32 << 10

// LogoPixels is the side of the rasterised logo.
const LogoPixels = 256

// maxSVGElements bounds the drawing work of one logo.
const maxSVGElements = 4000

// ErrUnsafeSVG means the SVG is not a safe SVG Tiny PS document.
var ErrUnsafeSVG = errors.New("the logo is not a safe SVG Tiny PS document")

// forbidden elements: scripts, foreign content, raster or external content, animation, interaction.
var forbiddenSVG = map[string]bool{
	"script": true, "foreignobject": true, "image": true, "iframe": true, "embed": true, "object": true,
	"video": true, "audio": true, "animate": true, "animatemotion": true, "animatetransform": true,
	"animatecolor": true, "set": true, "discard": true, "handler": true, "listener": true, "a": true,
	"switch": true, "font-face-uri": true, "cursor": true, "feimage": true,
}

// xmlDecl matches an XML declaration's encoding pseudo-attribute.
var xmlDecl = regexp.MustCompile(`^(\xef\xbb\xbf)?(<\?xml[^>]*?\bencoding\s*=\s*)(["'])([A-Za-z0-9._-]+)(["'])`)

// svgUTF8 transcodes a logo to UTF-8 by its XML declaration, and declares it UTF-8: UTF-8 and ASCII
// stay as they are, ISO-8859-1 (Latin-1) and windows-1252 are transcoded, any other encoding is
// refused. Only the check and the drawing read the result; the certificate's hash covers the bytes
// as fetched.
func svgUTF8(svg []byte) ([]byte, error) {
	m := xmlDecl.FindSubmatchIndex(svg)
	if m == nil {
		return svg, nil
	}
	var dec *encoding.Decoder
	switch strings.ToLower(string(svg[m[8]:m[9]])) {
	case "utf-8", "utf8", "us-ascii", "ascii":
		return svg, nil
	case "iso-8859-1", "iso8859-1", "iso_8859-1", "latin1", "latin-1", "l1":
		dec = charmap.ISO8859_1.NewDecoder()
	case "windows-1252", "cp1252":
		dec = charmap.Windows1252.NewDecoder()
	default:
		return nil, fmt.Errorf("%w: charset %q", ErrUnsafeSVG, svg[m[8]:m[9]])
	}
	out, err := dec.Bytes(svg)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsafeSVG, err)
	}
	// The declaration is ASCII in both encodings, so it sits at the same place after transcoding.
	return append(append(append([]byte(nil), out[:m[8]]...), "UTF-8"...), out[m[9]:]...), nil
}

// CheckSVG accepts only a self-contained SVG document: an <svg> root, no DOCTYPE or entities, no
// forbidden element, no event attribute and no reference outside the document.
func CheckSVG(svg []byte) error {
	if len(svg) == 0 || len(svg) > MaxSVGBytes {
		return fmt.Errorf("%w: size %d", ErrUnsafeSVG, len(svg))
	}
	svg, err := svgUTF8(svg)
	if err != nil {
		return err
	}
	dec := xml.NewDecoder(bytes.NewReader(svg))
	dec.Strict = true
	dec.CharsetReader = func(label string, r io.Reader) (io.Reader, error) {
		// svgUTF8 has already transcoded the document and declared it UTF-8.
		return nil, fmt.Errorf("charset %q", label)
	}
	depth, elements, root := 0, 0, false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return fmt.Errorf("%w: %v", ErrUnsafeSVG, err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			return fmt.Errorf("%w: a DOCTYPE or entity declaration", ErrUnsafeSVG)
		case xml.ProcInst:
			if t.Target != "xml" {
				return fmt.Errorf("%w: processing instruction %q", ErrUnsafeSVG, t.Target)
			}
		case xml.StartElement:
			elements++
			if elements > maxSVGElements {
				return fmt.Errorf("%w: too many elements", ErrUnsafeSVG)
			}
			name := strings.ToLower(t.Name.Local)
			if depth == 0 {
				if name != "svg" || root {
					return fmt.Errorf("%w: root <%s>", ErrUnsafeSVG, t.Name.Local)
				}
				root = true
			}
			depth++
			if forbiddenSVG[name] {
				return fmt.Errorf("%w: <%s>", ErrUnsafeSVG, t.Name.Local)
			}
			for _, a := range t.Attr {
				an := strings.ToLower(a.Name.Local)
				if strings.HasPrefix(an, "on") {
					return fmt.Errorf("%w: event attribute %s", ErrUnsafeSVG, a.Name.Local)
				}
				if an == "href" && !strings.HasPrefix(strings.TrimSpace(a.Value), "#") {
					return fmt.Errorf("%w: external reference", ErrUnsafeSVG)
				}
				if externalURL(a.Value) {
					return fmt.Errorf("%w: external url()", ErrUnsafeSVG)
				}
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth > 0 && (externalURL(string(t)) || strings.Contains(strings.ToLower(string(t)), "@import")) {
				return fmt.Errorf("%w: external reference in text or style", ErrUnsafeSVG)
			}
		}
	}
	if !root {
		return fmt.Errorf("%w: no <svg> root", ErrUnsafeSVG)
	}
	return nil
}

// externalURL reports a CSS url(...) that does not point inside the document.
func externalURL(s string) bool {
	l := strings.ToLower(s)
	for {
		i := strings.Index(l, "url(")
		if i < 0 {
			return false
		}
		arg := strings.TrimLeft(l[i+4:], " \t\r\n'\"")
		if !strings.HasPrefix(arg, "#") {
			return true
		}
		l = l[i+4:]
	}
}

// RasterizeSVG checks an SVG and draws it as a LogoPixels square PNG, keeping its aspect ratio.
func RasterizeSVG(svg []byte) (out []byte, err error) {
	if err = CheckSVG(svg); err != nil {
		return nil, err
	}
	if svg, err = svgUTF8(svg); err != nil {
		return nil, err
	}
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("%w: drawing failed", ErrUnsafeSVG)
		}
	}()
	icon, err := oksvg.ReadIconStream(bytes.NewReader(normalizeSVGArcs(svg)), oksvg.IgnoreErrorMode)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsafeSVG, err)
	}
	w, h := icon.ViewBox.W, icon.ViewBox.H
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("%w: no size", ErrUnsafeSVG)
	}
	side := float64(LogoPixels)
	tw, th := logoAvatarFrame(w, h, side)
	// Convert the view-box origin to zero before scaling into the centered avatar frame.
	icon.Transform = rasterx.Identity.Translate((side-tw)/2, (side-th)/2).Scale(tw/w, th/h).
		Translate(-icon.ViewBox.X, -icon.ViewBox.Y)
	img := image.NewRGBA(image.Rect(0, 0, LogoPixels, LogoPixels))
	scanner := rasterx.NewScannerGV(LogoPixels, LogoPixels, img, img.Bounds())
	icon.Draw(rasterx.NewDasher(LogoPixels, LogoPixels, scanner), 1)
	var buf bytes.Buffer
	if err = png.Encode(&buf, fitTransparentLogo(img)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func logoAvatarFrame(width, height, side float64) (float64, float64) {
	if width == height {
		return side, side
	}
	// Fit the non-square artwork's diagonal into the avatar circle.
	ratio := side / math.Hypot(width, height)
	return width * ratio, height * ratio
}
