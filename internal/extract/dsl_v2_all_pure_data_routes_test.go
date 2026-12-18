package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// recordedFixtureFile is one recorded adapter fixture (`internal/extract/adapters/<cat>/<id>/fixtures/*.json`
// or the legacy `hub/test/fixtures/adapters/*.json`).
type recordedFixtureFile struct {
	label string
	path  string
}

type recordedNegCase struct {
	Name     string `json:"name"`
	Status   int    `json:"status"`
	InputURL string `json:"inputUrl"`
	FinalURL string `json:"finalUrl"`
	Payload  string `json:"payload"`
}

type recordedAdapterFixture struct {
	AdapterID         string            `json:"adapterId"`
	Mode              string            `json:"mode"`
	AllowPageKeyTwins *bool             `json:"allowPageKeyTwins"`
	InputURL          string            `json:"inputUrl"`
	MockPayload       string            `json:"mockPayload"`
	NegativeCases     []recordedNegCase `json:"negativeCases"`
}

// listRecordedAdapterFixtureFiles lists adapter-local fixtures first, then the legacy hub fixtures.
func listRecordedAdapterFixtureFiles(t *testing.T) []recordedFixtureFile {
	t.Helper()
	var out []recordedFixtureFile
	if catEntries, err := os.ReadDir("adapters"); err == nil {
		for _, ce := range catEntries {
			if !ce.IsDir() || ce.Name() == "all" {
				continue
			}
			idEntries, rErr := os.ReadDir(filepath.Join("adapters", ce.Name()))
			if rErr != nil {
				continue
			}
			for _, ie := range idEntries {
				if !ie.IsDir() {
					continue
				}
				fxSub := filepath.Join("adapters", ce.Name(), ie.Name(), "fixtures")
				subEntries, sErr := os.ReadDir(fxSub)
				if sErr != nil {
					continue
				}
				for _, se := range subEntries {
					if !se.IsDir() && strings.HasSuffix(se.Name(), ".json") {
						out = append(out, recordedFixtureFile{
							label: filepath.ToSlash(filepath.Join("adapters", ce.Name(), ie.Name(), "fixtures", se.Name())),
							path:  filepath.Join(fxSub, se.Name()),
						})
					}
				}
			}
		}
	}
	fixturesDir := filepath.Join("..", "..", "hub", "test", "fixtures", "adapters")
	if entries, err := os.ReadDir(fixturesDir); err == nil {
		for _, de := range entries {
			if !de.IsDir() && strings.HasSuffix(de.Name(), ".json") {
				out = append(out, recordedFixtureFile{
					label: de.Name(),
					path:  filepath.Join(fixturesDir, de.Name()),
				})
			}
		}
	} else if len(out) == 0 {
		t.Fatalf("ReadDir(%s): %v", fixturesDir, err)
	}
	return out
}

// twinRoutesLikeInventory enumerates a manifest's twin routes exactly as `cmd/adapterinv` counts them:
// the single-route shorthand (match + twin + one of extract/dslV2/uses) first, then `routes[]`.
func twinRoutesLikeInventory(m *DeclarativeAdapterManifest) []DeclarativeRouteSpec {
	var routes []DeclarativeRouteSpec
	if m.Match != nil && m.Twin != nil && (m.Extract != nil || m.DSLV2 != nil || m.Uses != "") {
		r := DeclarativeRouteSpec{Match: *m.Match, Twin: *m.Twin, DSLV2: m.DSLV2, Uses: m.Uses}
		if m.Extract != nil {
			r.Extract = *m.Extract
		}
		routes = append(routes, r)
	}
	// P35: a route that sets none of extract / dslV2 / uses runs the manifest's shared dslV2, as adapterinv counts it.
	// resolveSharedRouteDSLV2 copies the routes slice before writing, so m (decoded from compiled.json) is unchanged.
	resolved := *m
	resolveSharedRouteDSLV2(&resolved)
	return append(routes, resolved.Routes...)
}

func htmlRoutesLikeInventory(m *DeclarativeAdapterManifest) []DeclarativeHTMLRouteSpec {
	resolved := *m
	resolveSharedRouteDSLV2(&resolved)
	return resolved.HTMLRoutes
}

// isPureDataTwinRouteLikeInventory mirrors the `cmd/adapterinv` pure-data rule for twin routes (DSL v1 or v2).
func isPureDataTwinRouteLikeInventory(r DeclarativeRouteSpec) bool {
	return r.Uses == "" && isPureDataTwinExtract(r.Extract)
}

