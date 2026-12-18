package extract

// Shared route spec.
//
// `defaults` lets the branches of one spec share definitions. A shared route spec lifts the same inheritance one level up:
// the routes of one manifest share one spec. A manifest that declares `routes[]` and a top-level `dslV2`, with no
// single-route `match` / `twin` / `extract` / `uses`, holds that spec once. Every route that sets none of
// `extract`, `dslV2` or `uses` inherits it whole, the way a branch inherits a key it does not set. A route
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
