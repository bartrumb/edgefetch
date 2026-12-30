package extract

import (
	"io"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// maxSiteJSONBytes caps a site adapter's JSON body: 4 MiB in the edge WASM build, 32 MiB in native builds.
const maxSiteJSONBytes = dsl.MaxJSONSourceBytes

// FormatReader formats a feed of size bytes read from r. A feed that fits the JSON cap formats exactly as Format does.
// A larger JSON feed on a dslV2 route is cropped while streaming; other larger feeds are refused, because their
// formatters count whole arrays and a cropped copy would report wrong totals.
func (m *DeclarativeTwinMatch) FormatReader(r io.Reader, size int64) (*DeclarativeFormattedDoc, bool) {
	if m == nil || r == nil {
		return nil, false
	}
	var sb strings.Builder
	if size <= maxSiteJSONBytes {
		if size > 0 {
			sb.Grow(int(size))
		}
		if n, err := io.Copy(&sb, io.LimitReader(r, maxSiteJSONBytes+1)); err != nil || n > maxSiteJSONBytes {
			return nil, false
		}
		return m.Format(sb.String())
	}
	if m.route.DSLV2 == nil || m.Kind != classify.KindJSON {
		return nil, false
	}
	if err := dsl.CapJSONArraysStream(&sb, r, maxSiteJSONBytes); err != nil {
		return nil, false
	}
	return m.Format(sb.String())
}
