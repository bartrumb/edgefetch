package extract

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWhereAdapterURLAndIdentifierTrace(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..")

	// 1. Pure-data URL trace: rubygems.org
	rubyRep, err := WhereAdapter("https://rubygems.org/gems/rails", AdapterWhereOptions{RepoRoot: repoRoot})
	if err != nil {
		t.Fatalf("WhereAdapter(rubygems URL): %v", err)
	}
	if rubyRep.QueryKind != "url" || rubyRep.WinningTwin == nil {
		t.Fatalf("expected winning twin for rubygems URL, got %#v", rubyRep)
	}
	if rubyRep.WinningTwin.AdapterID != "rubygems" || rubyRep.WinningTwin.Tier != "pure-data" {
		t.Fatalf("unexpected winning twin metadata: %#v", rubyRep.WinningTwin)
	}
	if rubyRep.WinningTwin.FetchURL != "https://rubygems.org/api/v1/gems/rails.json" {
		t.Fatalf("unexpected FetchURL: %q", rubyRep.WinningTwin.FetchURL)
	}
	wantRubyPath := "internal/extract/" + filepath.ToSlash(resolveManifestPath("rubygems"))
	if rubyRep.WinningTwin.ManifestPath != wantRubyPath {
		t.Fatalf("unexpected ManifestPath: got %q, want %q", rubyRep.WinningTwin.ManifestPath, wantRubyPath)
	}
	txt := FormatAdapterWhereText(rubyRep)
	if !strings.Contains(txt, "Pure Data (YAML DSL v2") || !strings.Contains(txt, "https://rubygems.org/api/v1/gems/rails.json") {
		t.Fatalf("unexpected formatted text:\n%s", txt)
	}

	// 1b. Pure-data YAML DSL v1 URL trace: api.nhtsa.gov
	nhtsaRep, err := WhereAdapter("https://api.nhtsa.gov/recalls/recallsByVehicle?make=honda&model=accord&modelYear=2020", AdapterWhereOptions{RepoRoot: repoRoot})
	if err != nil {
		t.Fatalf("WhereAdapter(nhtsa URL): %v", err)
	}
	nhtsaTxt := FormatAdapterWhereText(nhtsaRep)
	if !strings.Contains(nhtsaTxt, "Pure Data (YAML DSL v1") {
		t.Fatalf("expected DSL v1 tier formatting for nhtsa-vpic-recalls:\n%s", nhtsaTxt)
	}

	// 2. Legacy filename != manifest.id check: npmjs.com -> npm-registry -> adapter.yaml or manifests/npm.yaml
	npmRep, err := WhereAdapter("https://www.npmjs.com/package/react", AdapterWhereOptions{RepoRoot: repoRoot})
	if err != nil {
		t.Fatalf("WhereAdapter(npmjs URL): %v", err)
	}
	if npmRep.WinningTwin == nil || npmRep.WinningTwin.AdapterID != "npm-registry" {
		t.Fatalf("expected npm-registry winning twin, got %#v", npmRep.WinningTwin)
	}
	wantNpmPath := "internal/extract/" + filepath.ToSlash(resolveManifestPath("npm-registry"))
	if npmRep.WinningTwin.ManifestPath != wantNpmPath {
		t.Fatalf("expected ManifestPath=%s, got %q", wantNpmPath, npmRep.WinningTwin.ManifestPath)
	}

	// 3. A route that Go code formats names the function and where it is.
	secRep, err := WhereAdapter("https://data.sec.gov/api/xbrl/frames/us-gaap/Revenues/USD/CY2023Q1.json", AdapterWhereOptions{RepoRoot: repoRoot})
	if err != nil {
		t.Fatal(err)
	}
	win := secRep.WinningTwin
	if win == nil || win.Tier != "go-backed" || win.GoSymbol == nil || win.GoSymbol.Function != "formatSECXBRL" ||
		!strings.HasPrefix(win.GoSymbol.Location, "internal/extract/finance.go:") {
		t.Fatalf("unexpected winning twin: %+v", win)
	}

	// 4. Skipped route reason trace on non-matching path under claimed host
	skipRep, err := WhereAdapter("https://rubygems.org/", AdapterWhereOptions{RepoRoot: repoRoot})
	if err != nil {
		t.Fatalf("WhereAdapter(rubygems root): %v", err)
	}
	if skipRep.WinningTwin != nil {
		t.Fatalf("expected no winning twin on rubygems root, got %#v", skipRep.WinningTwin)
	}
	if len(skipRep.RouteTrace) == 0 || !strings.HasPrefix(skipRep.RouteTrace[0].Reason, "skipped:") {
		t.Fatalf("expected skipped route diagnostic on rubygems root, got %#v", skipRep.RouteTrace)
	}

	// 5. Identifier lookup by mode name and Go function name
	modeRep, err := WhereAdapter("sec_xbrl_frames_json", AdapterWhereOptions{RepoRoot: repoRoot})
	if err != nil {
		t.Fatalf("WhereAdapter(sec_xbrl_frames_json): %v", err)
	}
	if modeRep.QueryKind != "formatter" || len(modeRep.FormatterSymbols) == 0 || len(modeRep.Adapters) == 0 {
		t.Fatalf("unexpected formatter report: %#v", modeRep)
	}
	if !strings.Contains(FormatAdapterWhereText(modeRep), "sec_xbrl_frames_json") {
		t.Fatalf("expected sec_xbrl_frames_json in text output:\n%s", FormatAdapterWhereText(modeRep))
	}

	fnRep, err := WhereAdapter("formatSECXBRL", AdapterWhereOptions{RepoRoot: repoRoot})
	if err != nil {
		t.Fatalf("WhereAdapter(formatSECXBRL): %v", err)
	}
	if len(fnRep.Adapters) == 0 || len(fnRep.FormatterSymbols) == 0 || fnRep.FormatterSymbols[0].Name != "sec_xbrl_frames_json" {
		t.Fatalf("expected sec_xbrl_frames_json symbol from Go function lookup, got %#v", fnRep.FormatterSymbols)
	}

	// 6. Unknown identifier returns clean error
	if _, err := WhereAdapter("nonexistent_formatter_xyz_999", AdapterWhereOptions{RepoRoot: repoRoot}); err == nil {
		t.Fatal("expected error for unknown formatter/adapter identifier")
	}
}

