package jobs

// ResolveATSPreFetchLiteSpec returns the lightweight `?content=false` ATS pre-fetch spec for oversized
// Greenhouse boards that exceed the 4 MiB `?content=true` response budget, or nil when no lite variant exists.
func ResolveATSPreFetchLiteSpec(urlStr string) *ATSPreFetchSpec {
	spec := ResolveATSPreFetchSpec(urlStr)
	if spec == nil {
		return nil
	}
	return spec.LiteFallbackSpec()
}
