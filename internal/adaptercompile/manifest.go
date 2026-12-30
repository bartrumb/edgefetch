package adaptercompile

import (
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// checkManifest reports what is wrong with one adapter manifest and returns its content.
//
// The rules of internal/extract apply whenever a manifest is loaded. The ones here apply only to the repository's own
// manifests: they need the files on disk or the other manifests, or they catch a mistake that does no harm at run time.
func (p *problems) checkManifest(root string, fmts formatters, claims *extract.ManifestClaims) *object {
	tree, err := decodeTree(p.file.Manifest)
	if err != nil {
		p.add("", "%v", err)
		return nil
	}
	p.checkShape("", tree, manifestType, rule{})
	m, _ := tree.(*object)
	if p.any() {
		return m
	}
	p.checkIdentity(m)
	p.checkDomains(m)
	p.checkRoutes(root, fmts, m)
	if p.any() {
		return m
	}
	parsed, err := extract.ParseDeclarativeManifest(p.file.Manifest)
	if err == nil {
		err = claims.Add(parsed)
	}
	if err != nil {
		p.addEngineError(m, err)
	}
	return m
}

func (p *problems) checkIdentity(m *object) {
	if len(strings.TrimSpace(m.text("name"))) < 2 {
		p.add("name", "missing name")
	}
	if len(strings.TrimSpace(m.text("description"))) < 10 {
		p.add("description", "description too short")
	}
	if want := p.file.Category; want != "" && m.text("category") != want {
		p.add("category", "directory category %q does not match manifest category %q", want, m.text("category"))
	}
	if want := p.file.ID; want != "" && m.text("id") != want {
		p.add("id", "directory id %q does not match manifest id %q", want, m.text("id"))
	}
}

// checkDomains asks for each domain once, in the one spelling that every later comparison uses.
func (p *problems) checkDomains(m *object) {
	seen := map[string]bool{}
	for i, d := range m.texts("domains") {
		if clean := strings.TrimRight(strings.ToLower(strings.TrimSpace(d)), "."); clean != d {
			p.add(indexed("domains", i), "invalid domain %q: write it as %q", d, clean)
		}
		if seen[d] {
			p.add(indexed("domains", i), "duplicate domain %q within manifest %q", d, m.text("id"))
		}
		seen[d] = true
	}
}

func (p *problems) checkRoutes(root string, fmts formatters, m *object) {
	routes, pages := m.objects("routes"), m.objects("htmlRoutes")
	// A dslV2 beside routes is the spec of every route that sets none of its own. Any of the other route keys at the top
	// makes the manifest itself a single route.
	single := slices.ContainsFunc(words("match twin extract uses params justification"), m.has)
	sharesSpec := m.has("dslV2") && !single && len(routes)+len(pages) > 0
	if single || (m.has("dslV2") && !sharesSpec) {
		if len(routes) > 0 {
			p.add("", "cannot combine top-level single-route fields with routes[]")
		}
		if !m.has("match") || !m.has("twin") {
			p.add("", "single-route manifest must specify match, twin, and one of extract, dslV2, or uses")
		}
		p.checkTwinRoute(root, "", fmts, m, m, false)
	} else {
		p.checkSpec("dslV2", m.child("dslV2"), false)
	}
	for i, r := range routes {
		p.checkTwinRoute(root, indexed("routes", i), fmts, m, r, sharesSpec)
	}
	for i, r := range pages {
		p.checkPageRoute(root, indexed("htmlRoutes", i), fmts, m, r, sharesSpec)
	}
}

func (p *problems) checkTwinRoute(root, path string, fmts formatters, m, r *object, sharesSpec bool) {
	var set []string
	for _, k := range words("extract dslV2 uses") {
		if r.has(k) {
			set = append(set, k)
		}
	}
	switch {
	case len(set) > 1:
		p.add(path, "cannot combine uses, extract, and dslV2 (mutual exclusion): has %s", strings.Join(set, " and "))
	case len(set) == 0 && !sharesSpec:
		p.add(path, "must specify one of extract, dslV2, or uses")
	}
	p.checkUses(root, path, fmts, "twin", m, r)
	p.checkSpec(joinPath(path, "dslV2"), r.child("dslV2"), false)
	p.checkExtract(joinPath(path, "extract"), r.child("extract"))
	p.checkTwin(joinPath(path, "twin"), r.child("twin"))
}

func (p *problems) checkPageRoute(root, path string, fmts formatters, m, r *object, sharesSpec bool) {
	switch {
	case r.has("mode") && r.has("uses"):
		p.add(path, "cannot set both mode and uses (mutual exclusion)")
	case !r.has("mode") && !r.has("uses"):
		p.add(path, "must specify either mode (for pure-data HTML DSL) or uses (for Go formatter)")
	case r.has("uses") && r.has("dslV2"):
		p.add(path, "cannot combine uses and dslV2 (mutual exclusion)")
	case r.has("mode") && !r.has("match"):
		p.add(path, "missing required key %q", "match")
	case r.text("mode") == "dsl_v2" && !r.has("dslV2") && !sharesSpec:
		p.add(path, `dslV2 is required when mode is "dsl_v2"`)
	case r.has("mode") && r.text("mode") != "dsl_v2" && r.has("dslV2"):
		p.add(path, `dslV2 is only allowed when mode is "dsl_v2"`)
	}
	p.checkUses(root, path, fmts, "html", m, r)
	p.checkSpec(joinPath(path, "dslV2"), r.child("dslV2"), false)
	p.checkLabels(joinPath(path, "bullets"), r)
	p.checkExtract(joinPath(path, "extract"), r.child("extract"))
}

// checkUses checks that the formatter named by `uses:` exists.
func (p *problems) checkUses(root, path string, fmts formatters, stage string, m, r *object) {
	if !r.has("uses") {
		if r.has("params") || r.has("justification") {
			p.add(path, "params/justification require uses")
		}
		return
	}
	uses, at := r.text("uses"), joinPath(path, "uses")
	kind, name, _ := strings.Cut(uses, "/")
	if kind != "legacy" && !r.has("justification") {
		p.add(at, "%q requires a non-empty justification explaining why DSL v2 cannot express it", uses)
	}
	switch kind {
	case "legacy":
		var known []string
		if stage == "html" {
			known = fmts.pages
		} else {
			known = fmts.twins
		}
		if len(known) > 0 && !slices.Contains(known, name) {
			p.add(at, "legacy %s %q names no Go formatter%s", stage, name, didYouMean(name, known))
		}
	case "shared":
		if !exists(root, "internal", "extract", "formatters", name) {
			p.add(at, `shared formatter directory "internal/extract/formatters/%s" does not exist on disk`, name)
		}
	case "engines":
		if !slices.Contains(universalEngines, name) && !exists(root, "internal", "extract", "engines", name) {
			p.add(at, `engine %q is no universal engine and "internal/extract/engines/%s" does not exist on disk%s`,
				name, name, didYouMean(name, universalEngines))
		}
	case "self":
		category, id := m.text("category"), m.text("id")
		if root != "" && !exists(root, "internal", "extract", "adapters", category, id, "formatter.go") {
			p.add(at, `%q needs "internal/extract/adapters/%s/%s/formatter.go", which does not exist on disk`, uses, category, id)
		}
	}
}

func (p *problems) checkExtract(path string, e *object) {
	if e == nil {
		return
	}
	p.checkLabels(joinPath(path, "metaLine"), e)
	p.checkLabels(joinPath(path, "bullets"), e)
	p.checkExtract(joinPath(path, "fallbackExtract"), e.child("fallbackExtract"))
}

// checkLabels refuses placeholders in labels. A label is written out as it stands, so a placeholder would show up in
// the output. The last key of path names the list of labelled lines in parent.
func (p *problems) checkLabels(path string, parent *object) {
	for i, b := range parent.objects(lastKey(path)) {
		if strings.ContainsAny(b.text("label"), "{}") {
			p.add(indexed(path, i)+".label", "template variables ({...}) are forbidden in labels")
		}
	}
}

func (p *problems) checkTwin(path string, t *object) {
	if t == nil {
		return
	}
	urls := map[string]string{
		"fetchUrl":           t.text("fetchUrl"),
		"fallbackFetchUrl":   t.text("fallbackFetchUrl"),
		"companion.fetchUrl": t.child("companion").text("fetchUrl"),
	}
	for _, k := range words("fetchUrl fallbackFetchUrl companion.fetchUrl") {
		if u := urls[k]; strings.Contains(u, `\`) || strings.Contains(strings.ToLower(u), "%5c") {
			p.add(joinPath(path, k), "backslash is forbidden in %q", u)
		}
	}
	if t.has("fallbackFetchUrl") {
		// The primary URL was reviewed for its host, so the fallback may not lead elsewhere.
		main, mainOK := extract.PublicTemplateHost(t.text("fetchUrl"))
		other, otherOK := extract.PublicTemplateHost(t.text("fallbackFetchUrl"))
		if !mainOK || !otherOK || main != other {
			p.add(joinPath(path, "fallbackFetchUrl"), "must be an absolute https:// URL template on the same host as fetchUrl")
		}
	}
	if c := t.child("companion"); c != nil {
		if _, ok := extract.PublicTemplateHost(c.text("fetchUrl")); !ok {
			p.add(joinPath(path, "companion.fetchUrl"), "must be an absolute https:// URL template of a public host")
		}
	}
}
