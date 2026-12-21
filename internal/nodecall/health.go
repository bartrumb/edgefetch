package nodecall

import "math"

// HostHealth is how a site has answered lately.
type HostHealth struct {
	Host            string `json:"host"`
	OKCount         int    `json:"okCount"`
	RateLimitCount  int    `json:"rateLimit429Count"`
	ChallengeCount  int    `json:"challengeCount"`
	ErrorCount      int    `json:"error5xxCount"`
	RateLimitStreak int    `json:"rateLimitStreak"`
	TTFBMs          int64  `json:"ewmaTtfbMs"`
	// PauseMs is the recommended time between two requests. It grows with trouble and shrinks with good answers.
	PauseMs       int64  `json:"recommendedPauseMs"`
	LastWAFVendor string `json:"lastWafVendor,omitempty"`
	UpdatedAt     int64  `json:"updatedAt"`
}

// Outcome is one answer of a site.
type Outcome struct {
	Status  int    `json:"status"`
	Outcome string `json:"outcome"`
	// TTFBMs is the time to the first byte; nil when unknown.
	TTFBMs       *float64 `json:"ttfbMs,omitempty"`
	RetryAfterMs int64    `json:"retryAfterMs,omitempty"`
	WAFVendor    string   `json:"wafVendor,omitempty"`
	Now          int64    `json:"now"`
}

// After returns the health of the site after one more answer.
func (h HostHealth) After(o Outcome) HostHealth {
	switch {
	case o.Status == 429:
		h.RateLimitCount++
		h.RateLimitStreak++
		wait := int64(3_000)
		if o.RetryAfterMs > 0 {
			wait = min(max(o.RetryAfterMs, 2_000), MaxPauseMs)
		}
		shift := max(0, min(3, h.RateLimitStreak-1))
		h.PauseMs = min(wait<<shift, MaxPauseMs)
	case o.Outcome == "challenge" || o.WAFVendor != "":
		h.ChallengeCount++
		h.PauseMs = max(h.PauseMs, 5_000)
	case o.Status >= 500 && o.Status <= 599:
		h.ErrorCount++
		h.PauseMs = min(max(h.PauseMs, 2_500), MaxPauseMs)
	case o.Outcome == "ok" && o.Status >= 200 && o.Status < 400:
		h.OKCount++
		if h.PauseMs > 0 {
			if h.PauseMs = h.PauseMs * 7 / 10; h.PauseMs < 800 {
				h.PauseMs, h.RateLimitStreak = 0, 0
			}
		}
	}
	const maxTTFBMs = 24 * 60 * 60 * 1_000
	if o.TTFBMs != nil && !math.IsNaN(*o.TTFBMs) && !math.IsInf(*o.TTFBMs, 0) && *o.TTFBMs >= 0 {
		sample := min(*o.TTFBMs, maxTTFBMs)
		if h.TTFBMs == 0 {
			h.TTFBMs = int64(math.Round(sample))
		} else {
			h.TTFBMs = int64(math.Round(float64(h.TTFBMs)*0.75 + sample*0.25))
		}
	}
	if o.WAFVendor != "" {
		h.LastWAFVendor = o.WAFVendor
	}
	h.UpdatedAt = o.Now
	return h
}
