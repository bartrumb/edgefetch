package browser

import (
	"context"
	"math"
)

// CapActionScreenshots filters and bounds base64 action screenshots to at most MaxActionScreenshots items,
// dropping empty or >MaxSingleActionScreenshotChars entries and stopping once cumulative length would exceed MaxTotalActionScreenshotsChars.
func CapActionScreenshots(shots []string) []string {
	if len(shots) == 0 {
		return nil
	}
	out := make([]string, 0, len(shots))
	totalChars := 0
	for _, s := range shots {
		if len(out) >= MaxActionScreenshots {
			break
		}
		if s == "" || len(s) > MaxSingleActionScreenshotChars {
			continue
		}
		if totalChars+len(s) > MaxTotalActionScreenshotsChars {
			continue
		}
		out = append(out, s)
		totalChars += len(s)
	}
	return out
}

func canAppendActionScreenshot(dst *[]string) bool {
	if dst == nil || len(*dst) >= MaxActionScreenshots {
		return false
	}
	totalChars := 0
	for _, existing := range *dst {
		totalChars += len(existing)
	}
	return totalChars < MaxTotalActionScreenshotsChars
}

func appendBoundedActionScreenshot(dst *[]string, shot string) {
	if dst == nil || shot == "" || len(shot) > MaxSingleActionScreenshotChars || len(*dst) >= MaxActionScreenshots {
		return
	}
	totalChars := 0
	for _, existing := range *dst {
		totalChars += len(existing)
	}
	if totalChars+len(shot) > MaxTotalActionScreenshotsChars {
		return
	}
	*dst = append(*dst, shot)
}

func clampScreenshotClip(rawW, rawH float64, vpW, vpH int, dpr float64) map[string]any {
	if vpW <= 0 {
		vpW = 1366
	}
	if vpH <= 0 {
		vpH = 900
	}
	if rawW <= 0 || math.IsNaN(rawW) || math.IsInf(rawW, 0) {
		rawW = float64(vpW)
	}
	if rawH <= 0 || math.IsNaN(rawH) || math.IsInf(rawH, 0) {
		rawH = float64(vpH)
	}
	w := math.Ceil(rawW)
	h := math.Ceil(rawH)
	if w < 1 {
		w = 1
	}
	if w > maxScreenshotWidth {
		w = maxScreenshotWidth
	}
	if h < 1 {
		h = 1
	}
	if h > maxScreenshotHeight {
		h = maxScreenshotHeight
	}
	effDPR := dpr
	if effDPR < 1 || math.IsNaN(effDPR) || math.IsInf(effDPR, 0) {
		effDPR = 1
	}
	maxCSSArea := float64(maxScreenshotArea) / (effDPR * effDPR)
	if maxCSSArea < 1 {
		maxCSSArea = 1
	}
	if w*h > maxCSSArea {
		h = math.Floor(maxCSSArea / w)
		if h < 1 {
			h = 1
			w = math.Floor(maxCSSArea)
			if w < 1 {
				w = 1
			}
		}
	}
	return map[string]any{
		"x":      0,
		"y":      0,
		"width":  w,
		"height": h,
		"scale":  1,
	}
}

func captureBoundedScreenshot(ctx context.Context, cdp *cdpConn, sess *retainedSession, fullPage bool, quality int) (string, error) {
	sessionID := ""
	vpW, vpH := 1366, 900
	dpr := 1.0
	if sess != nil {
		sess.mu.Lock()
		sessionID = sess.cdpSessionID
		if sess.viewportWidth > 0 {
			vpW = sess.viewportWidth
		}
		if sess.viewportHeight > 0 {
			vpH = sess.viewportHeight
		}
		if sess.deviceScaleFactor > 0 {
			dpr = sess.deviceScaleFactor
		}
		sess.mu.Unlock()
	}

	shotParams := map[string]any{"format": "png"}
	if quality > 0 && quality < 100 {
		shotParams["format"] = "jpeg"
		shotParams["quality"] = quality
	}

	if fullPage {
		var metrics struct {
			CSSContentSize struct {
				Width  float64 `json:"width"`
				Height float64 `json:"height"`
			} `json:"cssContentSize"`
			ContentSize struct {
				Width  float64 `json:"width"`
				Height float64 `json:"height"`
			} `json:"contentSize"`
		}
		var rawW, rawH float64
		if mErr := cdp.call(ctx, sessionID, "Page.getLayoutMetrics", nil, &metrics); mErr != nil {
			if ctx.Err() != nil || cdp.isClosed() {
				return "", mErr
			}
		} else {
			rawW, rawH = metrics.CSSContentSize.Width, metrics.CSSContentSize.Height
			if rawW <= 0 || rawH <= 0 {
				rawW, rawH = metrics.ContentSize.Width, metrics.ContentSize.Height
			}
		}
		shotParams["captureBeyondViewport"] = true
		shotParams["clip"] = clampScreenshotClip(rawW, rawH, vpW, vpH, dpr)
	} else if float64(vpW)*float64(vpH)*dpr*dpr > float64(maxScreenshotArea) {
		shotParams["clip"] = clampScreenshotClip(float64(vpW), float64(vpH), vpW, vpH, dpr)
	}

	var shot struct {
		Data string `json:"data"`
	}
	if err := cdp.call(ctx, sessionID, "Page.captureScreenshot", shotParams, &shot); err != nil {
		return "", err
	}
	return shot.Data, nil
}
