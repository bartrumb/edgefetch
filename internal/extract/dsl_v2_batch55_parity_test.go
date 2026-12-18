package extract

import "testing"

// TestDSLV2Batch55Parity compares the Bosch eBike help spec with the old Go on every HTML fixture and on changed copies of
// them.
func TestDSLV2Batch55Parity(t *testing.T) {
	b51RunAll(t, []b51Case{
		{mode: "bosch_help_html", adapter: "bosch-ebike-help", allow: b54Allow(""), frozen: b55Frozen},
	}, 40)
}