// isPureDataDSLV2HTMLRoute mirrors the `cmd/adapterinv` pure-data rule for `mode: dsl_v2` HTML routes.
func isPureDataDSLV2HTMLRoute(hr DeclarativeHTMLRouteSpec) bool {
	return hr.Uses == "" && hr.Mode == "dsl_v2" && hr.DSLV2 != nil && (hr.Extract == nil || isPureDataTwinExtract(*hr.Extract))
}

// roundTripDSLSpec serializes a spec the way `compiled.json` (and the WASM / hub path) carries it and decodes it
// back strictly, failing on unknown fields or unstable serialization.
func roundTripDSLSpec(t *testing.T, label string, spec *dsl.Spec) dsl.Spec {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("%s: json.Marshal(dslV2): %v", label, err)
	}
	var out dsl.Spec
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("%s: strict decode of round-tripped dslV2: %v", label, err)
	}
	again, err := json.Marshal(&out)
	if err != nil {
		t.Fatalf("%s: json.Marshal(round-tripped dslV2): %v", label, err)
	}
	if !bytes.Equal(raw, again) {
		t.Fatalf("%s: dslV2 JSON serialization is not stable:\n first: %s\nsecond: %s", label, raw, again)
	}
	return out
}

func lazySpecOf(t *testing.T, spec dsl.Spec) *dsl.LazySpec {
	t.Helper()
	raw, err := json.Marshal(&spec)
	if err != nil {
		t.Fatalf("json.Marshal(dslV2): %v", err)
	}
	lazy := new(dsl.LazySpec)
	if err := json.Unmarshal(raw, lazy); err != nil {
		t.Fatalf("json.Unmarshal(dslV2): %v", err)
	}
	return lazy
}

type dslV2TwinCase struct {
	label   string
	tm      *DeclarativeTwinMatch
	payload string
	// positive cases must produce a non-empty document.
	positive bool
}

type dslV2HTMLCase struct {
	label     string
	rawURL    string
	rawHTML   string
	currentMD string
	positive  bool
}

// assertDSLV2TwinRoute runs one payload through the production twin dispatch (`DeclarativeTwinMatch.Format`),
// re-runs it, and runs `formatDSLV2TwinRouteGo` on the strictly JSON round-tripped spec; all three must be identical.
func assertDSLV2TwinRoute(t *testing.T, tc dslV2TwinCase) bool {
	t.Helper()
	prod, prodOK := tc.tm.Format(tc.payload)
	again, againOK := tc.tm.Format(tc.payload)
	if prodOK != againOK || !reflect.DeepEqual(prod, again) {
		t.Fatalf("%s: dsl:2 twin output is not deterministic:\n first: %#v\nsecond: %#v", tc.label, prod, again)
	}
	rt := roundTripDSLSpec(t, tc.label, tc.tm.route.DSLV2.Spec())
	direct, directOK := formatDSLV2TwinRouteWithFetchGo(rt, strings.TrimPrefix(tc.payload, "\ufeff"), tc.tm.origURL, tc.tm.FetchURL, tc.tm.params)
	if prodOK != directOK || !reflect.DeepEqual(prod, direct) {
		t.Fatalf("%s: production dsl:2 twin output differs from the round-tripped spec:\n production: %#v\nround-trip: %#v", tc.label, prod, direct)
	}
	if tc.positive && (!prodOK || prod == nil || strings.TrimSpace(prod.Markdown) == "") {
		t.Fatalf("%s: recorded positive payload produced no dsl:2 twin document (url=%s)", tc.label, tc.tm.origURL)
	}
	return prodOK
}

func newDSLV2HTMLTestContext(m *DeclarativeAdapterManifest, rawURL, rawHTML, currentMD string) (*htmlExtractContextDeclHTML, []string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	if m.HashRoutes {
		if hu, hp, okH := hashRouteAsPathGo(u); okH {
			u = hu
			rawParts = hp
		}
	}
	getCurMD := func() string {
		if currentMD != "" {
			return currentMD
		}
		return ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
			BaseURL:                 rawURL,
			OnlyMainContent:         true,
			IncludeImages:           true,
			SkipUniversalExtractors: true,
		}).Markdown
	}
	return &htmlExtractContextDeclHTML{
		u:              u,
		baseURL:        rawURL,
		host:           host,
		path:           u.Path,
		parts:          rawParts,
		rawHTML:        rawHTML,
		currentMD:      currentMD,
		getCurrentMD:   getCurMD,
		currentMDReady: currentMD != "",
	}, rawParts, true
}

