package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGoEntrySpanResolverLocatesEveryInventoryEntryPoint checks that every Go entry point listed in the committed
// docs/adapters/INVENTORY.json (which carries no line spans) resolves to a span whose first line declares it.
func TestGoEntrySpanResolverLocatesEveryInventoryEntryPoint(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(repoRoot, "docs", "adapters", "INVENTORY.json"))
	if err != nil {
		t.Fatalf("ReadFile(INVENTORY.json): %v", err)
	}
	var inv struct {
		EntryPoints []struct {
			ID       string `json:"id"`
			Function string `json:"function"`
			File     string `json:"file"`
		} `json:"entryPoints"`
	}
	if err := json.Unmarshal(raw, &inv); err != nil {
		t.Fatalf("Unmarshal(INVENTORY.json): %v", err)
	}
	if len(inv.EntryPoints) < 100 {
		t.Fatalf("expected the inventory to list Go entry points, got %d", len(inv.EntryPoints))
	}
	r := newGoEntrySpanResolver(repoRoot)
	for _, ep := range inv.EntryPoints {
		start, end := r.resolve(ep.File, ep.Function)
		if start <= 0 || end < start {
			t.Errorf("%s: no span for %s in %s (got %d-%d)", ep.ID, ep.Function, ep.File, start, end)
			continue
		}
		first := r.lines[ep.File][start-1]
		name := ep.Function
		if m := inlineCaseEntryRe.FindStringSubmatch(name); m != nil {
			if !strings.Contains(first, `"`+m[2]+`"`) {
				t.Errorf("%s: span %d-%d starts at %q, not at the %q case", ep.ID, start, end, first, m[2])
			}
			continue
		}
		if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
			name = name[dot+1:]
		}
		if !strings.HasPrefix(first, "func ") || !strings.Contains(first, name) {
			t.Errorf("%s: span %d-%d starts at %q, not at func %s", ep.ID, start, end, first, name)
		}
		if r.lines[ep.File][end-1] != "}" {
			t.Errorf("%s: span %d-%d does not end at the closing brace", ep.ID, start, end)
		}
	}
}

func TestGoEntrySpanResolverWithoutRepoRoot(t *testing.T) {
	if s, e := newGoEntrySpanResolver("").resolve("internal/extract/declarative.go", "formatCommerceTwinGo"); s != 0 || e != 0 {
		t.Fatalf("expected no span without a repo root, got %d-%d", s, e)
	}
}
