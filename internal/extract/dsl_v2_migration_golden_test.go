package extract

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// dslV2MigrationGoldenAdapters lists adapters whose Go formatters were migrated to `dsl: 2` by a
// PRIMITIVES-RFC primitive PR. Each golden file was captured from the legacy Go formatter on the
// adapter's recorded fixtures BEFORE the switch, so this test proves the DSL output is byte-identical.
//
// Regenerate only on purpose: UPDATE_DSLV2_MIGRATION_GOLDEN=1 go test ./internal/extract -run TestDSLV2MigrationGolden
var dslV2MigrationGoldenAdapters = []string{
	// P6 collection sources (`arrayPaths`, root rows, `unnest`)
	"commerce-social/yext-locator",
	"public-records/opengov-portals",
	"public-records/coursedog",
	// P1 typed record fields (recordTypes)
	"commerce-social/musicbrainz-coverart",
	"commerce-social/podcasts-apple-lookup",
	"developer/bgp-asn",
	// P4 per-element mapping (`each`)
	"public-records/cpsc-ebike-incidents",
	"developer/sourceforge-launchpad",
	// P10 shared defaults across variants (one store-locator row shape, several envelopes)
	"commerce-social/stockist",
	"commerce-social/storemapper",
	"commerce-social/storerocket",
}

type dslV2MigrationGoldenCase struct {
	Fixture string                   `json:"fixture"`
	Case    string                   `json:"case"`
	OK      bool                     `json:"ok"`
	Doc     *DeclarativeFormattedDoc `json:"doc,omitempty"`
}

func runDSLV2MigrationFixtureCases(t *testing.T, adapterDir string) []dslV2MigrationGoldenCase {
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
	var out []dslV2MigrationGoldenCase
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
			c := dslV2MigrationGoldenCase{Fixture: filepath.ToSlash(filepath.Base(f)), Case: name}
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

func TestDSLV2MigrationGolden(t *testing.T) {
	for _, ad := range dslV2MigrationGoldenAdapters {
		got := runDSLV2MigrationFixtureCases(t, ad)
		gotJSON, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		gotJSON = append(gotJSON, '\n')
		golden := filepath.Join("testdata", "dslv2_migrations", filepath.Base(ad)+".golden.json")
		if os.Getenv("UPDATE_DSLV2_MIGRATION_GOLDEN") != "" {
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
			if dir := os.Getenv("DSLV2_GOLDEN_GOT_DIR"); dir != "" {
				_ = os.WriteFile(filepath.Join(dir, filepath.Base(ad)+".got.json"), gotJSON, 0o644)
			}
			t.Errorf("%s: output differs from legacy Go golden %s (set DSLV2_GOLDEN_GOT_DIR to dump)", ad, golden)
		}
		if !got[0].OK {
			t.Errorf("%s: positive fixture must succeed", ad)
		}
	}
}

// TestDSLV2YextLocatorFormatterOnlyRejects covers yext-locator rejections whose 2xx payloads the hub content
// classifier treats as active, so they cannot be fixture negativeCases: Answers modules whose results carry no
// `data` rows, and empty or missing module and entity lists.
func TestDSLV2YextLocatorFormatterOnlyRejects(t *testing.T) {
	const u = "https://liveapi.yext.com/v2/accounts/me/answers/query"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no yext-locator twin for %s", u)
	}
	if _, ok := tm.Format(`{"response":{"modules":[{"results":[{"data":{"id":"e1","name":"Sample Clinic"}}]}]}}`); !ok {
		t.Fatal("control: a module with one data row must format")
	}
	for _, body := range []string{
		`{"response":{"modules":[{"results":[{"highlightedFields":{}}]}]}}`,
		`{"response":{"modules":[]}}`,
		`{"response":{"entities":[]}}`,
		`{"response":{}}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2OpenGovFormatterOnlyRejects covers opengov-portals JSON rejections whose 2xx payloads cannot be fixture
// negativeCases: empty envelopes, rows without a title or name, and error envelopes. A lone root object is only a
// row when no envelope array matched and it carries a title or name.
func TestDSLV2OpenGovFormatterOnlyRejects(t *testing.T) {
	const u = "https://exampleville.opengov.com/api/v1/reports"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no opengov-portals twin for %s", u)
	}
	if doc, ok := tm.Format(`{"reports":[{"id":"r1","name":"Sample Budget"}]}`); !ok || doc.Title != "OpenGov Transparency (exampleville.opengov.com)" {
		t.Fatalf("control: a named report must format, got ok=%v", ok)
	}
	for _, body := range []string{
		`{"data":[]}`,
		`{"data":[{"id":"r1","description":"no title or name"}]}`,
		`{"status":"error","message":"Report not found"}`,
		`{"error":"not found"}`,
		`{"id":"r1"}`,
		`[]`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2CoursedogFormatterOnlyRejects covers coursedog JSON rejections whose 2xx payloads the hub content
// classifier treats as active, so they cannot be fixture negativeCases: an in-body `statusCode >= 400` that still
// carries course rows, plus `error` envelopes and payloads without any course code or name.
func TestDSLV2CoursedogFormatterOnlyRejects(t *testing.T) {
	const u = "https://app.coursedog.com/api/v1/cm/demo/courses/search"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no coursedog twin for %s", u)
	}
	if doc, ok := tm.Format(`{"items":[{"code":"SYN-101","name":"Synthetic Foundations"}]}`); !ok || doc.Title != "SYN-101 — Synthetic Foundations" {
		t.Fatalf("control: one course must format with a code — name title, got ok=%v", ok)
	}
	for _, body := range []string{
		`{"statusCode":500,"data":[{"code":"SYN-101","name":"Synthetic Foundations"}]}`,
		`{"statusCode":404,"message":"Not Found"}`,
		`{"error":"Unauthorized","data":[{"code":"SYN-101"}]}`,
		`{"data":[{"description":"no code or name"}]}`,
		`{"results":[{"description":"No code and no name: skipped by both formatters."}]}`,
		`{"meta":{"page":1}}`,
		`[]`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}