// assertDSLV2HTMLRoute runs one payload through the production HTML route dispatch
// (`executeDeclarativeHTMLRouteDeclHTML`), re-runs it, and runs `executeDSLV2HTMLRouteGo` on the strictly
// JSON round-tripped spec; all three must be identical.
func assertDSLV2HTMLRoute(t *testing.T, m *DeclarativeAdapterManifest, hr DeclarativeHTMLRouteSpec, tc dslV2HTMLCase) bool {
	t.Helper()
	run := func() (*DeclarativePostFetchResult, bool) {
		ctx, rawParts, ok := newDSLV2HTMLTestContext(m, tc.rawURL, tc.rawHTML, tc.currentMD)
		if !ok {
			return nil, false
		}
		return executeDeclarativeHTMLRouteDeclHTML(m, hr, ctx, rawParts), true
	}
	prod, parsed := run()
	if !parsed {
		t.Fatalf("%s: unparseable URL %q", tc.label, tc.rawURL)
	}
	again, _ := run()
	if !reflect.DeepEqual(prod, again) {
		t.Fatalf("%s: dsl:2 HTML output is not deterministic:\n first: %#v\nsecond: %#v", tc.label, prod, again)
	}

	ctx, rawParts, _ := newDSLV2HTMLTestContext(m, tc.rawURL, tc.rawHTML, tc.currentMD)
	params, matched := matchDeclarativeRoute(hr.Match, ctx.u, ctx.host, rawParts)
	var direct *DeclarativePostFetchResult
	if matched {
		extractorID := hr.ID
		if extractorID == "" {
			extractorID = m.ID
		}
		hrRT := hr
		hrRT.DSLV2 = lazySpecOf(t, roundTripDSLSpec(t, tc.label, hr.DSLV2.Spec()))
		direct = executeDSLV2HTMLRouteGo(hrRT, ctx, params, extractorID, true)
	}
	if !reflect.DeepEqual(prod, direct) {
		t.Fatalf("%s: production dsl:2 HTML output differs from the round-tripped spec:\n production: %#v\nround-trip: %#v", tc.label, prod, direct)
	}
	fired := prod != nil && strings.TrimSpace(prod.Markdown) != ""
	if tc.positive && !fired {
		t.Fatalf("%s: recorded positive payload produced no dsl:2 HTML document (url=%s matched=%v)", tc.label, tc.rawURL, matched)
	}
	return fired
}

// dslV2RoutesWithoutRecordedPayload lists the `dsl: 2` pure-data routes that have no recorded fixture yet, and why.
// They are still executed (on empty and synthesized shells) for determinism and round-trip identity, but not for
// non-empty output. A route missing from this list and from the fixtures fails the test; a listed route that
// gains a fixture is only logged, so recording fixtures never breaks this test.
var dslV2RoutesWithoutRecordedPayload = map[string]string{
	"html:finra-brokercheck":  "live page is a ~4 KB client-rendered SPA shell; no server-rendered payload to record",
	"twin:fdic-bankfind":      "excluded from the Phase 1 fixture pass (owned by another workstream)",
	"twin:fred":               "excluded from the Phase 1 fixture pass (owned by another workstream)",
	"twin:ncua-credit-unions": "robots.txt disallows /CreditUnionDetails and /api",
	"twin:market-quotes-pack": "remaining routes (polygon, tiingo) require API keys",
	// Companion no-op HTML routes (DSL v2 batch 3): they never emit by design, so no payload can be positive.
	// TestDSLV2CompanionNoOpHTMLRoutes covers them instead.
	"html:aem":                  companionNoOpReason,
	"html:algolia":              companionNoOpReason,
	"html:bazaarvoice":          companionNoOpReason,
	"html:bloomreach-discovery": companionNoOpReason,
	"html:constructor-io":       companionNoOpReason,
	"html:coveo":                companionNoOpReason,
	"html:dealer-locator-pack":  companionNoOpReason,
	"html:judge-me":             companionNoOpReason,
	"html:klevu":                companionNoOpReason,
	"html:okendo":               companionNoOpReason,
	"html:powerreviews":         companionNoOpReason,
	"html:rebuy-searchanise":    companionNoOpReason,
	"html:searchspring":         companionNoOpReason,
	"html:shopify-filter-apps":  companionNoOpReason,
	"html:small-search":         companionNoOpReason,
	"html:stamped-loox-junip":   companionNoOpReason,
	"html:stockist":             companionNoOpReason,
	"html:storemapper":          companionNoOpReason,
	"html:storerocket":          companionNoOpReason,
	"html:yext-locator":         companionNoOpReason,
	"html:yotpo":                companionNoOpReason,
}

