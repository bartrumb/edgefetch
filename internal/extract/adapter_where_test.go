package extract

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWhereAdapterURLAndIdentifierTrace(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..")
	// The inventory is generated, not committed, so the Go-symbol enrichment gets it from adapterinv.
	inv := generatedInventory(t)

	// 1. Pure-data URL trace: rubygems.org
	rubyRep, err := WhereAdapter("https://rubygems.org/gems/rails", AdapterWhereOptions{RepoRoot: repoRoot, InventoryJSON: inv})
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
	if !strings.Contains(txt, "Pure Data (YAML DSL v1") || !strings.Contains(txt, "https://rubygems.org/api/v1/gems/rails.json") {
		t.Fatalf("unexpected formatted text:\n%s", txt)
	}

	// 2. Legacy filename != manifest.id check: npmjs.com -> npm-registry -> adapter.yaml or manifests/npm.yaml
	npmRep, err := WhereAdapter("https://www.npmjs.com/package/react", AdapterWhereOptions{RepoRoot: repoRoot, InventoryJSON: inv})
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

	// 3. Go-backed URL trace with INVENTORY.json Go symbol resolution
	congressRep, err := WhereAdapter("https://www.congress.gov/bill/118th-congress/house-bill/50", AdapterWhereOptions{RepoRoot: repoRoot, InventoryJSON: inv})
	if err != nil {
		t.Fatalf("WhereAdapter(congress URL): %v", err)
	}
	if !congressRep.InventorySymbolsLoaded {
		t.Fatal("expected InventorySymbolsLoaded=true when RepoRoot points to repository root")
	}
	if len(congressRep.HTMLCandidateChain) == 0 && congressRep.WinningTwin == nil {
		t.Fatalf("expected congress.gov candidate match, got %#v", congressRep)
	}
	if congressRep.WinningTwin != nil && congressRep.WinningTwin.Tier == "go-backed" {
		if congressRep.WinningTwin.GoSymbol == nil || congressRep.WinningTwin.GoSymbol.StartLine <= 0 {
			t.Fatalf("expected GoSymbol with line numbers on congress winning twin, got %#v", congressRep.WinningTwin)
		}
	}

	// 4. Skipped route reason trace on non-matching path under claimed host
	skipRep, err := WhereAdapter("https://rubygems.org/", AdapterWhereOptions{RepoRoot: repoRoot, InventoryJSON: inv})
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
	modeRep, err := WhereAdapter("congress_gov_json", AdapterWhereOptions{RepoRoot: repoRoot, InventoryJSON: inv})
	if err != nil {
		t.Fatalf("WhereAdapter(congress_gov_json): %v", err)
	}
	if modeRep.QueryKind != "formatter" || len(modeRep.FormatterSymbols) == 0 || len(modeRep.Adapters) == 0 {
		t.Fatalf("unexpected formatter report: %#v", modeRep)
	}
	if !strings.Contains(FormatAdapterWhereText(modeRep), "congress_gov_json") {
		t.Fatalf("expected congress_gov_json in text output:\n%s", FormatAdapterWhereText(modeRep))
	}

	fnRep, err := WhereAdapter("FormatBigCartelJSON", AdapterWhereOptions{RepoRoot: repoRoot, InventoryJSON: inv})
	if err != nil {
		t.Fatalf("WhereAdapter(FormatBigCartelJSON): %v", err)
	}
	if len(fnRep.FormatterSymbols) == 0 || fnRep.FormatterSymbols[0].Mode != "big_cartel_json" {
		t.Fatalf("expected big_cartel_json symbol from Go function lookup, got %#v", fnRep.FormatterSymbols)
	}

	// 6. Unknown identifier returns clean error
	if _, err := WhereAdapter("nonexistent_formatter_xyz_999", AdapterWhereOptions{RepoRoot: repoRoot, InventoryJSON: inv}); err == nil {
		t.Fatal("expected error for unknown formatter/adapter identifier")
	}
}
