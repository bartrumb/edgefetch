package otel

import "github.com/bartrumb/edgefetch/v2/internal/politeness"

func scrubRawURL(raw string) string {
	return politeness.SanitizeURL(raw)
}
