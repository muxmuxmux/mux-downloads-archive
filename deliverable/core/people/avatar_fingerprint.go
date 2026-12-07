package people

import (
	"bytes"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math/bits"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// MaxSuggestionAvatarBytes is the largest encoded local avatar considered for suggestions.
const MaxSuggestionAvatarBytes = 1 << 20

const (
	avatarSide           = 32
	maxAvatarSide        = 768
	minAvatarSide        = 48
	avatarGradientLimit  = 20
	avatarLuminanceLimit = 16
	avatarRGBRMSLimit    = 20
)

type avatarFingerprint struct {
	gradient  uint64
	luminance uint64
	color     [4 * 4 * 3]uint8
}

func fingerprintAvatar(raw []byte) (avatarFingerprint, bool) {
	var out avatarFingerprint
	if len(raw) == 0 || len(raw) > MaxSuggestionAvatarBytes {
		return out, false
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || format != "png" && format != "jpeg" && format != "webp" ||
		cfg.Width < minAvatarSide || cfg.Height < minAvatarSide || cfg.Width > maxAvatarSide || cfg.Height > maxAvatarSide ||
		cfg.Width*2 < cfg.Height || cfg.Height*2 < cfg.Width {
		return out, false
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
		return out, false
	}
	sample := image.NewNRGBA(image.Rect(0, 0, avatarSide, avatarSide))
	draw.ApproxBiLinear.Scale(sample, sample.Bounds(), img, img.Bounds(), draw.Src, nil)

	var greys [avatarSide * avatarSide]int
	var colors [4 * 4 * 3]int
	var detail [4 * 4]int
	var coloured, opaque, edges, sum, squareSum int
	bins := map[uint16]int{}
	for y := range avatarSide {
		for x := range avatarSide {
			i := y*avatarSide + x
			j := sample.PixOffset(x, y)
			r, g, b := int(sample.Pix[j]), int(sample.Pix[j+1]), int(sample.Pix[j+2])
			if sample.Pix[j+3] >= 250 {
				opaque++
			}
			if max(r, g, b)-min(r, g, b) >= 24 {
				coloured++
			}
			key := uint16((r>>3)<<10 | (g>>3)<<5 | b>>3)
			bins[key]++
			if bins[key] > avatarSide*avatarSide/4 {
				return out, false
			}
			grey := (77*r + 150*g + 29*b) >> 8
			greys[i] = grey
			sum += grey
			squareSum += grey * grey
			tile := (y/8)*4 + x/8
			colors[tile*3] += r
			colors[tile*3+1] += g
			colors[tile*3+2] += b
			if x > 0 && y > 0 {
				delta := absAvatar(grey-greys[i-1]) + absAvatar(grey-greys[i-avatarSide])
				if delta >= 12 && delta <= 120 {
					detail[tile]++
					edges++
				}
			}
		}
	}
	const area = avatarSide * avatarSide
	textured := 0
	for _, n := range detail {
		if n >= 9 {
			textured++
		}
	}
	if opaque < area*99/100 || coloured < area/3 || len(bins) < 96 || edges < area/6 || textured < 10 ||
		int64(squareSum)*area-int64(sum)*int64(sum) < int64(area)*area*18*18 {
		return out, false
	}
	for i, c := range colors {
		out.color[i] = uint8(c / 64)
	}
	for y := range 8 {
		for x := range 8 {
			i := y*8 + x
			if averageAvatarGrey(greys[:], x*4, y*4, x*4+4, y*4+4) >= sum/area {
				out.luminance |= 1 << i
			}
			left := averageAvatarGrey(greys[:], x*avatarSide/9, y*4, (x+1)*avatarSide/9, y*4+4)
			right := averageAvatarGrey(greys[:], (x+1)*avatarSide/9, y*4, (x+2)*avatarSide/9, y*4+4)
			if right > left {
				out.gradient |= 1 << i
			}
		}
	}
	if n := bits.OnesCount64(out.gradient); n < 12 || n > 52 {
		return out, false
	}
	return out, true
}

func averageAvatarGrey(greys []int, x0, y0, x1, y1 int) int {
	sum := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			sum += greys[y*avatarSide+x]
		}
	}
	return sum / ((x1 - x0) * (y1 - y0))
}

func absAvatar(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func closeAvatar(a, b avatarFingerprint) bool {
	if bits.OnesCount64(a.gradient^b.gradient) > avatarGradientLimit || bits.OnesCount64(a.luminance^b.luminance) > avatarLuminanceLimit {
		return false
	}
	const squaredLimit = len(a.color) * avatarRGBRMSLimit * avatarRGBRMSLimit
	var squared int
	for i, v := range a.color {
		d := int(v) - int(b.color[i])
		squared += d * d
		if squared > squaredLimit {
			return false
		}
	}
	return true
}
