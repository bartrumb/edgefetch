package extract

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dslV2Batch1Adapters lists the public-records adapters whose Go formatters were migrated to `dsl: 2` in
// bulk migration batch 1, using only DSL v2 ops that already existed. Each golden was captured from the
// legacy Go formatter on the adapter's recorded fixtures BEFORE the switch, so this test proves the DSL
// output is byte-identical (positive and negative fixture cases alike).
//
// Regenerate only on purpose, and only for an adapter still on its legacy Go formatter:
//
//	UPDATE_DSLV2_BATCH1_GOLDEN=1 DSLV2_BATCH1_ONLY=<adapter-id>[,<adapter-id>] go test ./internal/extract -run TestDSLV2Batch1MigrationGolden
//
// uspto-tsdr, national-archives, dpla, smithsonian-open-access and uspto-patentsview moved to dslV2MigrationGoldenAdapters (DSL v2
// batch 3): their remaining legacy routes gained fixtures, and those goldens hold every case these did.
// fpds-sam-contract-awards, grants-gov, opencorporates, sam-gov and state-sos-business moved there in DSL v2 batch 6 for the same reason.
// civicclerk and primegov moved there in DSL v2 batch 7 for the same reason.
// municode moved there in DSL v2 batch 40 for the same reason.
// fcc-ecfs and fcc-uls moved there in DSL v2 batch 44 for the same reason.
// edx-coursera moved there in DSL v2 batch 45 for the same reason.
var dslV2Batch1Adapters = []string{
	"public-records/transitland-gtfs",
	"public-records/usps-addresses",
}

type dslV2Batch1GoldenCase struct {
	Fixture string                   `json:"fixture"`
	Case    string                   `json:"case"`
	OK      bool                     `json:"ok"`
	Doc     *DeclarativeFormattedDoc `json:"doc,omitempty"`
}

func runDSLV2Batch1FixtureCases(t *testing.T, adapterDir string) []dslV2Batch1GoldenCase {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("adapters", adapterDir, "fixtures", "*.json"))
	if len(files) == 0 {
		t.Fatalf("%s: no fixtures", adapterDir)
	}
	type negCase struct {
		Name     string `json:"name"`
		InputURL string `json:"inputUrl"`
		Payload  string `json:"payload"`
	}
	type fixture struct {
		Mode              string    `json:"mode"`
		AllowPageKeyTwins *bool     `json:"allowPageKeyTwins"`
		InputURL          string    `json:"inputUrl"`
		MockPayload       string    `json:"mockPayload"`
		NegativeCases     []negCase `json:"negativeCases"`
	}
	var out []dslV2Batch1GoldenCase
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx fixture
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		run := func(name, inURL, payload string) {
			c := dslV2Batch1GoldenCase{Fixture: filepath.ToSlash(filepath.Base(f)), Case: name}
			if fx.Mode == "twin" {
				tm, ok := ResolveDeclarativeTwinWithOptions(inURL, DeclarativeResolveOptions{AllowPageKeyTwins: fx.AllowPageKeyTwins})
				if ok {
					c.Doc, c.OK = tm.Format(payload)
				}
			} else {
				res, ok := ApplyDeclarativeHTMLExtractor(payload, inURL, "", nil)
				if ok && res != nil {
					c.OK = true
					c.Doc = &DeclarativeFormattedDoc{
						Title: res.Title, Description: res.Description, Author: res.Author, PublishedTime: res.PublishedTime,
						Markdown: res.Markdown, Links: res.Links, Records: res.Records, Total: res.Total,
						Returned: res.Returned, Truncated: res.Truncated, NextCursor: res.NextCursor,
					}
				}
			}
			if !c.OK {
				c.Doc = nil
			}
			out = append(out, c)
		}
		run("positive", fx.InputURL, fx.MockPayload)
		for _, nc := range fx.NegativeCases {
			u := nc.InputURL
			if u == "" {
				u = fx.InputURL
			}
			run("negative:"+nc.Name, u, nc.Payload)
		}
	}
	return out
}

func TestDSLV2Batch1MigrationGolden(t *testing.T) {
	only := map[string]bool{}
	for _, id := range strings.Split(os.Getenv("DSLV2_BATCH1_ONLY"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			only[id] = true
		}
	}
	if os.Getenv("UPDATE_DSLV2_BATCH1_GOLDEN") != "" && len(only) == 0 {
		t.Fatal("UPDATE_DSLV2_BATCH1_GOLDEN requires DSLV2_BATCH1_ONLY so migrated adapters' legacy goldens are never overwritten")
	}
	for _, ad := range dslV2Batch1Adapters {
		if len(only) > 0 && !only[filepath.Base(ad)] {
			continue
		}
		got := runDSLV2Batch1FixtureCases(t, ad)
		gotJSON, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		gotJSON = append(gotJSON, '\n')
		golden := filepath.Join("testdata", "dslv2_batch1", filepath.Base(ad)+".golden.json")
		if os.Getenv("UPDATE_DSLV2_BATCH1_GOLDEN") != "" {
			if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(golden, gotJSON, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%s: missing golden %s: %v", ad, golden, err)
		}
		if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), gotJSON) {
			if dir := os.Getenv("DSLV2_BATCH1_GOT_DIR"); dir != "" {
				_ = os.WriteFile(filepath.Join(dir, filepath.Base(ad)+".got.json"), gotJSON, 0o644)
			}
			t.Errorf("%s: output differs from legacy Go golden %s (set DSLV2_BATCH1_GOT_DIR to dump)", ad, golden)
		}
		if !got[0].OK {
			t.Errorf("%s: positive fixture must succeed", ad)
		}
	}
}

// TestDSLV2Batch1TwinRejects pins payloads that a migrated twin must refuse to
// render, but that look like live content to the hub's raw-payload classifier
// (a records array with rows that lack names or IDs, an error code inside a
// 200 envelope, and so on). Fixture negativeCases also have to classify as
// non-active pages (hub ADAPTER-2), so these live here instead. Every case was
// pinned as {"ok": false} from the legacy Go formatter before migration.
func TestDSLV2Batch1TwinRejects(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "dslv2_batch1", "twin_rejects.json"))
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
