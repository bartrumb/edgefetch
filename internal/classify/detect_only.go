package classify

// DetectOnlyResult describes a pre-fetch official-API / user-authorized MCP guidance match.
type DetectOnlyResult struct {
	Matched             bool   `json:"matched"`
	ID                  string `json:"id,omitempty"`
	Status              string `json:"status,omitempty"`
	Reason              string `json:"reason,omitempty"`
	Guidance            string `json:"guidance,omitempty"`
	OfficialAPI         string `json:"officialApi,omitempty"`
	RecommendedMCP      string `json:"recommendedMcp,omitempty"`
	HandoffAdapter      string `json:"handoffAdapter,omitempty"`
	AllowJSONLDFallback bool   `json:"allowJsonLdFallback,omitempty"`
}

// ClassifyDetectOnly is retired in Round 2 (M0): pre-fetch `detect-only` policy refusals
// are disabled across the scraper/extractor so no public URL is blocked pre-fetch.
// Virtual OAuth MCP `closed_api_refusal` lives separately in `internal/mcpfed`.
func ClassifyDetectOnly(_, _ string) DetectOnlyResult {
	return DetectOnlyResult{Matched: false}
}
