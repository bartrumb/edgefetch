package browser

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"strconv"
)

// observeBadgeBox holds one numbered `observe` element's bounding box in CSS viewport coordinates.
type observeBadgeBox struct {
	ref        int
	x, y, w, h float64
}

// 5x7 bitmap glyphs for ASCII digits '0'..'9'. Each byte encodes one 5-column row (bit 4 = leftmost pixel).
var observeDigitGlyphs5x7 = [10][7]uint8{
	{0x0e, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0e}, // 0
	{0x04, 0x0c, 0x04, 0x04, 0x04, 0x04, 0x0e}, // 1
	{0x0e, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1f}, // 2
	{0x1f, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0e}, // 3
	{0x02, 0x06, 0x0a, 0x12, 0x1f, 0x02, 0x02}, // 4
	{0x1f, 0x10, 0x1e, 0x01, 0x01, 0x11, 0x0e}, // 5
	{0x06, 0x08, 0x10, 0x1e, 0x11, 0x11, 0x0e}, // 6
	{0x1f, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08}, // 7
	{0x0e, 0x11, 0x11, 0x0e, 0x11, 0x11, 0x0e}, // 8
	{0x0e, 0x11, 0x11, 0x0f, 0x01, 0x02, 0x0c}, // 9
}

var (
	observeBadgeFill   = color.RGBA{R: 0xd9, G: 0x2d, B: 0x20, A: 0xff}
	observeBadgeBorder = color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	observeBadgeText   = color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
)

const (
	maxObserveAnnotateDim  = 4096
	maxObserveAnnotateArea = 16_777_216
)

func clampObserveCoord(v float64) (int, bool) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	r := math.Round(v)
	if r < -1_000_000 {
		return -1_000_000, true
	}
	if r > 1_000_000 {
		return 1_000_000, true
	}
	return int(r), true
}

// annotateObserveScreenshotJPEG decodes a base64 JPEG screenshot, draws high-contrast numbered `ref` badges and
// element outlines purely in Go (never mutating the live page DOM), and re-encodes a base64 JPEG.
func annotateObserveScreenshotJPEG(rawJPEGBase64 string, boxes []observeBadgeBox, vpW, vpH float64) (string, error) {
	if len(rawJPEGBase64) > MaxSingleActionScreenshotChars {
		return "", fmt.Errorf("observe screenshot base64 length %d exceeds %d limit", len(rawJPEGBase64), MaxSingleActionScreenshotChars)
	}
	rawBytes, err := base64.StdEncoding.DecodeString(rawJPEGBase64)
	if err != nil {
		return "", fmt.Errorf("decode observe screenshot base64: %w", err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(rawBytes))
	if err != nil {
		return "", fmt.Errorf("decode observe screenshot jpeg header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return rawJPEGBase64, nil
	}
	if cfg.Width > maxObserveAnnotateDim || cfg.Height > maxObserveAnnotateDim || int64(cfg.Width)*int64(cfg.Height) > maxObserveAnnotateArea {
		return "", fmt.Errorf("observe screenshot dimensions %dx%d exceed %dx%d safety cap", cfg.Width, cfg.Height, maxObserveAnnotateDim, maxObserveAnnotateDim)
	}
	src, err := jpeg.Decode(bytes.NewReader(rawBytes))
	if err != nil {
		return "", fmt.Errorf("decode observe screenshot jpeg: %w", err)
	}
	b := src.Bounds()
	imgW, imgH := b.Dx(), b.Dy()
	if imgW <= 0 || imgH <= 0 {
		return rawJPEGBase64, nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, imgW, imgH))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)

	sx, sy := 1.0, 1.0
	if vpW > 0 {
		sx = float64(imgW) / vpW
	}
	if vpH > 0 {
		sy = float64(imgH) / vpH
	}
	scale := 2
	if sx >= 1.75 || sy >= 1.75 {
		scale = 3
	}

	fillRect := func(x0, y0, x1, y1 int, c color.RGBA) {
		if x0 < 0 {
			x0 = 0
		}
		if y0 < 0 {
			y0 = 0
		}
		if x1 > imgW {
			x1 = imgW
		}
		if y1 > imgH {
			y1 = imgH
		}
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				dst.SetRGBA(x, y, c)
			}
		}
	}

	strokeRect := func(x0, y0, x1, y1, thick int, c color.RGBA) {
		fillRect(x0, y0, x1, y0+thick, c)
		fillRect(x0, y1-thick, x1, y1, c)
		fillRect(x0, y0, x0+thick, y1, c)
		fillRect(x1-thick, y0, x1, y1, c)
	}

	drawDigits := func(px, py int, label string) {
		cx := px
		for i := 0; i < len(label); i++ {
			d := int(label[i] - '0')
			if d < 0 || d > 9 {
				continue
			}
			glyph := observeDigitGlyphs5x7[d]
			for row := 0; row < 7; row++ {
				bits := glyph[row]
				for col := 0; col < 5; col++ {
					if (bits & (1 << (4 - col))) != 0 {
						fillRect(cx+col*scale, py+row*scale, cx+(col+1)*scale, py+(row+1)*scale, observeBadgeText)
					}
				}
			}
			cx += 6 * scale
		}
	}

	for _, bx := range boxes {
		if bx.ref <= 0 || math.IsNaN(bx.w) || math.IsNaN(bx.h) || bx.w < 1 || bx.h < 1 {
			continue
		}
		x0, ok0 := clampObserveCoord(bx.x * sx)
		y0, ok1 := clampObserveCoord(bx.y * sy)
		x1, ok2 := clampObserveCoord((bx.x + bx.w) * sx)
		y1, ok3 := clampObserveCoord((bx.y + bx.h) * sy)
		if !ok0 || !ok1 || !ok2 || !ok3 || x1 <= x0 || y1 <= y0 {
			continue
		}
		if x1 <= 0 || y1 <= 0 || x0 >= imgW || y0 >= imgH {
			continue
		}
		strokeRect(x0, y0, x1, y1, max(1, scale-1), observeBadgeFill)

		label := strconv.Itoa(bx.ref)
		textW := len(label)*6*scale - scale
		textH := 7 * scale
		padX := 2 * scale
		padY := max(2, scale)
		badgeW := textW + 2*padX
		badgeH := textH + 2*padY

		bx0 := x0
		by0 := y0 - badgeH/2
		if bx0 < 1 {
			bx0 = 1
		}
		if by0 < 1 {
			by0 = 1
		}
		if bx0+badgeW > imgW-1 {
			bx0 = max(0, imgW-badgeW-1)
		}
		if by0+badgeH > imgH-1 {
			by0 = max(0, imgH-badgeH-1)
		}

		fillRect(bx0-1, by0-1, bx0+badgeW+1, by0+badgeH+1, observeBadgeBorder)
		fillRect(bx0, by0, bx0+badgeW, by0+badgeH, observeBadgeFill)
		drawDigits(bx0+padX, by0+padY, label)
	}

	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 82}); err != nil {
		return "", fmt.Errorf("encode annotated observe jpeg: %w", err)
	}
	return base64.StdEncoding.EncodeToString(out.Bytes()), nil
}
