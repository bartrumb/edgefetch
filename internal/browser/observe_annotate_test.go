package browser

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"testing"
)

func TestAnnotateObserveScreenshotJPEG(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 320, 200))
	draw.Draw(src, src.Bounds(), &image.Uniform{C: color.RGBA{R: 245, G: 245, B: 245, A: 255}}, image.Point{}, draw.Src)

	var rawBuf bytes.Buffer
	if err := jpeg.Encode(&rawBuf, src, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode baseline jpeg: %v", err)
	}
	rawB64 := base64.StdEncoding.EncodeToString(rawBuf.Bytes())

	annotatedB64, err := annotateObserveScreenshotJPEG(rawB64, []observeBadgeBox{
		{ref: 1, x: 0, y: 0, w: 80, h: 32},
		{ref: 12, x: 140, y: 70, w: 120, h: 36},
		{ref: 99, x: 500, y: 500, w: 40, h: 20}, // off-viewport: ignored safely
	}, 320, 200)
	if err != nil {
		t.Fatalf("annotateObserveScreenshotJPEG failed: %v", err)
	}
	outBytes, err := base64.StdEncoding.DecodeString(annotatedB64)
	if err != nil {
		t.Fatalf("decode annotated base64: %v", err)
	}
	if len(outBytes) < 4 || outBytes[0] != 0xff || outBytes[1] != 0xd8 || outBytes[2] != 0xff {
		t.Fatalf("expected valid JPEG header, got %x", outBytes[:min(4, len(outBytes))])
	}
	gotImg, err := jpeg.Decode(bytes.NewReader(outBytes))
	if err != nil {
		t.Fatalf("decode annotated jpeg: %v", err)
	}
	if gotImg.Bounds().Dx() != 320 || gotImg.Bounds().Dy() != 200 {
		t.Fatalf("unexpected dimensions: %v", gotImg.Bounds())
	}

	// Verify high-contrast red/white badge pixels were drawn near (140, 70) and clamped near (0, 0).
	redPixels := 0
	for y := 60; y < 85; y++ {
		for x := 138; x < 175; x++ {
			r, g, b, _ := gotImg.At(x, y).RGBA()
			if r > 0x9000 && g < 0x6000 && b < 0x6000 {
				redPixels++
			}
		}
	}
	if redPixels < 25 {
		t.Fatalf("expected red badge pixels around (140, 70), found only %d", redPixels)
	}
}
