package extract

import (
	"strings"
	"testing"
)

// TestRemovedDispatchModesAreNotRecognized pins the removal of Go dispatch modes that no manifest selected
// (Phase 2 item 12). chambermaster_growthzone_html and courseleaf_html were prefilter cases behind an
// IsWave3*HTMLMode guard that never admitted them, so they have no predicate to assert on.
func TestRemovedDispatchModesAreNotRecognized(t *testing.T) {
	predicates := map[string]func(string) bool{
		"IsWave2dSportsMiscJSONMode":      IsWave2dSportsMiscJSONMode,
		"IsWave3CommunityJSONMode":        IsWave3CommunityJSONMode,
		"IsWave3CommunityHTMLMode":        IsWave3CommunityHTMLMode,
		"IsWave3EduHTMLMode":              IsWave3EduHTMLMode,
		"IsWave2cHealthTransportTextMode": IsWave2cHealthTransportTextMode,
		"IsWave2cHealthTransportJSONMode": IsWave2cHealthTransportJSONMode,
		"IsWave2dMediaVideoJSONMode":      IsWave2dMediaVideoJSONMode,
		"IsWave2dMediaVideoTextMode":      IsWave2dMediaVideoTextMode,
		"IsWave2dSportsMiscTextMode":      IsWave2dSportsMiscTextMode,
		"IsWave2dSportsMiscHTMLMode":      IsWave2dSportsMiscHTMLMode,
		"IsWave2cHealthTransportHTMLMode": IsWave2cHealthTransportHTMLMode,
		"IsWave2dMediaVideoHTMLMode":      IsWave2dMediaVideoHTMLMode,
		"IsWave3EduJSONMode":              IsWave3EduJSONMode,
	}
	for _, mode := range []string{
		"calendly_booking_json",
		"speakerdeck_oembed_json",
		"peertube_json",
		"fueleconomy_xml",
		"chambermaster_growthzone_html",
		"courseleaf_html",
	} {
		for name, is := range predicates {
			if is(mode) {
				t.Errorf("%s(%q) = true; the mode was removed because no manifest selects it", name, mode)
			}
		}
	}
}

// TestMediumJSONModeStaysReachableThroughXSSI guards the one suspected-dead mode that is live: medium_xssi_json
// (selected by the medium adapter) forwards to the medium_json formatter after stripping the anti-XSSI prefix.
func TestMediumJSONModeStaysReachableThroughXSSI(t *testing.T) {
	raw := `])}while(1);</x>{"success":true,"payload":{"value":{"title":"Synthetic Post","creatorId":"u1","firstPublishedAt":1700000000000,"content":{"subtitle":"A synthetic subtitle"}},"references":{"User":{"u1":{"name":"Example Author"}}}}}`
	doc, ok := FormatWave2dMediaVideoTextDoc("medium_xssi_json", raw, nil, "https://medium.com/p/000000000000")
	if !ok || doc == nil || !strings.Contains(doc.Markdown+doc.Title, "Synthetic Post") {
		t.Fatalf("medium_xssi_json -> medium_json path broke: ok=%v doc=%+v", ok, doc)
	}
}
