package extract

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

var legacyManifestStemToID = map[string]string{
	"bluesky":          "bluesky-thread",
	"discourse":        "discourse-topic",
	"greenhouse-lever": "greenhouse-lever-boards",
	"mastodon":         "mastodon-status",
	"npm":              "npm-registry",
	"pypi":             "pypi-project",
	"reddit":           "reddit-thread",
	"stackexchange":    "stackexchange-qa",
}

var canonicalIDToLegacyStem = map[string]string{
	"bluesky-thread":          "bluesky",
	"discourse-topic":         "discourse",
	"greenhouse-lever-boards": "greenhouse-lever",
	"mastodon-status":         "mastodon",
	"npm-registry":            "npm",
	"pypi-project":            "pypi",
	"reddit-thread":           "reddit",
	"stackexchange-qa":        "stackexchange",
}

// resolveManifestPath locates an adapter manifest across the unified
// `internal/extract/adapters/<category>/<id>/adapter.yaml` layout first and
// falls back to `internal/extract/manifests/<slug>.yaml` during Phase 1.5 coexistence.
func resolveManifestPath(slug string) string {
	clean := strings.TrimSpace(slug)
	clean = strings.TrimSuffix(strings.TrimSuffix(clean, ".yaml"), ".yml")

	canonicalID := clean
	if mapped, ok := legacyManifestStemToID[clean]; ok {
		canonicalID = mapped
	}

	idCandidates := []string{canonicalID}
	if canonicalID != clean {
		idCandidates = append(idCandidates, clean)
	}
	for _, candID := range idCandidates {
		if matches, err := filepath.Glob(filepath.Join("adapters", "*", candID, "adapter.yaml")); err == nil && len(matches) == 1 {
			if st, sErr := os.Stat(matches[0]); sErr == nil && !st.IsDir() {
				return matches[0]
			}
		}
	}

	stemCandidates := []string{clean}
	if legacyStem, ok := canonicalIDToLegacyStem[clean]; ok && legacyStem != clean {
		stemCandidates = append(stemCandidates, legacyStem)
	}
	if canonicalID != clean {
		stemCandidates = append(stemCandidates, canonicalID)
	}
	for _, stem := range stemCandidates {
		cand := filepath.Join("manifests", stem+".yaml")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return filepath.Join("manifests", clean+".yaml")
}

type testManifestFile struct {
	Label string
	Path  string
	Raw   []byte
}

// readAllManifestYAMLsForTest discovers and reads all adapter YAML manifests across both
// `adapters/<category>/<id>/adapter.yaml` and `manifests/*.yaml`.
func readAllManifestYAMLsForTest(t testing.TB) []testManifestFile {
	t.Helper()
	var out []testManifestFile

	if catEntries, err := os.ReadDir("adapters"); err == nil {
		sort.Slice(catEntries, func(i, j int) bool { return catEntries[i].Name() < catEntries[j].Name() })
		for _, ce := range catEntries {
			if !ce.IsDir() || ce.Name() == "all" {
				continue
			}
			idEntries, rErr := os.ReadDir(filepath.Join("adapters", ce.Name()))
			if rErr != nil {
				t.Fatalf("ReadDir(adapters/%s): %v", ce.Name(), rErr)
			}
			sort.Slice(idEntries, func(i, j int) bool { return idEntries[i].Name() < idEntries[j].Name() })
			for _, ie := range idEntries {
				if !ie.IsDir() {
					continue
				}
				p := filepath.Join("adapters", ce.Name(), ie.Name(), "adapter.yaml")
				if st, sErr := os.Stat(p); sErr == nil && !st.IsDir() {
					raw, fErr := os.ReadFile(p)
					if fErr != nil {
						t.Fatalf("ReadFile(%s): %v", p, fErr)
					}
					out = append(out, testManifestFile{
						Label: filepath.ToSlash(p),
						Path:  p,
						Raw:   raw,
					})
				}
			}
		}
	}

	if entries, err := os.ReadDir("manifests"); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			name := ent.Name()
			if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
				continue
			}
			p := filepath.Join("manifests", name)
			raw, fErr := os.ReadFile(p)
			if fErr != nil {
				t.Fatalf("ReadFile(%s): %v", p, fErr)
			}
			out = append(out, testManifestFile{
				Label: filepath.ToSlash(p),
				Path:  p,
				Raw:   raw,
			})
		}
	} else if !os.IsNotExist(err) {
		t.Fatalf("ReadDir(manifests): %v", err)
	}

	return out
}

// resolveAdapterFixturePath locates an adapter fixture across the unified
// `internal/extract/adapters/<category>/<slug>/fixtures/default.json` layout first
// (including secondary `<slug>.json` fixtures) and falls back to
// `hub/test/fixtures/adapters/<slug>.json`.
func resolveAdapterFixturePath(slug string) string {
	clean := strings.TrimSuffix(strings.TrimSpace(slug), ".json")

	if matches, err := filepath.Glob(filepath.Join("adapters", "*", clean, "fixtures", "default.json")); err == nil && len(matches) == 1 {
		if st, sErr := os.Stat(matches[0]); sErr == nil && !st.IsDir() {
			return matches[0]
		}
	}
	if matches, err := filepath.Glob(filepath.Join("adapters", "*", "*", "fixtures", clean+".json")); err == nil && len(matches) == 1 {
		if st, sErr := os.Stat(matches[0]); sErr == nil && !st.IsDir() {
			return matches[0]
		}
	}
	return filepath.Join("..", "..", "hub", "test", "fixtures", "adapters", clean+".json")
}

// EffectiveMode returns the HTML route's execution mode across both `mode:` and `uses: legacy/<mode>`.
func (hr DeclarativeHTMLRouteSpec) EffectiveMode() string {
	if hr.Mode != "" {
		return hr.Mode
	}
	if hr.Uses != "" {
		if m, ok, err := resolveHTMLUsesToLegacyModeGo(hr.Uses); err == nil && ok {
			return m
		}
		return hr.Uses
	}
	return ""
}

// ExtractMode returns the matched twin route's JSON formatter mode across both `extract.jsonMode` and `uses: legacy/<mode>`.
func (m *DeclarativeTwinMatch) ExtractMode() string {
	if m == nil {
		return ""
	}
	if m.route.Extract.JSONMode != "" {
		return m.route.Extract.JSONMode
	}
	if m.route.Uses != "" {
		if ext, ok, err := resolveTwinUsesToExtractGo(m.route.Uses, m.route.Twin.Kind); err == nil && ok {
			return ext.JSONMode
		}
	}
	return ""
}

// RouteExtractTextMode returns the matched twin route's text formatter mode across both `extract.textMode` and `uses: legacy/<mode>`.
func (m *DeclarativeTwinMatch) RouteExtractTextMode() string {
	if m == nil {
		return ""
	}
	if m.route.Extract.TextMode != "" {
		return m.route.Extract.TextMode
	}
	if m.route.Uses != "" {
		if ext, ok, err := resolveTwinUsesToExtractGo(m.route.Uses, m.route.Twin.Kind); err == nil && ok {
			return ext.TextMode
		}
	}
	return ""
}