const companionNoOpReason = "companion no-op HTML route: never emits, so there is no positive payload to record"

// TestAllPureDataRoutesV1ToV2ByteIdentical covers EVERY pure-data route in `compiled.json`, computed with the same
// rules as `cmd/adapterinv` (so the total must equal `docs/adapters/INVENTORY.json` summary.combinedRoutes.pureData):
//
//   - DSL v1 pure-data routes (twin + html): translated to `dsl: 2`, run on a synthesized matching URL and payload
//     through BOTH engines, and asserted non-empty and byte-identical.
//   - Native `dsl: 2` routes (twin + `mode: dsl_v2` html): run through the production dispatch on every recorded
//     fixture payload (positive + negative) and asserted deterministic and identical to a strictly JSON round-tripped
//     spec; positive recorded payloads must produce non-empty output. Routes without a recorded payload must be
//     listed in `dslV2RoutesWithoutRecordedPayload`.
func TestAllPureDataRoutesV1ToV2ByteIdentical(t *testing.T) {
	rawCompiled, err := EmbeddedCompiledManifestJSON()
	if err != nil {
		t.Fatalf("ReadFile(manifests/compiled.json): %v", err)
	}
	var bundle compiledManifestBundle
	dec := json.NewDecoder(bytes.NewReader(rawCompiled))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&bundle); err != nil {
		t.Fatalf("Decode compiled.json: %v", err)
	}
	byID := make(map[string]*DeclarativeAdapterManifest, len(bundle.Manifests))
	for i := range bundle.Manifests {
		byID[bundle.Manifests[i].ID] = &bundle.Manifests[i]
	}

	// Index recorded fixture payloads by the dsl:2 route they exercise.
	type routeKey struct {
		adapterID string
		kind      string
		idx       int
	}
	twinCases := map[routeKey][]dslV2TwinCase{}
	htmlCases := map[routeKey][]dslV2HTMLCase{}
	for _, fe := range listRecordedAdapterFixtureFiles(t) {
		rawFx, err := os.ReadFile(fe.path)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", fe.label, err)
		}
		var fx recordedAdapterFixture
		if err := json.Unmarshal(rawFx, &fx); err != nil {
			t.Fatalf("Unmarshal(%s): %v", fe.label, err)
		}
		m := byID[fx.AdapterID]
		if m == nil {
			// HTML fixtures name the emitted extractorId, which is the route id when it differs from the adapter id.
			for _, cand := range byID {
				for i := range cand.HTMLRoutes {
					if cand.HTMLRoutes[i].ID == fx.AdapterID {
						m = cand
					}
				}
			}
		}
		if m == nil {
			continue
		}
		switch fx.Mode {
		case "twin":
			opts := DeclarativeResolveOptions{AllowPageKeyTwins: fx.AllowPageKeyTwins}
			resolve := func(rawURL string) (*DeclarativeTwinMatch, int) {
				tm, ok := ResolveDeclarativeTwinWithOptions(rawURL, opts)
				if !ok || tm == nil || tm.AdapterID != m.ID || tm.route.DSLV2 == nil {
					return nil, -1
				}
				return tm, dslV2TwinRouteIndex(t, fe.label, m, tm.route)
			}
			tm, idx := resolve(fx.InputURL)
			if tm == nil {
				continue
			}
			k := routeKey{m.ID, "twin", idx}
			twinCases[k] = append(twinCases[k], dslV2TwinCase{label: "fixture:" + fe.label + ":positive", tm: tm, payload: fx.MockPayload, positive: true})
			for _, nc := range fx.NegativeCases {
				ncURL := nc.InputURL
				if ncURL == "" {
					ncURL = fx.InputURL
				}
				if nc.FinalURL != "" && nc.FinalURL != ncURL {
					continue // redirect-target transport case rather than a body formatter case
				}
				ncTM, ncIdx := resolve(ncURL)
				if ncTM == nil {
					continue
				}
				nk := routeKey{m.ID, "twin", ncIdx}
				twinCases[nk] = append(twinCases[nk], dslV2TwinCase{label: "fixture:" + fe.label + ":neg:" + nc.Name, tm: ncTM, payload: nc.Payload})
			}
		case "html":
			u, err := url.Parse(fx.InputURL)
			if err != nil {
				continue
			}
			host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
			rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
			hIdx := -1
			hrs := htmlRoutesLikeInventory(m)
			for i := range hrs {
				if _, matched := matchDeclarativeRoute(hrs[i].Match, u, host, rawParts); matched {
					if isPureDataDSLV2HTMLRoute(hrs[i]) {
						hIdx = i
					}
					break
				}
			}
			if hIdx < 0 {
				continue
			}
			k := routeKey{m.ID, "html", hIdx}
			baseMD := ExtractHTMLDocumentFull(fx.MockPayload, FullExtractOptions{
				BaseURL:                 fx.InputURL,
				OnlyMainContent:         true,
				IncludeImages:           true,
				SkipUniversalExtractors: true,
			}).Markdown
			htmlCases[k] = append(htmlCases[k], dslV2HTMLCase{label: "fixture:" + fe.label + ":positive", rawURL: fx.InputURL, rawHTML: fx.MockPayload, currentMD: baseMD, positive: true})
			for _, nc := range fx.NegativeCases {
				ncFinal := nc.FinalURL
				if ncFinal == "" {
					ncFinal = nc.InputURL
				}
				if ncFinal == "" {
					ncFinal = fx.InputURL
				}
				htmlCases[k] = append(htmlCases[k], dslV2HTMLCase{label: "fixture:" + fe.label + ":neg:" + nc.Name, rawURL: ncFinal, rawHTML: nc.Payload})
			}
		}
	}

	var v1Twin, v1HTML, v2Twin, v2HTML, v2Recorded, recordedPayloads int
	unrecorded := map[string]int{}

	for i := range bundle.Manifests {
		m := &bundle.Manifests[i]

		for rIdx, r := range twinRoutesLikeInventory(m) {
			if !isPureDataTwinRouteLikeInventory(r) {
				continue
			}
			label := fmt.Sprintf("twin[%s#%d]", m.ID, rIdx)
			origURL, params := synthesizeMatchingURLForAdapter(m, r.Match)

			if r.DSLV2 == nil {
				v1Twin++
				var payload string
				if r.Extract.XML != nil {
					payload = synthesizeXMLPayloadForSpec(r.Extract.XML)
				} else if r.Twin.Kind == "text" && r.Extract.JSONSource == "" {
					payload = "Plain text twin document body for " + m.ID + "."
				} else {
					payload = synthesizeJSONPayloadForExtract(r.Extract, params)
				}
				if !runSingleTwinRouteBothVersions(t, label, r, params, origURL, payload) {
					t.Fatalf("%s: synthesized payload did not produce non-empty dsl:1/dsl:2 output (url=%s params=%v payload=%s)", label, origURL, params, payload)
				}
				continue
			}

			v2Twin++
			cases := twinCases[routeKey{m.ID, "twin", rIdx}]
			if len(cases) > 0 {
				v2Recorded++
			} else {
				unrecorded["twin:"+m.ID]++
			}
			// Empty and wrong-shape shells: must not panic and must stay deterministic + round-trip identical.
			shell := &DeclarativeTwinMatch{ID: r.Twin.ID, AdapterID: m.ID, params: params, origURL: origURL, route: r}
			for _, body := range []string{"", "{}", "[]", "<!doctype html><html><body><h1>Not Found</h1></body></html>"} {
				cases = append(cases, dslV2TwinCase{label: label + ":shell", tm: shell, payload: body})
			}
			for _, tc := range cases {
				if tc.positive {
					recordedPayloads++
				}
				assertDSLV2TwinRoute(t, tc)
			}
		}

		for hIdx, hr := range htmlRoutesLikeInventory(m) {
			label := fmt.Sprintf("html[%s#%d:%s]", m.ID, hIdx, hr.Mode)
			switch {
			case isPureDataHTMLRoute(hr):
				v1HTML++
				origURL, params := synthesizeMatchingURLForAdapter(m, hr.Match)
				rawHTML, curMD := synthesizeHTMLPayloadForRoute(hr, params)
				matchedURL, fired := runSingleHTMLRouteBothVersions(t, label, m, hr, origURL, rawHTML, curMD)
				if !matchedURL || !fired {
					t.Fatalf("%s: synthesized HTML route did not fire (matchedURL=%v fired=%v url=%s html=%s)", label, matchedURL, fired, origURL, rawHTML)
				}
			case isPureDataDSLV2HTMLRoute(hr):
				v2HTML++
				cases := htmlCases[routeKey{m.ID, "html", hIdx}]
				if len(cases) > 0 {
					v2Recorded++
				} else {
					unrecorded["html:"+m.ID]++
				}
				origURL, _ := synthesizeMatchingURLForAdapter(m, hr.Match)
				for _, body := range []string{"", "<!doctype html><html><head><title>404 Not Found</title></head><body><h1>Page not found</h1></body></html>"} {
					cases = append(cases, dslV2HTMLCase{label: label + ":shell", rawURL: origURL, rawHTML: body})
				}
				for _, tc := range cases {
					if tc.positive {
						recordedPayloads++
					}
					assertDSLV2HTMLRoute(t, m, hr, tc)
				}
			}
		}
	}

	var unlisted, stale []string
	for k, n := range unrecorded {
		if _, ok := dslV2RoutesWithoutRecordedPayload[k]; !ok {
			unlisted = append(unlisted, fmt.Sprintf("%s (x%d)", k, n))
		}
	}
	for k := range dslV2RoutesWithoutRecordedPayload {
		if unrecorded[k] == 0 {
			stale = append(stale, k)
		}
	}
	sort.Strings(unlisted)
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Logf("dslV2RoutesWithoutRecordedPayload entries that now have fixtures (remove them): %s", strings.Join(stale, ", "))
	}
	if len(unlisted) > 0 {
		t.Fatalf("dsl:2 pure-data routes without a recorded fixture payload (record one with `npm run adapter:test <id> <url> --record`, or list the route with a reason): %s", strings.Join(unlisted, ", "))
	}

	total := v1Twin + v1HTML + v2Twin + v2HTML
	t.Logf("[equivalence] %d pure-data routes: dsl:1 %d twin + %d html (byte-identical v1<->v2); dsl:2 %d twin + %d html (%d with %d recorded payloads, all deterministic and round-trip identical)",
		total, v1Twin, v1HTML, v2Twin, v2HTML, v2Recorded, recordedPayloads)

	want := inventoryPureDataRouteCount(t)
	if total != want {
		t.Fatalf("pure-data route count %d (dsl:1 %d twin + %d html, dsl:2 %d twin + %d html) != docs/adapters/INVENTORY.json summary.combinedRoutes.pureData %d; regenerate with `go run ./cmd/adapterinv` or align the pure-data rules",
			total, v1Twin, v1HTML, v2Twin, v2HTML, want)
	}
}

