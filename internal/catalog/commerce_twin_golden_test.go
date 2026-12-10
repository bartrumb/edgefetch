package catalog

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// commerceTwinGoldenAdapters are the adapters whose twin routes use a Shopify / WooCommerce commerceMode. Their
// fixtures format through extract's commerce registry (internal/catalog), the path the Go node, the self-hosted Go
// hub and the Worker share since batch 14, and the output is pinned in testdata/commerce_twin_goldens.
//
// These goldens are the canonical output a future `dsl: 2` migration of the routes must reproduce byte for byte.
//
// Regenerate only on purpose: UPDATE_COMMERCE_TWIN_GOLDEN=1 go test ./internal/catalog -run TestCommerceTwinAdapterFixtures
var commerceTwinGoldenAdapters = []string{
	"commerce-social/shopify",
	"commerce-social/woocommerce",
	"commerce-social/used-bikes-shopify",
}

type commerceTwinGoldenCase struct {
	Fixture string                           `json:"fixture"`
	Case    string                           `json:"case"`
	OK      bool                             `json:"ok"`
	Doc     *extract.DeclarativeFormattedDoc `json:"doc,omitempty"`
}

func TestCommerceTwinAdapterFixtures(t *testing.T) {
	type negCase struct {
		Name     string `json:"name"`
		InputURL string `json:"inputUrl"`
		Payload  string `json:"payload"`
	}
	type fixture struct {
		Mode                       string    `json:"mode"`
		InputURL                   string    `json:"inputUrl"`
		ExpectedFetchURL           string    `json:"expectedFetchUrl"`
		MockPayload                string    `json:"mockPayload"`
		ExpectTitleIncludes        string    `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes     []string  `json:"expectMarkdownIncludes"`
		NegativeCases              []negCase `json:"negativeCases"`
		FormatterOnlyNegativeCases []negCase `json:"formatterOnlyNegativeCases"`
	}
	for _, ad := range commerceTwinGoldenAdapters {
		files, _ := filepath.Glob(filepath.Join("..", "extract", "adapters", ad, "fixtures", "*.json"))
		if len(files) == 0 {
			t.Fatalf("%s: no fixtures", ad)
		}
		var got []commerceTwinGoldenCase
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var fx fixture
			if err := json.Unmarshal(raw, &fx); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			if fx.Mode != "twin" {
				continue
			}
			tm, ok := extract.ResolveDeclarativeTwin(fx.InputURL)
			if !ok || tm == nil {
				t.Fatalf("%s: %s does not resolve to a twin", f, fx.InputURL)
			}
			if tm.CommerceMode() != "" {
				t.Fatalf("%s: %s expected pure-data dslV2 twin, got commerceMode %q", f, fx.InputURL, tm.CommerceMode())
			}
			if fx.ExpectedFetchURL != "" && tm.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("%s: FetchURL=%q, want %q", f, tm.FetchURL, fx.ExpectedFetchURL)
			}
			run := func(name, inURL, payload string) commerceTwinGoldenCase {
				c := commerceTwinGoldenCase{Fixture: filepath.ToSlash(filepath.Base(f)), Case: name}
				if tmc, okc := extract.ResolveDeclarativeTwin(inURL); okc {
					c.Doc, c.OK = tmc.Format(payload)
				}
				if !c.OK {
					c.Doc = nil
				}
				got = append(got, c)
				return c
			}
			pos := run("positive", fx.InputURL, fx.MockPayload)
			if !pos.OK {
				t.Fatalf("%s: positive fixture must format", f)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(pos.Doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s: title %q missing %q", f, pos.Doc.Title, fx.ExpectTitleIncludes)
			}
			for _, sub := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(pos.Doc.Markdown, sub) {
					t.Fatalf("%s: markdown missing %q\n%s", f, sub, pos.Doc.Markdown)
				}
			}
			for _, nc := range append(append([]negCase(nil), fx.NegativeCases...), fx.FormatterOnlyNegativeCases...) {
				u := nc.InputURL
				if u == "" {
					u = fx.InputURL
				}
				if c := run("negative:"+nc.Name, u, nc.Payload); c.OK {
					t.Fatalf("%s: negative case %q formatted", f, nc.Name)
				}
			}
		}
		gotJSON, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		gotJSON = append(gotJSON, '\n')
		golden := filepath.Join("testdata", "commerce_twin_goldens", filepath.Base(ad)+".golden.json")
		if os.Getenv("UPDATE_COMMERCE_TWIN_GOLDEN") != "" {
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
			t.Errorf("%s: commerce twin output differs from golden %s", ad, golden)
		}
	}
}
