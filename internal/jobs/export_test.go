package jobs

import "time"

// ResolveATSPreFetchLiteSpec returns the lightweight `?content=false` ATS pre-fetch spec for oversized
// Greenhouse boards that exceed the 4 MiB `?content=true` response budget, or nil when no lite variant exists.
func ResolveATSPreFetchLiteSpec(urlStr string) *ATSPreFetchSpec {
	spec := ResolveATSPreFetchSpec(urlStr)
	if spec == nil {
		return nil
	}
	return spec.LiteFallbackSpec()
}

// FormatATSResponse finds the job board behind urlStr and formats rawBody as that board's reply.
func FormatATSResponse(urlStr, rawBody, origURL string, htmlToMD HTMLToMDFunc, now time.Time) *ATSFormattedResult {
	spec := ResolveATSPreFetchSpec(urlStr)
	if spec == nil {
		return nil
	}
	if origURL == "" {
		origURL = urlStr
	}
	return spec.formatWithNow(rawBody, origURL, htmlToMD, now)
}