func TestWhereAdapterNamesTheAdapterOfAURL(t *testing.T) {
	t.Parallel()
	for url, want := range map[string]string{
		"https://rubygems.org/gems/rails":                                                         "developer/rubygems",
		"https://crates.io/crates/serde":                                                          "developer/crates-io",
		"https://www.npmjs.com/package/@cfworker/json-schema":                                     "developer/npm-registry",
		"https://huggingface.co/Qwen/Qwen2.5-Coder-32B-Instruct":                                  "genai/huggingface",
		"https://openrouter.ai/anthropic/claude-sonnet-5.5":                                       "genai/openrouter",
		"https://replicate.com/meta/meta-llama-3-8b-instruct":                                     "genai/model-hub-pack",
		"https://posthog.bamboohr.com/careers":                                                    "jobs/bamboohr-breezy-recruitee",
		"https://jobs.smartrecruiters.com/Canva/6000000001554828-enterprise-security-manager-":    "jobs/enterprise-ats",
		"https://data.usajobs.gov/api/search?Keyword=software":                                    "jobs/usajobs",
		"https://apps.bea.gov/api/data?method=GetDataSetList&ResultFormat=JSON":                   "finance/bea",
		"https://www.consumerfinance.gov/data-research/consumer-complaints/search/detail/3204968": "finance/cfpb-complaints",
		"https://polymarket.com/event/fed-decision-in-december":                                   "finance/polymarket",
		"https://www.federalregister.gov/documents/2024/05/07/2024-09171/non-compete-clause-rule": "public-records/federal-register",
		"https://www.saferproducts.gov/RestWebServices/Recall?format=json&RecallNumber=24123":     "public-records/cpsc-recalls",
		"https://bikeindex.org/api/v3/search?page=1&per_page=5":                                   "public-records/bike-index",
		"https://arxiv.org/abs/1706.03762":                                                        "research-health/arxiv",
		"https://api.ror.org/v2/organizations/03yrm5c26":                                          "research-health/ror",
		"https://api.biorxiv.org/details/biorxiv/10.1101/2020.09.02.278911/na/json":               "research-health/biorxiv-medrxiv",
		"https://news.ycombinator.com/item?id=41000000":                                           "commerce-social/hackernews",
		"https://apnews.com/hub/us-news":                                                          "commerce-social/ap-news",
	} {
		rep, err := WhereAdapter(url, AdapterWhereOptions{})
		if err != nil {
			t.Fatal(err)
		}
		winner := rep.WinningTwin
		for i := range rep.HTMLCandidateChain {
			h := &rep.HTMLCandidateChain[i]
			if winner == nil && h.Matched && slices.ContainsFunc(rep.HostCandidates, func(c WhereHostCandidate) bool { return c.AdapterID == h.AdapterID }) {
				winner = h
			}
		}
		if winner == nil || winner.Category+"/"+winner.AdapterID != want || winner.RouteID == "" {
			t.Errorf("%s: got %+v, want %s", url, winner, want)
		} else if !strings.Contains(FormatAdapterWhereText(rep), winner.AdapterID) {
			t.Errorf("%s: the text does not name %s", url, winner.AdapterID)
		}
	}

	rep, err := WhereAdapter("https://unclaimed-domain.example.org/unknown", AdapterWhereOptions{})
	if err != nil || len(rep.HostCandidates) != 0 || rep.WinningTwin != nil {
		t.Fatalf("a site without an adapter: %+v, %v", rep, err)
	}
}
