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
var dslV2Batch1Adapters = []string{
	"public-records/tyler-energov",
	"public-records/census-foreign-trade",
	"public-records/boarddocs",
	"public-records/junar-tyler-data",
	"public-records/gao-reports",
	"public-records/pacer-case-locator",
	"public-records/osha-establishment",
	"public-records/state-court-portals",
	"public-records/usps-addresses",
	"public-records/state-sos-business",
	"public-records/ustr-301",
	"public-records/american-legal-publishing",
	"public-records/ecode360-general-code",
	"public-records/ferc-nrc-dockets",
	"public-records/opencorporates",
	"public-records/primegov",
	"public-records/agenda-portal-pack",
	"public-records/oversight-gov",
	"public-records/fcc-test-report",
	"public-records/transitland-gtfs",
	"public-records/accela-citizen-access",
	"public-records/eeoc-litigation",
	"public-records/dkan",
	"public-records/ftc-cases",
	"public-records/edx-coursera",
	"public-records/bis-entity-list",
	"public-records/civicclerk",
	"public-records/uspto-ppubs",
	"public-records/laserfiche-weblink",
	"public-records/fcc-id",
	"public-records/edlio-thrillshare",
	"public-records/municipal-cms-pack",
	"public-records/blackboard-wcm",
	"public-records/grants-gov",
	"public-records/nlrb-cases",
	"public-records/national-archives",
	"public-records/dpla",
	"public-records/smithsonian-open-access",
	"public-records/acalog",
	"public-records/uspto-tsdr",
	"public-records/uscode-house",
	"public-records/granicus-govdelivery",
	"public-records/prop65-warnings",
	"public-records/coursedog",
	"public-records/bts-transtats",
	"public-records/fcc-ecfs",
	"public-records/fema-openfema",
	"public-records/eia",
	"public-records/sam-gov",
	"public-records/opengov-portals",
	"public-records/finalsite",
	"public-records/civicplus",
	"public-records/arcgis-hub",
	"public-records/municode",
	"public-records/fpds-sam-contract-awards",
	"public-records/senate-lda",
	"public-records/fcc-uls",
	"public-records/public-bid-portals",
	"public-records/county-assessor",
	"public-records/uspto-patentsview",
	"public-records/census",
	"public-records/schema-course",
	"public-records/supremecourt-gov",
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
