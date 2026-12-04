package extract

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dslV2MigrationGoldenAdapters lists adapters whose Go formatters were migrated to `dsl: 2` by a
// PRIMITIVES-RFC primitive PR. Each golden file was captured from the legacy Go formatter on the
// adapter's recorded fixtures BEFORE the switch, so this test proves the DSL output is byte-identical.
//
// Regenerate only on purpose: UPDATE_DSLV2_MIGRATION_GOLDEN=1 go test ./internal/extract -run TestDSLV2MigrationGolden
var dslV2MigrationGoldenAdapters = []string{
	// P3 ConditionSpec everywhere (variant when.condition lenEq, guard.rejectWhen lenGte / any-contains, step matches)
	"research-health/nsf-awards",
	"developer/confluence-public",
	"developer/ansible-puppet-forge",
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
	// P5 path extensions (`[-1]` latest reading, `[*]` fan-out, `*` dynamic-key unwrap)
	"research-health/usgs-water",
	"commerce-social/steam-store",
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

// TestDSLV2NSFAwardsFormatterOnlyRejects covers legacy rejections whose payloads still look like live
// data, so they cannot be fixture negativeCases (the hub harness also requires every 2xx negative to be
// non-active for the content classifier):
//   - any serviceNotification rejects even when awards are present (guard.rejectWhen lenGte);
//   - awards without a title are skipped, so a list of only untitled awards rejects (failIfEmptyRows).
func TestDSLV2NSFAwardsFormatterOnlyRejects(t *testing.T) {
	const u = "https://api.nsf.gov/services/v1/awards.json?keyword=synthetic"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no nsf-awards twin for %s", u)
	}
	award := `{"id":"2400101","title":"Synthetic Award","awardeeName":"Example University"}`
	if _, ok := tm.Format(`{"response":{"award":[` + award + `]}}`); !ok {
		t.Fatal("control: a plain award list must format")
	}
	for _, body := range []string{
		`{"response":{"serviceNotification":[{"notificationType":"ERROR"}],"award":[` + award + `]}}`,
		`{"response":{"serviceNotification":[{"notificationType":"ERROR"}],"award":[` + award + `,` + award + `]}}`,
		`{"response":{"award":[{"id":"2400103","agency":"NSF","title":"","awardeeName":"Skipped University"}]}}`,
		`{"response":{"award":[{"id":"2400103","title":""},{"id":"","title":"No Id"}]}}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2ConfluencePublicFormatterOnlyRejects covers confluence-public rejections that still carry page
// data, so they cannot be hub fixture negativeCases: an error message beside a page, a trashed/deleted
// status (guard.rejectWhen), and a missing title or blank body (guard.requireVars). It also pins
// collectLinks: only https, deduplicated body links reach doc.Links.
func TestDSLV2ConfluencePublicFormatterOnlyRejects(t *testing.T) {
	const u = "https://ecosystem.atlassian.net/wiki/api/v2/pages/424242"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no confluence-public twin for %s", u)
	}
	page := func(extra string) string {
		return `{"id":"1","title":"Synthetic Page"` + extra + `,"body":{"view":{"value":"<p>Body <a href=\"https://docs.example.com/a\">a</a> <a href=\"http://x.example.com/\">b</a> <a href=\"https://docs.example.com/a\">c</a></p>"}}}`
	}
	doc, ok := tm.Format(page(""))
	if !ok {
		t.Fatal("control: a plain page must format")
	}
	if len(doc.Links) != 1 || doc.Links[0] != "https://docs.example.com/a" {
		t.Errorf("collectLinks: got %q, want one https link", doc.Links)
	}
	for _, body := range []string{
		page(`,"message":"NotFoundException: page"`),
		page(`,"message":"Forbidden"`),
		page(`,"message":"You cannot access Confluence content"`),
		page(`,"status":"TRASHED"`),
		page(`,"status":"deleted"`),
		`{"id":"1","title":"","body":{"view":{"value":"<p>Body</p>"}}}`,
		`{"id":"1","title":"Synthetic Page","body":{"view":{"value":"   "}}}`,
		`{"id":"1","title":"Synthetic Page"}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2PuppetForgeConditionRules pins the forgeapi.puppet.com twin's ConditionSpec rules: slug and name must
// be valid package identifiers (`matches`), a hyphen-free title becomes "<owner>-<name>" (`all` of `matches` and
// `truthy`), invalid versions are dropped, and a module with neither a valid slug nor a valid name is rejected.
func TestDSLV2PuppetForgeConditionRules(t *testing.T) {
	const u = "https://forgeapi.puppet.com/v3/modules/examplecorp-synthmod"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no ansible-puppet-forge twin for %s", u)
	}
	for _, tc := range []struct{ body, title, notIn string }{
		{`{"slug":"examplecorp-synthmod","name":"synthmod","owner":{"username":"examplecorp"}}`, "examplecorp-synthmod", ""},
		{`{"slug":"synthmod","name":"synthmod","owner":{"username":"examplecorp"}}`, "examplecorp-synthmod", ""},
		{`{"slug":"synthmod","name":"synthmod"}`, "synthmod", ""},
		{`{"slug":"not valid","name":"tool","current_release":{"version":"1.x"}}`, "tool", "**Version**"},
		{`{"name":"tool","supported":"yes"}`, "tool", "**Supported**"},
	} {
		doc, ok := tm.Format(tc.body)
		if !ok {
			t.Errorf("must format %s", tc.body)
			continue
		}
		if doc.Title != tc.title {
			t.Errorf("title %q, want %q for %s", doc.Title, tc.title, tc.body)
		}
		if tc.notIn != "" && strings.Contains(doc.Markdown, tc.notIn) {
			t.Errorf("markdown must not contain %q for %s", tc.notIn, tc.body)
		}
	}
	for _, body := range []string{
		`{"slug":"bad slug","name":"bad name","owner":{"username":"examplecorp"}}`,
		`{"owner":{"username":"examplecorp"}}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}
