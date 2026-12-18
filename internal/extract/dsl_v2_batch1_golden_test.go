package extract

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDSLV2Batch1TwinRejects pins payloads that a migrated twin must refuse to
// render, but that look like live content to the hub's raw-payload classifier
// (a records array with rows that lack names or IDs, an error code inside a
// 200 envelope, and so on). Fixture negativeCases also have to classify as
// non-active pages (hub ADAPTER-2), so these live here instead. Every case was
// pinned as {"ok": false} from the legacy Go formatter before migration.
func TestDSLV2Batch1TwinRejects(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "twin_rejects.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Adapter           string `json:"adapter"`
		Fixture           string `json:"fixture"`
		Name              string `json:"name"`
		InputURL          string `json:"inputUrl"`
		Payload           string `json:"payload"`
		AllowPageKeyTwins *bool  `json:"allowPageKeyTwins"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("twin_rejects.json has no cases")
	}
	for _, c := range cases {
		id := c.Adapter + "/" + c.Fixture + ":" + c.Name
		tm, ok := ResolveDeclarativeTwinWithOptions(c.InputURL, DeclarativeResolveOptions{AllowPageKeyTwins: c.AllowPageKeyTwins})
		if !ok {
			t.Errorf("%s: %s resolves no twin", id, c.InputURL)
			continue
		}
		if tm.AdapterID != c.Adapter {
			t.Errorf("%s: resolved adapter %q", id, tm.AdapterID)
		}
		if tm.route.DSLV2 == nil {
			t.Errorf("%s: route is not dsl: 2", id)
		}
		if doc, ok := tm.Format(c.Payload); ok {
			t.Errorf("%s: twin rendered a payload it must reject: %+v", id, doc)
		}
	}
}