// dslV2TwinRouteIndex finds the inventory-order index of the resolved (normalized) dsl:2 twin route in the raw manifest.
func dslV2TwinRouteIndex(t *testing.T, label string, m *DeclarativeAdapterManifest, resolved DeclarativeRouteSpec) int {
	t.Helper()
	routes := twinRoutesLikeInventory(m)
	var sameID []int
	for i, r := range routes {
		if r.DSLV2 != nil && r.Twin.ID == resolved.Twin.ID {
			sameID = append(sameID, i)
		}
	}
	if len(sameID) == 1 {
		return sameID[0]
	}
	for _, i := range sameID {
		if reflect.DeepEqual(routes[i].Match, resolved.Match) {
			return i
		}
	}
	t.Fatalf("%s: cannot map resolved dsl:2 twin route %q of %s back to compiled.json", label, resolved.Twin.ID, m.ID)
	return -1
}

func inventoryPureDataRouteCount(t *testing.T) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "adapters", "INVENTORY.json"))
	if err != nil {
		t.Fatalf("ReadFile(docs/adapters/INVENTORY.json): %v", err)
	}
	var inv struct {
		Summary struct {
			CombinedRoutes struct {
				PureData *int `json:"pureData"`
			} `json:"combinedRoutes"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(raw, &inv); err != nil {
		t.Fatalf("Unmarshal(docs/adapters/INVENTORY.json): %v", err)
	}
	if inv.Summary.CombinedRoutes.PureData == nil {
		t.Fatalf("docs/adapters/INVENTORY.json has no summary.combinedRoutes.pureData")
	}
	return *inv.Summary.CombinedRoutes.PureData
}
