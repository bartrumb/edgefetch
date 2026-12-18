package extract

import (
	"fmt"
	"io/fs"
	"sort"
	"strings"
)

func loadRegistryFromFS(fsys fs.ReadDirFS) (*declarativeRegistry, error) {
	reg := &declarativeRegistry{
		byHost: make(map[string][]*DeclarativeAdapterManifest),
	}
	entries, err := fsys.ReadDir("manifests")
	if err != nil {
		return reg, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var initErr error
	var parsedManifests []DeclarativeAdapterManifest
	seenIDs := make(map[string]bool)
	twinOwners := make(map[string]string)
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		nameLower := strings.ToLower(ent.Name())
		if nameLower == "compiled.json" {
			continue
		}
		isYAML := strings.HasSuffix(nameLower, ".yaml") || strings.HasSuffix(nameLower, ".yml")
		isJSON := strings.HasSuffix(nameLower, ".json")
		if !isYAML && !isJSON {
			continue
		}
		raw, rErr := fs.ReadFile(fsys, "manifests/"+ent.Name())
		if rErr != nil {
			initErr = rErr
			continue
		}
		var m *DeclarativeAdapterManifest
		var pErr error
		if isYAML {
			m, pErr = ParseDeclarativeYAMLManifest(raw)
		} else {
			m, pErr = ParseDeclarativeManifest(raw)
		}
		if pErr != nil {
			initErr = fmt.Errorf("%s: %w", ent.Name(), pErr)
			continue
		}
		parsedManifests = append(parsedManifests, *m)
	}
	if catEntries, errA := fsys.ReadDir("adapters"); errA == nil {
		sort.Slice(catEntries, func(i, j int) bool { return catEntries[i].Name() < catEntries[j].Name() })
		hasAdapted := false
		for _, ce := range catEntries {
			if !ce.IsDir() || ce.Name() == "all" {
				continue
			}
			idEntries, rErr := fsys.ReadDir("adapters/" + ce.Name())
			if rErr != nil {
				initErr = rErr
				continue
			}
			sort.Slice(idEntries, func(i, j int) bool { return idEntries[i].Name() < idEntries[j].Name() })
			for _, ie := range idEntries {
				if !ie.IsDir() {
					continue
				}
				rel := "adapters/" + ce.Name() + "/" + ie.Name() + "/adapter.yaml"
				raw, fErr := fs.ReadFile(fsys, rel)
				if fErr != nil {
					continue
				}
				m, pErr := ParseDeclarativeYAMLManifest(raw)
				if pErr != nil {
					initErr = fmt.Errorf("%s: %w", rel, pErr)
					continue
				}
				parsedManifests = append(parsedManifests, *m)
				hasAdapted = true
			}
		}
		if hasAdapted {
			sort.Slice(parsedManifests, func(i, j int) bool {
				return parsedManifests[i].ID+".yaml" < parsedManifests[j].ID+".yaml"
			})
		}
	}
	if initErr == nil {
		if vErr := ValidateDeclarativeManifests(parsedManifests); vErr != nil {
			return reg, vErr
		}
	}
	for i := range parsedManifests {
		mCopy := parsedManifests[i]
		if regErr := registerManifestInRegistry(reg, &mCopy, seenIDs, twinOwners); regErr != nil {
			initErr = regErr
			continue
		}
	}
	return reg, initErr
}

// ResolveTwinOnManifest evaluates twin resolution against an explicit (ad-hoc or custom) DeclarativeAdapterManifest.
func ResolveTwinOnManifest(m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	return ResolveTwinOnManifestWithOptions(m, rawURL, DeclarativeResolveOptions{})
}

// ResolveTwinOnManifestWithOptions validates a copy of m, then resolves rawURL against it.
func ResolveTwinOnManifestWithOptions(m *DeclarativeAdapterManifest, rawURL string, opts DeclarativeResolveOptions) (*DeclarativeTwinMatch, bool) {
	if m == nil {
		return nil, false
	}
	cp := *m
	if err := validateManifestRulesGo(&cp); err != nil {
		return nil, false
	}
	return ResolveTwinOnValidatedManifestWithOptions(&cp, rawURL, opts)
}

// ExtractHTMLOnManifest validates a copy of m, then runs its HTML routes on one page.
func ExtractHTMLOnManifest(m *DeclarativeAdapterManifest, rawHTML, baseURL, currentMD string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativePostFetchResult, bool) {
	if m == nil {
		return nil, false
	}
	cp := *m
	if err := validateManifestRulesGo(&cp); err != nil || len(cp.HTMLRoutes) == 0 {
		return nil, false
	}
	return ExtractHTMLOnValidatedManifest(&cp, rawHTML, baseURL, currentMD, htmlToMD)
}

// ApplyDeclarativeHTMLExtractor runs the built-in site adapters on one page whose Markdown is already known.
func ApplyDeclarativeHTMLExtractor(rawHTML, baseURL, currentMD string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativePostFetchResult, bool) {
	return ApplyDeclarativeHTMLExtractorLazy(rawHTML, baseURL, currentMD, nil, false, htmlToMD)
}

// FormatTwinOnManifest resolves and formats a twin body against an explicit DeclarativeAdapterManifest.
func FormatTwinOnManifest(m *DeclarativeAdapterManifest, requestURL, rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	tm, ok := ResolveTwinOnManifest(m, requestURL)
	if !ok || tm == nil {
		return nil, false
	}
	if strings.TrimSpace(origURL) != "" {
		tm.origURL = strings.TrimSpace(origURL)
	}
	return tm.Format(rawBody)
}

// ApplyAdapterDSLV2HTML runs the built-in adapter's dslV2 html routes on one page without matching the route's hosts.
func ApplyAdapterDSLV2HTML(adapterID, rawHTML, pageURL string) *DeclarativePostFetchResult {
	return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, pageURL, nil, adapterID)
}
