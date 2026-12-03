package browser

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"math"
	"testing"
)

func TestSecurityReviewBrowserRegressions(t *testing.T) {
	t.Run("F09_AnnotateObserveScreenshotRejectsOversizedDimensionsAndHandlesExtremeCoords", func(t *testing.T) {
		// 1. A 5000x5000 solid JPEG encodes to tiny base64 (< 50 KB) but would allocate 100 MiB RGBA if decoded!
		huge := image.NewYCbCr(image.Rect(0, 0, 5000, 5000), image.YCbCrSubsampleRatio420)
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, huge, &jpeg.Options{Quality: 20}); err != nil {
			t.Fatal(err)
		}
		hugeB64 := base64.StdEncoding.EncodeToString(buf.Bytes())
		if _, err := annotateObserveScreenshotJPEG(hugeB64, []observeBadgeBox{{ref: 1, x: 10, y: 10, w: 20, h: 20}}, 1366, 900); err == nil {
			t.Fatalf("SECURITY: expected annotateObserveScreenshotJPEG to reject 5000x5000 JPEG bomb via DecodeConfig!")
		}

		// 2. NaN / +Inf / 1e30 box coordinates on a valid 64x64 JPEG MUST NOT overflow int(...) or panic!
		small := image.NewRGBA(image.Rect(0, 0, 64, 64))
		buf.Reset()
		if err := jpeg.Encode(&buf, small, &jpeg.Options{Quality: 80}); err != nil {
			t.Fatal(err)
		}
		smallB64 := base64.StdEncoding.EncodeToString(buf.Bytes())
		outB64, err := annotateObserveScreenshotJPEG(smallB64, []observeBadgeBox{
			{ref: 1, x: math.NaN(), y: 10, w: 20, h: 20},
			{ref: 2, x: 1e30, y: -1e30, w: 1e30, h: 1e30},
			{ref: 3, x: 5, y: 5, w: 20, h: 20},
		}, 64, 64)
		if err != nil || outB64 == "" {
			t.Fatalf("expected clean annotation with NaN/extreme coords skipped/clamped, got err=%v", err)
		}
	})
}
