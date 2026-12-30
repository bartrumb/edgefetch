package adaptercompile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyUsesValidatedPerStageWithDidYouMean(t *testing.T) {
	// Unknown twin formatter close to a real twin formatter suggests didYouMean.
	mTwin := sample()
	set(mTwin, "dslV2", nil)
	set(mTwin, "dsl", nil)
	set(mTwin, "uses", "legacy/sec_xbrl_frames_jso")
	if _, err := Compile(repo, repo, Input{Adapters: []File{file(mTwin)}, ValidateOnly: true}); err == nil ||
		!strings.Contains(err.Error(), "names no Go formatter") ||
		!strings.Contains(err.Error(), `did you mean "sec_xbrl_frames_json"?`) {
		t.Fatalf("expected didYouMean for misspelled twin formatter, got: %v", err)
	}

	// Valid twin formatter rejected on an htmlRoute.
	mHTML := sample()
	set(mHTML, "htmlRoutes", []any{kv{
		"match": kv{"pathPrefix": "/items/"},
		"uses":  "legacy/sec_xbrl_frames_json",
	}})
	if _, err := Compile(repo, repo, Input{Adapters: []File{file(mHTML)}, ValidateOnly: true}); err == nil ||
		!strings.Contains(err.Error(), "legacy html") {
		t.Fatalf("expected twin formatter rejected on htmlRoute, got: %v", err)
	}
}

func TestSchemaSharedUsesPageRouteDslV2AndProviderChecks(t *testing.T) {
	// Schema accepts shared/... in uses:.
	schema := currentSchema(t)
	mShared := sample()
	set(mShared, "dslV2", nil)
	set(mShared, "dsl", nil)
	set(mShared, "uses", "shared/demo-fmt")
	set(mShared, "justification", "Shared formatter test.")
	if errs := schema.errors(schema.root, any(mShared), ""); len(errs) > 0 {
		t.Fatalf("expected schema to accept uses: shared/demo-fmt, got: %v", errs)
	}

	// htmlRoute rejects mode != "dsl_v2" paired with dslV2.
	mBadPage := sample()
	set(mBadPage, "htmlRoutes", samplePage(kv{
		"mode":  "dom",
		"dslV2": kv{"source": kv{"kind": "html"}, "emit": kv{"titleTemplate": "T"}},
	}))
	if got := check(file(mBadPage)); !strings.Contains(got, `dslV2 is only allowed when mode is "dsl_v2"`) {
		t.Fatalf("expected mode=dom + dslV2 rejected, got: %q", got)
	}

	// Provider rejects binding: true + rest: true on the same param.
	prov := kv{
		"id": "sample", "name": "Sample", "secret": "SAMPLE_API_KEY", "auth": kv{"header": "x-api-key"},
		"request": kv{
			"method": "POST", "url": "https://api.example.com/search", "timeoutMs": 5000, "minGapMs": 0,
			"binding": "AI.search",
			"params":  []any{kv{"name": "q", "value": "{query}", "binding": true, "rest": true}},
		},
		"response":     kv{"lists": []any{kv{"path": "results", "url": "url"}}},
		"cost":         kv{"usdPerRequest": 0.001, "basis": "Price list"},
		"capabilities": kv{"domainFilter": "none", "timeRange": false, "freshness": "low"},
	}
	raw, err := json.Marshal(prov)
	if err != nil {
		t.Fatal(err)
	}
	p := &problems{file: File{Label: "sample.yaml", Manifest: raw}}
	p.checkProvider()
	if got := strings.Join(p.lines(), "\n"); !strings.Contains(got, "cannot set both binding and rest") {
		t.Fatalf("expected binding+rest rejection, got: %q", got)
	}

	// Widened placeholderPattern detects placeholders containing digits, underscores, or hyphens.
	set(prov, "request.params", []any{kv{"name": "q", "value": "{var.api_v2-host}"}})
	raw, _ = json.Marshal(prov)
	p = &problems{file: File{Label: "sample.yaml", Manifest: raw}}
	p.checkProvider()
	if got := strings.Join(p.lines(), "\n"); !strings.Contains(got, `{var.api_v2-host} names an undeclared var`) {
		t.Fatalf("expected widened placeholderPattern to flag undeclared var api_v2-host, got: %q", got)
	}

	// All compiled repository search providers validate cleanly.
	compiledRaw, err := os.ReadFile(filepath.Join(repo, "internal/websearch/providers/compiled.json"))
	if err != nil {
		t.Fatal(err)
	}
	var compiled struct {
		Providers []json.RawMessage `json:"providers"`
	}
	if err := json.Unmarshal(compiledRaw, &compiled); err != nil {
		t.Fatal(err)
	}
	if len(compiled.Providers) < 6 {
		t.Fatalf("expected at least 6 providers in compiled.json, got %d", len(compiled.Providers))
	}
	for _, pr := range compiled.Providers {
		var meta struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(pr, &meta)
		pp := &problems{file: File{Label: meta.ID + ".yaml", Manifest: rawJSON(pr)}}
		pp.checkProvider()
		if len(pp.lines()) > 0 {
			t.Errorf("provider %s failed validation: %s", meta.ID, strings.Join(pp.lines(), "\n"))
		}
	}
}
