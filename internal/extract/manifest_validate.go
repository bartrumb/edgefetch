package extract

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// validateManifestRulesGo checks an adapter manifest before it is used or written into the bundle. It also turns the
// single-route shorthand (match, twin, extract at the top level) into routes[0].
func validateManifestRules(m *DeclarativeAdapterManifest) error {
	// A top-level dslV2 next to routes[] (and no single-route fields) is the routes' shared spec, not the shorthand.
	v := &manifestValidator{m: m, sharesSpec: manifestSharesRouteDSLV2(m)}
	for _, check := range []func() error{
		v.metadata,
		v.domains,
		v.exampleURLs,
		v.catalogAndVersion,
		v.sharedSpec,
		v.singleRoute,
		v.twins,
		v.htmlRoutes,
		v.routeFormats,
	} {
		if err := check(); err != nil {
			return err
		}
	}
	return validateManifestTemplateLiterals(m)
}

type manifestValidator struct {
	m *DeclarativeAdapterManifest
	// sharesSpec is set when routes without a spec of their own use the top-level dslV2. That spec is one definition,
	// so it is validated once (sharedSpecChecked) and not once per route.
	sharesSpec        bool
	sharedSpecChecked bool
}

func (v *manifestValidator) metadata() error {
	m := v.m
	if !isValidAdapterID(m.ID) {
		return fmt.Errorf("manifest has invalid id %q", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" || len(m.Domains) == 0 || len(m.ExampleURLs) == 0 {
		return fmt.Errorf("manifest %q missing required metadata", m.ID)
	}
	if !isValidAuthMode(m.AuthMode) {
		return fmt.Errorf("manifest %q has invalid auth_mode %q", m.ID, m.AuthMode)
	}
	if len(m.UserAgentProfile) > 128 {
		return fmt.Errorf("manifest %q user_agent_profile exceeds 128 chars", m.ID)
	}
	if !isPrintableASCIIRange(m.UserAgentProfile, 0, len(m.UserAgentProfile)) {
		return fmt.Errorf("manifest %q user_agent_profile must be printable ASCII", m.ID)
	}
	const weekMs = 604_800_000
	if m.MinIntervalMs < 0 || m.MinIntervalMs > weekMs {
		return fmt.Errorf("manifest %q min_interval_ms (%d) out of range", m.ID, m.MinIntervalMs)
	}
	if m.MaxCacheTtlMs < 0 || m.MaxCacheTtlMs > weekMs {
		return fmt.Errorf("manifest %q max_cache_ttl_ms (%d) out of range", m.ID, m.MaxCacheTtlMs)
	}
	if m.MaxConcurrent < 0 || m.MaxConcurrent > 100 {
		return fmt.Errorf("manifest %q max_concurrent (%d) out of range", m.ID, m.MaxConcurrent)
	}
	switch m.Category {
	case "developer", "genai", "jobs", "finance", "public-records", "research-health", "commerce-social":
		return nil
	}
	return fmt.Errorf("manifest %q has invalid category %q", m.ID, m.Category)
}

func (v *manifestValidator) domains() error {
	for _, domain := range v.m.Domains {
		if err := validateManifestDomain(v.m.ID, domain); err != nil {
			return err
		}
	}
	return nil
}

// validateManifestDomain rejects a domain that would claim sites the adapter has nothing to do with: every host, a
// whole top-level domain, or a hosting provider that many owners share.
func validateManifestDomain(id, domain string) error {
	pattern := strings.ToLower(strings.TrimSpace(domain))
	if pattern == "" || pattern == "*" || pattern == "*.*" || strings.ContainsAny(pattern, " \t\r\n/\\:?#@") {
		return fmt.Errorf("manifest %q domain %q is forbidden", id, domain)
	}
	if !isPrintableASCIIRange(pattern, 0, len(pattern)) {
		return fmt.Errorf("manifest %q non-ASCII domain %q is forbidden", id, domain)
	}
	if reservedCoreATSDomains[pattern] {
		return fmt.Errorf("manifest %q domain %q is reserved by a built-in core ATS adapter and is forbidden", id, domain)
	}
	if !strings.Contains(pattern, "*") {
		if IsPublicOrPrivateSuffix(pattern) || HasPrivateSharedHostingSuffix(pattern) {
			return fmt.Errorf("manifest %q claims forbidden public or private shared-hosting suffix in domain %q", id, domain)
		}
		return nil
	}
	if parent, ok := strings.CutPrefix(pattern, "*."); ok && !strings.Contains(parent, "*") {
		// Every Shopify store has a myshopify.com name, so the Shopify adapter may claim that shared suffix.
		ownsSuffix := id == "shopify" && pattern == "*.myshopify.com"
		if !ownsSuffix && (IsPublicOrPrivateSuffix(parent) || HasPrivateSharedHostingSuffix(parent)) {
			return fmt.Errorf("manifest %q overly broad TLD/eTLD/hosting wildcard %q is forbidden", id, domain)
		}
	}
	if name, ok := strings.CutSuffix(pattern, ".*"); ok && (len(name) < 3 || strings.Contains(name, "*")) {
		return fmt.Errorf("manifest %q invalid prefix wildcard %q is forbidden", id, domain)
	}
	return nil
}

func (v *manifestValidator) exampleURLs() error {
	for _, example := range v.m.ExampleURLs {
		withoutFragment, _, _ := strings.Cut(example, "#")
		if !isSafePublicTwinURL(withoutFragment) {
			return fmt.Errorf("manifest %q exampleUrl %q must be a safe public https:// URL", v.m.ID, example)
		}
	}
	return nil
}

func (v *manifestValidator) catalogAndVersion() error {
	m := v.m
	if m.Catalog != nil {
		platform := strings.ToLower(strings.TrimSpace(m.Catalog.Platform))
		if platform != "shopify" && platform != "woocommerce" {
			return fmt.Errorf("manifest %q has unsupported catalog.platform %q (expected \"shopify\" or \"woocommerce\")", m.ID, m.Catalog.Platform)
		}
	}
	if m.DSL != 0 && m.DSL != 1 && m.DSL != dsl.Version2 {
		return fmt.Errorf("manifest %q has unsupported dsl version %d (expected 1 or 2)", m.ID, m.DSL)
	}
	return nil
}

func (v *manifestValidator) sharedSpec() error {
	if !v.sharesSpec {
		return nil
	}
	if v.m.DSL != dsl.Version2 {
		return fmt.Errorf("manifest %q %s", v.m.ID, SharedRouteDSLV2ErrNeedsDSL2)
	}
	if resolveSharedRouteDSLV2(v.m) == 0 {
		return fmt.Errorf("manifest %q %s", v.m.ID, SharedRouteDSLV2ErrUnused)
	}
	return nil
}

// singleRoute checks the top-level route fields and copies them into routes[0].
func (v *manifestValidator) singleRoute() error {
	m := v.m
	if m.Twin != nil {
		scope := fmt.Sprintf("manifest %q twin", m.ID)
		if !isValidAuthMode(m.Twin.AuthMode) {
			return fmt.Errorf("%s has invalid auth_mode %q", scope, m.Twin.AuthMode)
		}
		if err := validateTwinRequest(scope, *m.Twin); err != nil {
			return err
		}
	}
	ownSpec := m.DSLV2 != nil && !v.sharesSpec
	if m.Match == nil && m.Twin == nil && m.Extract == nil && !ownSpec && m.Uses == "" && len(m.Params) == 0 && m.Justification == "" {
		if len(m.Routes) == 0 && len(m.HTMLRoutes) == 0 && m.Catalog == nil {
			return fmt.Errorf("manifest %q must define routes, match/twin/extract, htmlRoutes, or catalog", m.ID)
		}
		return nil
	}
	if m.Match == nil || m.Twin == nil {
		return fmt.Errorf("manifest %q single-route shorthand requires match, twin, and exactly one of extract, dslV2, or uses", m.ID)
	}
	formats := 0
	for _, set := range []bool{m.Extract != nil, m.DSLV2 != nil, m.Uses != ""} {
		if set {
			formats++
		}
	}
	if formats != 1 {
		return fmt.Errorf("manifest %q single-route shorthand must set exactly one of extract, dslV2, or uses (mutual exclusion)", m.ID)
	}
	if m.DSLV2 != nil && m.DSL != dsl.Version2 {
		return fmt.Errorf("manifest %q top-level dslV2 requires dsl: 2", m.ID)
	}
	if m.Uses == "" && (len(m.Params) > 0 || m.Justification != "") {
		return fmt.Errorf("manifest %q params/justification require uses", m.ID)
	}
	if len(m.Routes) > 0 {
		return nil
	}
	route := DeclarativeRouteSpec{
		Match:         *m.Match,
		Twin:          *m.Twin,
		DSLV2:         m.DSLV2,
		Uses:          m.Uses,
		Params:        m.Params,
		Justification: m.Justification,
	}
	if m.Extract != nil {
		route.Extract = *m.Extract
	}
	m.Routes = []DeclarativeRouteSpec{route}
	return nil
}

// validateTwinRequest checks the request a twin sends and the size of the answer it accepts.
func validateTwinRequest(scope string, twin DeclarativeTwinSpec) error {
	if err := validateSafeTwinTransport(scope, twin); err != nil {
		return err
	}
	if twin.MaxBytes != 0 && (twin.MaxBytes < 16_384 || twin.MaxBytes > (4<<20)) {
		return fmt.Errorf("%s.maxBytes (%d) must be between 16384 and %d", scope, twin.MaxBytes, 4<<20)
	}
	return nil
}

func (v *manifestValidator) twins() error {
	for i, route := range v.m.Routes {
		if err := validateRouteTwin(fmt.Sprintf("manifest %q route %d", v.m.ID, i), route.Twin); err != nil {
			return err
		}
	}
	return nil
}

func validateRouteTwin(scope string, twin DeclarativeTwinSpec) error {
	if !isValidAuthMode(twin.AuthMode) {
		return fmt.Errorf("%s twin has invalid auth_mode %q", scope, twin.AuthMode)
	}
	if twin.Kind != "json" && twin.Kind != "text" {
		return fmt.Errorf("%s has unsupported twin kind %q", scope, twin.Kind)
	}
	if twin.ID != "" && !isValidAdapterID(twin.ID) {
		return fmt.Errorf("%s has invalid twin.id %q", scope, twin.ID)
	}
	if err := validateTwinRequest(scope+" twin", twin); err != nil {
		return err
	}
	if !validTwinFallbackFetchURL(twin.FallbackFetchURL) {
		return fmt.Errorf("%s twin.fallbackFetchUrl must be an absolute https:// URL template", scope)
	}
	if text := twin.NotFoundText; text != "" && (strings.TrimSpace(text) == "" || len(text) > maxTwinNotFoundTextChars) {
		return fmt.Errorf("%s twin.notFoundText must be 1..%d chars", scope, maxTwinNotFoundTextChars)
	}
	if err := validateTwinCompanion(scope, twin); err != nil {
		return err
	}
	if err := validateTemplatedFetchHosts(scope, twin); err != nil {
		return err
	}
	return validateTwinFetchURL(scope, twin.FetchURL)
}

// validateTemplatedFetchHosts checks each fetch template whose host holds placeholders: the host must end with a
// fixed domain, and no placeholder in it may be a rawPathParams entry, whose value keeps its slashes.
func validateTemplatedFetchHosts(scope string, twin DeclarativeTwinSpec) error {
	templates := []string{twin.FetchURL, twin.FallbackFetchURL}
	if twin.Companion != nil {
		templates = append(templates, twin.Companion.FetchURL)
	}
	for _, template := range templates {
		hostTemplate, ok := templatedFetchHost(template)
		if !ok {
			continue
		}
		if _, ok := fixedDomainOfHostTemplate(hostTemplate); !ok {
			return fmt.Errorf("%s twin fetch host %q must end with a fixed domain after its last placeholder", scope, hostTemplate)
		}
		for _, name := range twin.RawPathParams {
			if strings.Contains(hostTemplate, "{"+name+"}") {
				return fmt.Errorf("%s twin.rawPathParams entry %q fills the host of %q; raw values are for the path only", scope, name, template)
			}
		}
	}
	return nil
}

func validateTwinCompanion(scope string, twin DeclarativeTwinSpec) error {
	c := twin.Companion
	if c == nil {
		return nil
	}
	if twin.Kind != "json" {
		return fmt.Errorf("%s twin.companion requires a json twin", scope)
	}
	if c.FetchURL == "" || !validTwinFallbackFetchURL(c.FetchURL) {
		return fmt.Errorf("%s twin.companion.fetchUrl must be an absolute https:// URL template", scope)
	}
	if !isValidCompanionField(c.IntoField) {
		return fmt.Errorf("%s twin.companion.intoField %q must be a simple field name", scope, c.IntoField)
	}
	if c.MaxBytes != 0 && (c.MaxBytes < 4096 || c.MaxBytes > (1<<20)) {
		return fmt.Errorf("%s twin.companion.maxBytes (%d) must be between 4096 and %d", scope, c.MaxBytes, 1<<20)
	}
	if len(c.Accept) > 128 {
		return fmt.Errorf("%s twin.companion.accept exceeds 128 chars", scope)
	}
	if len(c.ParamsFromJSON) > 8 {
		return fmt.Errorf("%s twin.companion.paramsFromJson exceeds 8 entries", scope)
	}
	for paramName, paths := range c.ParamsFromJSON {
		if !isValidCompanionField(paramName) || paramName == "host" || paramName == "origin" || paramName == "requestUrl" {
			return fmt.Errorf("%s twin.companion.paramsFromJson key %q is invalid", scope, paramName)
		}
		if len(paths) == 0 || len(paths) > 8 {
			return fmt.Errorf("%s twin.companion.paramsFromJson[%q] must list 1..8 JSON paths", scope, paramName)
		}
		for _, p := range paths {
			if len(p) == 0 || len(p) > 128 || strings.ContainsAny(p, " \t\r\n") {
				return fmt.Errorf("%s twin.companion.paramsFromJson[%q] path %q is invalid", scope, paramName, p)
			}
		}
	}
	return nil
}

// validateTwinFetchURL checks that whatever the page URL fills into a fetchUrl template, the request goes to a public
// HTTPS host: the page's own host, or the fixed one the template names.
func validateTwinFetchURL(scope, fetchURL string) error {
	if fetchURL == "{requestUrl}" {
		return nil
	}
	if !strings.HasPrefix(fetchURL, "https://") && !strings.HasPrefix(fetchURL, "{origin}/") {
		return fmt.Errorf("%s fetchUrl must use https://", scope)
	}
	if strings.Contains(fetchURL, "{host}") || strings.Contains(fetchURL, "{origin}") {
		return validateSameOriginFetchURL(scope, fetchURL)
	}
	sample := expandTemplate(fetchURL, func(string) string { return "sample" })
	if !isSafePublicTwinURL(sample) {
		return fmt.Errorf("%s fetchUrl failed public HTTPS check: %q", scope, fetchURL)
	}
	if u, err := url.Parse(sample); err == nil {
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		if IsPublicOrPrivateSuffix(host) || HasPrivateSharedHostingSuffix(host) {
			return fmt.Errorf("%s fetchUrl targets forbidden public or shared-hosting suffix: %q", scope, fetchURL)
		}
	}
	return nil
}

func validateSameOriginFetchURL(scope, fetchURL string) error {
	path, ok := strings.CutPrefix(fetchURL, "{origin}/")
	if !ok {
		path, ok = strings.CutPrefix(fetchURL, "https://{host}/")
	}
	if !ok || strings.HasPrefix(path, "/") {
		return fmt.Errorf("%s cannot interpolate {host}/{origin} into non-origin URL %q", scope, fetchURL)
	}
	if strings.Contains(path, "{origin}") {
		return fmt.Errorf("%s cannot repeat {origin} in fetchUrl %q", scope, fetchURL)
	}
	sample := expandTemplate(fetchURL, func(name string) string {
		switch name {
		case "host":
			return "example.com"
		case "origin":
			return "https://example.com"
		}
		return "sample"
	})
	u, err := url.Parse(sample)
	if err != nil || !isSafePublicTwinURL(sample) || strings.ToLower(u.Hostname()) != "example.com" {
		return fmt.Errorf("%s fetchUrl failed same-origin public HTTPS check: %q", scope, fetchURL)
	}
	return nil
}

func (v *manifestValidator) htmlRoutes() error {
	for i, route := range v.m.HTMLRoutes {
		if err := v.htmlRoute(fmt.Sprintf("manifest %q htmlRoute %d", v.m.ID, i), route); err != nil {
			return err
		}
	}
	return nil
}

func (v *manifestValidator) htmlRoute(scope string, route DeclarativeHTMLRouteSpec) error {
	if route.ID != "" && !isValidAdapterID(route.ID) {
		return fmt.Errorf("%s has invalid id %q", scope, route.ID)
	}
	if (route.Mode != "") == (route.Uses != "") {
		return fmt.Errorf("%s must set exactly one of mode or uses (never both)", scope)
	}
	if route.Uses != "" {
		if route.DSLV2 != nil || route.Extract != nil || route.XML != nil || len(route.Vars) > 0 || route.CleanPreset != "" {
			return fmt.Errorf("%s cannot combine uses with pure-data mode/dslV2/vars/extract/xml fields", scope)
		}
		return validateRouteUsesFields(scope, route.Uses, route.Params, route.Justification, true)
	}
	if len(route.Params) > 0 || route.Justification != "" {
		return fmt.Errorf("%s params/justification require uses", scope)
	}
	if route.Mode != "dsl_v2" {
		if route.DSLV2 != nil {
			return fmt.Errorf("%s sets dslV2 without mode: \"dsl_v2\"", scope)
		}
		return nil
	}
	if route.DSLV2 == nil {
		return fmt.Errorf("%s mode \"dsl_v2\" requires dslV2", scope)
	}
	return v.routeSpec(scope, route.DSLV2)
}

// routeFormats checks how each twin route formats its answer: exactly one of extract, dslV2 or uses.
func (v *manifestValidator) routeFormats() error {
	for i, route := range v.m.Routes {
		if err := v.routeFormat(fmt.Sprintf("manifest %q route %d", v.m.ID, i), route); err != nil {
			return err
		}
	}
	return nil
}

func (v *manifestValidator) routeFormat(scope string, route DeclarativeRouteSpec) error {
	hasExtract := !isZeroDeclarativeExtractSpec(route.Extract)
	if route.Uses != "" {
		if hasExtract || route.DSLV2 != nil {
			return fmt.Errorf("%s cannot combine uses with extract or dslV2 (mutual exclusion)", scope)
		}
		return validateRouteUsesFields(scope, route.Uses, route.Params, route.Justification, false)
	}
	if len(route.Params) > 0 || route.Justification != "" {
		return fmt.Errorf("%s params/justification require uses", scope)
	}
	if route.DSLV2 == nil {
		return nil
	}
	if hasExtract {
		return fmt.Errorf("%s cannot combine dslV2 with extract (mutual exclusion)", scope)
	}
	return v.routeSpec(scope, route.DSLV2)
}

func (v *manifestValidator) routeSpec(scope string, lazy *dsl.LazySpec) error {
	if v.sharesSpec && lazy == v.m.DSLV2 {
		if v.sharedSpecChecked {
			return nil
		}
		v.sharedSpecChecked = true
	}
	spec, err := lazy.Get()
	if err != nil {
		return err
	}
	return validateDSLV2Spec(scope+" dslV2", *spec, 0)
}
