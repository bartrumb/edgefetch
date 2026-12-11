package extract

// Shared route spec (PRIMITIVES-RFC P35).
//
// P10 `defaults` lets the branches of one spec share definitions. P35 lifts the same inheritance one level up:
// the routes of one manifest share one spec. A manifest that declares `routes[]` and a top-level `dslV2`, with no
// single-route `match` / `twin` / `extract` / `uses`, holds that spec once. Every route that sets none of
// `extract`, `dslV2` or `uses` inherits it whole, the way a P10 branch inherits a key it does not set. A route
// that sets its own `dslV2` (or `uses`, or `extract`) keeps it; nothing is merged field by field.
//
// Bounds: inheritance is one pointer per route, resolved once when the manifest is validated or registered. A
// spec cannot refer to another spec or to a route, so there is nothing to recurse into, and the fan-out is the
// route count. The signed-pack literal cap counts the spec once (ValidatePackTemplates, scanLazySpecOnce).

// Validation messages shared with the hub compiler (`SHARED_ROUTE_DSLV2_ERRORS` in
// hub/scripts/compile-manifests.mjs); `shared_route_spec_validation_cases.json` pins both sides.
const (
	SharedRouteDSLV2ErrNeedsDSL2 = "top-level dslV2 shared by routes requires dsl: 2"
	SharedRouteDSLV2ErrUnused    = "top-level dslV2 is not inherited by any route (a route inherits it when it sets none of extract, dslV2 or uses)"
)

// manifestSharesRouteDSLV2 reports whether m's top-level dslV2 is the shared spec of its routes / htmlRoutes rather
// than the single-route shorthand's spec.
func manifestSharesRouteDSLV2(m *DeclarativeAdapterManifest) bool {
	return m.DSLV2 != nil && (len(m.Routes) > 0 || len(m.HTMLRoutes) > 0) && m.Match == nil && m.Twin == nil && m.Extract == nil &&
		m.Uses == "" && len(m.Params) == 0 && m.Justification == ""
}

// routeInheritsSharedDSLV2 reports whether r sets none of extract, dslV2 or uses.
func routeInheritsSharedDSLV2(r *DeclarativeRouteSpec) bool {
	return r.DSLV2 == nil && r.Uses == "" && isZeroDeclarativeExtractSpec(r.Extract)
}

// htmlRouteInheritsSharedDSLV2 reports whether hr is a `mode: "dsl_v2"` HTML route with no inline `dslV2` or `uses`.
func htmlRouteInheritsSharedDSLV2(hr *DeclarativeHTMLRouteSpec) bool {
	return hr.Mode == "dsl_v2" && hr.DSLV2 == nil && hr.Uses == ""
}

// resolveSharedRouteDSLV2 points every inheriting route and htmlRoute of m at m's shared spec and returns how many
// routes use it. It is idempotent. It never writes through to a caller's slice: m.Routes / m.HTMLRoutes are copied
// before the first change.
func resolveSharedRouteDSLV2(m *DeclarativeAdapterManifest) int {
	if !manifestSharesRouteDSLV2(m) {
		return 0
	}
	used := 0
	var routes []DeclarativeRouteSpec
	for i := range m.Routes {
		if m.Routes[i].DSLV2 == m.DSLV2 {
			used++
			continue
		}
		if !routeInheritsSharedDSLV2(&m.Routes[i]) {
			continue
		}
		if routes == nil {
			routes = append([]DeclarativeRouteSpec(nil), m.Routes...)
		}
		routes[i].DSLV2 = m.DSLV2
		used++
	}
	if routes != nil {
		m.Routes = routes
	}
	var htmlRoutes []DeclarativeHTMLRouteSpec
	for i := range m.HTMLRoutes {
		if m.HTMLRoutes[i].DSLV2 == m.DSLV2 {
			used++
			continue
		}
		if !htmlRouteInheritsSharedDSLV2(&m.HTMLRoutes[i]) {
			continue
		}
		if htmlRoutes == nil {
			htmlRoutes = append([]DeclarativeHTMLRouteSpec(nil), m.HTMLRoutes...)
		}
		htmlRoutes[i].DSLV2 = m.DSLV2
		used++
	}
	if htmlRoutes != nil {
		m.HTMLRoutes = htmlRoutes
	}
	return used
}

// SharedRouteDSLV2AsAuthored returns m with the routes that inherit its shared dslV2 (P35) set back to no spec, as
// they were authored. Marshalling a resolved manifest would emit one full copy of the shared spec per inheriting
// route (the WASM validate_manifest round trip feeds validate_manifest_set, which has a 4 MiB input budget).
// Resolution is idempotent, so the result validates and resolves again. m and its routes slices are not modified.
//
// Every remaining dslV2 spec (top-level, route and HTML route) is also handed back as authored (dsl.LazySpec
// AsAuthored), so P10 `defaults` stay one block instead of one merged copy per variant. DSL v2 batch 24: a six-variant
// route-level spec re-encoded to 62 KB and pushed the full-bundle validate_manifest_set request past that budget.
func SharedRouteDSLV2AsAuthored(m *DeclarativeAdapterManifest) *DeclarativeAdapterManifest {
	if m == nil {
		return m
	}
	shares := manifestSharesRouteDSLV2(m)
	out := *m
	out.DSLV2 = m.DSLV2.AsAuthored()
	if !shares && m.Match != nil && m.Twin != nil && len(m.Routes) == 1 {
		// Single-route shorthand synthesizes m.Routes[0] from top-level match/twin/extract/dslV2 during validation;
		// drop the synthesized slice so validate_manifest hands back one copy instead of two.
		out.Routes = nil
	} else {
		out.Routes = append([]DeclarativeRouteSpec(nil), m.Routes...)
		for i := range out.Routes {
			if shares && out.Routes[i].DSLV2 == m.DSLV2 {
				out.Routes[i].DSLV2 = nil
				continue
			}
			out.Routes[i].DSLV2 = out.Routes[i].DSLV2.AsAuthored()
		}
	}
	out.HTMLRoutes = append([]DeclarativeHTMLRouteSpec(nil), m.HTMLRoutes...)
	for i := range out.HTMLRoutes {
		if shares && out.HTMLRoutes[i].DSLV2 == m.DSLV2 {
			out.HTMLRoutes[i].DSLV2 = nil
			continue
		}
		out.HTMLRoutes[i].DSLV2 = out.HTMLRoutes[i].DSLV2.AsAuthored()
	}
	return &out
}
