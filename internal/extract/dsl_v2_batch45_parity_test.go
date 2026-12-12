package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// DSL v2 Batch 45 HTML parity suite: 33,000 differential HTML mutation trials (1,000 per migrated htmlMode)
// verifying 100% byte-for-byte fixture parity and mutation resilience across all 33 Wave 3 HTML modes in
// wave3_resale (1), wave3_prop_rest_ir (8), wave3_cycling_oems (7), wave3_edu (8), and wave3_cycling_components (9).

type batch45HTMLSeed struct {
	html string
	url  string
}

type batch45ModeSpec struct {
	mode       string
	adapterID  string
	adapterDir string
	legacyRun  func(rawHTML, targetURL string) *DeclarativePostFetchResult
	dslRun     func(rawHTML, targetURL string) *DeclarativePostFetchResult
}

func batch45NormalizeResult(res *DeclarativePostFetchResult) ([]byte, bool) {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil, false
	}
	clean := sanitizePostFetchResultDeclHTML(res)
	if clean == nil || strings.TrimSpace(clean.Markdown) == "" {
		return nil, false
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return nil, false
	}
	return encoded, true
}

func loadBatch45Seeds(t *testing.T, adapterDir string) []batch45HTMLSeed {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("adapters", adapterDir, "fixtures", "*.json"))
	sort.Strings(files)
	var seeds []batch45HTMLSeed
	for _, f := range files {
		if isLegacyDefectFixture(f) {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read fixture %s: %v", f, err)
		}
		var fx struct {
			Mode        string `json:"mode"`
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
			Negatives   []struct {
				FinalURL string `json:"finalUrl"`
				InputURL string `json:"inputUrl"`
				Payload  string `json:"payload"`
			} `json:"negativeCases"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal %s: %v", f, err)
		}
		if fx.Mode == "html" {
			seeds = append(seeds, batch45HTMLSeed{html: fx.MockPayload, url: fx.InputURL})
			for _, neg := range fx.Negatives {
				u := neg.FinalURL
				if u == "" {
					u = neg.InputURL
				}
				if u == "" {
					u = fx.InputURL
				}
				seeds = append(seeds, batch45HTMLSeed{html: neg.Payload, url: u})
			}
		}
	}
	if len(seeds) == 0 {
		t.Fatalf("no HTML seeds found for %s", adapterDir)
	}
	return seeds
}

var batch45MutationTitles = []string{
	"<title>404 Page Not Found</title>",
	"<title>Scheduled Maintenance</title>",
	"<title>Just a moment...</title>",
	"<title>Search</title>",
	"<title>Valid Overview | Portal</title>",
}

func mutateBatch45Seed(rng *rand.Rand, base batch45HTMLSeed) (string, string) {
	html := base.html
	u := base.url
	ops := 1 + rng.Intn(3)
	for i := 0; i < ops; i++ {
		switch rng.Intn(8) {
		case 0:
			low := strings.ToLower(html)
			if a := strings.Index(low, "<script"); a >= 0 {
				if b := strings.Index(low[a:], "</script>"); b >= 0 {
					html = html[:a] + html[a+b+9:]
				}
			}
		case 1:
			low := strings.ToLower(html)
			if a := strings.Index(low, "<h1"); a >= 0 {
				if b := strings.Index(low[a:], "</h1>"); b >= 0 {
					html = html[:a] + html[a+b+5:]
				}
			}
		case 2:
			low := strings.ToLower(html)
			if a := strings.Index(low, "<meta"); a >= 0 {
				if b := strings.Index(low[a:], ">"); b >= 0 {
					html = html[:a] + html[a+b+1:]
				}
			}
		case 3:
			low := strings.ToLower(html)
			if a := strings.Index(low, "<table"); a >= 0 {
				if b := strings.Index(low[a:], "</table>"); b >= 0 {
					html = html[:a] + html[a+b+8:]
				}
			}
		case 4:
			snip := batch45MutationTitles[rng.Intn(len(batch45MutationTitles))]
			low := strings.ToLower(html)
			if a := strings.Index(low, "<title>"); a >= 0 {
				if b := strings.Index(low[a:], "</title>"); b >= 0 {
					html = html[:a] + snip + html[a+b+8:]
				}
			}
		case 5:
			suffixes := []string{"", "/404", "/error", "/page-not-found", "/login"}
			if parsedU, err := url.Parse(u); err == nil && parsedU.Host != "" {
				suf := suffixes[rng.Intn(len(suffixes))]
				if suf != "" {
					parsedU.Path = suf
				}
				u = parsedU.String()
			}
		case 6:
			shells := []string{
				"",
				"plain text without angle brackets",
				`<html><head><title>Just a moment...</title></head><body><div id="root"></div></body></html>`,
				`<!doctype html><html><head><title>Loading</title></head><body><div id="app"></div></body></html>`,
				`<!doctype html><html><head><title>403 Forbidden</title></head><body><h1>Access Denied</h1></body></html>`,
			}
			html = shells[rng.Intn(len(shells))]
		case 7:
			low := strings.ToLower(html)
			if idx := strings.Index(low, "</body>"); idx >= 0 && len(html) < 32768 {
				html = html[:idx] + "\n<!-- comment -->\n" + html[idx:]
			}
		}
	}
	return html, u
}

func batch45AllModes() []batch45ModeSpec {
	runResale := func(mode, dir string) batch45ModeSpec {
		id := wave3ResaleDefaultExtractorID(mode)
		return batch45ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult { return frozenB45ResaleRunHTML(mode, h, u, id) },
			dslRun:    func(h, u string) *DeclarativePostFetchResult { return Wave3ResaleRunHTML(mode, h, u, id) },
		}
	}
	runPRIR := func(mode, dir string) batch45ModeSpec {
		id := wave3PRIRDefaultExtractorID(mode)
		return batch45ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult { return frozenB45PropRestIRRunHTML(mode, h, u, id) },
			dslRun:    func(h, u string) *DeclarativePostFetchResult { return Wave3PropRestIRRunHTML(mode, h, u, id) },
		}
	}
	runCycOEM := func(mode, dir string) batch45ModeSpec {
		id := wave3CyclingDefaultExtractorID(mode)
		return batch45ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult { return frozenB45CyclingOEMsRunHTML(mode, h, u, id) },
			dslRun:    func(h, u string) *DeclarativePostFetchResult { return Wave3CyclingOEMsRunHTML(mode, h, u, id) },
		}
	}
	runEdu := func(mode, dir string) batch45ModeSpec {
		id := wave3EduDefaultExtractorID(mode)
		return batch45ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult { return frozenB45EduRunHTML(mode, h, u, id) },
			dslRun:    func(h, u string) *DeclarativePostFetchResult { return Wave3EduRunHTML(mode, h, u, id) },
		}
	}
	runCycComp := func(mode, dir string) batch45ModeSpec {
		id := wave3CycDefaultExtractorID(mode)
		return batch45ModeSpec{
			mode: mode, adapterID: id, adapterDir: dir,
			legacyRun: func(h, u string) *DeclarativePostFetchResult {
				return frozenB45CyclingComponentsRunHTML(mode, h, u, id)
			},
			dslRun: func(h, u string) *DeclarativePostFetchResult { return Wave3CyclingComponentsRunHTML(mode, h, u, id) },
		}
	}
	return []batch45ModeSpec{
		// wave3_resale (1)
		runResale("used_bikes_shopify_html", "commerce-social/used-bikes-shopify"),
		// wave3_prop_rest_ir (8)
		runPRIR("multifamily_portals_html", "commerce-social/multifamily-portals"),
		runPRIR("idx_broker_showcase_html", "commerce-social/idx-broker-showcase"),
		runPRIR("bentobox_html", "commerce-social/bentobox"),
		runPRIR("square_toast_menu_html", "commerce-social/square-toast-menu"),
		runPRIR("schema_menu_html", "commerce-social/schema-menu"),
		runPRIR("q4_ir_html", "finance/q4-ir"),
		runPRIR("ir_portal_pack_html", "finance/ir-portal-pack"),
		runPRIR("company_newsrooms_html", "commerce-social/company-newsrooms"),
		// wave3_cycling_oems (7)
		runCycOEM("qbp_frame_brands_html", "commerce-social/qbp-frame-brands"),
		runCycOEM("mtb_geometry_brands_html", "commerce-social/mtb-geometry-brands"),
		runCycOEM("geometrygeeks_99spokes_html", "commerce-social/geometrygeeks-99spokes"),
		runCycOEM("sheldon_brown_html", "research-health/sheldon-brown"),
		runCycOEM("ul_product_iq_html", "public-records/ul-product-iq"),
		runCycOEM("e_bike_state_laws_html", "public-records/e-bike-state-laws"),
		runCycOEM("cpsc_ebike_incidents_html", "public-records/cpsc-ebike-incidents"),
		// wave3_edu (8)
		runEdu("finalsite_html", "public-records/finalsite"),
		runEdu("blackboard_wcm_html", "public-records/blackboard-wcm"),
		runEdu("edlio_thrillshare_html", "public-records/edlio-thrillshare"),
		runEdu("acalog_html", "public-records/acalog"),
		runEdu("coursedog_html", "public-records/coursedog"),
		runEdu("canvas_public_html", "public-records/canvas-public-courses"),
		runEdu("edx_coursera_html", "public-records/edx-coursera"),
		runEdu("schema_course_html", "public-records/schema-course"),
		// wave3_cycling_components (9)
		runCycComp("fox_ridefox_html", "developer/fox-ridefox"),
		runCycComp("park_tool_html", "developer/park-tool"),
		runCycComp("ifixit_html", "developer/ifixit"),
		runCycComp("ebike_drive_systems_html", "commerce-social/ebike-drive-systems"),
		runCycComp("specialized_turbo_support_html", "developer/specialized-turbo-support"),
		runCycComp("bicycle_tire_specs_html", "commerce-social/bicycle-tire-specs"),
		runCycComp("wheel_hub_specs_html", "commerce-social/wheel-hub-specs"),
		runCycComp("bicycle_brake_docs_html", "commerce-social/bicycle-brake-docs"),
		runCycComp("suspension_cockpit_compat_html", "commerce-social/suspension-cockpit-compat"),
	}
}

func TestBatch45HTMLParityAndDiffFuzz33000(t *testing.T) {
	specs := batch45AllModes()
	if len(specs) != 33 {
		t.Fatalf("expected 33 Batch 45 HTML modes, got %d", len(specs))
	}
	trials := 1000
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	for idx, sp := range specs {
		sp := sp
		seedVal := int64(45000 + idx)
		t.Run(sp.mode, func(t *testing.T) {
			seeds := loadBatch45Seeds(t, sp.adapterDir)
			// 1. Exact byte-for-byte parity on every recorded HTML fixture & negativeCase
			for sIdx, sd := range seeds {
				wantBytes, wantOK := batch45NormalizeResult(sp.legacyRun(sd.html, sd.url))
				gotBytes, gotOK := batch45NormalizeResult(sp.dslRun(sd.html, sd.url))
				if wantOK != gotOK || !bytes.Equal(wantBytes, gotBytes) {
					t.Fatalf("[%s seed#%d url=%s] byte parity mismatch:\nlegacy (ok=%v): %s\ndslV2  (ok=%v): %s",
						sp.mode, sIdx, sd.url, wantOK, string(wantBytes), gotOK, string(gotBytes))
				}
			}
			// 2. 1,000 deterministic differential HTML mutation trials (panic-freedom + security rejection parity)
			rng := rand.New(rand.NewSource(seedVal))
			for trial := 0; trial < trials; trial++ {
				base := seeds[trial%len(seeds)]
				mutHTML, mutURL := mutateBatch45Seed(rng, base)
				_, legOK := batch45NormalizeResult(sp.legacyRun(mutHTML, mutURL))
				gotBytes, dslOK := batch45NormalizeResult(sp.dslRun(mutHTML, mutURL))
				if !legOK && dslOK {
					lowU := strings.ToLower(mutURL)
					lowH := strings.ToLower(mutHTML)
					if strings.Contains(lowU, "/404") || strings.Contains(lowU, "/error") || strings.Contains(lowU, "/login") ||
						strings.Contains(lowH, "403 forbidden") || strings.Contains(lowH, "just a moment...") ||
						strings.Contains(lowH, "<title>404 ") || strings.Contains(lowH, "<title>scheduled maintenance</title>") {
						t.Fatalf("[%s trial#%d] DSL accepted negative shell rejected by legacy (url=%s): %s",
							sp.mode, trial, mutURL, string(gotBytes))
					}
				}
			}
		})
	}
}

// ── Frozen wave3_resale.go HTML extractor ──
const (
	wave3ResaleMaxRecords = 25
)

var (
	wave3ResaleRxGTIN = newLazyRegexp(`^(?:\d{8}|\d{12}|\d{13}|\d{14})$`)
)

var wave3ResaleTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"forbidden", "blocked", "listing not found", "item not found",
		"item not available", "product not found", "posting deleted", "posting has been deleted",
	},
	ExtraGenericTitles: []string{
		"search", "login", "log in", "signin", "sign in",
		"facebook", "marketplace", "gumroad", "lemonsqueezy", "lemon squeezy",
		"payhip", "sellfy", "backmarket", "back market", "swappa", "mercari",
		"poshmark", "depop", "grailed", "pinkbike", "upway",
		"the pro's closet", "the pros closet", "bicycle blue book", "chairish", "1stdibs",
	},
}

var wave3ResaleNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound:  true,
		RejectError1:        true,
		RejectErrorAspx:     true,
		RejectLoginPaths:    true,
		ExtraPathSubstrings: []string{"/testchallengepage"},
	},
	Title:                 wave3ResaleTitleOpts,
	GateChallengePlatform: true,
	CheckOGURL404:         true,
	CheckPasswordWall:     true,
	PasswordExemptMarkers: []string{`"product"`, `"itemlist"`},
	SPAShellMaxBytes:      0,
	UseRootDivRegex:       true,
	IncludeMainContentDiv: true,
	ExtraSPAShellMarkers:  []string{`id="mount_0_0"`},
	ExtraRichBodyMarkers:  []string{"__initial_state__", "postingbody", "buysell", "&quot;props&quot;"},
	HardBodyMarkers: []string{
		"cf-mitigated", "just a moment...", "checking your browser",
		"error from cloudfront", "the request could not be satisfied",
		"the requested url was rejected", "your support id is",
		"geo.captcha-delivery.com", "captcha-delivery.com",
		"vercel security checkpoint", "failed to verify your browser",
		"scheduled maintenance", "down for maintenance", "temporarily unavailable",
		"site maintenance", "bot-need-challenge", "testchallengepage",
		"forbidden - depop", "this posting has been deleted",
		"this posting has expired", "listing not found",
		"whoops, we couldn't find that page", "log in to facebook",
		"you must log in to continue", `id="login_form"`, `name="login_form"`,
	},
}

// Wave3ResaleRunHTML executes a Category P HTML extractor and returns DeclarativePostFetchResult.
func frozenB45ResaleRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3ResaleHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := wave3ResaleMaxHTMLBytes
	if len(rawHTML) > maxHTML {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, maxHTML)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	if !wave3ResaleMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, &wave3ResaleNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3ResaleDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	if mode == "used_bikes_shopify_html" {
		res = wave3ResaleExtractUsedBikesHTML(rawHTML, baseURL, urlLower, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3ResaleFinalizePostFetch(res)
}

// ── Prefilters & Shared Hygiene Helpers ──────────────────────────────────────────────────────────

func wave3ResaleMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	if mode != "used_bikes_shopify_html" {
		return false
	}
	return strings.Contains(urlLower, "upway.co") ||
		strings.Contains(urlLower, "theproscloset.com") ||
		strings.Contains(probeLower, "data-upway-hydrogen") ||
		strings.Contains(probeLower, "upway") ||
		strings.Contains(probeLower, "theproscloset") ||
		strings.Contains(probeLower, "application/ld+json")
}

func wave3ResaleSlimHTMLForDOM(rawHTML string, maxBytes int) string {
	slim := stripScriptsAndStylesDeclHTML(rawHTML)
	if maxBytes > 0 && len(slim) > maxBytes {
		slim = truncateUTF8SafeFullDocGo(slim, maxBytes)
	}
	return slim
}

func wave3ResaleIntPtr(n int) *int    { return &n }
func wave3ResaleBoolPtr(b bool) *bool { return &b }

func wave3ResaleFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3ResaleMaxRecords {
		if res.Total == nil {
			res.Total = wave3ResaleIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3ResaleMaxRecords]
		res.Returned = wave3ResaleIntPtr(len(res.Records))
		res.Truncated = wave3ResaleBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3ResaleStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3ResaleFloatVal(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case json.Number:
		f, err := tv.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(tv), "$"), ",", ""))
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func wave3ResalePlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(waveCommonCleanText(wave3ResaleStringVal(v)), maxLen)
}

func wave3ResaleFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3ResaleValidGTIN(raw string) string {
	s := strings.TrimSpace(raw)
	if wave3ResaleRxGTIN.MatchString(s) {
		return s
	}
	return ""
}

func wave3ResaleValidCurrency(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if waveCommonIsCurrency3(s, false) {
		return s
	}
	return ""
}

func wave3ResaleFormatPrice(amount any, currency string) (string, string, string) {
	cur := wave3ResaleValidCurrency(currency)
	f, ok := wave3ResaleFloatVal(amount)
	if !ok || f < 0 {
		return "", "", cur
	}
	numStr := strconv.FormatFloat(f, 'f', 2, 64)
	if cur != "" {
		return fmt.Sprintf("%s %s", numStr, cur), numStr, cur
	}
	return numStr, numStr, ""
}

func wave3ResaleCapitalizeWords(s string) string {
	parts := strings.Fields(s)
	for i, p := range parts {
		if len(p) > 0 && p[0] >= 'a' && p[0] <= 'z' {
			parts[i] = string(p[0]-'a'+'A') + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

func wave3ResaleAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3ResaleNestedMap(obj map[string]any, keys ...string) map[string]any {
	cur := obj
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func wave3ResaleCleanSchemaEnum(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return SanitizeSchemaPlainField(s, 80)
}

func wave3ResaleExtractBrandName(v any) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(tv, 120)
	case map[string]any:
		return SanitizeSchemaPlainField(wave3ResaleStringVal(tv["name"]), 120)
	case []any:
		for _, el := range tv {
			if n := wave3ResaleExtractBrandName(el); n != "" {
				return n
			}
		}
	}
	return ""
}

func wave3ResaleExtractJSONLDProduct(ldObjs []map[string]any) map[string]any {
	for _, obj := range ldObjs {
		if waveCommonHasJSONLDType(obj, "Product", "IndividualProduct", "ProductModel") {
			return obj
		}
	}
	for _, obj := range ldObjs {
		if waveCommonHasJSONLDType(obj, "ProductGroup") {
			return obj
		}
	}
	return nil
}

type wave3ResaleOfferInfo struct {
	Price        string
	Currency     string
	LowPrice     string
	HighPrice    string
	OfferCount   string
	Availability string
	Condition    string
	Seller       string
	URL          string
}

func wave3ResaleParseOffers(v any, baseURL string) []wave3ResaleOfferInfo {
	var out []wave3ResaleOfferInfo
	parseOne := func(m map[string]any) {
		if m == nil {
			return
		}
		cur := wave3ResaleValidCurrency(wave3ResaleStringVal(m["priceCurrency"]))
		var info wave3ResaleOfferInfo
		info.Currency = cur
		if _, pStr, _ := wave3ResaleFormatPrice(m["price"], cur); pStr != "" {
			info.Price = pStr
		} else if ps, okP := wave3ResaleNestedMap(m, "priceSpecification"), true; okP && ps != nil {
			if pCur := wave3ResaleFirstNonEmpty(cur, wave3ResaleValidCurrency(wave3ResaleStringVal(ps["priceCurrency"]))); pCur != "" {
				info.Currency = pCur
			}
			if _, pStr2, _ := wave3ResaleFormatPrice(ps["price"], info.Currency); pStr2 != "" {
				info.Price = pStr2
			}
		}
		if _, lp, _ := wave3ResaleFormatPrice(m["lowPrice"], cur); lp != "" {
			info.LowPrice = lp
		}
		if _, hp, _ := wave3ResaleFormatPrice(m["highPrice"], cur); hp != "" {
			info.HighPrice = hp
		}
		if f, ok := wave3ResaleFloatVal(m["offerCount"]); ok && f >= 0 {
			info.OfferCount = strconv.Itoa(int(f))
		}
		info.Availability = wave3ResaleCleanSchemaEnum(wave3ResaleStringVal(m["availability"]))
		info.Condition = wave3ResaleCleanSchemaEnum(wave3ResaleStringVal(m["itemCondition"]))
		info.Seller = wave3ResaleExtractBrandName(m["seller"])
		info.URL = SanitizeSchemaHTTPSURL(wave3ResaleStringVal(m["url"]), baseURL)
		if info.Price != "" || info.LowPrice != "" || info.Availability != "" || info.Condition != "" {
			out = append(out, info)
		}
	}
	switch tv := v.(type) {
	case map[string]any:
		if nested, hasNested := tv["offers"]; hasNested {
			out = append(out, wave3ResaleParseOffers(nested, baseURL)...)
		}
		if len(out) == 0 {
			parseOne(tv)
		}
	case []any:
		for _, el := range tv {
			if len(out) >= 12 {
				break
			}
			if em, ok := el.(map[string]any); ok {
				parseOne(em)
			}
		}
	}
	return out
}

func wave3ResaleTitleFromURLSlug(itemURL string) string {
	u, err := url.Parse(strings.TrimSpace(itemURL))
	if err != nil {
		return ""
	}
	p := strings.Trim(u.Path, "/")
	if p == "" {
		return ""
	}
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		p = p[idx+1:]
	}
	for _, ext := range []string{".html", ".htm", ".php"} {
		if strings.HasSuffix(strings.ToLower(p), ext) {
			p = p[:len(p)-len(ext)]
			break
		}
	}
	if strings.Contains(p, "%") {
		if unesc, uErr := url.PathUnescape(p); uErr == nil {
			p = unesc
		}
	}
	p = strings.NewReplacer("-", " ", "_", " ").Replace(p)
	tokens := strings.Fields(p)
	if len(tokens) == 0 {
		return ""
	}
	// Drop trailing Poshmark-style hex ID (e.g. 6a67deaeb6af921bbc5288a4) or numeric ID when descriptive words precede it.
	if len(tokens) >= 2 {
		last := tokens[len(tokens)-1]
		isHex := len(last) >= 12
		isDigits := len(last) >= 4
		for i := 0; i < len(last); i++ {
			c := last[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				isHex = false
			}
			if c < '0' || c > '9' {
				isDigits = false
			}
		}
		if isHex || isDigits {
			tokens = tokens[:len(tokens)-1]
		}
	}
	joined := strings.Join(tokens, " ")
	hasAlpha := false
	hasUpper := false
	for i := 0; i < len(joined); i++ {
		c := joined[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			hasAlpha = true
		}
		if c >= 'A' && c <= 'Z' {
			hasUpper = true
		}
	}
	if !hasAlpha {
		return ""
	}
	low := strings.ToLower(joined)
	switch low {
	case "listing", "item", "product", "women", "men", "category", "discover":
		return ""
	}
	if !hasUpper {
		joined = wave3ResaleCapitalizeWords(joined)
	}
	return SanitizeSchemaPlainField(joined, 200)
}

func wave3ResaleExtractItemList(ldObjs []map[string]any, baseURL string) ([]map[string]any, [][]string, []string) {
	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	pushItem := func(title, price, cur, cond, itemURL string) {
		if title == "" || len(recs) >= wave3ResaleMaxRecords {
			return
		}
		priceCell := "-"
		if price != "" {
			if cur != "" {
				priceCell = price + " " + cur
			} else {
				priceCell = price
			}
		}
		condCell := wave3ResaleFirstNonEmpty(cond, "-")
		rows = append(rows, []string{escapeDeclMarkdownBrackets(title), priceCell, condCell})
		rec := map[string]any{"title": title}
		if price != "" {
			rec["price"] = price
		}
		if cur != "" {
			rec["currency"] = cur
		}
		if cond != "" {
			rec["condition"] = cond
		}
		if itemURL != "" {
			rec["url"] = itemURL
			wave3ResaleAddLink(&links, seen, itemURL, baseURL)
		}
		recs = append(recs, rec)
	}

	for _, obj := range ldObjs {
		if !waveCommonHasJSONLDType(obj, "ItemList", "SearchResultsPage", "CollectionPage") {
			continue
		}
		var elems []any
		if arr, ok := obj["itemListElement"].([]any); ok {
			elems = arr
		} else if mainEnt := wave3ResaleNestedMap(obj, "mainEntity"); mainEnt != nil {
			if arr, ok := mainEnt["itemListElement"].([]any); ok {
				elems = arr
			}
		}
		for _, rawEl := range elems {
			if len(recs) >= wave3ResaleMaxRecords {
				break
			}
			el, ok := rawEl.(map[string]any)
			if !ok {
				continue
			}
			target := el
			if sub, okSub := el["item"].(map[string]any); okSub && sub != nil {
				target = sub
			}
			itemURL := wave3ResaleFirstNonEmpty(
				SanitizeSchemaHTTPSURL(wave3ResaleStringVal(target["url"]), baseURL),
				SanitizeSchemaHTTPSURL(wave3ResaleStringVal(el["url"]), baseURL),
			)
			title := wave3ResaleFirstNonEmpty(
				wave3ResalePlain(target["name"], 200),
				wave3ResalePlain(el["name"], 200),
				wave3ResalePlain(target["alternateName"], 200),
				wave3ResalePlain(el["alternateName"], 200),
			)
			if title == "" && itemURL != "" {
				title = wave3ResaleTitleFromURLSlug(itemURL)
			}
			var price, cur, cond string
			if offers := wave3ResaleParseOffers(target["offers"], baseURL); len(offers) > 0 {
				price = wave3ResaleFirstNonEmpty(offers[0].Price, offers[0].LowPrice)
				cur = offers[0].Currency
				cond = offers[0].Condition
			}
			pushItem(title, price, cur, cond, itemURL)
		}
	}
	return recs, rows, links
}

// ── #359 Reverb (`reverb_listing_json`, `reverb_search_json`) ────────────────────────────────────

// ── #361 Used Bikes Shopify + Upway Hydrogen (`used_bikes_shopify_html`) ───────────────────────

func wave3ResaleExtractUsedBikesHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	// Reject .js / .json paths that fall through to an HTML homepage/404 shell.
	if strings.HasSuffix(urlLower, ".js") || strings.HasSuffix(urlLower, ".json") ||
		strings.Contains(urlLower, ".js?") || strings.Contains(urlLower, ".json?") {
		return nil
	}
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 24)
	prod := wave3ResaleExtractJSONLDProduct(ldObjs)
	recsList, listRows, listLinks := wave3ResaleExtractItemList(ldObjs, baseURL)
	if prod == nil && len(recsList) == 0 {
		return nil
	}

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			slim := wave3ResaleSlimHTMLForDOM(rawHTML, 512*1024)
			doc = ParseHTMLDoc(slim, 512*1024)
		}
		return doc
	}
	title := waveCommonExtractDocTitle(nil, rawHTML, &wave3ResaleTitleOpts, true, false)
	if title == "" && (strings.Contains(rawHTML, "<h1") || strings.Contains(rawHTML, "<H1")) {
		title = waveCommonExtractDocTitle(ensureDoc(), rawHTML, &wave3ResaleTitleOpts, true, false)
	}

	if prod != nil {
		name := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["name"], 240), title)
		if name == "" {
			return nil
		}
		brand := wave3ResaleExtractBrandName(prod["brand"])
		sku := wave3ResalePlain(prod["sku"], 80)
		gtin := wave3ResaleValidGTIN(wave3ResaleFirstNonEmpty(
			wave3ResaleStringVal(prod["gtin13"]),
			wave3ResaleStringVal(prod["gtin12"]),
			wave3ResaleStringVal(prod["gtin"]),
		))
		desc := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["description"], 1800), waveCommonExtractMetaDesc(rawHTML))
		offers := wave3ResaleParseOffers(prod["offers"], baseURL)

		var bullets []string
		rec := map[string]any{"title": name}
		if brand != "" {
			bullets = append(bullets, "- **Brand**: "+brand)
			rec["brand"] = brand
		}
		if len(offers) > 0 {
			o := offers[0]
			if o.Price != "" {
				disp := o.Price
				if o.Currency != "" {
					disp += " " + o.Currency
					rec["currency"] = o.Currency
				}
				bullets = append(bullets, "- **Price**: "+disp)
				rec["price"] = o.Price
			}
			if o.Condition != "" {
				bullets = append(bullets, "- **Condition**: "+o.Condition)
				rec["condition"] = o.Condition
			}
			if o.Availability != "" {
				bullets = append(bullets, "- **Availability**: "+o.Availability)
			}
		}
		if sku != "" {
			bullets = append(bullets, "- **SKU**: "+sku)
			rec["sku"] = sku
		}
		if gtin != "" {
			bullets = append(bullets, "- **GTIN**: "+gtin)
			rec["gtin"] = gtin
		}

		// Collect bike/e-bike spec pairs from DOM (<dl> or <table>)
		var specRows [][]string
		if strings.Contains(rawHTML, "<dl") || strings.Contains(rawHTML, "<DL") || strings.Contains(rawHTML, "<table") || strings.Contains(rawHTML, "<TABLE") {
			if d := ensureDoc(); d != nil {
				dlMap := d.DLMap("dl")
				for _, k := range []string{"frame material", "frame size", "drivetrain", "motor", "battery", "mileage", "year", "wheel size", "weight", "condition"} {
					if v := SanitizeSchemaPlainField(dlMap[k], 120); v != "" {
						specRows = append(specRows, []string{wave3ResaleCapitalizeWords(k), v})
					}
				}
				if len(specRows) == 0 {
					for _, r := range d.TableRows("table") {
						if len(r) == 2 {
							k := SanitizeSchemaPlainField(r[0], 64)
							v := SanitizeSchemaPlainField(r[1], 140)
							if k != "" && v != "" {
								specRows = append(specRows, []string{k, v})
							}
						}
						if len(specRows) >= 20 {
							break
						}
					}
				}
			}
		}

		blocks := []string{"# " + name}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if len(specRows) > 0 {
			blocks = append(blocks, "## Specifications\n\n"+formatDeclarativeGFMTable([]string{"Spec", "Value"}, specRows))
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+desc)
		}
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       name,
			Description: sliceRunesMax(desc, 260),
			Author:      brand,
			Markdown:    strings.Join(blocks, "\n\n"),
			Records:     []map[string]any{rec},
		}
	}

	if len(recsList) > 0 {
		if title == "" {
			title = "Certified Pre-Owned Bikes"
		}
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Bike", "Price", "Condition"}, listRows)
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       title,
			Markdown:    md,
			Links:       listLinks,
			Records:     recsList,
		}
	}
	return nil
}

// ── Frozen wave3_prop_rest_ir.go HTML extractors ──
const (
	wave3PRIRMaxRecords = 30
)

var (
	wave3PRIRRxRent      = newLazyRegexp(`\$\s*([0-9][0-9,]*(?:\.[0-9]{2})?)(?:\s*(?:-|to|\x{2013})\s*\$?\s*([0-9][0-9,]*(?:\.[0-9]{2})?))?(?:\s*/\s*(?:mo|month))?`)
	wave3PRIRRxBeds      = newLazyRegexp(`(?i)\b(studio|\d+(?:\.\d+)?)\s*(?:bd|bed|beds|br|bedroom|bedrooms)\b`)
	wave3PRIRRxBaths     = newLazyRegexp(`(?i)\b(\d+(?:\.\d+)?)\s*(?:ba|bath|baths|bathroom|bathrooms)\b`)
	wave3PRIRRxSqft      = newLazyRegexp(`(?i)\b([0-9][0-9,]*(?:\s*-\s*[0-9][0-9,]*)?)\s*(?:sq\.?\s*ft\.?|sqft|sf)\b`)
	wave3PRIRRxBootstrap = newLazyRegexp(`__BOOTSTRAP_STATE__\s*=`)
	wave3PRIRRxQ4Date    = newLazyRegexp(`(\d{1,2}/\d{1,2}/\d{4}|\d{4}-\d{2}-\d{2}|(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\s+\d{1,2},\s+\d{4})`)
)

var wave3PRIRTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"forbidden", "listing not found", "property not found",
		"menu not found", "press release not found",
	},
	ExtraLoginSubstrings: []string{"resident portal login"},
}

var wave3PRIRNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound: true,
		RejectError1:       true,
		Reject404Dot:       true,
		RejectErrorAspx:    true,
	},
	Title:                   wave3PRIRTitleOpts,
	GateChallengePlatform:   true,
	ConditionalMaintMaxB:    48 * 1024,
	CheckLoginTitleMaxBytes: 48 * 1024,
	CheckPasswordWall:       true,
	PasswordRequireSmall:    true,
	SPAShellMaxBytes:        16384,
	ExtraSPAShellMarkers:    []string{"<ui-view></ui-view>"},
	ExtraRichBodyMarkers: []string{
		"<main", "__bootstrap_state__", "__nuxt_data__", "__apollo_state__",
	},
	HardBodyMarkers: []string{
		"cf-turnstile", "challenges.cloudflare.com/turnstile", "<title>just a moment",
		"page not found | appfolio", "window.kpsdk", "kp_uidz",
		"_incapsula_resource", "incapsula incident",
	},
	CustomCheck: func(_, rawHTML, _, _, title string, _ bool) bool {
		if title != "" && len(rawHTML) < 48*1024 && !hasJSONLDScriptToken(rawHTML) {
			norm := strings.ToLower(strings.TrimSpace(waveCommonCollapseSpace(title)))
			if strings.HasPrefix(norm, "resident portal login") {
				return true
			}
		}
		return false
	},
}

func wave3PRIRMatchesModePrefilter(mode, rawHTML, baseURL string) bool {
	probe256K := rawHTML
	if len(probe256K) > 256*1024 {
		probe256K = probe256K[:256*1024]
	}
	switch mode {
	case "multifamily_portals_html":
		return containsAnyFoldASCIIExtract(probe256K, "floorplan", "lease-term-wrap", "rentcafe", "entrata", "realpage", "activebuilding", "jonah systems", "apartmentcomplex")
	case "idx_broker_showcase_html":
		return containsAnyFoldASCIIExtract(baseURL, "idxbroker", "showcaseidx") ||
			containsAnyFoldASCIIExtract(probe256K, "showcaseidx", "idxbroker", "idx-results", "idx-details", "idx-listing", "idx-main", `id="idx-`, `id='idx-`, "sidx-", "data-mls", ".idx-")
	case "bentobox_html":
		return containsAnyFoldASCIIExtract(probe256K, "getbento.com", "bentobox", "bento-analytics", "bento-menu", "menu-section__header")
	case "square_toast_menu_html":
		return containsAnyFoldASCIIExtract(baseURL, ".square.site", "order.toasttab.com") ||
			containsAnyFoldASCIIExtract(probe256K, "__bootstrap_state__", "square-online-featureflags", "toasttab", "toast-menu")
	case "schema_menu_html":
		if !hasJSONLDScriptToken(rawHTML) {
			return false
		}
		probe512K := rawHTML
		if len(probe512K) > 512*1024 {
			probe512K = probe512K[:512*1024]
		}
		return containsAnyFoldASCIIExtract(probe512K, `"menu"`, `"menusection"`, `"menuitem"`, `"hasmenu"`, `"hasmenusection"`, `"hasmenuitem"`)
	case "q4_ir_html":
		return containsAnyFoldASCIIExtract(probe256K, "q4cdn.com", "q4web.com", "pressrelease.svc", "event.svc", "q4-ir", "module-news", "module-event", "irw-")
	case "ir_portal_pack_html":
		return containsAnyFoldASCIIExtract(probe256K, "wd_newsfeed", "wd_item_", "wd_script_id", "equisolve", "irwebsites", "nir-widget", "ir-news")
	case "company_newsrooms_html":
		return containsAnyFoldASCIIExtract(baseURL, "cision.com", "prowly.com", "prezly.com") ||
			containsAnyFoldASCIIExtract(probe256K, "prowly", "pr-story", "prezly", "cision", "prnewswire")
	default:
		return true
	}
}

// Wave3PropRestIRRunHTML executes a Category F/G/H HTML extractor and returns DeclarativePostFetchResult.
func frozenB45PropRestIRRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3PropRestIRHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3PRIRMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3PRIRMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3PRIRDefaultExtractorID(mode)
	}
	if !wave3PRIRMatchesModePrefilter(mode, rawHTML, baseURL) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, "", baseURL, &wave3PRIRNegShellOpts) {
		return nil
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "multifamily_portals_html":
		res = wave3PRIRExtractMultifamilyHTML(rawHTML, baseURL, extractorID)
	case "idx_broker_showcase_html":
		res = wave3PRIRExtractIDXShowcaseHTML(rawHTML, baseURL, extractorID)
	case "bentobox_html":
		res = wave3PRIRExtractBentoBoxHTML(rawHTML, baseURL, extractorID)
	case "square_toast_menu_html":
		res = wave3PRIRExtractSquareToastMenuHTML(rawHTML, baseURL, extractorID)
	case "schema_menu_html":
		res = wave3PRIRExtractSchemaMenuHTML(rawHTML, baseURL, extractorID)
	case "q4_ir_html":
		res = wave3PRIRExtractQ4IRHTML(rawHTML, baseURL, extractorID)
	case "ir_portal_pack_html":
		res = wave3PRIRExtractIRPortalPackHTML(rawHTML, baseURL, extractorID)
	case "company_newsrooms_html":
		res = wave3PRIRExtractCompanyNewsroomsHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

// ── Shared Hygiene & Parsing Helpers ──────────────────────────────────────────────────────────────

func wave3PRIRIntPtr(v int) *int    { return &v }
func wave3PRIRBoolPtr(v bool) *bool { return &v }

func wave3PRIRFinalizeResult(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3PRIRMaxRecords {
		if res.Total == nil {
			res.Total = wave3PRIRIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3PRIRMaxRecords]
		res.Returned = wave3PRIRIntPtr(len(res.Records))
		res.Truncated = wave3PRIRBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3PRIRContainsAny(lower string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}

func wave3PRIRFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3PRIRPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave3PRIRProbeLower(rawHTML string, maxBytes int) string {
	if len(rawHTML) > maxBytes {
		rawHTML = rawHTML[:maxBytes]
	}
	return asciiLowerExtractString(rawHTML)
}

func wave3PRIRAddLink(links *[]string, seen map[string]bool, raw, baseURL string) string {
	safe := SanitizeSchemaHTTPSURL(raw, baseURL)
	if safe == "" {
		return ""
	}
	if !seen[safe] {
		seen[safe] = true
		*links = append(*links, safe)
	}
	return safe
}

func wave3PRIRPageMeta(doc *HTMLDoc) (title, siteName, desc string) {
	if doc == nil {
		return "", "", ""
	}
	title = SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("h1"),
		doc.Text("title"),
	), 260)
	siteName = SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 180)
	desc = SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.AttrOf(`meta[name="description"]`, "content"),
	), 500)
	return title, siteName, desc
}

func wave3PRIRNodeAttr(n *HTMLNode, name string) string {
	if n == nil {
		return ""
	}
	return strings.TrimSpace(n.AttrOrEmpty(name))
}

func wave3PRIRExtractBalancedAfterRegex(rawHTML string, rx *lazyRegexp, maxBytes int) (map[string]any, string, bool) {
	loc := rx.FindStringIndex(rawHTML)
	if loc == nil {
		return nil, "", false
	}
	tail := rawHTML[loc[1]:]
	brace := strings.IndexByte(tail, '{')
	if brace < 0 || brace > 64 {
		return nil, "", false
	}
	rawJSON, _, okBal := ExtractBalancedJSONAt(tail, brace, maxBytes)
	if !okBal {
		return nil, "", false
	}
	parsed, ok := decodeJSONWithNumbers([]byte(rawJSON))
	if !ok {
		return nil, "", false
	}
	m, okM := parsed.(map[string]any)
	return m, rawJSON, okM
}

func wave3PRIRParsePriceSpec(text string) string {
	if m := wave3PRIRRxRent.FindStringSubmatch(text); len(m) >= 2 {
		if m[2] != "" {
			return "$" + m[1] + " - $" + m[2]
		}
		return "$" + m[1]
	}
	return ""
}

func wave3PRIRParsePropertySpecs(text string) (rent, beds, baths, sqft string) {
	rent = wave3PRIRParsePriceSpec(text)
	if m := wave3PRIRRxBeds.FindStringSubmatch(text); len(m) >= 2 {
		beds = m[1]
	}
	if m := wave3PRIRRxBaths.FindStringSubmatch(text); len(m) >= 2 {
		baths = m[1]
	}
	if m := wave3PRIRRxSqft.FindStringSubmatch(text); len(m) >= 2 {
		sqft = m[1]
	}
	return
}

// ── #253 multifamily-portals ──────────────────────────────────────────────────────────────────────

func wave3PRIRExtractMultifamilyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if strings.Contains(strings.ToLower(baseURL), ".ashx") {
		return nil
	}
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hasMarker := wave3PRIRContainsAny(lower,
		"floorplan-details",
		"lease-term-wrap",
		"rentcafe",
		"entrata",
		"realpage",
		"activebuilding",
		"jonah systems",
		"apartmentcomplex",
	) || (strings.Contains(lower, "floorplan") && wave3PRIRContainsAny(lower, "bed", "bath", "sq ft", "sqft", "$"))
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "Multifamily Floor Plans & Availability"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string

	// Parse JSON-LD ApartmentComplex / Apartment / FloorPlan if present
	if hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 40) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			if !waveCommonHasJSONLDType(obj, "ApartmentComplex", "Apartment", "FloorPlan", "Residence") {
				continue
			}
			name := wave3PRIRPlain(obj["name"], 200)
			if name == "" {
				continue
			}
			rec := map[string]any{"name": name, "source": "schema-multifamily"}
			if beds := wave3PRIRPlain(obj["numberOfBedrooms"], 32); beds != "" {
				rec["beds"] = beds
			}
			if baths := wave3PRIRPlain(obj["numberOfBathroomsTotal"], 32); baths != "" {
				rec["baths"] = baths
			}
			if u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL); u != "" {
				rec["url"] = u
			}
			records = append(records, rec)
			blocks = append(blocks, "### "+escapeDeclMarkdownBrackets(name))
		}
	}

	fpNodes := doc.Select(`.floorplan-details__toggle, .floorplan-card, .fp-card, .fp-row, [class*="floorplan-item"], .unit-card, .lease-term-wrap__item`, 60)
	seenFP := map[string]bool{}
	for _, node := range fpNodes {
		if len(records) >= wave3PRIRMaxRecords {
			break
		}
		txt := waveCommonCleanText(node.Text())
		if txt == "" {
			continue
		}
		name := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
			node.Text(`.floorplan-name, .fp-name, h2, h3, h4, .title`),
			node.AttrOrEmpty("data-floorplan-name"),
		), 180)
		rent, beds, baths, sqft := wave3PRIRParsePropertySpecs(txt)
		if name == "" {
			name = SanitizeSchemaPlainField(txt, 100)
		}
		if name == "" || seenFP[name] || (rent == "" && beds == "" && baths == "" && sqft == "") {
			continue
		}
		seenFP[name] = true
		var href string
		if a := node.First(`a[href]`); a != nil {
			href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(a, "href"), baseURL)
		}
		rec := map[string]any{"name": name, "source": "multifamily-dom"}
		if rent != "" {
			rec["rent"] = rent
		}
		if beds != "" {
			rec["beds"] = beds
		}
		if baths != "" {
			rec["baths"] = baths
		}
		if sqft != "" {
			rec["sqft"] = sqft
		}
		if href != "" {
			rec["url"] = href
		}
		records = append(records, rec)

		var meta []string
		if rent != "" {
			meta = append(meta, "Rent: "+rent)
		}
		if beds != "" {
			meta = append(meta, "Beds: "+beds)
		}
		if baths != "" {
			meta = append(meta, "Baths: "+baths)
		}
		if sqft != "" {
			meta = append(meta, "Sq Ft: "+sqft)
		}
		blocks = append(blocks, "### "+escapeDeclMarkdownBrackets(name)+"\n- "+strings.Join(meta, " | "))
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Community**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Floor Plans & Pricing\n\n"+strings.Join(blocks, "\n\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #254 idx-broker-showcase ──────────────────────────────────────────────────────────────────────

func wave3PRIRExtractIDXShowcaseHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hostLower := ""
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		hostLower = strings.ToLower(u.Hostname())
	}
	hasIDXHost := strings.Contains(hostLower, "idxbroker") || strings.Contains(hostLower, "showcaseidx")
	hasMarker := hasIDXHost || wave3PRIRContainsAny(lower,
		"showcaseidx",
		"idxbroker",
		"idx-results",
		"idx-details",
		"idx-listing",
		"idx-main",
		`id="idx-`,
		`id='idx-`,
		"sidx-",
		"data-mls",
		".idx-",
	)
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "IDX Real Estate Listings"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string
	var agentBullets []string

	if hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 40) {
			if waveCommonHasJSONLDType(obj, "RealEstateAgent", "Organization") {
				name := wave3PRIRPlain(obj["name"], 180)
				tel := wave3PRIRPlain(obj["telephone"], 60)
				if name != "" {
					agentBullets = append(agentBullets, "- **Brokerage / Agent**: "+escapeDeclMarkdownBlock(name))
				}
				if tel != "" {
					agentBullets = append(agentBullets, "- **Phone**: "+escapeDeclMarkdownBlock(tel))
				}
				if u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL); u != "" && len(records) == 0 {
					records = append(records, map[string]any{"name": wave3PRIRFirstNonEmpty(name, pageTitle), "telephone": tel, "url": u, "kind": "brokerage"})
				}
			}
			if waveCommonHasJSONLDType(obj, "RealEstateListing", "SingleFamilyResidence", "Product") && len(records) < wave3PRIRMaxRecords {
				name := wave3PRIRPlain(obj["name"], 200)
				price := ""
				if offers, ok := obj["offers"].(map[string]any); ok {
					price = wave3PRIRPlain(offers["price"], 40)
				}
				u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL)
				if name != "" {
					rec := map[string]any{"title": name, "kind": "listing"}
					if price != "" {
						rec["price"] = price
					}
					if u != "" {
						rec["url"] = u
					}
					records = append(records, rec)
					line := "### " + escapeDeclMarkdownBrackets(name)
					if u != "" {
						line = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(name), u)
					}
					if price != "" {
						line += "\n- Price: $" + price
					}
					blocks = append(blocks, line)
				}
			}
		}
	}

	cards := doc.Select(`.IDX-resultsCell, .idx-listing, .sidx-listing, .sidx-card, .property-listing, [data-mls]`, 60)
	for _, card := range cards {
		if len(records) >= wave3PRIRMaxRecords {
			break
		}
		txt := waveCommonCleanText(card.Text())
		if txt == "" {
			continue
		}
		addr := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
			card.Text(`.IDX-resultsAddress, .idx-address, .sidx-address, h2, h3`),
			card.AttrOrEmpty("data-address"),
		), 200)
		price, beds, baths, sqft := wave3PRIRParsePropertySpecs(txt)
		mls := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(card.AttrOrEmpty("data-mls"), card.Text(`.IDX-resultsMLS, .mls-number`)), 64)
		var href string
		if a := card.First(`a[href]`); a != nil {
			href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(a, "href"), baseURL)
		}
		if addr == "" {
			addr = SanitizeSchemaPlainField(txt, 120)
		}
		if addr == "" || (price == "" && beds == "" && mls == "" && href == "") {
			continue
		}
		rec := map[string]any{"title": addr, "kind": "listing"}
		if price != "" {
			rec["price"] = price
		}
		if beds != "" {
			rec["beds"] = beds
		}
		if baths != "" {
			rec["baths"] = baths
		}
		if sqft != "" {
			rec["sqft"] = sqft
		}
		if mls != "" {
			rec["mls"] = mls
		}
		if href != "" {
			rec["url"] = href
		}
		records = append(records, rec)

		hdr := "### " + escapeDeclMarkdownBrackets(addr)
		if href != "" {
			hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(addr), href)
		}
		var meta []string
		if price != "" {
			meta = append(meta, "Price: "+price)
		}
		if beds != "" {
			meta = append(meta, "Beds: "+beds)
		}
		if baths != "" {
			meta = append(meta, "Baths: "+baths)
		}
		if sqft != "" {
			meta = append(meta, "Sq Ft: "+sqft)
		}
		if mls != "" {
			meta = append(meta, "MLS: "+mls)
		}
		if len(meta) > 0 {
			blocks = append(blocks, hdr+"\n- "+strings.Join(meta, " | "))
		} else {
			blocks = append(blocks, hdr)
		}
	}

	if len(records) == 0 && len(agentBullets) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Site**: "+escapeDeclMarkdownBlock(siteName))
	}
	if len(agentBullets) > 0 {
		md = append(md, strings.Join(agentBullets, "\n"))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	if len(blocks) > 0 {
		md = append(md, "## Property Listings\n\n"+strings.Join(blocks, "\n\n"))
	}

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

func wave3PRIRExtractBentoBoxHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hasMarker := wave3PRIRContainsAny(lower,
		"getbento.com",
		"bentobox",
		"bento-analytics",
		"bento-menu",
	) || (strings.Contains(lower, "menu-section__header") && strings.Contains(lower, "menu-item__heading"))
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "BentoBox Restaurant Menu"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var sectionBlocks []string

	sections := doc.Select(`.menu-section`, 30)
	for _, sec := range sections {
		if len(records) >= wave3PRIRMaxRecords {
			break
		}
		secName := SanitizeSchemaPlainField(sec.Text(`.menu-section__header, h2, h3`), 160)
		var itemLines []string
		for _, item := range sec.Select(`.menu-item`, 40) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			name := SanitizeSchemaPlainField(item.Text(`.menu-item__heading--name, .menu-item__heading, h3, h4`), 180)
			if name == "" {
				continue
			}
			desc := SanitizeSchemaPlainField(item.Text(`.menu-item__details--description, .menu-description`), 300)
			price := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
				item.Text(`.menu-item__details--price`),
				wave3PRIRParsePriceSpec(item.Text()),
			), 40)
			rec := map[string]any{"name": name, "source": "bentobox"}
			if secName != "" {
				rec["section"] = secName
			}
			if price != "" {
				rec["price"] = price
			}
			if desc != "" {
				rec["description"] = desc
			}
			records = append(records, rec)
			line := "- **" + escapeDeclMarkdownBlock(name) + "**"
			if price != "" {
				line += " (" + price + ")"
			}
			if desc != "" {
				line += " — " + escapeDeclMarkdownBlock(desc)
			}
			itemLines = append(itemLines, line)
		}
		if len(itemLines) > 0 {
			if secName != "" {
				sectionBlocks = append(sectionBlocks, "### "+escapeDeclMarkdownBlock(secName)+"\n"+strings.Join(itemLines, "\n"))
			} else {
				sectionBlocks = append(sectionBlocks, strings.Join(itemLines, "\n"))
			}
		}
	}

	if len(records) == 0 {
		var itemLines []string
		for _, item := range doc.Select(`.menu-item`, 60) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			name := SanitizeSchemaPlainField(item.Text(`.menu-item__heading--name, .menu-item__heading`), 180)
			if name == "" {
				continue
			}
			desc := SanitizeSchemaPlainField(item.Text(`.menu-item__details--description`), 300)
			price := SanitizeSchemaPlainField(item.Text(`.menu-item__details--price`), 40)
			rec := map[string]any{"name": name, "source": "bentobox"}
			if price != "" {
				rec["price"] = price
			}
			if desc != "" {
				rec["description"] = desc
			}
			records = append(records, rec)
			line := "- **" + escapeDeclMarkdownBlock(name) + "**"
			if price != "" {
				line += " (" + price + ")"
			}
			if desc != "" {
				line += " — " + escapeDeclMarkdownBlock(desc)
			}
			itemLines = append(itemLines, line)
		}
		if len(itemLines) > 0 {
			sectionBlocks = append(sectionBlocks, strings.Join(itemLines, "\n"))
		}
	}

	var venueBullets []string
	if len(records) == 0 && hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 32) {
			if waveCommonHasJSONLDType(obj, "FoodEstablishment", "Restaurant", "Organization") {
				vName := wave3PRIRPlain(obj["name"], 180)
				vType := wave3PRIRFirstNonEmpty(normalizeSchemaTypesSchemaGo(obj["@type"])...)
				if vName != "" {
					venueBullets = append(venueBullets, "- **Venue**: "+escapeDeclMarkdownBlock(vName))
					if u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL); u != "" {
						records = append(records, map[string]any{"name": vName, "type": vType, "url": u, "source": "bentobox"})
					} else {
						records = append(records, map[string]any{"name": vName, "type": vType, "source": "bentobox"})
					}
				}
			}
		}
	}

	if len(records) == 0 && strings.Contains(lower, "getbento.com") {
		mainText := waveCommonCleanText(doc.Text(`main, h1, h2`))
		if len(mainText) >= 40 {
			records = append(records, map[string]any{"name": pageTitle, "source": "bentobox"})
			sectionBlocks = append(sectionBlocks, SanitizeSchemaPlainField(mainText, 800))
		}
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Restaurant / Site**: "+escapeDeclMarkdownBlock(siteName))
	}
	if len(venueBullets) > 0 {
		md = append(md, strings.Join(venueBullets, "\n"))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	if len(sectionBlocks) > 0 {
		md = append(md, "## Menu & Details\n\n"+strings.Join(sectionBlocks, "\n\n"))
	}

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #257 square-toast-menu ────────────────────────────────────────────────────────────────────────

func wave3PRIRExtractSquareToastMenuHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	baseLower := strings.ToLower(baseURL)

	isSquareRestaurant := (strings.Contains(rawHTML, "__BOOTSTRAP_STATE__") || strings.Contains(lower, "square-online-featureflags") || strings.Contains(baseLower, ".square.site")) &&
		(strings.Contains(rawHTML, `"selectedVertical":"restaurant"`) ||
			strings.Contains(rawHTML, `"selectedVertical": "restaurant"`) ||
			strings.Contains(rawHTML, `"quick-serve-restaurant"`) ||
			strings.Contains(rawHTML, "/shop/online-menu/") ||
			strings.Contains(baseLower, "/shop/online-menu/") ||
			strings.Contains(rawHTML, `"Online Menu"`))

	isToastMenu := (strings.Contains(baseLower, "order.toasttab.com") || strings.Contains(lower, "toasttab") || strings.Contains(lower, "toast-menu")) &&
		wave3PRIRContainsAny(lower, "menuitem", "menu-item", "menugroup", "menu-group", "ld+json", "__next_data__", `data-testid="menu`)

	if !isSquareRestaurant && !isToastMenu {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var bullets []string
	var sections []string

	if isSquareRestaurant {
		if boot, bootJSON, ok := wave3PRIRExtractBalancedAfterRegex(rawHTML, wave3PRIRRxBootstrap, 512_000); ok {
			if merchantID := wave3PRIRPlain(boot["squareMerchantId"], 120); merchantID != "" {
				bullets = append(bullets, "- **Square Merchant ID**: `"+merchantID+"`")
			}
			if vert := wave3PRIRPlain(wave3PRIRFirstNonEmpty(jsonScalarToString(boot["verticalV4"]), jsonScalarToString(boot["selectedVertical"])), 80); vert != "" {
				bullets = append(bullets, "- **Vertical**: `"+vert+"`")
			}
			if storeInfo, okSI := boot["storeInfo"].(map[string]any); okSI {
				if sn := wave3PRIRPlain(storeInfo["name"], 180); sn != "" && siteName == "" {
					siteName = sn
				}
				if cur := wave3PRIRPlain(storeInfo["currency"], 16); cur != "" {
					bullets = append(bullets, "- **Currency**: `"+cur+"`")
				}
				if sm := wave3PRIRPlain(storeInfo["store_mode"], 64); sm != "" {
					bullets = append(bullets, "- **Order Mode**: "+escapeDeclMarkdownBlock(sm))
				}
			}
			if cl, okCL := boot["commerceLinks"].(map[string]any); okCL {
				if cats, okCats := cl["categories"].(map[string]any); okCats {
					var catLines []string
					// Frozen-copy determinization: the shipped legacy ranged over the decoded Go map, so its
					// category order was random per run. Any order was a valid legacy output; iterate in
					// document order (the order the dslV2 spec and the golden use) so parity is stable.
					for _, catKey := range orderedKeysWithFallbackFmtGo([]byte(bootJSON), []string{"commerceLinks", "categories"}, cats) {
						rawCat := cats[catKey]
						if len(records) >= wave3PRIRMaxRecords {
							break
						}
						cm, okCM := rawCat.(map[string]any)
						if !okCM {
							continue
						}
						cn := wave3PRIRPlain(cm["name"], 160)
						cu := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(cm["site_link"]), baseURL)
						if cn == "" {
							continue
						}
						rec := map[string]any{"name": cn, "platform": "square-online-restaurant", "kind": "menu-category"}
						if cu != "" {
							rec["url"] = cu
							catLines = append(catLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(cn), cu))
						} else {
							catLines = append(catLines, "- "+escapeDeclMarkdownBlock(cn))
						}
						records = append(records, rec)
					}
					if len(catLines) > 0 {
						sections = append(sections, "## Menu Categories\n\n"+strings.Join(catLines, "\n"))
					}
				}
			}
		}
	}

	// Toast / Square DOM menu items & JSON-LD Menu/Product fallback
	if hasJSONLDScriptToken(rawHTML) {
		var ldBlocks []string
		wave3PRIRCollectMenuJSONLD(rawHTML, baseURL, &records, &links, seenLinks, &ldBlocks)
		if len(ldBlocks) > 0 {
			sections = append(sections, "## Menu Items\n\n"+strings.Join(ldBlocks, "\n"))
		}
	}

	if isToastMenu {
		var toastLines []string
		for _, item := range doc.Select(`[data-testid*="menu-item"], .menu-item, .item-card, [class*="menuItem"]`, 60) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			name := SanitizeSchemaPlainField(item.Text(`h3, h4, .item-name, [data-testid*="item-name"]`), 180)
			if name == "" {
				continue
			}
			price := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
				item.Text(`.price, [data-testid*="price"]`),
				wave3PRIRParsePriceSpec(item.Text()),
			), 40)
			desc := SanitizeSchemaPlainField(item.Text(`.description, p`), 300)
			rec := map[string]any{"name": name, "platform": "toast", "kind": "menu-item"}
			if price != "" {
				rec["price"] = price
			}
			if desc != "" {
				rec["description"] = desc
			}
			records = append(records, rec)
			line := "- **" + escapeDeclMarkdownBlock(name) + "**"
			if price != "" {
				line += " (" + price + ")"
			}
			if desc != "" {
				line += " — " + escapeDeclMarkdownBlock(desc)
			}
			toastLines = append(toastLines, line)
		}
		if len(toastLines) > 0 {
			sections = append(sections, "## Toast Online Menu\n\n"+strings.Join(toastLines, "\n"))
		}
	}

	if len(records) == 0 {
		return nil
	}
	if pageTitle == "" {
		pageTitle = wave3PRIRFirstNonEmpty(siteName, "Restaurant Online Menu")
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Restaurant**: "+escapeDeclMarkdownBlock(siteName))
	}
	if len(bullets) > 0 {
		md = append(md, strings.Join(bullets, "\n"))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, sections...)

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #258 schema-menu ──────────────────────────────────────────────────────────────────────────────

func wave3PRIRCollectMenuJSONLD(rawHTML, baseURL string, records *[]map[string]any, links *[]string, seenLinks map[string]bool, lines *[]string) bool {
	foundMenu := false
	objs := ExtractJSONLDObjects(rawHTML, 80)

	var visitMenuSection func(sec map[string]any, menuName string)
	var visitMenu func(menu map[string]any)

	addMenuItem := func(item map[string]any, sectionName string) {
		if len(*records) >= wave3PRIRMaxRecords {
			return
		}
		name := wave3PRIRPlain(item["name"], 180)
		if name == "" {
			return
		}
		desc := wave3PRIRPlain(item["description"], 300)
		price := ""
		currency := ""
		if offers, ok := item["offers"].(map[string]any); ok {
			price = wave3PRIRPlain(offers["price"], 40)
			currency = wave3PRIRPlain(offers["priceCurrency"], 16)
		}
		diet := wave3PRIRPlain(item["suitableForDiet"], 80)
		u := wave3PRIRAddLink(links, seenLinks, jsonScalarToString(item["url"]), baseURL)

		rec := map[string]any{"name": name, "kind": "MenuItem"}
		if sectionName != "" {
			rec["section"] = sectionName
		}
		if price != "" {
			rec["price"] = price
		}
		if currency != "" {
			rec["priceCurrency"] = currency
		}
		if desc != "" {
			rec["description"] = desc
		}
		if diet != "" {
			rec["diet"] = diet
		}
		if u != "" {
			rec["url"] = u
		}
		*records = append(*records, rec)

		line := "- **" + escapeDeclMarkdownBlock(name) + "**"
		if price != "" {
			if currency != "" {
				line += " (" + currency + " " + price + ")"
			} else {
				line += " ($" + price + ")"
			}
		}
		if desc != "" {
			line += " — " + escapeDeclMarkdownBlock(desc)
		}
		*lines = append(*lines, line)
	}

	visitMenuSection = func(sec map[string]any, menuName string) {
		foundMenu = true
		secName := wave3PRIRPlain(sec["name"], 160)
		secURL := wave3PRIRAddLink(links, seenLinks, jsonScalarToString(sec["url"]), baseURL)
		itemCount := 0
		if rawItems, ok := sec["hasMenuItem"]; ok {
			for _, it := range waveCommonAsSlice(rawItems) {
				if im, okIM := it.(map[string]any); okIM {
					addMenuItem(im, secName)
					itemCount++
				}
			}
		}
		if itemCount == 0 && secName != "" && len(*records) < wave3PRIRMaxRecords {
			rec := map[string]any{"name": secName, "kind": "MenuSection"}
			if menuName != "" {
				rec["menu"] = menuName
			}
			if secURL != "" {
				rec["url"] = secURL
			}
			*records = append(*records, rec)
			if secURL != "" {
				*lines = append(*lines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(secName), secURL))
			} else {
				*lines = append(*lines, "- "+escapeDeclMarkdownBlock(secName))
			}
		}
		if rawSubSecs, ok := sec["hasMenuSection"]; ok {
			for _, sub := range waveCommonAsSlice(rawSubSecs) {
				if sm, okSM := sub.(map[string]any); okSM {
					visitMenuSection(sm, menuName)
				}
			}
		}
	}

	visitMenu = func(menu map[string]any) {
		foundMenu = true
		menuName := wave3PRIRPlain(menu["name"], 160)
		if rawSecs, ok := menu["hasMenuSection"]; ok {
			for _, s := range waveCommonAsSlice(rawSecs) {
				if sm, okSM := s.(map[string]any); okSM {
					visitMenuSection(sm, menuName)
				}
			}
		}
		if rawItems, ok := menu["hasMenuItem"]; ok {
			for _, it := range waveCommonAsSlice(rawItems) {
				if im, okIM := it.(map[string]any); okIM {
					addMenuItem(im, menuName)
				}
			}
		}
		if len(*records) == 0 && menuName != "" {
			rec := map[string]any{"name": menuName, "kind": "Menu"}
			if u := wave3PRIRAddLink(links, seenLinks, jsonScalarToString(menu["url"]), baseURL); u != "" {
				rec["url"] = u
			}
			*records = append(*records, rec)
			*lines = append(*lines, "- "+escapeDeclMarkdownBlock(menuName))
		}
	}

	for _, obj := range objs {
		if waveCommonHasJSONLDType(obj, "Menu") {
			visitMenu(obj)
		} else if waveCommonHasJSONLDType(obj, "MenuSection") {
			visitMenuSection(obj, "")
		} else if waveCommonHasJSONLDType(obj, "MenuItem") {
			foundMenu = true
			addMenuItem(obj, "")
		} else if hm, ok := obj["hasMenu"]; ok && hm != nil {
			for _, entry := range waveCommonAsSlice(hm) {
				if mm, okMM := entry.(map[string]any); okMM {
					visitMenu(mm)
				}
			}
		}
	}
	return foundMenu && len(*records) > 0
}

func wave3PRIRExtractSchemaMenuHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !hasJSONLDScriptToken(rawHTML) {
		return nil
	}
	lower := wave3PRIRProbeLower(rawHTML, 512*1024)
	if !wave3PRIRContainsAny(lower, `"menu"`, `"menusection"`, `"menuitem"`, `"hasmenu"`, `"hasmenusection"`, `"hasmenuitem"`) {
		return nil
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var lines []string
	if !wave3PRIRCollectMenuJSONLD(rawHTML, baseURL, &records, &links, seenLinks, &lines) {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "Restaurant Menu"
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Restaurant**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Menu\n\n"+strings.Join(lines, "\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #259 q4-ir ────────────────────────────────────────────────────────────────────────────────────

func wave3PRIRExtractQ4IRHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hasMarker := wave3PRIRContainsAny(lower,
		"q4cdn.com",
		"q4web.com",
		"pressrelease.svc",
		"event.svc",
		"q4-ir",
		"module-news",
		"module-event",
		"irw-",
	)
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "Investor Relations"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string

	if hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 40) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			if !waveCommonHasJSONLDType(obj, "NewsArticle", "Article", "Event", "Report") {
				continue
			}
			title := wave3PRIRPlain(wave3PRIRFirstNonEmpty(jsonScalarToString(obj["headline"]), jsonScalarToString(obj["name"])), 240)
			if title == "" {
				continue
			}
			dateStr := wave3PRIRPlain(wave3PRIRFirstNonEmpty(jsonScalarToString(obj["datePublished"]), jsonScalarToString(obj["startDate"])), 64)
			u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL)
			rec := map[string]any{"title": title, "source": "q4-ir"}
			if dateStr != "" {
				rec["date"] = dateStr
			}
			if u != "" {
				rec["url"] = u
			}
			records = append(records, rec)
			hdr := "### " + escapeDeclMarkdownBrackets(title)
			if u != "" {
				hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), u)
			}
			if dateStr != "" {
				hdr += "\n- Date: " + dateStr
			}
			blocks = append(blocks, hdr)
		}
	}

	if len(records) == 0 {
		for _, item := range doc.Select(`.module_item, .module-news_item, .module-event_item, .irw-news-item, article`, 60) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			title := SanitizeSchemaPlainField(item.Text(`.module_headline, .module-news_title, .module-event_title, h2, h3, a`), 240)
			if title == "" {
				continue
			}
			dateStr := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
				item.Text(`.module_date-text, .module-news_date, time`),
				wave3PRIRRxQ4Date.FindString(item.Text()),
			), 64)
			href := ""
			if a := item.First(`a[href]`); a != nil {
				href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(a, "href"), baseURL)
			}
			rec := map[string]any{"title": title, "source": "q4-ir"}
			if dateStr != "" {
				rec["date"] = dateStr
			}
			if href != "" {
				rec["url"] = href
			}
			records = append(records, rec)
			hdr := "### " + escapeDeclMarkdownBrackets(title)
			if href != "" {
				hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), href)
			}
			if dateStr != "" {
				hdr += "\n- Date: " + dateStr
			}
			blocks = append(blocks, hdr)
		}
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Company**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Investor Releases & Events\n\n"+strings.Join(blocks, "\n\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #260 ir-portal-pack ───────────────────────────────────────────────────────────────────────────

func wave3PRIRExtractIRPortalPackHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hasMarker := wave3PRIRContainsAny(lower,
		"wd_newsfeed",
		"wd_item_",
		"wd_script_id",
		"equisolve",
		"irwebsites",
		"nir-widget",
		"ir-news",
	)
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "Investor Relations Portal"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string

	// Discover RSS feed links
	for _, linkEl := range doc.Select(`link[type="application/rss+xml"], link[type="application/atom+xml"]`, 10) {
		wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(linkEl, "href"), baseURL)
	}

	// Notified / Intrado (`wd_item`), Nasdaq IR (`nir-news`), Equisolve release rows
	for _, item := range doc.Select(`.wd_item, .wd_newsfeed_releases .wd_item, .nir-widget--news .nir-widget--list .nir-widget--item, .press-release-item, article`, 60) {
		if len(records) >= wave3PRIRMaxRecords {
			break
		}
		title := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
			item.Text(`.wd_title, .nir-widget--news--headline, h2, h3`),
			item.Text(`a`),
		), 240)
		if title == "" {
			continue
		}
		dateStr := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
			item.Text(`.wd_date, .nir-widget--news--date-time, time`),
			wave3PRIRRxQ4Date.FindString(item.Text()),
		), 64)
		summary := SanitizeSchemaPlainField(item.Text(`.wd_subtitle, .wd_summary, p`), 300)
		href := ""
		if a := item.First(`.wd_title a, a[href]`); a != nil {
			href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(a, "href"), baseURL)
		}
		rec := map[string]any{"title": title, "source": "ir-portal-pack"}
		if dateStr != "" {
			rec["date"] = dateStr
		}
		if href != "" {
			rec["url"] = href
		}
		if summary != "" {
			rec["summary"] = summary
		}
		records = append(records, rec)

		hdr := "### " + escapeDeclMarkdownBrackets(title)
		if href != "" {
			hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), href)
		}
		if dateStr != "" {
			hdr += "\n- Date: " + dateStr
		}
		if summary != "" {
			hdr += "\n" + escapeDeclMarkdownBlock(summary)
		}
		blocks = append(blocks, hdr)
	}

	// JSON-LD Corporation / NewsArticle fallback (e.g. Equisolve IR homepages)
	if len(records) == 0 && hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 32) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			if !waveCommonHasJSONLDType(obj, "Corporation", "Organization", "NewsArticle", "WebSite") {
				continue
			}
			name := wave3PRIRPlain(wave3PRIRFirstNonEmpty(jsonScalarToString(obj["headline"]), jsonScalarToString(obj["name"])), 240)
			if name == "" {
				continue
			}
			u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL)
			ticker := wave3PRIRPlain(obj["tickerSymbol"], 32)
			rec := map[string]any{"name": name, "source": "ir-portal-pack"}
			if ticker != "" {
				rec["ticker"] = ticker
			}
			if u != "" {
				rec["url"] = u
			}
			records = append(records, rec)
			line := "- **" + escapeDeclMarkdownBlock(name) + "**"
			if ticker != "" {
				line += " (`" + ticker + "`)"
			}
			if u != "" {
				line += " — " + u
			}
			blocks = append(blocks, line)
		}
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Company**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Investor News & Releases\n\n"+strings.Join(blocks, "\n\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #261 company-newsrooms ────────────────────────────────────────────────────────────────────────

func wave3PRIRExtractCompanyNewsroomsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hostLower := ""
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		hostLower = strings.ToLower(u.Hostname())
	}
	hasMarker := strings.Contains(hostLower, "cision.com") ||
		strings.Contains(hostLower, "prowly.com") ||
		strings.Contains(hostLower, "prezly.com") ||
		wave3PRIRContainsAny(lower,
			"prowly",
			"pr-story",
			"prezly",
			"theme-assets.prezly.com",
			"news.cision.com",
			"multimedia.cision.com",
			"cision.com",
			"cision-",
			"cision_",
			"cisionweb",
			"prnewswire",
			"powered by cision",
		)
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "Company Newsroom"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string

	// Discover RSS/Atom feed links
	for _, linkEl := range doc.Select(`link[type="application/rss+xml"], link[type="application/atom+xml"]`, 10) {
		wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(linkEl, "href"), baseURL)
	}

	// JSON-LD NewsArticle / Article
	if hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 40) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			if !waveCommonHasJSONLDType(obj, "NewsArticle", "Article", "BlogPosting") {
				continue
			}
			title := wave3PRIRPlain(wave3PRIRFirstNonEmpty(jsonScalarToString(obj["headline"]), jsonScalarToString(obj["name"])), 240)
			if title == "" {
				continue
			}
			dateStr := wave3PRIRPlain(obj["datePublished"], 64)
			desc := wave3PRIRPlain(obj["description"], 300)
			u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL)
			rec := map[string]any{"title": title, "source": "company-newsrooms"}
			if dateStr != "" {
				rec["publishedAt"] = dateStr
			}
			if u != "" {
				rec["url"] = u
			}
			if desc != "" {
				rec["description"] = desc
			}
			records = append(records, rec)
			hdr := "### " + escapeDeclMarkdownBrackets(title)
			if u != "" {
				hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), u)
			}
			if dateStr != "" {
				hdr += "\n- Published: " + dateStr
			}
			if desc != "" {
				hdr += "\n" + escapeDeclMarkdownBlock(desc)
			}
			blocks = append(blocks, hdr)
		}
	}

	// Prowly (.pr-story), Prezly (story-card), Cision (.release-item / .container-card / .card-information / article)
	if len(records) == 0 {
		extractCardItems := func(selector string) {
			for _, item := range doc.Select(selector, 60) {
				if len(records) >= wave3PRIRMaxRecords {
					break
				}
				title := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
					item.Text(`.pr-story-title, .pr-story__header, .card-information h2, .card-information h3, .card-information h4, .card-information h5, .card-information .title, .card-information .headline, h2, h3, h4, h5`),
					item.Text(`.card-information a, a`),
				), 240)
				if title == "" {
					continue
				}
				dateStr := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
					item.Text(`time, .date, .published-at, .card-information time, .card-information .date`),
					wave3PRIRRxQ4Date.FindString(item.Text()),
				), 64)
				summary := SanitizeSchemaPlainField(item.Text(`p, .summary, .pr-story-lead, .pr-story__lead, .card-information p`), 300)
				href := ""
				if a := item.First(`a[href]`); a != nil {
					href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(a, "href"), baseURL)
				} else if item.Tag() == "a" {
					href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(item, "href"), baseURL)
				}
				rec := map[string]any{"title": title, "source": "company-newsrooms"}
				if dateStr != "" {
					rec["publishedAt"] = dateStr
				}
				if href != "" {
					rec["url"] = href
				}
				if summary != "" {
					rec["description"] = summary
				}
				records = append(records, rec)
				hdr := "### " + escapeDeclMarkdownBrackets(title)
				if href != "" {
					hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), href)
				}
				if dateStr != "" {
					hdr += "\n- Published: " + dateStr
				}
				if summary != "" {
					hdr += "\n" + escapeDeclMarkdownBlock(summary)
				}
				blocks = append(blocks, hdr)
			}
		}
		extractCardItems(`.pr-story, .story-card, [class*="StoryCard"], .release-item, .cision-article, .container-card, article`)
		if len(records) == 0 {
			extractCardItems(`.card-information`)
		}
	}

	// Prezly Next.js __NEXT_DATA__ stories fallback
	if len(records) == 0 && strings.Contains(rawHTML, "__NEXT_DATA__") {
		if nd := waveCommonExtractNextDataObj(rawHTML); nd != nil {
			if props, okP := nd["props"].(map[string]any); okP {
				if pageProps, okPP := props["pageProps"].(map[string]any); okPP {
					if stories, okS := pageProps["stories"].([]any); okS {
						for _, st := range stories {
							if len(records) >= wave3PRIRMaxRecords {
								break
							}
							sm, okSM := st.(map[string]any)
							if !okSM {
								continue
							}
							title := wave3PRIRPlain(sm["title"], 240)
							if title == "" {
								continue
							}
							dateStr := wave3PRIRPlain(sm["published_at"], 64)
							sub := wave3PRIRPlain(sm["subtitle"], 300)
							u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(sm["url"]), baseURL)
							rec := map[string]any{"title": title, "source": "company-newsrooms"}
							if dateStr != "" {
								rec["publishedAt"] = dateStr
							}
							if u != "" {
								rec["url"] = u
							}
							if sub != "" {
								rec["description"] = sub
							}
							records = append(records, rec)
							hdr := "### " + escapeDeclMarkdownBrackets(title)
							if u != "" {
								hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), u)
							}
							blocks = append(blocks, hdr)
						}
					}
				}
			}
		}
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Newsroom**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Stories & Press Releases\n\n"+strings.Join(blocks, "\n\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── Frozen wave3_cycling_oems.go HTML extractors ──
const (
	wave3CyclingMaxRecords   = 25
	wave3CyclingMaxBodyChars = 32000
)

var (
	wave3CyclingTitleOpts = waveNegativeTitleOpts{
		ExtraNotFoundWordTokens: []string{"403", "429", "forbidden", "uh oh!"},
		ExtraGenericTitles: []string{
			"search", "99spokes", "99 spokes", "geometrygeeks", "geometry geeks",
			"ulproductiq", "ul productiq", "ulproduct iq", "ul product iq", "saferproducts",
		},
	}
	wave3CyclingNegShellOpts = waveNegativeShellOpts{
		GateChallengePlatform: true,
		GateTurnstileBodyMaxB: 1, // original wave3_cycling_oems did not hard-block challenge-platform/cf-turnstile
		CheckOGURL404:         true,
		SPAShellMaxBytes:      0,
		UseRootDivRegex:       true,
		IncludeMainContentDiv: true,
		URL: waveNegativeURLOpts{
			RejectPageNotFound: true,
			RejectError1:       true,
			RejectErrorAspx:    true,
			RejectLoginPaths:   true,
			ExtraURLSubstrings: []string{"/404-error-page"},
		},
		Title: wave3CyclingTitleOpts,
		HardBodyMarkers: []string{
			"cf-mitigated", "sorry, you have been blocked", "you have been blocked",
			"<title>just a moment...</title>", "warning: blocked - ul prospector",
			"cname cross-user banned", "error from cloudfront",
			"the request could not be satisfied", "the requested url was rejected",
			"your support id is", "geo.captcha-delivery.com", "captcha-delivery.com",
			"vercel security checkpoint", "failed to verify your browser",
			"scheduled maintenance", "down for maintenance",
			"site is currently under maintenance", "temporarily unavailable",
			"no http resource was found", "404 error page",
		},
		CustomCheck: func(mode, rawHTML, probeLower, _ string, _ string, _ bool) bool {
			if mode != "geometrygeeks_99spokes_html" {
				return false
			}
			hasEmptyNextDiv := strings.Contains(probeLower, `<div id="__next"></div>`)
			if !hasEmptyNextDiv && len(rawHTML) > 65536 {
				hasEmptyNextDiv = indexFoldASCIIExtract(rawHTML[65536:], `<div id="__next"></div>`) >= 0
			}
			if !hasEmptyNextDiv {
				return false
			}
			hasGeoPayload := strings.Contains(probeLower, "<table") ||
				strings.Contains(probeLower, "<h1") ||
				strings.Contains(probeLower, "bike-geometry-table") ||
				strings.Contains(probeLower, `"reach"`) ||
				strings.Contains(probeLower, `"geometry"`)
			if !hasGeoPayload && len(rawHTML) > 65536 {
				tail := rawHTML[65536:]
				hasGeoPayload = indexFoldASCIIExtract(tail, "<table") >= 0 ||
					indexFoldASCIIExtract(tail, "<h1") >= 0 ||
					indexFoldASCIIExtract(tail, "bike-geometry-table") >= 0 ||
					indexFoldASCIIExtract(tail, `"reach"`) >= 0 ||
					indexFoldASCIIExtract(tail, `"geometry"`) >= 0
			}
			return !hasGeoPayload
		},
	}
	wave3CyclingRxEbikeClass  = newLazyRegexp(`(?i)\b(Class\s*[123](?:\s*/\s*[123])?)\b`)
	wave3CyclingRxULStandard  = newLazyRegexp(`(?i)\b((?:ANSI/CAN/)?UL\s*(?:2849|2271|2272|2580|1642|2054|94))\b`)
	wave3CyclingRxULFileNum   = newLazyRegexp(`\b(E\d{5,7})\b`)
	wave3CyclingRxULCCN       = newLazyRegexp(`(?i)\b(?:CCN|Category\s*Control\s*Number)\s*[:\-]?\s*([A-Z]{4}\d?)\b`)
	wave3CyclingRxStatuteCite = newLazyRegexp(`(?i)\b(Minn\.\s*Stat\.\s*§?\s*\d+\.\d+|RCW\s+\d+\.\d+\.\d+|C\.R\.S\.?\s*§?\s*\d+-\d+-\d+|Cal\.\s*Veh\.\s*Code\s*§?\s*\d+(?:\.\d+)?|\d+\s+U\.S\.C\.\s*§?\s*\d+|16\s+CFR\s+(?:Part\s+)?\d+)\b`)
	wave3CyclingRxStateName   = newLazyRegexp(`\b(Alabama|Alaska|Arizona|Arkansas|California|Colorado|Connecticut|Delaware|Florida|Georgia|Hawaii|Idaho|Illinois|Indiana|Iowa|Kansas|Kentucky|Louisiana|Maine|Maryland|Massachusetts|Michigan|Minnesota|Mississippi|Missouri|Montana|Nebraska|Nevada|New Hampshire|New Jersey|New Mexico|New York|North Carolina|North Dakota|Ohio|Oklahoma|Oregon|Pennsylvania|Rhode Island|South Carolina|South Dakota|Tennessee|Texas|Utah|Vermont|Virginia|Washington|West Virginia|Wisconsin|Wyoming)\b`)
)

// Wave3CyclingOEMsRunHTML executes a Category O2 HTML extractor and returns DeclarativePostFetchResult.
func frozenB45CyclingOEMsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3CyclingOEMsHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := wave3CyclingStdHTMLMaxBytes
	switch mode {
	case "qbp_frame_brands_html", "mtb_geometry_brands_html", "e_bike_state_laws_html":
		maxHTML = wave3CyclingMaxHTMLBytes
	}
	if len(rawHTML) > maxHTML {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, maxHTML)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	if !wave3CyclingMatchesModePrefilter(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, &wave3CyclingNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3CyclingDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "qbp_frame_brands_html":
		res = wave3CyclingExtractQBPFrameHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "mtb_geometry_brands_html":
		res = wave3CyclingExtractMTBGeometryHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "geometrygeeks_99spokes_html":
		res = wave3CyclingExtractGeometryGeeks99SpokesHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "sheldon_brown_html":
		res = wave3CyclingExtractSheldonBrownHTML(rawHTML, baseURL, extractorID)
	case "ul_product_iq_html":
		res = wave3CyclingExtractULProductIQHTML(rawHTML, baseURL, extractorID)
	case "e_bike_state_laws_html":
		res = wave3CyclingExtractEBikeStateLawsHTML(rawHTML, baseURL, urlLower, extractorID)
	case "cpsc_ebike_incidents_html":
		res = wave3CyclingExtractCPSCPublicSearchHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3CyclingFinalizePostFetch(res)
}

// ── Prefilters & Shared Negative-Shell Guards ───────────────────────────────────────────────────

func wave3CyclingMatchesModePrefilter(mode, rawHTML, probeLower, urlLower string) bool {
	switch mode {
	case "qbp_frame_brands_html":
		return strings.Contains(urlLower, "surlybikes.com") ||
			strings.Contains(urlLower, "salsacycles.com") ||
			strings.Contains(urlLower, "allcitycycles.com") ||
			strings.Contains(urlLower, "retiredbrandresources.com") ||
			strings.Contains(probeLower, "surly") ||
			strings.Contains(probeLower, "salsa") ||
			strings.Contains(probeLower, "all-city") ||
			hasJSONLDScriptToken(probeLower) ||
			strings.Contains(probeLower, "<table")
	case "mtb_geometry_brands_html":
		return strings.Contains(urlLower, "yeticycles.com") ||
			strings.Contains(urlLower, "ibiscycles.com") ||
			strings.Contains(urlLower, "pivotcycles.com") ||
			strings.Contains(urlLower, "transitionbikes.com") ||
			strings.Contains(urlLower, "revelbikes.com") ||
			strings.Contains(probeLower, "__nuxt") ||
			strings.Contains(probeLower, "reach") ||
			strings.Contains(probeLower, "stack") ||
			strings.Contains(probeLower, "wheelbase") ||
			hasJSONLDScriptToken(probeLower) ||
			strings.Contains(probeLower, "<table")
	case "geometrygeeks_99spokes_html":
		return strings.Contains(urlLower, "geometrygeeks.bike") ||
			strings.Contains(urlLower, "99spokes.com") ||
			strings.Contains(probeLower, "bike-geometry-table") ||
			strings.Contains(probeLower, "geometry geeks") ||
			strings.Contains(probeLower, "99 spokes") ||
			strings.Contains(probeLower, "99spokes") ||
			strings.Contains(probeLower, "__next_data__")
	case "sheldon_brown_html":
		return strings.Contains(urlLower, "sheldonbrown.com") ||
			strings.Contains(probeLower, "sheldon brown") ||
			strings.Contains(probeLower, "<table") ||
			strings.Contains(probeLower, "<dl")
	case "ul_product_iq_html":
		return strings.Contains(urlLower, "iq.ul.com") ||
			strings.Contains(urlLower, "productiq.ulprospector.com") ||
			strings.Contains(urlLower, "iq.ulprospector.com") ||
			strings.Contains(probeLower, "ul iq") ||
			strings.Contains(probeLower, "product iq") ||
			strings.Contains(probeLower, "ul 2849") ||
			strings.Contains(probeLower, "ul 2271")
	case "e_bike_state_laws_html":
		return strings.Contains(urlLower, "ncsl.org") ||
			strings.Contains(urlLower, "revisor.mn.gov") ||
			strings.Contains(urlLower, "app.leg.wa.gov") ||
			strings.Contains(urlLower, "content.leg.colorado.gov") ||
			strings.Contains(urlLower, "leg.colorado.gov") ||
			strings.Contains(probeLower, "electric bicycle") ||
			strings.Contains(probeLower, "e-bike") ||
			strings.Contains(probeLower, "ncsl")
	case "cpsc_ebike_incidents_html":
		return strings.Contains(urlLower, "saferproducts.gov") ||
			strings.Contains(probeLower, "saferproducts") ||
			strings.Contains(probeLower, "incident") ||
			strings.Contains(probeLower, "<table")
	default:
		return false
	}
}

// ── Shared Extraction Utilities ─────────────────────────────────────────────────────────────────

func wave3CyclingStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3CyclingPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3CyclingStringVal(v), maxLen)
}

func wave3CyclingFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3CyclingAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

type wave3CyclingProductJSONLD struct {
	Name         string
	Brand        string
	SKU          string
	Price        string
	Currency     string
	Availability string
	Description  string
	URL          string
}

func wave3CyclingSlimHTMLForDOM(rawHTML string, maxBytes int) string {
	slim := stripScriptsAndStylesDeclHTML(rawHTML)
	if maxBytes > 0 && len(slim) > maxBytes {
		slim = truncateUTF8SafeFullDocGo(slim, maxBytes)
	}
	return slim
}

func wave3CyclingParsePrice(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return ""
	}
	rawNum := waveCommonExtractPriceNum(cleaned)
	if rawNum == "" {
		return ""
	}
	numStr := strings.ReplaceAll(rawNum, ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val <= 0 || val > 1000000 {
		return ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64)
}

func wave3CyclingExtractProductJSONLD(nodes []map[string]any, baseURL string) *wave3CyclingProductJSONLD {
	for _, obj := range nodes {
		if !waveCommonHasJSONLDType(obj, "Product", "IndividualProduct", "ProductGroup", "Vehicle") {
			continue
		}
		p := &wave3CyclingProductJSONLD{
			Name:        wave3CyclingPlain(obj["name"], 240),
			SKU:         wave3CyclingPlain(obj["sku"], 80),
			Description: wave3CyclingPlain(obj["description"], 800),
			URL:         SanitizeSchemaHTTPSURL(wave3CyclingStringVal(obj["url"]), baseURL),
		}
		switch b := obj["brand"].(type) {
		case string:
			p.Brand = wave3CyclingPlain(b, 120)
		case map[string]any:
			p.Brand = wave3CyclingPlain(b["name"], 120)
		}
		extractOffer := func(om map[string]any) {
			if om == nil {
				return
			}
			if p.Price == "" {
				p.Price = wave3CyclingFirstNonEmpty(
					wave3CyclingParsePrice(wave3CyclingStringVal(om["price"])),
					wave3CyclingParsePrice(wave3CyclingStringVal(om["lowPrice"])),
				)
			}
			if p.Currency == "" {
				cur := strings.ToUpper(wave3CyclingPlain(om["priceCurrency"], 8))
				if len(cur) == 3 {
					p.Currency = cur
				}
			}
			if p.Availability == "" {
				avail := wave3CyclingStringVal(om["availability"])
				if idx := strings.LastIndexAny(avail, "/:"); idx >= 0 {
					avail = avail[idx+1:]
				}
				p.Availability = wave3CyclingPlain(avail, 48)
			}
		}
		switch off := obj["offers"].(type) {
		case map[string]any:
			extractOffer(off)
		case []any:
			for _, item := range off {
				if om, ok := item.(map[string]any); ok {
					extractOffer(om)
					if p.Price != "" {
						break
					}
				}
			}
		}
		if p.Name != "" || p.SKU != "" || p.Price != "" {
			return p
		}
	}
	return nil
}

func wave3CyclingExtractHTMLTables(doc *HTMLDoc, selector string, maxTables, maxRows, maxCols int) ([]string, [][][]string) {
	if doc == nil {
		return nil, nil
	}
	tables := doc.Select(selector, maxTables*2)
	var rendered []string
	var parsed [][][]string
	for _, tbl := range tables {
		if len(rendered) >= maxTables {
			break
		}
		rows := tbl.TableRows()
		if len(rows) < 2 {
			continue
		}
		// Skip single-row noscript warnings or empty layout tables.
		var cleanRows [][]string
		for _, r := range rows {
			if len(r) == 0 {
				continue
			}
			joined := strings.ToLower(strings.Join(r, " "))
			if strings.Contains(joined, "must use a web browser") || strings.Contains(joined, "add to compare") {
				continue
			}
			cleanRows = append(cleanRows, r)
		}
		if len(cleanRows) < 2 {
			continue
		}
		headers := cleanRows[0]
		cols := len(headers)
		if cols == 0 {
			continue
		}
		if cols > maxCols {
			cols = maxCols
		}
		cleanHdr := make([]string, cols)
		nonEmptyHdr := 0
		for i := 0; i < cols; i++ {
			cleanHdr[i] = SanitizeSchemaPlainField(headers[i], 64)
			if cleanHdr[i] == "" {
				if i == 0 {
					cleanHdr[i] = "Metric"
				} else {
					cleanHdr[i] = fmt.Sprintf("Col %d", i+1)
				}
			} else {
				nonEmptyHdr++
			}
		}
		if nonEmptyHdr == 0 && cols < 2 {
			continue
		}
		var dataRows [][]string
		for i := 1; i < len(cleanRows) && len(dataRows) < maxRows; i++ {
			r := cleanRows[i]
			dr := make([]string, cols)
			nonEmpty := false
			for c := 0; c < cols; c++ {
				if c < len(r) {
					dr[c] = SanitizeSchemaPlainField(r[c], 120)
					if dr[c] != "" {
						nonEmpty = true
					}
				}
			}
			if nonEmpty {
				dataRows = append(dataRows, dr)
			}
		}
		if len(dataRows) == 0 {
			continue
		}
		rendered = append(rendered, formatDeclarativeGFMTable(cleanHdr, dataRows))
		allRows := append([][]string{cleanHdr}, dataRows...)
		parsed = append(parsed, allRows)
	}
	return rendered, parsed
}

func wave3CyclingExtractBodyProse(doc *HTMLDoc, baseURL string) (string, []string) {
	if doc == nil {
		return "", nil
	}
	var container *HTMLNode
	for _, sel := range []string{"main", "article", "[role='main']", ".article-body", ".content", "body"} {
		if c := doc.First(sel); c != nil {
			container = c
			break
		}
	}
	if container == nil {
		container = &doc.HTMLNode
	}

	var parts []string
	seenText := make(map[string]bool)
	totalBytes := 0
	for _, nd := range container.Select("h2, h3, h4, p, li, blockquote, dt, dd", 120) {
		txt := waveCommonCleanText(nd.Text())
		if txt == "" || seenText[txt] {
			continue
		}
		seenText[txt] = true
		var line string
		switch nd.Tag() {
		case "h2":
			line = "## " + escapeDeclMarkdownBrackets(txt)
		case "h3", "h4":
			line = "### " + escapeDeclMarkdownBrackets(txt)
		case "li":
			line = "- " + txt
		case "blockquote":
			line = "> " + txt
		case "dt":
			line = "**" + txt + "**"
		default:
			line = txt
		}
		if totalBytes > 0 && totalBytes+len(line)+2 > 8000 {
			break
		}
		parts = append(parts, line)
		totalBytes += len(line) + 2
	}

	md := strings.Join(parts, "\n\n")
	if md == "" {
		md = waveCommonCleanText(container.Text())
		if len(md) > 8000 {
			md = truncateUTF8SafeFullDocGo(md, 8000)
		}
	}

	var links []string
	seenLinks := make(map[string]bool)
	for _, a := range container.Select("a[href]", 100) {
		wave3CyclingAddLink(&links, seenLinks, a.AttrOrEmpty("href"), baseURL)
	}
	return md, links
}

func wave3CyclingNestedMap(obj map[string]any, keys ...string) map[string]any {
	cur := obj
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func wave3CyclingIntPtr(n int) *int    { return &n }
func wave3CyclingBoolPtr(b bool) *bool { return &b }

func wave3CyclingFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3CyclingMaxRecords {
		if res.Total == nil {
			res.Total = wave3CyclingIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3CyclingMaxRecords]
		res.Returned = wave3CyclingIntPtr(len(res.Records))
		res.Truncated = wave3CyclingBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	if len(res.Markdown) > wave3CyclingMaxBodyChars {
		res.Markdown = truncateUTF8SafeFullDocGo(res.Markdown, wave3CyclingMaxBodyChars)
	}
	return res
}

// ── #352 Frame & Touring Bike Brands ────────────────────────────────────────────────────────────

func wave3CyclingExtractQBPFrameHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	// Handle retiredbrandresources.com minimal retirement notice cleanly as non-active when no geometry/product specs exist.
	isRetiredBrandNotice := strings.Contains(urlLower, "retiredbrandresources") || strings.Contains(probeLower, "retiredbrandresources")
	doc := ParseHTMLDoc(rawHTML, wave3CyclingMaxHTMLBytes)
	nodes := extractJSONLDObjectsDeclHTML(rawHTML, 24)
	prod := wave3CyclingExtractProductJSONLD(nodes, baseURL)
	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, "table", 4, 25, 10)

	if isRetiredBrandNotice && len(tables) == 0 && prod == nil {
		return nil
	}

	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CyclingTitleOpts, true, true)
	if title == "" && prod != nil {
		title = prod.Name
	}
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	if desc == "" && prod != nil {
		desc = prod.Description
	}

	var bullets []string
	rec := map[string]any{"model": title}
	if prod != nil && prod.Brand != "" {
		bullets = append(bullets, "- **Brand**: "+prod.Brand)
		rec["brand"] = prod.Brand
	}
	if prod != nil && prod.SKU != "" {
		bullets = append(bullets, "- **SKU**: `"+prod.SKU+"`")
		rec["sku"] = prod.SKU
	}
	if prod != nil && prod.Price != "" {
		pStr := prod.Price
		if prod.Currency != "" {
			pStr = prod.Currency + " " + pStr
		}
		bullets = append(bullets, "- **Price**: "+pStr)
		rec["price"] = prod.Price
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}

	var recs []map[string]any
	recs = append(recs, rec)
	for idx, tbl := range tables {
		heading := "## Frame & Geometry Specifications"
		if idx > 0 {
			heading = fmt.Sprintf("## Specifications Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
		if idx < len(parsedTables) && len(parsedTables[idx]) >= 2 {
			hdr := parsedTables[idx][0]
			for _, r := range parsedTables[idx][1:] {
				if len(recs) >= wave3CyclingMaxRecords {
					break
				}
				rowRec := map[string]any{"metric": r[0]}
				for c := 1; c < len(r) && c < len(hdr); c++ {
					if r[c] != "" {
						rowRec[hdr[c]] = r[c]
					}
				}
				recs = append(recs, rowRec)
			}
		}
	}

	var links []string
	seenLinks := make(map[string]bool)
	if prod != nil && prod.URL != "" {
		wave3CyclingAddLink(&links, seenLinks, prod.URL, baseURL)
	}
	if len(tables) == 0 {
		prose, pLinks := wave3CyclingExtractBodyProse(doc, baseURL)
		if prose == "" && desc == "" && len(bullets) == 0 {
			return nil
		}
		if prose != "" {
			blocks = append(blocks, "## Frame Details\n\n"+prose)
		}
		for _, l := range pLinks {
			wave3CyclingAddLink(&links, seenLinks, l, baseURL)
		}
	} else if desc != "" {
		blocks = append(blocks, "## Frame Overview\n\n"+desc)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #353 MTB Geometry Brands ────────────────────────────────────────────────────────────────────

func wave3CyclingScanNuxtGeomKVLinear(src string, kv map[string]string, rows *[][]string, seenKeys map[string]bool) {
	if src == "" || len(*rows) >= 20 {
		return
	}
	n := len(src)
	pos := 0
	visits := 0
	for pos < n && len(*rows) < 20 && visits < 25000 {
		rel := strings.IndexByte(src[pos:], ':')
		if rel < 0 {
			break
		}
		colon := pos + rel
		pos = colon + 1
		visits++

		// Scan backwards from colon for optional whitespace + optional quote + identifier
		kEnd := colon - 1
		for kEnd >= 0 && (src[kEnd] == ' ' || src[kEnd] == '\t') {
			kEnd--
		}
		if kEnd < 0 {
			continue
		}
		quoteChar := byte(0)
		if src[kEnd] == '"' || src[kEnd] == '\'' {
			quoteChar = src[kEnd]
			kEnd--
		}
		kStart := kEnd
		for kStart >= 0 && ((src[kStart] >= 'a' && src[kStart] <= 'z') || (src[kStart] >= 'A' && src[kStart] <= 'Z')) {
			if kEnd-kStart >= 24 {
				break
			}
			kStart--
		}
		kStart++
		if kStart > kEnd {
			continue
		}
		if quoteChar != 0 {
			if kStart == 0 || src[kStart-1] != quoteChar {
				continue
			}
		} else if kStart > 0 {
			prev := src[kStart-1]
			if prev != '{' && prev != ',' && prev != ' ' && prev != '\t' && prev != '\n' && prev != '\r' {
				continue
			}
		}

		rawKey := src[kStart : kEnd+1]
		lk := strings.ToLower(rawKey)
		switch lk {
		case "reach", "stack", "headtubeangle", "seattubeangle", "chainstay", "chainstaylength", "wheelbase", "bbdrop", "standover", "fronttravel", "reartravel":
		default:
			continue
		}

		// Scan forward from colon+1 for optional whitespace + optional quote + numeric value
		vStart := colon + 1
		for vStart < n && (src[vStart] == ' ' || src[vStart] == '\t') {
			vStart++
		}
		if vStart >= n {
			continue
		}
		vQuote := byte(0)
		if src[vStart] == '"' || src[vStart] == '\'' {
			vQuote = src[vStart]
			vStart++
		}
		vEnd := vStart
		seenDot := false
		for vEnd < n && vEnd-vStart < 24 {
			c := src[vEnd]
			if c >= '0' && c <= '9' {
				vEnd++
				continue
			}
			if c == '.' && !seenDot && vEnd > vStart {
				seenDot = true
				vEnd++
				continue
			}
			break
		}
		if vEnd == vStart || src[vEnd-1] == '.' {
			continue
		}
		if vQuote != 0 {
			if vEnd >= n || src[vEnd] != vQuote {
				continue
			}
		} else if vEnd < n {
			next := src[vEnd]
			if next != ',' && next != '}' && next != ']' && next != ' ' && next != '\t' && next != '\n' && next != '\r' && next != ';' {
				continue
			}
		}

		k := SanitizeSchemaPlainField(rawKey, 40)
		v := SanitizeSchemaPlainField(src[vStart:vEnd], 32)
		if k == "" || v == "" || seenKeys[lk] {
			continue
		}
		seenKeys[lk] = true
		kv[k] = v
		*rows = append(*rows, []string{k, v})
	}
}

func wave3CyclingExtractNuxtGeometry(rawHTML string) (map[string]string, [][]string) {
	if indexFoldASCIIExtract(rawHTML, "__nuxt") < 0 {
		return nil, nil
	}
	kv := make(map[string]string)
	var rows [][]string
	seenKeys := make(map[string]bool)

	// 1. Bounded linear scan of <script id="__NUXT_DATA__">...</script> (no full-tree JSON unmarshal)
	for _, needle := range []string{`id="__nuxt_data__"`, `id='__nuxt_data__'`} {
		if idx := indexFoldASCIIExtract(rawHTML, needle); idx >= 0 {
			gt := strings.IndexByte(rawHTML[idx:], '>')
			if gt >= 0 {
				bodyStart := idx + gt + 1
				maxSlice := bodyStart + 512*1024
				if maxSlice > len(rawHTML) {
					maxSlice = len(rawHTML)
				}
				window := rawHTML[bodyStart:maxSlice]
				if endRel := indexFoldASCIIExtract(window, "</script"); endRel >= 0 {
					window = window[:endRel]
				}
				wave3CyclingScanNuxtGeomKVLinear(window, kv, &rows, seenKeys)
				break
			}
		}
	}

	// 2. Bounded linear scan of window.__NUXT__ literals
	if len(rows) == 0 {
		if idx := indexFoldASCIIExtract(rawHTML, "window.__nuxt__"); idx >= 0 {
			maxSlice := idx + 256*1024
			if maxSlice > len(rawHTML) {
				maxSlice = len(rawHTML)
			}
			window := rawHTML[idx:maxSlice]
			if endRel := indexFoldASCIIExtract(window, "</script"); endRel >= 0 {
				window = window[:endRel]
			}
			wave3CyclingScanNuxtGeomKVLinear(window, kv, &rows, seenKeys)
		}
	}

	return kv, rows
}

func wave3CyclingExtractMTBGeometryHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	nodes := extractJSONLDObjectsDeclHTML(rawHTML, 24)
	prod := wave3CyclingExtractProductJSONLD(nodes, baseURL)
	desc := waveCommonExtractMetaDesc(rawHTML)
	if desc == "" && prod != nil {
		desc = prod.Description
	}
	nuxtKV, nuxtRows := wave3CyclingExtractNuxtGeometry(rawHTML)

	slimHTML := wave3CyclingSlimHTMLForDOM(rawHTML, 512*1024)
	doc := ParseHTMLDoc(slimHTML, 512*1024)

	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CyclingTitleOpts, true, true)
	if title == "" && prod != nil {
		title = prod.Name
	}
	if title == "" {
		return nil
	}

	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, "table", 4, 25, 10)

	var bullets []string
	var recs []map[string]any
	if prod != nil {
		if prod.Brand != "" {
			bullets = append(bullets, "- **Brand**: "+prod.Brand)
		}
		if prod.Price != "" {
			pStr := prod.Price
			if prod.Currency != "" {
				pStr = prod.Currency + " " + pStr
			}
			bullets = append(bullets, "- **Price**: "+pStr)
		}
	}
	if strings.Contains(urlLower, "yeticycles.com") || strings.Contains(probeLower, "__nuxt__") {
		bullets = append(bullets, "- **Hydration Source**: Nuxt SSR")
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}

	if len(nuxtRows) > 0 {
		blocks = append(blocks, "## Hydration Geometry Specs\n\n"+formatDeclarativeGFMTable([]string{"Parameter", "Value"}, nuxtRows))
		rec := map[string]any{"model": title}
		for k, v := range nuxtKV {
			rec[k] = v
		}
		recs = append(recs, rec)
	}

	for idx, tbl := range tables {
		heading := "## Geometry & Build Kits"
		if idx > 0 {
			heading = fmt.Sprintf("## Build / Geometry Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
		if idx < len(parsedTables) && len(parsedTables[idx]) >= 2 {
			hdr := parsedTables[idx][0]
			for _, r := range parsedTables[idx][1:] {
				if len(recs) >= wave3CyclingMaxRecords {
					break
				}
				rowRec := map[string]any{"metric": r[0]}
				for c := 1; c < len(r) && c < len(hdr); c++ {
					if r[c] != "" {
						rowRec[hdr[c]] = r[c]
					}
				}
				recs = append(recs, rowRec)
			}
		}
	}

	var links []string
	seenLinks := make(map[string]bool)
	if prod != nil && prod.URL != "" {
		wave3CyclingAddLink(&links, seenLinks, prod.URL, baseURL)
	}
	if len(tables) == 0 && len(nuxtRows) == 0 {
		prose, pLinks := wave3CyclingExtractBodyProse(doc, baseURL)
		if prose == "" && desc == "" {
			return nil
		}
		if prose != "" {
			blocks = append(blocks, "## Build Kits & Overview\n\n"+prose)
		}
		for _, l := range pLinks {
			wave3CyclingAddLink(&links, seenLinks, l, baseURL)
		}
	} else if desc != "" {
		blocks = append(blocks, "## Overview\n\n"+desc)
	}

	if len(recs) == 0 {
		rec := map[string]any{"model": title}
		if prod != nil && prod.Price != "" {
			rec["price"] = prod.Price
		}
		recs = append(recs, rec)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #354 Geometry Geeks & 99 Spokes (REAL adapter, NEVER detect-only) ───────────────────────────

func wave3CyclingExtractGeometryGeeks99SpokesHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CyclingMaxHTMLBytes)
	nodes := extractJSONLDObjectsDeclHTML(rawHTML, 24)
	prod := wave3CyclingExtractProductJSONLD(nodes, baseURL)

	// 1. Check 99spokes __NEXT_DATA__ hydration JSON if present.
	nextObj := waveCommonExtractNextDataObj(rawHTML)
	var nextBike map[string]any
	if nextObj != nil {
		if pp := wave3CyclingNestedMap(nextObj, "props", "pageProps"); pp != nil {
			if b, ok := pp["bike"].(map[string]any); ok {
				nextBike = b
			} else if pp["geometry"] != nil || pp["specs"] != nil || pp["sizes"] != nil {
				nextBike = pp
			}
		}
	}

	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CyclingTitleOpts, true, true)
	if title == "" && nextBike != nil {
		title = wave3CyclingFirstNonEmpty(
			wave3CyclingPlain(nextBike["name"], 200),
			wave3CyclingPlain(nextBike["model"], 200),
		)
	}
	if title == "" && prod != nil {
		title = prod.Name
	}
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	if desc == "" && prod != nil {
		desc = prod.Description
	}

	var blocks []string
	var recs []map[string]any
	var links []string
	seenLinks := make(map[string]bool)
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))

	var bullets []string
	if prod != nil && prod.Brand != "" {
		bullets = append(bullets, "- **Brand**: "+prod.Brand)
	}
	if nextBike != nil {
		if maker := wave3CyclingPlain(nextBike["maker"], 80); maker != "" {
			bullets = append(bullets, "- **Maker**: "+maker)
		}
		if yr := wave3CyclingPlain(nextBike["year"], 16); yr != "" {
			bullets = append(bullets, "- **Model Year**: "+yr)
		}
		if cat := wave3CyclingPlain(nextBike["category"], 64); cat != "" {
			bullets = append(bullets, "- **Category**: "+cat)
		}
		if price := wave3CyclingParsePrice(wave3CyclingStringVal(nextBike["msrp"])); price != "" {
			bullets = append(bullets, "- **MSRP**: $"+price)
		}
	} else if prod != nil && prod.Price != "" {
		pStr := prod.Price
		if prod.Currency != "" {
			pStr = prod.Currency + " " + pStr
		}
		bullets = append(bullets, "- **MSRP / Price**: "+pStr)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}

	// 2. GeometryGeeks `table.bike-geometry-table` or generic HTML geometry tables.
	tableSelector := "table.bike-geometry-table, table"
	if strings.Contains(probeLower, "bike-geometry-table") {
		tableSelector = "table.bike-geometry-table"
	}
	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, tableSelector, 3, 30, 12)
	for idx, tbl := range tables {
		heading := "## Geometry Table"
		if idx > 0 {
			heading = fmt.Sprintf("## Component & Geometry Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
		if idx < len(parsedTables) && len(parsedTables[idx]) >= 2 {
			hdr := parsedTables[idx][0]
			for _, r := range parsedTables[idx][1:] {
				if len(recs) >= wave3CyclingMaxRecords {
					break
				}
				rowRec := map[string]any{"metric": r[0]}
				for c := 1; c < len(r) && c < len(hdr); c++ {
					if r[c] != "" {
						rowRec[hdr[c]] = r[c]
					}
				}
				recs = append(recs, rowRec)
			}
		}
	}

	// 3. 99spokes __NEXT_DATA__ geometry & component specs.
	if nextBike != nil {
		if sizesArr, ok := nextBike["sizes"].([]any); ok && len(sizesArr) > 0 {
			var geoRows [][]string
			for i, rawSz := range sizesArr {
				if i >= wave3CyclingMaxRecords {
					break
				}
				sm, okSM := rawSz.(map[string]any)
				if !okSM {
					continue
				}
				szName := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["name"], 32), wave3CyclingPlain(sm["size"], 32), "-")
				reach := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["reach"], 24), "-")
				stack := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["stack"], 24), "-")
				hta := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["headTubeAngle"], 24), wave3CyclingPlain(sm["hta"], 24), "-")
				sta := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["seatTubeAngle"], 24), wave3CyclingPlain(sm["sta"], 24), "-")
				cs := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["chainstayLength"], 24), wave3CyclingPlain(sm["chainstay"], 24), "-")
				wb := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["wheelbase"], 24), "-")
				geoRows = append(geoRows, []string{szName, reach, stack, hta, sta, cs, wb})
				recs = append(recs, map[string]any{
					"size":          szName,
					"reach":         reach,
					"stack":         stack,
					"headTubeAngle": hta,
					"seatTubeAngle": sta,
					"chainstay":     cs,
					"wheelbase":     wb,
				})
			}
			if len(geoRows) > 0 {
				blocks = append(blocks, "## Geometry by Size\n\n"+formatDeclarativeGFMTable(
					[]string{"Size", "Reach", "Stack", "HTA", "STA", "Chainstay", "Wheelbase"},
					geoRows,
				))
			}
		}
		if comps, ok := nextBike["components"].(map[string]any); ok && len(comps) > 0 {
			var compRows [][]string
			for k, v := range comps {
				if len(compRows) >= 20 {
					break
				}
				sv := ""
				switch tv := v.(type) {
				case map[string]any:
					sv = wave3CyclingFirstNonEmpty(wave3CyclingPlain(tv["description"], 120), wave3CyclingPlain(tv["model"], 120), wave3CyclingPlain(tv["name"], 120))
				default:
					sv = wave3CyclingPlain(tv, 120)
				}
				if sv != "" {
					compRows = append(compRows, []string{SanitizeSchemaPlainField(k, 48), sv})
				}
			}
			if len(compRows) > 0 {
				blocks = append(blocks, "## Components\n\n"+formatDeclarativeGFMTable([]string{"Component", "Specification"}, compRows))
			}
		}
	}

	if len(tables) == 0 && len(recs) == 0 {
		// Must have real geometry/component content; reject bare non-bike shells.
		prose, pLinks := wave3CyclingExtractBodyProse(doc, baseURL)
		if prose == "" && desc == "" {
			return nil
		}
		if strings.Contains(urlLower, "99spokes.com") && prose == "" {
			return nil
		}
		if prose != "" {
			blocks = append(blocks, "## Specifications\n\n"+prose)
		}
		for _, l := range pLinks {
			wave3CyclingAddLink(&links, seenLinks, l, baseURL)
		}
	}
	if prod != nil && prod.URL != "" {
		wave3CyclingAddLink(&links, seenLinks, prod.URL, baseURL)
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"bike": title})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #355 Sheldon Brown Technical Reference ──────────────────────────────────────────────────────

func wave3CyclingExtractSheldonBrownHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CyclingStdHTMLMaxBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CyclingTitleOpts, true, true)
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, "table", 3, 25, 8)
	dlMap := map[string]string{}
	if doc != nil {
		dlMap = doc.DLMap("dl")
	}

	var blocks []string
	var recs []map[string]any
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if desc != "" {
		blocks = append(blocks, "> "+desc)
	}

	if len(dlMap) > 0 {
		var glossRows [][]string
		// Frozen-copy determinization: the shipped legacy ranged over the DLMap Go map, so its
		// glossary order was random per run. Any order was a valid legacy output; iterate in
		// sorted term order (the order the dslV2 spec's `sort: [term]` and the golden use).
		glossTerms := make([]string, 0, len(dlMap))
		for term := range dlMap {
			glossTerms = append(glossTerms, term)
		}
		sort.Strings(glossTerms)
		for _, term := range glossTerms {
			defn := dlMap[term]
			if len(glossRows) >= wave3CyclingMaxRecords {
				break
			}
			ct := SanitizeSchemaPlainField(term, 80)
			cd := SanitizeSchemaPlainField(defn, 220)
			if ct != "" && cd != "" {
				glossRows = append(glossRows, []string{ct, cd})
				recs = append(recs, map[string]any{"term": ct, "definition": cd})
			}
		}
		if len(glossRows) > 0 {
			blocks = append(blocks, "## Glossary & Definitions\n\n"+formatDeclarativeGFMTable([]string{"Term", "Definition"}, glossRows))
		}
	}

	for idx, tbl := range tables {
		heading := "## Reference & Crib Table"
		if idx > 0 {
			heading = fmt.Sprintf("## Technical Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
		if idx < len(parsedTables) && len(parsedTables[idx]) >= 2 && len(recs) < wave3CyclingMaxRecords {
			hdr := parsedTables[idx][0]
			for _, r := range parsedTables[idx][1:] {
				if len(recs) >= wave3CyclingMaxRecords {
					break
				}
				rowRec := map[string]any{}
				for c := 0; c < len(r) && c < len(hdr); c++ {
					if r[c] != "" {
						rowRec[hdr[c]] = r[c]
					}
				}
				if len(rowRec) > 0 {
					recs = append(recs, rowRec)
				}
			}
		}
	}

	prose, links := wave3CyclingExtractBodyProse(doc, baseURL)
	if prose != "" {
		blocks = append(blocks, "## Technical Article\n\n"+prose)
	} else if len(tables) == 0 && len(dlMap) == 0 {
		return nil
	}

	if len(recs) == 0 {
		recs = append(recs, map[string]any{"title": title})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Author:      "Sheldon Brown",
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #356 UL Product iQ / UL iQ ──────────────────────────────────────────────────────────────────

func wave3CyclingExtractULProductIQHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CyclingStdHTMLMaxBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CyclingTitleOpts, true, true)
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)

	bodyText := ""
	if doc != nil {
		bodyText = doc.Text("body")
	}
	scanText := title + "\n" + desc + "\n" + bodyText

	var standards []string
	seenStd := make(map[string]bool)
	for _, m := range wave3CyclingRxULStandard.FindAllStringSubmatch(scanText, 12) {
		if len(m) >= 2 {
			stdName := strings.ToUpper(waveCommonCleanText(m[1]))
			if stdName != "" && !seenStd[stdName] {
				seenStd[stdName] = true
				standards = append(standards, stdName)
			}
		}
	}

	var fileNums []string
	seenFile := make(map[string]bool)
	for _, m := range wave3CyclingRxULFileNum.FindAllStringSubmatch(scanText, 12) {
		if len(m) >= 2 && !seenFile[m[1]] {
			seenFile[m[1]] = true
			fileNums = append(fileNums, m[1])
		}
	}

	ccn := ""
	if m := wave3CyclingRxULCCN.FindStringSubmatch(scanText); len(m) >= 2 {
		ccn = m[1]
	}

	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, "table", 3, 25, 8)
	var dbNames []string
	if doc != nil {
		for _, inp := range doc.Select(`input[type="submit"], button`, 20) {
			val := SanitizeSchemaPlainField(inp.AttrOrEmpty("value"), 80)
			if val == "" {
				val = SanitizeSchemaPlainField(inp.Text(), 80)
			}
			if val != "" && !strings.EqualFold(val, "Search") && !strings.EqualFold(val, "Submit") {
				dbNames = append(dbNames, val)
			}
		}
	}

	if len(standards) == 0 && len(fileNums) == 0 && len(tables) == 0 && len(dbNames) == 0 && strings.TrimSpace(bodyText) == "" {
		return nil
	}

	var bullets []string
	rec := map[string]any{"title": title}
	if len(standards) > 0 {
		bullets = append(bullets, "- **UL Standards**: "+strings.Join(standards, ", "))
		rec["standards"] = standards
	}
	if len(fileNums) > 0 {
		bullets = append(bullets, "- **UL File Numbers**: `"+strings.Join(fileNums, "`, `")+"`")
		rec["fileNumbers"] = fileNums
	}
	if ccn != "" {
		bullets = append(bullets, "- **Category Control Number (CCN)**: `"+ccn+"`")
		rec["ccn"] = ccn
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(dbNames) > 0 {
		var dbRows [][]string
		for _, d := range dbNames {
			dbRows = append(dbRows, []string{d})
		}
		blocks = append(blocks, "## UL iQ Certification Databases\n\n"+formatDeclarativeGFMTable([]string{"Database"}, dbRows))
		rec["databases"] = dbNames
	}
	for idx, tbl := range tables {
		heading := "## Certification Listings"
		if idx > 0 {
			heading = fmt.Sprintf("## Certification Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
	}

	var recs []map[string]any
	recs = append(recs, rec)
	if len(parsedTables) > 0 && len(parsedTables[0]) >= 2 {
		hdr := parsedTables[0][0]
		for _, r := range parsedTables[0][1:] {
			if len(recs) >= wave3CyclingMaxRecords {
				break
			}
			rowRec := map[string]any{}
			for c := 0; c < len(r) && c < len(hdr); c++ {
				if r[c] != "" {
					rowRec[hdr[c]] = r[c]
				}
			}
			if len(rowRec) > 0 {
				recs = append(recs, rowRec)
			}
		}
	}

	prose, links := wave3CyclingExtractBodyProse(doc, baseURL)
	if prose != "" && len(tables) == 0 && len(dbNames) == 0 {
		blocks = append(blocks, "## Details\n\n"+prose)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #357 E-Bike State Laws & Legislative Citations ──────────────────────────────────────────────

func wave3CyclingStateSlug(stateName string) string {
	switch strings.ToLower(strings.TrimSpace(stateName)) {
	case "alabama":
		return "AL"
	case "alaska":
		return "AK"
	case "arizona":
		return "AZ"
	case "arkansas":
		return "AR"
	case "california":
		return "CA"
	case "colorado":
		return "CO"
	case "connecticut":
		return "CT"
	case "delaware":
		return "DE"
	case "florida":
		return "FL"
	case "georgia":
		return "GA"
	case "hawaii":
		return "HI"
	case "idaho":
		return "ID"
	case "illinois":
		return "IL"
	case "indiana":
		return "IN"
	case "iowa":
		return "IA"
	case "kansas":
		return "KS"
	case "kentucky":
		return "KY"
	case "louisiana":
		return "LA"
	case "maine":
		return "ME"
	case "maryland":
		return "MD"
	case "massachusetts":
		return "MA"
	case "michigan":
		return "MI"
	case "minnesota":
		return "MN"
	case "mississippi":
		return "MS"
	case "missouri":
		return "MO"
	case "montana":
		return "MT"
	case "nebraska":
		return "NE"
	case "nevada":
		return "NV"
	case "new hampshire":
		return "NH"
	case "new jersey":
		return "NJ"
	case "new mexico":
		return "NM"
	case "new york":
		return "NY"
	case "north carolina":
		return "NC"
	case "north dakota":
		return "ND"
	case "ohio":
		return "OH"
	case "oklahoma":
		return "OK"
	case "oregon":
		return "OR"
	case "pennsylvania":
		return "PA"
	case "rhode island":
		return "RI"
	case "south carolina":
		return "SC"
	case "south dakota":
		return "SD"
	case "tennessee":
		return "TN"
	case "texas":
		return "TX"
	case "utah":
		return "UT"
	case "vermont":
		return "VT"
	case "virginia":
		return "VA"
	case "washington":
		return "WA"
	case "west virginia":
		return "WV"
	case "wisconsin":
		return "WI"
	case "wyoming":
		return "WY"
	default:
		return ""
	}
}

func wave3CyclingExtractEBikeStateLawsHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	desc := waveCommonExtractMetaDesc(rawHTML)
	slimHTML := wave3CyclingSlimHTMLForDOM(rawHTML, 512*1024)
	doc := ParseHTMLDoc(slimHTML, 512*1024)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CyclingTitleOpts, true, true)
	if title == "" {
		return nil
	}
	prose, pLinks := wave3CyclingExtractBodyProse(doc, baseURL)
	tables, _ := wave3CyclingExtractHTMLTables(doc, "table", 3, 25, 8)
	if prose == "" && len(tables) == 0 && desc == "" {
		return nil
	}

	scanText := title + "\n" + desc + "\n" + prose
	stateName := ""
	switch {
	case strings.Contains(urlLower, "revisor.mn.gov"):
		stateName = "Minnesota"
	case strings.Contains(urlLower, "app.leg.wa.gov"):
		stateName = "Washington"
	case strings.Contains(urlLower, "content.leg.colorado.gov") || strings.Contains(urlLower, "leg.colorado.gov"):
		stateName = "Colorado"
	default:
		if m := wave3CyclingRxStateName.FindStringSubmatch(title + "\n" + desc); len(m) >= 2 {
			stateName = m[1]
		}
	}

	var citations []string
	seenCite := make(map[string]bool)
	for _, m := range wave3CyclingRxStatuteCite.FindAllStringSubmatch(scanText, 10) {
		if len(m) >= 2 {
			c := SanitizeSchemaPlainField(m[1], 80)
			if c != "" && !seenCite[c] {
				seenCite[c] = true
				citations = append(citations, c)
			}
		}
	}

	var classes []string
	seenClass := make(map[string]bool)
	for _, m := range wave3CyclingRxEbikeClass.FindAllStringSubmatch(scanText, 6) {
		if len(m) >= 2 {
			cl := SanitizeSchemaPlainField(m[1], 24)
			if cl != "" && !seenClass[strings.ToLower(cl)] {
				seenClass[strings.ToLower(cl)] = true
				classes = append(classes, cl)
			}
		}
	}

	cornellRef := "https://www.law.cornell.edu/cfr/text/16/part-1512"
	legiscanRef := "https://legiscan.com/"
	if code := wave3CyclingStateSlug(stateName); code != "" {
		legiscanRef = "https://legiscan.com/" + code + "/legislation"
	}

	var bullets []string
	rec := map[string]any{"title": title}
	if stateName != "" {
		bullets = append(bullets, "- **Jurisdiction**: "+stateName)
		rec["jurisdiction"] = stateName
	}
	if len(citations) > 0 {
		bullets = append(bullets, "- **Statute Citations**: `"+strings.Join(citations, "`, `")+"`")
		rec["citations"] = citations
	}
	if len(classes) > 0 {
		bullets = append(bullets, "- **E-Bike Classes Referenced**: "+strings.Join(classes, ", "))
		rec["ebikeClasses"] = classes
	}
	bullets = append(bullets,
		fmt.Sprintf("- **Federal & Statutory Cross-References**: [Cornell LII 16 CFR Part 1512](%s) · [LegiScan State Legislation](%s)", cornellRef, legiscanRef),
	)

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	for idx, tbl := range tables {
		heading := "## State Statute & Legislative Table"
		if idx > 0 {
			heading = fmt.Sprintf("## Legislative Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
	}
	if prose != "" {
		blocks = append(blocks, "## Statutory & Legislative Text\n\n"+prose)
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CyclingAddLink(&links, seenLinks, cornellRef, baseURL)
	wave3CyclingAddLink(&links, seenLinks, legiscanRef, baseURL)
	for _, l := range pLinks {
		wave3CyclingAddLink(&links, seenLinks, l, baseURL)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
	}
}

// ── #358 CPSC SaferProducts E-Bike & Micromobility Incidents ────────────────────────────────────

func wave3CyclingExtractCPSCPublicSearchHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CyclingStdHTMLMaxBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CyclingTitleOpts, true, true)
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)

	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, "table", 2, 25, 8)
	var recs []map[string]any
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))

	for idx, tbl := range tables {
		heading := "## SaferProducts Incident Results"
		if idx > 0 {
			heading = fmt.Sprintf("## SaferProducts Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
		if idx < len(parsedTables) && len(parsedTables[idx]) >= 2 {
			hdr := parsedTables[idx][0]
			for _, r := range parsedTables[idx][1:] {
				if len(recs) >= wave3CyclingMaxRecords {
					break
				}
				rowRec := map[string]any{}
				for c := 0; c < len(r) && c < len(hdr); c++ {
					if r[c] != "" {
						rowRec[hdr[c]] = r[c]
					}
				}
				if len(rowRec) > 0 {
					recs = append(recs, rowRec)
				}
			}
		}
	}

	// Reject unhydrated PublicSearch shells that contain only the search form & spinner without result rows/cards.
	if len(tables) == 0 {
		if doc != nil {
			reportItems := doc.Select(".search-result-item, .incident-report, .report-detail, article", 25)
			var cardRows [][]string
			for _, it := range reportItems {
				txt := SanitizeSchemaPlainField(it.Text(), 220)
				if txt != "" {
					cardRows = append(cardRows, []string{txt})
					recs = append(recs, map[string]any{"summary": txt})
				}
			}
			if len(cardRows) > 0 {
				blocks = append(blocks, "## Incident Reports\n\n"+formatDeclarativeGFMTable([]string{"Report"}, cardRows))
			}
		}
		if len(recs) == 0 {
			return nil
		}
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       nil,
		Records:     recs,
	}
}

// ── Frozen wave3_edu.go HTML extractors ──
const (
	wave3EduMaxRecords = 30
)

var (
	wave3EduRxCourseCode = newLazyRegexp(`\b([A-Z]{2,6}[ -]?\d{2,4}[A-Z]{0,2})\b`)

	wave3EduTitleOpts = waveNegativeTitleOpts{
		ExtraNotFoundWordTokens: []string{"forbidden", "course not found", "catalog not found"},
		ExtraGenericTitles:      []string{"search", "calendar", "news", "courses", "catalog", "menu", "navigation"},
	}
	wave3EduNegShellOpts = waveNegativeShellOpts{
		AllowEmptyRawHTML:       true,
		ConditionalMaintMaxB:    48 * 1024,
		CheckLoginTitleMaxBytes: 48 * 1024,
		CheckPasswordWall:       true,
		PasswordRequireSmall:    true,
		PasswordExemptMarkers:   []string{"courseblock", "fscalendar"},
		SPAShellMaxBytes:        16384,
		ExtraSPAShellMarkers:    []string{"<ui-view></ui-view>"},
		ExtraRichBodyMarkers:    []string{"__nuxt_data__"},
		URL: waveNegativeURLOpts{
			RejectError1:    true,
			Reject404Dot:    true,
			RejectErrorAspx: true,
		},
		Title: wave3EduTitleOpts,
		HardBodyMarkers: []string{
			"window.kpsdk", "kp_uidz", "_incapsula_resource", "incapsula incident",
		},
		CustomCheck: func(_ string, _ string, probeLower, _ string, _ string, _ bool) bool {
			return strings.Contains(probeLower, "free-for-teacher platform") &&
				(strings.Contains(probeLower, "unavailable") || strings.Contains(probeLower, "maintenance"))
		},
	}
	wave3EduRxTitleSep      = newLazyRegexp(`\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
	wave3EduRxAcalogCredits = newLazyRegexp(`(?i)\b(?:credits?|units?|hours?)\s*[:\-]\s*([0-9]+(?:\.[0-9]+)?(?:\s*-\s*[0-9]+(?:\.[0-9]+)?)?)`)
	wave3EduRxCourseCredits = newLazyRegexp(`\(\s*([0-9]+(?:\.[0-9]+)?(?:\s*[-\x{2013}]\s*[0-9]+(?:\.[0-9]+)?)?)\s*(?:credits?|credit\s+hours?|units?|hrs?\.?)?\s*\)`)
)

func wave3EduMatchesModePrefilter(mode, rawHTML, baseURL string) bool {
	probe180K := rawHTML
	if len(probe180K) > 180_000 {
		probe180K = probe180K[:180_000]
	}
	probe256K := rawHTML
	if len(probe256K) > 256*1024 {
		probe256K = probe256K[:256*1024]
	}
	switch mode {
	case "finalsite_html":
		return containsAnyFoldASCIIExtract(rawHTML, "finalsite", "/fs/", "fselement", "fscalendar", "fsresource", "fsnews", "resources.finalsite.net", "fspage")
	case "blackboard_wcm_html":
		return containsAnyFoldASCIIExtract(probe180K, "sw-content-layout", "schoolwires", "cs-calendar", "schoolmessenger", "sw-calendar", "sw-module", "ui-article", "/media/filter/news", "blackboard")
	case "edlio_thrillshare_html":
		return containsAnyFoldASCIIExtract(probe180K, "edlio", "edliocdn", "/apps/news/", "/apps/events/", "school_news_app", "apptegy", "thrillshare")
	case "acalog_html":
		return containsAnyFoldASCIIExtract(probe180K, "acalog", "preview_course", "preview_program", "block_content", "catoid=")
	case "coursedog_html":
		return containsAnyFoldASCIIExtract(probe256K, "coursedog")
	case "canvas_public_html":
		return containsAnyFoldASCIIExtract(probe180K, "instructure", "ic-app", "course_syllabus", "env.course", "canvas commons")
	case "edx_coursera_html":
		return containsAnyFoldASCIIExtract(baseURL, "coursera.org", "edx.org") ||
			containsAnyFoldASCIIExtract(probe180K, "coursera", "edx")
	case "schema_course_html":
		return hasJSONLDScriptToken(rawHTML) &&
			containsAnyFoldASCIIExtract(probe256K, "course", "courseinstance", "educationaloccupationalprogram")
	default:
		return true
	}
}

// Wave3EduRunHTML executes a Category B Education HTML extractor and returns DeclarativePostFetchResult.
func frozenB45EduRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3EduHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3EduMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3EduMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3EduDefaultExtractorID(mode)
	}
	if !wave3EduMatchesModePrefilter(mode, rawHTML, baseURL) {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &wave3EduNegShellOpts) {
		return nil
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "finalsite_html":
		res = wave3EduExtractFinalsiteHTML(rawHTML, baseURL, extractorID)
	case "blackboard_wcm_html":
		res = wave3EduExtractBlackboardWCMHTML(rawHTML, baseURL, extractorID)
	case "edlio_thrillshare_html":
		res = wave3EduExtractEdlioThrillshareHTML(rawHTML, baseURL, extractorID)
	case "acalog_html":
		res = wave3EduExtractAcalogHTML(rawHTML, baseURL, extractorID)
	case "coursedog_html":
		res = wave3EduExtractCoursedogHTML(rawHTML, baseURL, extractorID)
	case "canvas_public_html":
		res = wave3EduExtractCanvasPublicHTML(rawHTML, baseURL, extractorID)
	case "edx_coursera_html":
		res = wave3EduExtractEdxCourseraHTML(rawHTML, baseURL, extractorID)
	case "schema_course_html":
		res = wave3EduExtractSchemaCourseHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

// ── Shared Hygiene & Parsing Helpers ──────────────────────────────────────────────────────────────

func wave3EduLowerProbe(rawHTML string, maxBytes int) string {
	if len(rawHTML) > maxBytes {
		rawHTML = rawHTML[:maxBytes]
	}
	return asciiLowerExtractString(rawHTML)
}

func wave3EduContainsAny(lower string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}

func wave3EduFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3EduPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave3EduValidateISODate(raw string) string {
	s := strings.TrimSpace(raw)
	if ymd, ok := waveCommonMatchISODatePrefix(s, false); ok {
		return ymd
	}
	return ""
}

func wave3EduValidateCurrency(raw string) string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if waveCommonIsCurrency3(c, false) {
		return c
	}
	return ""
}

func wave3EduValidatePrice(raw any) (string, bool) {
	switch v := raw.(type) {
	case json.Number:
		if f, err := v.Float64(); err == nil && f >= 0 {
			if f == 0 {
				return "0", true
			}
			return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", f), "0"), "."), true
		}
	case float64:
		if v >= 0 {
			if v == 0 {
				return "0", true
			}
			return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), "."), true
		}
	case int:
		if v >= 0 {
			return strconv.Itoa(v), true
		}
	case string:
		s := strings.TrimSpace(strings.TrimPrefix(v, "$"))
		s = strings.ReplaceAll(s, ",", "")
		if s == "" {
			return "", false
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 0 {
			if f == 0 {
				return "0", true
			}
			return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", f), "0"), "."), true
		}
	}
	return "", false
}

func wave3EduExtractAttr(tag, attrName string) string {
	lowTag := asciiLowerExtractString(tag)
	needle := strings.ToLower(attrName) + "="
	idx := strings.Index(lowTag, needle)
	for idx > 0 {
		prev := lowTag[idx-1]
		if prev == ' ' || prev == '\t' || prev == '\n' || prev == '\r' {
			break
		}
		nextIdx := strings.Index(lowTag[idx+len(needle):], needle)
		if nextIdx < 0 {
			idx = -1
			break
		}
		idx = idx + len(needle) + nextIdx
	}
	if idx < 0 {
		return ""
	}
	rest := strings.TrimLeft(tag[idx+len(needle):], " \t\r\n")
	if rest == "" {
		return ""
	}
	quote := rest[0]
	if quote == '"' || quote == '\'' {
		rest = rest[1:]
		if end := strings.IndexByte(rest, quote); end >= 0 {
			return rest[:end]
		}
		return ""
	}
	end := strings.IndexAny(rest, " \t\r\n>")
	if end >= 0 {
		return rest[:end]
	}
	return rest
}

func wave3EduExtractScriptByID(rawHTML, scriptID string) string {
	pos := 0
	needle := strings.ToLower(scriptID)
	for pos < len(rawHTML) {
		idx := indexFoldASCIIExtract(rawHTML[pos:], "<script")
		if idx < 0 {
			return ""
		}
		start := pos + idx
		gt := strings.IndexByte(rawHTML[start:], '>')
		if gt < 0 {
			return ""
		}
		openTag := rawHTML[start : start+gt+1]
		pos = start + gt + 1
		if !strings.Contains(asciiLowerExtractString(openTag), needle) {
			continue
		}
		if strings.EqualFold(wave3EduExtractAttr(openTag, "id"), scriptID) {
			closeIdx := indexFoldASCIIExtract(rawHTML[pos:], "</script")
			if closeIdx < 0 {
				return ""
			}
			return strings.TrimSpace(rawHTML[pos : pos+closeIdx])
		}
	}
	return ""
}

func wave3EduExtractBalancedDivsByClass(rawHTML, classNeedle string, limit int) []string {
	var out []string
	needleLower := strings.ToLower(classNeedle)
	pos := 0
	for pos < len(rawHTML) && len(out) < limit {
		idx := indexFoldASCIIExtract(rawHTML[pos:], needleLower)
		if idx < 0 {
			break
		}
		hit := pos + idx
		openStart := strings.LastIndex(rawHTML[:hit], "<div")
		if openStart < 0 || hit-openStart > 400 {
			pos = hit + len(needleLower)
			continue
		}
		gt := strings.IndexByte(rawHTML[openStart:], '>')
		if gt < 0 || openStart+gt < hit {
			pos = hit + len(needleLower)
			continue
		}
		depth := 1
		cur := openStart + gt + 1
		endPos := -1
		for cur < len(rawHTML) && cur-openStart < 32768 {
			nextOpen := indexFoldASCIIExtract(rawHTML[cur:], "<div")
			nextClose := indexFoldASCIIExtract(rawHTML[cur:], "</div")
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				depth++
				cur += nextOpen + 4
			} else {
				depth--
				cur += nextClose + 6
				if depth == 0 {
					endPos = cur
					break
				}
			}
		}
		if endPos > openStart {
			out = append(out, rawHTML[openStart:endPos])
			pos = endPos
		} else {
			pos = hit + len(needleLower)
		}
	}
	return out
}

type wave3EduTagMatch struct {
	Tag     string
	OpenTag string
	Inner   string
}

func wave3EduScanTags(htmlStr string, limit int) []wave3EduTagMatch {
	var out []wave3EduTagMatch
	pos := 0
	for pos < len(htmlStr) && len(out) < limit {
		lt := strings.IndexByte(htmlStr[pos:], '<')
		if lt < 0 {
			break
		}
		start := pos + lt
		if start+2 >= len(htmlStr) {
			break
		}
		if htmlStr[start+1] == '/' || htmlStr[start+1] == '!' || htmlStr[start+1] == '?' {
			gt := strings.IndexByte(htmlStr[start:], '>')
			if gt < 0 {
				break
			}
			pos = start + gt + 1
			continue
		}
		gt := strings.IndexByte(htmlStr[start:], '>')
		if gt < 0 {
			break
		}
		openTag := htmlStr[start : start+gt+1]
		nameEnd := 1
		for nameEnd < len(openTag)-1 {
			c := openTag[nameEnd]
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/' || c == '>' {
				break
			}
			nameEnd++
		}
		tag := asciiLowerExtractString(openTag[1:nameEnd])
		pos = start + gt + 1
		if tag == "script" || tag == "style" || tag == "noscript" || tag == "svg" {
			if closeIdx := indexFoldASCIIExtract(htmlStr[pos:], "</"+tag); closeIdx >= 0 {
				if cgt := strings.IndexByte(htmlStr[pos+closeIdx:], '>'); cgt >= 0 {
					pos = pos + closeIdx + cgt + 1
					continue
				}
			}
			continue
		}
		switch tag {
		case "h1", "h2", "h3", "p", "li", "tr", "td", "th", "article", "time":
			closeTok := "</" + tag
			closeIdx := indexFoldASCIIExtract(htmlStr[pos:], closeTok)
			if closeIdx >= 0 && closeIdx <= 16384 {
				out = append(out, wave3EduTagMatch{
					Tag:     tag,
					OpenTag: openTag,
					Inner:   htmlStr[pos : pos+closeIdx],
				})
				if tag != "article" && tag != "tr" {
					if cgt := strings.IndexByte(htmlStr[pos+closeIdx:], '>'); cgt >= 0 {
						pos = pos + closeIdx + cgt + 1
					}
				}
			}
		}
	}
	return out
}

func wave3EduExtractBestHeadingAndPageTitle(rawHTML string) (string, string) {
	probe := rawHTML
	if len(probe) > 128*1024 {
		probe = probe[:128*1024]
	}
	pageTitle := waveCommonCleanText(extractTitleLinearQuick(probe))
	ogTitle := waveCommonExtractMetaBounded(probe, "og:title")
	siteName := waveCommonExtractMetaBounded(probe, "og:site_name")

	h1 := ""
	matches := wave3EduScanTags(probe, 60)
	for _, m := range matches {
		if m.Tag == "h1" {
			cand := waveCommonCleanText(m.Inner)
			if cand != "" && !waveCommonIsGenericTitle(cand, &wave3EduTitleOpts) && len(cand) <= 220 {
				h1 = cand
				break
			}
		}
	}

	cleanedPage := pageTitle
	if cleanedPage != "" {
		parts := wave3EduRxTitleSep.Split(cleanedPage, 4)
		for _, p := range parts {
			cand := strings.TrimSpace(p)
			if cand != "" && !waveCommonIsGenericTitle(cand, &wave3EduTitleOpts) {
				cleanedPage = cand
				break
			}
		}
	}
	best := wave3EduFirstNonEmpty(h1, ogTitle, cleanedPage, pageTitle)
	if waveCommonIsGenericTitle(best, &wave3EduTitleOpts) && siteName != "" {
		best = siteName + " — " + best
	}
	return best, siteName
}

func wave3EduExtractDOMSnippets(rawHTML string, maxSnippets int) (headings []string, paragraphs []string, listItems []string) {
	scan := rawHTML
	if len(scan) > 256*1024 {
		scan = scan[:256*1024]
	}
	lower := asciiLowerExtractString(scan)
	if idx := strings.Index(lower, "<main"); idx >= 0 {
		if end := strings.Index(lower[idx:], "</main>"); end > 0 {
			scan = scan[idx : idx+end+7]
		}
	}
	seen := make(map[string]bool)
	matches := wave3EduScanTags(scan, 250)
	for _, m := range matches {
		txt := waveCommonCleanText(m.Inner)
		if len(txt) < 4 || len(txt) > 800 || seen[txt] {
			continue
		}
		seen[txt] = true
		switch m.Tag {
		case "h1", "h2", "h3":
			if !waveCommonIsGenericTitle(txt, &wave3EduTitleOpts) && len(headings) < maxSnippets {
				headings = append(headings, txt)
			}
		case "p", "article":
			if len(txt) >= 24 && len(paragraphs) < maxSnippets {
				paragraphs = append(paragraphs, txt)
			}
		case "li":
			if len(txt) >= 12 && len(listItems) < maxSnippets {
				listItems = append(listItems, txt)
			}
		}
	}
	return headings, paragraphs, listItems
}

func wave3EduExtractAnchorLinks(rawHTML, baseURL string, pathNeedles []string, limit int) []struct{ Text, URL string } {
	var out []struct{ Text, URL string }
	seen := make(map[string]bool)
	scan := rawHTML
	if len(scan) > 512*1024 {
		scan = scan[:512*1024]
	}
	pos := 0
	for pos < len(scan) && len(out) < limit {
		idx := indexFoldASCIIExtract(scan[pos:], "<a ")
		if idx < 0 {
			break
		}
		start := pos + idx
		gt := strings.IndexByte(scan[start:], '>')
		if gt < 0 {
			break
		}
		openTag := scan[start : start+gt+1]
		closeIdx := indexFoldASCIIExtract(scan[start+gt+1:], "</a>")
		pos = start + gt + 1
		if closeIdx < 0 || closeIdx > 2048 {
			continue
		}
		inner := waveCommonCleanText(scan[pos : pos+closeIdx])
		pos += closeIdx + 4
		href := wave3EduExtractAttr(openTag, "href")
		resolved := waveCommonResolveHTTPURL(href, baseURL, false)
		if resolved == "" || seen[resolved] {
			continue
		}
		if len(pathNeedles) > 0 {
			lowURL := strings.ToLower(resolved)
			matched := false
			for _, pn := range pathNeedles {
				if strings.Contains(lowURL, pn) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		seen[resolved] = true
		if inner == "" {
			inner = resolved
		}
		out = append(out, struct{ Text, URL string }{Text: inner, URL: resolved})
	}
	return out
}

func wave3EduRenderBulletsAndSections(title string, bullets []string, sections []string) string {
	var sb strings.Builder
	if title != "" {
		sb.WriteString("# ")
		sb.WriteString(escapeDeclMarkdownBrackets(title))
		sb.WriteString("\n\n")
	}
	for _, b := range bullets {
		if strings.TrimSpace(b) != "" {
			sb.WriteString(b)
			sb.WriteByte('\n')
		}
	}
	if len(bullets) > 0 && len(sections) > 0 {
		sb.WriteByte('\n')
	}
	for _, sec := range sections {
		if strings.TrimSpace(sec) != "" {
			sb.WriteString(sec)
			sb.WriteString("\n\n")
		}
	}
	return strings.TrimSpace(sb.String())
}

// ── #217 Finalsite HTML Extractor ─────────────────────────────────────────────────────────────────

func wave3EduExtractFinalsiteHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if len(rawHTML) > wave3EduMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3EduMaxHTMLBytes)
	}
	if !containsAnyFoldASCIIExtract(rawHTML, "finalsite", "/fs/", "fselement", "fscalendar", "fsresource", "fsnews", "resources.finalsite.net", "fspage") {
		return nil
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if rawPageTitle := waveCommonCleanText(extractTitleLinearQuick(rawHTML)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!waveCommonIsGenericTitle(rawPageTitle, &wave3EduTitleOpts) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")
	if desc == "" {
		desc = waveCommonExtractMetaBounded(rawHTML, "og:description")
	}

	var records []map[string]any
	var links []string
	var eventLines []string
	var newsLines []string
	var resourceLines []string

	// 1. JSON-LD events / news / school metadata
	if hasJSONLDScriptToken(rawHTML) {
		for _, ent := range flattenJsonLdEntitiesFullDocGo(rawHTML) {
			t := strings.ToLower(wave3EduPlain(ent["@type"], 80))
			switch {
			case strings.Contains(t, "school") || strings.Contains(t, "educationalorganization") || strings.Contains(t, "organization"):
				if siteName == "" {
					siteName = wave3EduPlain(ent["name"], 160)
				}
			case strings.Contains(t, "event"):
				evName := wave3EduPlain(ent["name"], 180)
				evDate := wave3EduFirstNonEmpty(wave3EduValidateISODate(wave3EduPlain(ent["startDate"], 64)), wave3EduPlain(ent["startDate"], 64))
				evURL := SanitizeSchemaHTTPSURL(ent["url"], baseURL)
				if evName != "" && len(records) < wave3EduMaxRecords {
					rec := map[string]any{"kind": "event", "title": evName}
					if evDate != "" {
						rec["date"] = evDate
					}
					if evURL != "" {
						rec["url"] = evURL
						links = append(links, evURL)
					}
					records = append(records, rec)
					eventLines = append(eventLines, fmt.Sprintf("- **%s**%s", escapeDeclMarkdownBrackets(evName), func() string {
						if evDate != "" {
							return " (" + evDate + ")"
						}
						return ""
					}()))
				}
			case strings.Contains(t, "article"):
				nTitle := wave3EduPlain(ent["headline"], 180)
				if nTitle == "" {
					nTitle = wave3EduPlain(ent["name"], 180)
				}
				nDate := wave3EduValidateISODate(wave3EduPlain(ent["datePublished"], 64))
				if nTitle != "" && len(records) < wave3EduMaxRecords {
					rec := map[string]any{"kind": "news", "title": nTitle}
					if nDate != "" {
						rec["date"] = nDate
					}
					records = append(records, rec)
					newsLines = append(newsLines, "- "+escapeDeclMarkdownBrackets(nTitle))
				}
			}
		}
	}

	// 2. Finalsite Calendar blocks (fsCalendarEvent / fsEvent)
	for _, blk := range wave3EduExtractBalancedDivsByClass(rawHTML, "fsCalendarEvent", 20) {
		evTitle := ""
		for _, m := range wave3EduScanTags(blk, 12) {
			txt := waveCommonCleanText(m.Inner)
			if txt != "" && len(txt) <= 200 {
				evTitle = txt
				break
			}
		}
		if evTitle == "" {
			evTitle = waveCommonCleanText(blk)
		}
		if len(evTitle) > 180 {
			evTitle = evTitle[:180]
		}
		evLinks := wave3EduExtractAnchorLinks(blk, baseURL, nil, 1)
		evURL := ""
		if len(evLinks) > 0 {
			evURL = evLinks[0].URL
			if evLinks[0].Text != "" && len(evLinks[0].Text) <= 180 {
				evTitle = evLinks[0].Text
			}
			links = append(links, evURL)
		}
		if evTitle != "" && len(records) < wave3EduMaxRecords {
			rec := map[string]any{"kind": "event", "title": evTitle}
			if evURL != "" {
				rec["url"] = evURL
			}
			records = append(records, rec)
			eventLines = append(eventLines, "- "+escapeDeclMarkdownBrackets(evTitle))
		}
	}

	// 3. Finalsite News / Post blocks
	for _, blk := range wave3EduExtractBalancedDivsByClass(rawHTML, "fsPost", 15) {
		nLinks := wave3EduExtractAnchorLinks(blk, baseURL, nil, 1)
		nTitle := ""
		nURL := ""
		if len(nLinks) > 0 {
			nTitle = nLinks[0].Text
			nURL = nLinks[0].URL
			links = append(links, nURL)
		}
		if nTitle == "" {
			nTitle = waveCommonCleanText(blk)
		}
		if len(nTitle) > 180 {
			nTitle = nTitle[:180]
		}
		if nTitle != "" && len(records) < wave3EduMaxRecords {
			rec := map[string]any{"kind": "news", "title": nTitle}
			if nURL != "" {
				rec["url"] = nURL
			}
			records = append(records, rec)
			newsLines = append(newsLines, "- "+escapeDeclMarkdownBrackets(nTitle))
		}
	}

	// 4. Calendar event & resource links
	for _, l := range wave3EduExtractAnchorLinks(rawHTML, baseURL, []string{"/calendar/event-details/", "/fs/resource-manager/view/", "/fs/pages/"}, 25) {
		links = append(links, l.URL)
		if strings.Contains(strings.ToLower(l.URL), "/resource-manager/") {
			resourceLines = append(resourceLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(l.Text), l.URL))
			if len(records) < wave3EduMaxRecords {
				records = append(records, map[string]any{"kind": "resource", "title": l.Text, "url": l.URL})
			}
		} else if strings.Contains(strings.ToLower(l.URL), "/event-details/") && len(eventLines) < 15 {
			eventLines = append(eventLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(l.Text), l.URL))
			if len(records) < wave3EduMaxRecords {
				records = append(records, map[string]any{"kind": "event", "title": l.Text, "url": l.URL})
			}
		}
	}

	headings, paras, items := wave3EduExtractDOMSnippets(rawHTML, 15)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && desc == "" && len(records) == 0 && len(paras) == 0 {
		return nil
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **Organization**: "+escapeDeclMarkdownBrackets(siteName))
	}
	bullets = append(bullets, "- **Platform**: Finalsite")
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(eventLines) > 0 {
		sections = append(sections, "## Calendar Events\n\n"+strings.Join(eventLines, "\n"))
	}
	if len(newsLines) > 0 {
		sections = append(sections, "## News & Announcements\n\n"+strings.Join(newsLines, "\n"))
	}
	if len(resourceLines) > 0 {
		sections = append(sections, "## Resources\n\n"+strings.Join(resourceLines, "\n"))
	}
	if len(eventLines) == 0 && len(newsLines) == 0 && len(paras) > 0 {
		sections = append(sections, "## Page Content\n\n"+strings.Join(paras, "\n\n"))
	} else if len(eventLines) == 0 && len(newsLines) == 0 && len(items) > 0 {
		var itemLines []string
		for _, it := range items {
			itemLines = append(itemLines, "- "+escapeDeclMarkdownBrackets(it))
		}
		sections = append(sections, "## Highlights\n\n"+strings.Join(itemLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

// ── #218 Blackboard WCM / SchoolMessenger Presence HTML Extractor ─────────────────────────────────

func wave3EduExtractBlackboardWCMHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if len(rawHTML) > wave3EduMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3EduMaxHTMLBytes)
	}
	// Strictly exclude Finalsite /fs/ migrated districts across the full bounded HTML to avoid cross-platform collision.
	if containsAnyFoldASCIIExtract(rawHTML, "/fs/", "fselement", "fscalendar", "resources.finalsite.net", "finalsite") {
		return nil
	}
	lowerProbe := wave3EduLowerProbe(rawHTML, 180_000)
	hasMarker := wave3EduContainsAny(lowerProbe,
		"sw-content-layout",
		"schoolwires",
		"cs-calendar",
		"schoolmessenger",
		"sw-calendar",
		"sw-module",
		"ui-article",
		"/media/filter/news",
	) || (strings.Contains(lowerProbe, "blackboard") && wave3EduContainsAny(lowerProbe, "wcm", "school", "district", "calendar", "staff"))
	if !hasMarker {
		return nil
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if rawPageTitle := waveCommonCleanText(extractTitleLinearQuick(rawHTML)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!waveCommonIsGenericTitle(rawPageTitle, &wave3EduTitleOpts) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")
	platformLabel := "Blackboard WCM"
	if wave3EduContainsAny(lowerProbe, "schoolmessenger", "cs-calendar", "/media/filter/news") {
		platformLabel = "SchoolMessenger Presence"
	}

	var records []map[string]any
	var links []string
	var itemLines []string

	if hasJSONLDScriptToken(rawHTML) {
		for _, ent := range flattenJsonLdEntitiesFullDocGo(rawHTML) {
			t := strings.ToLower(wave3EduPlain(ent["@type"], 80))
			if strings.Contains(t, "educationalorganization") || strings.Contains(t, "school") {
				if siteName == "" {
					siteName = wave3EduPlain(ent["name"], 160)
				}
			} else if strings.Contains(t, "event") || strings.Contains(t, "article") {
				n := wave3EduFirstNonEmpty(wave3EduPlain(ent["name"], 180), wave3EduPlain(ent["headline"], 180))
				if n != "" && len(records) < wave3EduMaxRecords {
					rec := map[string]any{"title": n}
					if dt := wave3EduValidateISODate(wave3EduPlain(ent["startDate"], 64)); dt != "" {
						rec["date"] = dt
					}
					records = append(records, rec)
					itemLines = append(itemLines, "- "+escapeDeclMarkdownBrackets(n))
				}
			}
		}
	}

	for _, className := range []string{"ui-article", "sw-calendar-block", "cs-calendar", "news-item", "staff-member"} {
		for _, blk := range wave3EduExtractBalancedDivsByClass(rawHTML, className, 12) {
			txt := waveCommonCleanText(blk)
			if len(txt) < 8 {
				continue
			}
			if len(txt) > 220 {
				txt = txt[:220]
			}
			bLinks := wave3EduExtractAnchorLinks(blk, baseURL, nil, 1)
			rec := map[string]any{"kind": className, "title": txt}
			if len(bLinks) > 0 {
				rec["url"] = bLinks[0].URL
				links = append(links, bLinks[0].URL)
			}
			if len(records) < wave3EduMaxRecords {
				records = append(records, rec)
			}
			itemLines = append(itemLines, "- "+escapeDeclMarkdownBrackets(txt))
		}
	}

	headings, paras, domItems := wave3EduExtractDOMSnippets(rawHTML, 15)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && len(records) == 0 && len(paras) == 0 {
		return nil
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **District / School**: "+escapeDeclMarkdownBrackets(siteName))
	}
	bullets = append(bullets, "- **Platform**: "+platformLabel)
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(itemLines) > 0 {
		sections = append(sections, "## Announcements & Events\n\n"+strings.Join(itemLines, "\n"))
	} else if len(paras) > 0 {
		sections = append(sections, "## Page Content\n\n"+strings.Join(paras, "\n\n"))
	} else if len(domItems) > 0 {
		var dLines []string
		for _, di := range domItems {
			dLines = append(dLines, "- "+escapeDeclMarkdownBrackets(di))
		}
		sections = append(sections, "## Highlights\n\n"+strings.Join(dLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

// ── #219 Edlio & Apptegy Thrillshare HTML Extractor ───────────────────────────────────────────────

func wave3EduExtractEdlioThrillshareHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3EduLowerProbe(rawHTML, 180_000)
	isEdlio := wave3EduContainsAny(lowerProbe, "edlio", "edliocdn", "/apps/news/", "/apps/events/", "school_news_app")
	isApptegy := wave3EduContainsAny(lowerProbe, "apptegy", "thrillshare", "cmsv2-static-cdn-prod.apptegy.net")
	if !isEdlio && !isApptegy {
		return nil
	}

	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > 393_216 {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, 393_216)
	}
	slimLower := asciiLowerExtractString(slimHTML)

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(headProbe)
	if rawPageTitle := waveCommonCleanText(extractTitleLinearQuick(headProbe)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!waveCommonIsGenericTitle(rawPageTitle, &wave3EduTitleOpts) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := waveCommonExtractMetaBounded(headProbe, "description")
	platformLabel := "Edlio"
	if isApptegy && !isEdlio {
		platformLabel = "Apptegy Thrillshare"
	} else if isApptegy && isEdlio {
		platformLabel = "Edlio / Apptegy Thrillshare"
	}

	var records []map[string]any
	var links []string
	var feedLines []string

	for _, className := range []string{"news-article", "article-card", "live-feed", "event-item", "news-item"} {
		if !strings.Contains(slimLower, className) {
			continue
		}
		for _, blk := range wave3EduExtractBalancedDivsByClass(slimHTML, className, 15) {
			txt := waveCommonCleanText(blk)
			if len(txt) < 8 {
				continue
			}
			if len(txt) > 220 {
				txt = txt[:220]
			}
			bLinks := wave3EduExtractAnchorLinks(blk, baseURL, nil, 1)
			rec := map[string]any{"kind": className, "title": txt}
			if len(bLinks) > 0 {
				rec["url"] = bLinks[0].URL
				links = append(links, bLinks[0].URL)
				if bLinks[0].Text != "" && len(bLinks[0].Text) <= 180 {
					rec["title"] = bLinks[0].Text
				}
			}
			if len(records) < wave3EduMaxRecords {
				records = append(records, rec)
			}
			feedLines = append(feedLines, "- "+escapeDeclMarkdownBrackets(txt))
		}
	}

	for _, l := range wave3EduExtractAnchorLinks(slimHTML, baseURL, []string{"/apps/news/", "/apps/events/", "/o/", "/article/", "/events"}, 20) {
		links = append(links, l.URL)
		if len(feedLines) < 20 && len(l.Text) >= 6 {
			feedLines = append(feedLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(l.Text), l.URL))
			if len(records) < wave3EduMaxRecords {
				records = append(records, map[string]any{"kind": "link", "title": l.Text, "url": l.URL})
			}
		}
	}

	headings, paras, domItems := wave3EduExtractDOMSnippets(slimHTML, 15)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && len(records) == 0 && len(paras) == 0 && len(domItems) == 0 {
		return nil
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **District / School**: "+escapeDeclMarkdownBrackets(siteName))
	}
	bullets = append(bullets, "- **Platform**: "+platformLabel)
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(feedLines) > 0 {
		sections = append(sections, "## News & Feed Items\n\n"+strings.Join(feedLines, "\n"))
	}
	if len(paras) > 0 {
		sections = append(sections, "## Content\n\n"+strings.Join(paras, "\n\n"))
	} else if len(feedLines) == 0 && len(domItems) > 0 {
		var dLines []string
		for _, di := range domItems {
			dLines = append(dLines, "- "+escapeDeclMarkdownBrackets(di))
		}
		sections = append(sections, "## Items\n\n"+strings.Join(dLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

// ── #220 Acalog HTML Extractor ────────────────────────────────────────────────────────────────────

func wave3EduExtractAcalogHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowURL := strings.ToLower(baseURL)
	// Avoid Acalog /ajax/, /portfolio.php, /search_advanced.php routes disallowed by robots.txt
	if strings.Contains(lowURL, "/ajax/") || strings.Contains(lowURL, "/portfolio.php") || strings.Contains(lowURL, "/search_advanced.php") {
		return nil
	}
	lowerProbe := wave3EduLowerProbe(rawHTML, 180_000)
	if wave3EduContainsAny(lowerProbe, "coursedog", "courseleaf") {
		return nil
	}
	hasMarker := wave3EduContainsAny(lowerProbe, "acalog", "acalog-clients", "preview_course_nopop", "preview_course.php", "preview_program.php", "block_content") ||
		(strings.Contains(lowerProbe, "catoid=") && wave3EduContainsAny(lowerProbe, "coid=", "navoid=", "poid="))
	if !hasMarker {
		return nil
	}
	if wave3EduContainsAny(lowerProbe, "invalid catoid", "invalid coid", "course could not be found", "catalog could not be found") {
		return nil
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if courseH1 := wave3EduExtractBalancedByIDOrTag(rawHTML, "course_preview_title"); courseH1 != "" {
		title = courseH1
	}

	var records []map[string]any
	var links []string
	var courseLinks []string
	for _, l := range wave3EduExtractAnchorLinks(rawHTML, baseURL, []string{"preview_course", "preview_program", "content.php"}, 25) {
		links = append(links, l.URL)
		if strings.Contains(strings.ToLower(l.URL), "preview_course") && len(l.Text) >= 3 {
			courseLinks = append(courseLinks, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(l.Text), l.URL))
			if len(records) < wave3EduMaxRecords {
				rec := map[string]any{"kind": "course", "title": l.Text, "url": l.URL}
				if cm := wave3EduRxCourseCode.FindStringSubmatch(l.Text); len(cm) == 2 {
					rec["courseCode"] = cm[1]
				}
				records = append(records, rec)
			}
		}
	}

	headings, paras, items := wave3EduExtractDOMSnippets(rawHTML, 20)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && len(paras) == 0 && len(courseLinks) == 0 {
		return nil
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **Catalog**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if cm := wave3EduRxCourseCode.FindStringSubmatch(title); len(cm) == 2 {
		bullets = append(bullets, "- **Course Code**: `"+cm[1]+"`")
	}
	joinedProse := strings.Join(paras, " ")
	if cr := wave3EduRxAcalogCredits.FindStringSubmatch(joinedProse); len(cr) == 2 {
		bullets = append(bullets, "- **Credits**: "+cr[1])
	} else if cr := wave3EduRxCourseCredits.FindStringSubmatch(title); len(cr) == 2 {
		bullets = append(bullets, "- **Credits**: "+cr[1])
	}
	bullets = append(bullets, "- **Platform**: Acalog")

	var sections []string
	if len(paras) > 0 {
		sections = append(sections, "## Description\n\n"+strings.Join(paras, "\n\n"))
	}
	if len(courseLinks) > 0 {
		sections = append(sections, "## Catalog Courses\n\n"+strings.Join(courseLinks, "\n"))
	} else if len(items) > 0 {
		var iLines []string
		for _, it := range items {
			iLines = append(iLines, "- "+escapeDeclMarkdownBrackets(it))
		}
		sections = append(sections, "## Requirements & Navigation\n\n"+strings.Join(iLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

func wave3EduExtractBalancedByIDOrTag(rawHTML, idAttr string) string {
	needle := strings.ToLower(idAttr)
	pos := 0
	for pos < len(rawHTML) {
		idx := indexFoldASCIIExtract(rawHTML[pos:], needle)
		if idx < 0 {
			return ""
		}
		hit := pos + idx
		openStart := strings.LastIndexByte(rawHTML[:hit], '<')
		if openStart < 0 || hit-openStart > 300 {
			pos = hit + len(needle)
			continue
		}
		gt := strings.IndexByte(rawHTML[openStart:], '>')
		if gt < 0 || openStart+gt < hit {
			pos = hit + len(needle)
			continue
		}
		openTag := rawHTML[openStart : openStart+gt+1]
		if !strings.EqualFold(wave3EduExtractAttr(openTag, "id"), idAttr) {
			pos = hit + len(needle)
			continue
		}
		// Determine tag name
		tagFields := strings.Fields(openTag[1 : len(openTag)-1])
		if len(tagFields) == 0 {
			return ""
		}
		tagName := strings.ToLower(tagFields[0])
		openTok := "<" + tagName
		closeTok := "</" + tagName
		depth := 1
		cur := openStart + gt + 1
		endPos := -1
		for cur < len(rawHTML) && cur-openStart < 32768 {
			nextOpen := indexFoldASCIIExtract(rawHTML[cur:], openTok)
			nextClose := indexFoldASCIIExtract(rawHTML[cur:], closeTok)
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				// Ensure tag boundary
				afterIdx := cur + nextOpen + len(openTok)
				if afterIdx < len(rawHTML) && (rawHTML[afterIdx] == ' ' || rawHTML[afterIdx] == '>' || rawHTML[afterIdx] == '\t' || rawHTML[afterIdx] == '\n') {
					depth++
				}
				cur = afterIdx
			} else {
				depth--
				if depth == 0 {
					endPos = cur + nextClose
					break
				}
				cur += nextClose + len(closeTok)
			}
		}
		if endPos > openStart+gt+1 {
			return waveCommonCleanText(rawHTML[openStart+gt+1 : endPos])
		}
		return ""
	}
	return ""
}

// ── #222 Coursedog JSON & Nuxt SSR HTML Extractor ─────────────────────────────────────────────────

func wave3EduExtractCoursedogHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3EduLowerProbe(rawHTML, 256*1024)
	if !wave3EduContainsAny(lowerProbe, "coursedog", "static.catalog.prod.coursedog.com", "app.coursedog.com") {
		return nil
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if rawPageTitle := waveCommonCleanText(extractTitleLinearQuick(rawHTML)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!waveCommonIsGenericTitle(rawPageTitle, &wave3EduTitleOpts) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")

	var records []map[string]any
	var links []string
	var courseLines []string

	// 1. Inspect SSR __NUXT_DATA__ payload if present
	if nuxtRaw := wave3EduExtractScriptByID(rawHTML, "__NUXT_DATA__"); nuxtRaw != "" && len(nuxtRaw) <= 1024*1024 {
		if parsed, ok := decodeJSONWithNumbers([]byte(nuxtRaw)); ok {
			if arr, isArr := parsed.([]any); isArr {
				wave3EduScanNuxtDataForCoursedog(arr, &records, &courseLines)
			}
		}
	}

	// 2. Rendered catalog DOM (course cards/rows, headings, links)
	for _, l := range wave3EduExtractAnchorLinks(rawHTML, baseURL, []string{"/courses/", "/programs/", "/departments/", "/course/"}, 25) {
		links = append(links, l.URL)
		if len(l.Text) >= 4 && len(records) < wave3EduMaxRecords {
			rec := map[string]any{"kind": "catalog_item", "title": l.Text, "url": l.URL}
			if cm := wave3EduRxCourseCode.FindStringSubmatch(l.Text); len(cm) == 2 {
				rec["courseCode"] = cm[1]
			}
			records = append(records, rec)
			courseLines = append(courseLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(l.Text), l.URL))
		}
	}

	headings, paras, domItems := wave3EduExtractDOMSnippets(rawHTML, 20)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if len(records) == 0 && len(paras) == 0 && len(domItems) == 0 {
		return nil
	}
	if title == "" {
		title = wave3EduFirstNonEmpty(siteName, "Coursedog Catalog")
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **Institution**: "+escapeDeclMarkdownBrackets(siteName))
	}
	bullets = append(bullets, "- **Platform**: Coursedog")
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(courseLines) > 0 {
		sections = append(sections, "## Catalog Entries\n\n"+strings.Join(courseLines, "\n"))
	}
	if len(paras) > 0 {
		sections = append(sections, "## Overview\n\n"+strings.Join(paras, "\n\n"))
	} else if len(courseLines) == 0 && len(domItems) > 0 {
		var dLines []string
		for _, di := range domItems {
			dLines = append(dLines, "- "+escapeDeclMarkdownBrackets(di))
		}
		sections = append(sections, "## Catalog Items\n\n"+strings.Join(dLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

func wave3EduScanNuxtDataForCoursedog(arr []any, records *[]map[string]any, lines *[]string) {
	resolveStr := func(v any) string {
		switch idx := v.(type) {
		case json.Number:
			if i, err := idx.Int64(); err == nil && i >= 0 && int(i) < len(arr) {
				if s, ok := arr[int(i)].(string); ok {
					return strings.TrimSpace(s)
				}
			}
		case string:
			return strings.TrimSpace(idx)
		}
		return ""
	}
	seen := make(map[string]bool)
	for _, item := range arr {
		if len(*records) >= wave3EduMaxRecords {
			break
		}
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		code := wave3EduFirstNonEmpty(resolveStr(m["code"]), resolveStr(m["courseNumber"]))
		name := wave3EduFirstNonEmpty(resolveStr(m["longName"]), resolveStr(m["name"]), resolveStr(m["title"]))
		if code == "" || name == "" || len(code) > 32 || len(name) > 200 {
			continue
		}
		// Ensure code looks like a course code (contains a digit)
		hasDigit := false
		for i := 0; i < len(code); i++ {
			if code[i] >= '0' && code[i] <= '9' {
				hasDigit = true
				break
			}
		}
		if !hasDigit || seen[code+"|"+name] {
			continue
		}
		seen[code+"|"+name] = true
		rec := map[string]any{"kind": "course", "courseCode": code, "title": name}
		if desc := resolveStr(m["description"]); desc != "" && len(desc) <= 600 {
			rec["description"] = desc
		}
		*records = append(*records, rec)
		*lines = append(*lines, fmt.Sprintf("- **%s** — %s", escapeDeclMarkdownBrackets(code), escapeDeclMarkdownBrackets(name)))
	}
}

// ── #223 Canvas LMS Public Courses HTML Extractor ─────────────────────────────────────────────────

func wave3EduExtractCanvasPublicHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowURL := strings.ToLower(baseURL)
	if wave3EduContainsAny(lowURL, "/login/saml", "/login/canvas", "/login/ldap", "/idp/", "/shibboleth", "/adfs/", "/saml2/") {
		return nil
	}
	lowerProbe := wave3EduLowerProbe(rawHTML, 180_000)
	if !wave3EduContainsAny(lowerProbe, "instructure", "ic-app-main", `class="ic-app`, `class='ic-app`, "course_syllabus", "env.course", "canvas commons", "lor.instructure.com") {
		return nil
	}
	if wave3EduContainsAny(lowerProbe, "samlrequest", "samlresponse", "log in to canvas", "free-for-teacher platform") {
		return nil
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if rawPageTitle := waveCommonCleanText(extractTitleLinearQuick(rawHTML)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!waveCommonIsGenericTitle(rawPageTitle, &wave3EduTitleOpts) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")
	syllabus := wave3EduExtractBalancedByIDOrTag(rawHTML, "course_syllabus")
	if syllabus == "" {
		if divs := wave3EduExtractBalancedDivsByClass(rawHTML, "show-content", 1); len(divs) > 0 {
			syllabus = waveCommonCleanText(divs[0])
		}
	}
	headings, paras, items := wave3EduExtractDOMSnippets(rawHTML, 15)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && syllabus == "" && len(paras) == 0 {
		return nil
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **Institution / Portal**: "+escapeDeclMarkdownBrackets(siteName))
	}
	bullets = append(bullets, "- **Platform**: Canvas LMS")
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if syllabus != "" {
		sections = append(sections, "## Syllabus\n\n"+syllabus)
	} else if len(paras) > 0 {
		sections = append(sections, "## Course Overview\n\n"+strings.Join(paras, "\n\n"))
	} else if len(items) > 0 {
		var iLines []string
		for _, it := range items {
			iLines = append(iLines, "- "+escapeDeclMarkdownBrackets(it))
		}
		sections = append(sections, "## Modules & Resources\n\n"+strings.Join(iLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
	}
}

// ── #224 edX & Coursera JSON & HTML Extractor ─────────────────────────────────────────────────────

func wave3EduExtractEdxCourseraHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3EduLowerProbe(rawHTML, 180_000)
	isCoursera := strings.Contains(strings.ToLower(baseURL), "coursera.org") || strings.Contains(lowerProbe, "coursera")
	isEdx := strings.Contains(strings.ToLower(baseURL), "edx.org") || strings.Contains(lowerProbe, "edx")
	if !isCoursera && !isEdx {
		return nil
	}

	// Prefer rich Course JSON-LD if present (Coursera & edX)
	if hasJSONLDScriptToken(rawHTML) {
		if courseRes := wave3EduExtractCourseJSONLDCore(rawHTML, baseURL, extractorID); courseRes != nil {
			return courseRes
		}
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if rawPageTitle := waveCommonCleanText(extractTitleLinearQuick(rawHTML)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!waveCommonIsGenericTitle(rawPageTitle, &wave3EduTitleOpts) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")
	headings, paras, items := wave3EduExtractDOMSnippets(rawHTML, 15)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && len(paras) == 0 && len(items) == 0 {
		return nil
	}
	plat := "edX"
	if isCoursera && !isEdx {
		plat = "Coursera"
	}
	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **Platform**: "+escapeDeclMarkdownBrackets(siteName))
	} else {
		bullets = append(bullets, "- **Platform**: "+plat)
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(paras) > 0 {
		sections = append(sections, "## Overview\n\n"+strings.Join(paras, "\n\n"))
	} else if len(items) > 0 {
		var iLines []string
		for _, it := range items {
			iLines = append(iLines, "- "+escapeDeclMarkdownBrackets(it))
		}
		sections = append(sections, "## Highlights\n\n"+strings.Join(iLines, "\n"))
	}
	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
	}
}

// ── #225 Universal Schema.org Course / CourseInstance / EducationalOccupationalProgram ────────────

func wave3EduExtractSchemaCourseHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !hasJSONLDScriptToken(rawHTML) {
		return nil
	}
	lowerProbe := wave3EduLowerProbe(rawHTML, 256*1024)
	if !wave3EduContainsAny(lowerProbe, "course", "courseinstance", "educationaloccupationalprogram") {
		return nil
	}
	return wave3EduExtractCourseJSONLDCore(rawHTML, baseURL, extractorID)
}

func wave3EduNormalizeSchemaTypes(raw any) []string {
	var out []string
	push := func(s string) {
		s = strings.TrimSpace(s)
		if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
			s = s[idx+1:]
		}
		if s != "" {
			out = append(out, strings.ToLower(s))
		}
	}
	switch v := raw.(type) {
	case string:
		push(v)
	case []any:
		for _, el := range v {
			if s, ok := el.(string); ok {
				push(s)
			}
		}
	}
	return out
}

func wave3EduExtractCourseJSONLDCore(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	entities := flattenJsonLdEntitiesFullDocGo(rawHTML)
	if len(entities) == 0 {
		return nil
	}

	var primary map[string]any
	var primaryKind string
	var instances []map[string]any
	var programCourses []map[string]any

	for _, ent := range entities {
		for _, t := range wave3EduNormalizeSchemaTypes(ent["@type"]) {
			switch t {
			case "educationaloccupationalprogram":
				if primary == nil || primaryKind != "educationaloccupationalprogram" {
					primary = ent
					primaryKind = "educationaloccupationalprogram"
				}
			case "course":
				if primary == nil {
					primary = ent
					primaryKind = "course"
				}
			case "courseinstance":
				instances = append(instances, ent)
				if primary == nil {
					primary = ent
					primaryKind = "courseinstance"
				}
			}
		}
	}
	if primary == nil {
		return nil
	}

	name := wave3EduPlain(primary["name"], 220)
	if name == "" && primaryKind == "courseinstance" {
		if cm := wave3EduPlain(primary["courseMode"], 80); cm != "" {
			hTitle, _ := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
			name = wave3EduFirstNonEmpty(hTitle, "Course Instance ("+cm+")")
		}
	}
	if name == "" {
		return nil
	}
	desc := wave3EduPlain(primary["description"], 1200)
	provider := extractPublisherNameSchemaGo(firstNonNilSchemaGo(primary["provider"], primary["publisher"], primary["creator"]))
	courseCode := wave3EduPlain(primary["courseCode"], 60)
	eduLevel := wave3EduPlain(primary["educationalLevel"], 120)
	inLang := wave3EduPlain(primary["inLanguage"], 40)
	credential := wave3EduPlain(firstNonNilSchemaGo(primary["educationalCredentialAwarded"], primary["occupationalCredentialAwarded"]), 160)
	workload := wave3EduPlain(firstNonNilSchemaGo(primary["courseWorkload"], primary["timeRequired"], primary["timeToComplete"]), 80)
	credits := wave3EduPlain(primary["numberOfCredits"], 40)
	programType := wave3EduPlain(primary["programType"], 80)
	occCategory := wave3EduPlain(primary["occupationalCategory"], 120)
	finAid := wave3EduPlain(primary["financialAidEligible"], 40)

	var bullets []string
	bullets = append(bullets, "- **Schema Type**: "+primaryKind)
	if provider != "" {
		bullets = append(bullets, "- **Provider**: "+escapeDeclMarkdownBrackets(provider))
	}
	if courseCode != "" {
		bullets = append(bullets, "- **Course Code**: `"+courseCode+"`")
	}
	if eduLevel != "" {
		bullets = append(bullets, "- **Level**: "+escapeDeclMarkdownBrackets(eduLevel))
	}
	if credential != "" {
		bullets = append(bullets, "- **Credential**: "+escapeDeclMarkdownBrackets(credential))
	}
	if programType != "" {
		bullets = append(bullets, "- **Program Type**: "+escapeDeclMarkdownBrackets(programType))
	}
	if occCategory != "" {
		bullets = append(bullets, "- **Occupational Category**: "+escapeDeclMarkdownBrackets(occCategory))
	}
	if credits != "" {
		bullets = append(bullets, "- **Credits**: "+credits)
	}
	if workload != "" {
		bullets = append(bullets, "- **Workload / Duration**: "+escapeDeclMarkdownBrackets(workload))
	}
	if inLang != "" {
		bullets = append(bullets, "- **Language**: "+inLang)
	}
	if finAid != "" {
		bullets = append(bullets, "- **Financial Aid Eligible**: "+finAid)
	}

	// Offers (price + currency validation per Rule 4)
	offerObj := wave3EduFirstMap(primary["offers"])
	if offerObj != nil {
		if price, ok := wave3EduValidatePrice(offerObj["price"]); ok {
			curr := wave3EduValidateCurrency(wave3EduPlain(offerObj["priceCurrency"], 10))
			if curr != "" {
				bullets = append(bullets, fmt.Sprintf("- **Price**: %s %s", price, curr))
			} else {
				bullets = append(bullets, "- **Price**: "+price)
			}
		}
	}

	// Collect nested hasCourseInstance
	if rawInst := primary["hasCourseInstance"]; rawInst != nil {
		instances = append(instances, wave3EduAsMapSlice(rawInst)...)
	}
	// Collect nested hasCourse (EducationalOccupationalProgram)
	if rawCourses := primary["hasCourse"]; rawCourses != nil {
		programCourses = append(programCourses, wave3EduAsMapSlice(rawCourses)...)
	}

	var records []map[string]any
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}

	if len(instances) > 0 {
		var instRows []string
		seenInst := make(map[string]bool)
		for _, inst := range instances {
			mode := wave3EduPlain(inst["courseMode"], 80)
			start := wave3EduValidateISODate(wave3EduPlain(inst["startDate"], 64))
			end := wave3EduValidateISODate(wave3EduPlain(inst["endDate"], 64))
			instructor := extractAuthorNameSchemaGo(inst["instructor"])
			if mode == "" && start == "" && end == "" && instructor == "" {
				continue
			}
			key := mode + "|" + start + "|" + end + "|" + instructor
			if seenInst[key] {
				continue
			}
			seenInst[key] = true
			rec := map[string]any{"kind": "CourseInstance"}
			if mode != "" {
				rec["courseMode"] = mode
			}
			if start != "" {
				rec["startDate"] = start
			}
			if end != "" {
				rec["endDate"] = end
			}
			if instructor != "" {
				rec["instructor"] = instructor
			}
			if len(records) < wave3EduMaxRecords {
				records = append(records, rec)
			}
			instRows = append(instRows, fmt.Sprintf("| %s | %s | %s | %s |",
				wave3EduFirstNonEmpty(mode, "-"),
				wave3EduFirstNonEmpty(start, "-"),
				wave3EduFirstNonEmpty(end, "-"),
				escapeDeclMarkdownBrackets(wave3EduFirstNonEmpty(instructor, "-")),
			))
		}
		if len(instRows) > 0 {
			sections = append(sections, "## Course Instances\n\n| Mode | Start | End | Instructor |\n|---|---|---|---|\n"+strings.Join(instRows, "\n"))
		}
	}

	if len(programCourses) > 0 {
		var pcRows []string
		for _, pc := range programCourses {
			cName := wave3EduPlain(pc["name"], 180)
			cCode := wave3EduPlain(pc["courseCode"], 40)
			if cName == "" {
				continue
			}
			rec := map[string]any{"kind": "Course", "name": cName}
			if cCode != "" {
				rec["courseCode"] = cCode
			}
			if len(records) < wave3EduMaxRecords {
				records = append(records, rec)
			}
			pcRows = append(pcRows, fmt.Sprintf("| `%s` | %s |", wave3EduFirstNonEmpty(cCode, "-"), escapeDeclMarkdownBrackets(cName)))
		}
		if len(pcRows) > 0 {
			sections = append(sections, "## Program Courses\n\n| Code | Course |\n|---|---|\n"+strings.Join(pcRows, "\n"))
		}
	}

	// Standalone CourseInstance top-level bullets when primary is CourseInstance
	if primaryKind == "courseinstance" {
		if cm := wave3EduPlain(primary["courseMode"], 80); cm != "" {
			bullets = append(bullets, "- **Course Mode**: "+cm)
		}
		if sd := wave3EduValidateISODate(wave3EduPlain(primary["startDate"], 64)); sd != "" {
			bullets = append(bullets, "- **Start Date**: "+sd)
		}
	}

	var links []string
	if u := SanitizeSchemaHTTPSURL(primary["url"], baseURL); u != "" {
		links = append(links, u)
	}
	md := wave3EduRenderBulletsAndSections(name, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

func wave3EduFirstMap(v any) map[string]any {
	switch x := v.(type) {
	case map[string]any:
		return x
	case []any:
		for _, el := range x {
			if m, ok := el.(map[string]any); ok {
				return m
			}
		}
	}
	return nil
}

func wave3EduAsMapSlice(v any) []map[string]any {
	switch x := v.(type) {
	case map[string]any:
		return []map[string]any{x}
	case []any:
		var out []map[string]any
		for _, el := range x {
			if m, ok := el.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

// ── Frozen wave3_cycling_components.go HTML extractors ──
const (
	wave3CycMaxRecords = 25
)

var (
	wave3CycTitleOpts = waveNegativeTitleOpts{
		ExtraNotFoundWordTokens: []string{"406", "429", "forbidden"},
		ExtraGenericTitles:      []string{"search", "kenda tire | corporate | error", "kenda tire|corporate|error"},
	}
	wave3CycNegShellOpts = waveNegativeShellOpts{
		GateChallengePlatform: true,
		SPAShellMaxBytes:      0,
		UseRootDivRegex:       true,
		IncludeMainContentDiv: true,
		ExtraSPAShellMarkers:  []string{"salesforce/aura"},
		URL: waveNegativeURLOpts{
			RejectPageNotFound: true,
			RejectError1:       true,
			RejectErrorAspx:    true,
			RejectLoginPaths:   true,
		},
		Title: wave3CycTitleOpts,
		HardBodyMarkers: []string{
			"just a moment...", "sorry, you have been blocked",
			"enable javascript and cookies to continue",
			"error from cloudfront", "the request could not be satisfied",
			"the requested url was rejected", "your support id is",
			"geo.captcha-delivery.com", "captcha-delivery.com",
			"vercel security checkpoint", "failed to verify your browser",
			"scheduled maintenance", "down for maintenance", "temporarily unavailable",
			"missing authentication token", "whoops, we couldn't find that page",
			"kenda tire | corporate | error",
		},
		CustomCheck: func(mode, rawHTML, probeLower, baseURL, _ string, _ bool) bool {
			if mode == "ifixit_html" && strings.Contains(baseURL, "/embed/") {
				return true
			}
			if mode == "specialized_turbo_support_html" {
				rawLower := probeLower
				if len(rawHTML) > len(probeLower) && len(rawHTML) <= 256*1024 {
					rawLower = asciiLowerExtractString(rawHTML)
				}
				isEGain := strings.Contains(probeLower, "loading_container") ||
					strings.Contains(probeLower, "parselaunchparams") ||
					strings.Contains(probeLower, "saveparamsandloadpage") ||
					strings.Contains(probeLower, "egglobal")
				hasKB := strings.Contains(rawLower, "<article") ||
					strings.Contains(rawLower, "kb-article") ||
					strings.Contains(rawLower, "article-body") ||
					(strings.Contains(rawLower, "<h1") && strings.Contains(rawLower, "<p") && !strings.Contains(rawLower, `<p class="loading_container">`))
				if isEGain && !hasKB {
					return true
				}
			}
			return false
		},
	}
	wave3CycFinalizeOpts = waveFinalizeOpts{MaxRecords: wave3CycMaxRecords}
	wave3CycRxGTIN       = newLazyRegexp(`^\d{8}$|^\d{12}$|^\d{13}$|^\d{14}$`)

	// #341 FOX Tune ID / code
	wave3CycRxFoxTuneCode = newLazyRegexp(`(?i)\b(?:tune\s*(?:id|code)|id\s*code|4-?digit\s*code)\s*[:#]?\s*([A-Z0-9]{4,8})\b`)
	wave3CycRxFoxPathCode = newLazyRegexp(`(?i)/code/([A-Z0-9]{4,8})(?:[/?#]|$)`)

	// #344 E-bike drive system specs
	wave3CycRxTorqueNm   = newLazyRegexp(`(?i)\b(\d{2,3}(?:\.\d+)?)\s*Nm\b`)
	wave3CycRxBatteryWh  = newLazyRegexp(`(?i)\b(\d{3,4}(?:\.\d+)?)\s*Wh\b`)
	wave3CycRxMotorWatt  = newLazyRegexp(`(?i)\b(\d{3,4})\s*W(?:att)?s?\b`)
	wave3CycRxDriveVolt  = newLazyRegexp(`(?i)\b(24|36|43|48|50\.4|52)\s*V\b`)
	wave3CycRxWeightSpec = newLazyRegexp(`(?i)\b(\d{2,4}(?:\.\d+)?)\s*(g|grams|kg)\b`)

	// #346 Tire specs (ETRTO ISO 5775 + imperial/French + TPI + tubeless)
	wave3CycRxETRTOCandidate = newLazyRegexp(`(?:^|[^0-9A-Za-z])(\d{2,3})\s*-\s*(\d{3})(?:$|[^0-9A-Za-z])`)
	wave3CycRxTireSizeImp    = newLazyRegexp(`(?i)\b((?:700|650)\s*[x×]\s*\d{2,3}(?:\s*[bBcC])?|(?:20|24|26|27\.5|29)\s*[x×]\s*\d+(?:\.\d{1,2})?)\b`)
	wave3CycRxTPI            = newLazyRegexp(`(?i)\b(\d{2,3})\s*TPI\b`)

	// #347 Wheel & hub specs
	wave3CycRxHubOLD        = newLazyRegexp(`(?i)\b(100|110|130|135|142|148|150|157|177|197)\s*mm\b`)
	wave3CycRxHubHoles      = newLazyRegexp(`(?i)\b(16|20|24|28|32|36)\s*(?:H|hole|holes|spoke)\b`)
	wave3CycRxHubEngagement = newLazyRegexp(`(?i)\b(\d{2,3}\s*(?:T\s*ratchet|POE|points?\s+of\s+engagement)|[0-9]+(?:\.[0-9]+)?\s*(?:deg|degree|°)\s*engagement)\b`)

	// #348 Brake specs
	wave3CycRxBrakeRotor   = newLazyRegexp(`(?i)\b(140|160|180|200|203|220|223)\s*mm\b`)
	wave3CycRxBrakeThick   = newLazyRegexp(`(?i)\b(1\.8|2\.0|2\.25|2\.3)\s*mm\b`)
	wave3CycRxBrakePistons = newLazyRegexp(`(?i)\b([246])\s*-?\s*piston\b`)

	// #349 Suspension & cockpit compatibility
	wave3CycRxSHIS      = newLazyRegexp(`(?i)\b((?:IS|ZS|EC)(?:34|41|42|44|49|52|56)(?:/[0-9.]+)?)\b`)
	wave3CycRxBCD       = newLazyRegexp(`(?i)\b((?:94|96|104|110|130|144)\s*BCD|Direct\s+Mount|3-Bolt|8-Bolt|Cinch)\b`)
	wave3CycRxShockSize = newLazyRegexp(`(?i)\b((?:165|185|190|200|205|210|216|225|230|240|250)\s*[x×]\s*(?:38|40|42\.5|45|47\.5|50|52\.5|55|57\.5|60|62\.5|65|70|75)(?:\s*mm)?)\b`)
	wave3CycRxClampDiam = newLazyRegexp(`(?i)\b(27\.2|30\.9|31\.6|31\.8|34\.9|35(?:\.0)?)\s*mm\b`)
)

// Wave3CyclingComponentsRunHTML executes a Category O1 HTML extractor and returns DeclarativePostFetchResult.
func frozenB45CyclingComponentsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3CyclingComponentsHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := wave3CycStdHTMLMaxBytes
	if mode == "bicycle_tire_specs_html" || mode == "wheel_hub_specs_html" || mode == "suspension_cockpit_compat_html" || mode == "ebike_drive_systems_html" {
		maxHTML = wave3CycMaxHTMLBytes
	}
	if len(rawHTML) > maxHTML {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, maxHTML)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	// Cheap byte prefilter BEFORE common negative-shell checks or DOM parsing.
	if !wave3CycMatchesPrefilter(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, &wave3CycNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3CycDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "fox_ridefox_html":
		res = wave3CycExtractFoxRidefoxHTML(rawHTML, baseURL, extractorID)
	case "park_tool_html":
		res = wave3CycExtractParkToolHTML(rawHTML, baseURL, extractorID)
	case "ifixit_html":
		res = wave3CycExtractIFixitHTML(rawHTML, baseURL, extractorID)
	case "ebike_drive_systems_html":
		res = wave3CycExtractEBikeDriveHTML(rawHTML, baseURL, extractorID)
	case "specialized_turbo_support_html":
		res = wave3CycExtractSpecializedTurboSupportHTML(rawHTML, baseURL, extractorID)
	case "bicycle_tire_specs_html":
		res = wave3CycExtractBicycleTireSpecsHTML(rawHTML, baseURL, extractorID)
	case "wheel_hub_specs_html", "bicycle_brake_docs_html":
		res = wave3CycExtractComponentSpecHTML(mode, rawHTML, baseURL, extractorID)
	case "suspension_cockpit_compat_html":
		res = wave3CycExtractSuspensionCockpitHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3CycFinalizePostFetch(res)
}

// ── Prefilters & Negative-Shell Guards ───────────────────────────────────────────────────────────

func wave3CycMatchesPrefilter(mode, rawHTML, probeLower, urlLower string) bool {
	if strings.Contains(probeLower, "<h1") ||
		strings.Contains(probeLower, "<table") ||
		strings.Contains(probeLower, "<article") ||
		strings.Contains(probeLower, "application/ld+json") {
		return true
	}
	switch mode {
	case "fox_ridefox_html":
		return strings.Contains(urlLower, "ridefox.com") &&
			(strings.Contains(probeLower, "ridefox") || strings.Contains(probeLower, "tune") || strings.Contains(probeLower, "float") || strings.Contains(probeLower, "service"))
	case "park_tool_html":
		return strings.Contains(urlLower, "parktool.com") &&
			(strings.Contains(probeLower, "park tool") || strings.Contains(probeLower, "repair") || strings.Contains(probeLower, "<ol") || strings.Contains(probeLower, "tools needed"))
	case "ifixit_html":
		return strings.Contains(urlLower, "ifixit.com") &&
			(strings.Contains(probeLower, "ifixit") || strings.Contains(probeLower, "step") || strings.Contains(probeLower, "difficulty"))
	case "ebike_drive_systems_html":
		return (strings.Contains(urlLower, "yamaha") || strings.Contains(urlLower, "brose") || strings.Contains(urlLower, "qore-system") || strings.Contains(urlLower, "mahle") || strings.Contains(urlLower, "fazua")) &&
			(strings.Contains(probeLower, "wh") || strings.Contains(probeLower, "nm") || strings.Contains(probeLower, "motor") || strings.Contains(probeLower, "battery") || strings.Contains(probeLower, "drive"))
	case "specialized_turbo_support_html":
		return strings.Contains(urlLower, "support.specialized.com") &&
			(strings.Contains(probeLower, "turbo") || strings.Contains(probeLower, "specialized") || strings.Contains(probeLower, "kb"))
	case "bicycle_tire_specs_html":
		if strings.Contains(probeLower, "tpi") || strings.Contains(probeLower, "etrto") || strings.Contains(probeLower, "tubeless") || strings.Contains(probeLower, "data-row") {
			return true
		}
		if len(rawHTML) > 65536 {
			tail := rawHTML[65536:]
			return indexFoldASCIIExtract(tail, "tpi") >= 0 ||
				indexFoldASCIIExtract(tail, "<table") >= 0 ||
				indexFoldASCIIExtract(tail, "application/ld+json") >= 0
		}
		return false
	case "wheel_hub_specs_html":
		if strings.Contains(probeLower, "hub") || strings.Contains(probeLower, "boost") || strings.Contains(probeLower, "148") || strings.Contains(probeLower, "142") || strings.Contains(probeLower, "engagement") || strings.Contains(probeLower, "bearing") {
			return true
		}
		if len(rawHTML) > 65536 {
			tail := rawHTML[65536:]
			return indexFoldASCIIExtract(tail, "<h1") >= 0 ||
				indexFoldASCIIExtract(tail, "<table") >= 0 ||
				indexFoldASCIIExtract(tail, "application/ld+json") >= 0
		}
		return false
	case "bicycle_brake_docs_html":
		if strings.Contains(probeLower, "rotor") || strings.Contains(probeLower, "caliper") || strings.Contains(probeLower, "brake") || strings.Contains(probeLower, "mineral oil") || strings.Contains(probeLower, "dot ") {
			return true
		}
		if len(rawHTML) > 65536 {
			tail := rawHTML[65536:]
			return indexFoldASCIIExtract(tail, "<h1") >= 0 ||
				indexFoldASCIIExtract(tail, "<table") >= 0 ||
				indexFoldASCIIExtract(tail, "application/ld+json") >= 0
		}
		return false
	case "suspension_cockpit_compat_html":
		if strings.Contains(probeLower, "shis") || strings.Contains(probeLower, "bcd") || strings.Contains(probeLower, "headset") || strings.Contains(probeLower, "chainring") || strings.Contains(probeLower, "shock") || strings.Contains(probeLower, "compat") {
			return true
		}
		if len(rawHTML) > 65536 {
			tail := rawHTML[65536:]
			return indexFoldASCIIExtract(tail, "<h1") >= 0 ||
				indexFoldASCIIExtract(tail, "<table") >= 0 ||
				indexFoldASCIIExtract(tail, "application/ld+json") >= 0
		}
		return false
	default:
		return false
	}
}

// ── Shared Extraction & Hygiene Helpers ──────────────────────────────────────────────────────────

func wave3CycStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3CycPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3CycStringVal(v), maxLen)
}

func wave3CycFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3CycIntPtr(n int) *int    { return &n }
func wave3CycBoolPtr(b bool) *bool { return &b }

func wave3CycFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3CycMaxRecords {
		if res.Total == nil {
			res.Total = wave3CycIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3CycMaxRecords]
		res.Returned = wave3CycIntPtr(len(res.Records))
		res.Truncated = wave3CycBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3CycAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3CycSlimHTMLForDOM(rawHTML string, maxBytes int) string {
	slim := stripScriptsAndStylesDeclHTML(rawHTML)
	if maxBytes > 0 && len(slim) > maxBytes {
		slim = truncateUTF8SafeFullDocGo(slim, maxBytes)
	}
	return slim
}

func wave3CycFragToMD(frag, baseURL string) string {
	if strings.TrimSpace(frag) == "" {
		return ""
	}
	if len(frag) > 128*1024 {
		frag = truncateUTF8SafeFullDocGo(frag, 128*1024)
	}
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           false,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown)
}

func wave3CycParseStrictPrice(raw string) (string, string) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "$$", "$")
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return "", ""
	}
	var currency string
	upper := strings.ToUpper(cleaned)
	switch {
	case strings.Contains(upper, "USD") || strings.Contains(cleaned, "$"):
		currency = "USD"
	case strings.Contains(upper, "EUR") || strings.Contains(cleaned, "€"):
		currency = "EUR"
	case strings.Contains(upper, "GBP") || strings.Contains(cleaned, "£"):
		currency = "GBP"
	case strings.Contains(upper, "CAD"):
		currency = "CAD"
	case strings.Contains(upper, "AUD"):
		currency = "AUD"
	}
	rawNum := waveCommonExtractPriceNum(cleaned)
	if rawNum == "" {
		return "", ""
	}
	numStr := strings.ReplaceAll(rawNum, ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val <= 0 || val > 1_000_000 {
		return "", ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64), currency
}

func wave3CycValidGTIN(raw string) string {
	s := strings.TrimSpace(raw)
	if wave3CycRxGTIN.MatchString(s) {
		return s
	}
	return ""
}

type wave3CycProductMeta struct {
	Name         string
	Brand        string
	SKU          string
	MPN          string
	GTIN         string
	Price        string
	Currency     string
	Availability string
	Description  string
}

func wave3CycExtractProductJSONLD(rawHTML string) wave3CycProductMeta {
	var out wave3CycProductMeta
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 32) {
		if !jsonLDHasType(ld, "Product") && !jsonLDHasType(ld, "ProductGroup") {
			continue
		}
		if out.Name == "" {
			out.Name = wave3CycPlain(ld["name"], 220)
		}
		if out.Description == "" {
			out.Description = wave3CycPlain(ld["description"], 800)
		}
		if out.Brand == "" {
			switch br := ld["brand"].(type) {
			case map[string]any:
				out.Brand = wave3CycPlain(br["name"], 100)
			case string:
				out.Brand = wave3CycPlain(br, 100)
			}
		}
		if out.SKU == "" {
			out.SKU = wave3CycPlain(ld["sku"], 80)
		}
		if out.MPN == "" {
			out.MPN = wave3CycPlain(ld["mpn"], 80)
		}
		if out.GTIN == "" {
			for _, gk := range []string{"gtin14", "gtin13", "gtin12", "gtin8", "gtin"} {
				if g := wave3CycValidGTIN(wave3CycStringVal(ld[gk])); g != "" {
					out.GTIN = g
					break
				}
			}
		}
		parseOffer := func(o map[string]any) {
			if out.Price == "" {
				p, c := wave3CycParseStrictPrice(wave3CycStringVal(o["price"]))
				if p != "" {
					out.Price = p
					if nc := normalizeCurrencyWave2b(o["priceCurrency"]); nc != "" {
						out.Currency = nc
					} else if c != "" {
						out.Currency = c
					}
				}
			}
			if out.Availability == "" {
				out.Availability = normalizeAvailabilityDeclHTML(wave3CycStringVal(o["availability"]))
			}
		}
		switch off := ld["offers"].(type) {
		case map[string]any:
			parseOffer(off)
		case []any:
			for _, elem := range off {
				if om, ok := elem.(map[string]any); ok {
					parseOffer(om)
					if out.Price != "" {
						break
					}
				}
			}
		}
	}
	return out
}

func wave3CycAppendProductBullets(bullets *[]string, pm wave3CycProductMeta) {
	if pm.Brand != "" {
		*bullets = append(*bullets, "- **Brand**: "+pm.Brand)
	}
	if pm.SKU != "" {
		*bullets = append(*bullets, "- **SKU**: `"+pm.SKU+"`")
	}
	if pm.MPN != "" && pm.MPN != pm.SKU {
		*bullets = append(*bullets, "- **MPN**: `"+pm.MPN+"`")
	}
	if pm.GTIN != "" {
		*bullets = append(*bullets, "- **GTIN**: `"+pm.GTIN+"`")
	}
	if pm.Price != "" {
		if pm.Currency != "" {
			*bullets = append(*bullets, "- **Price**: "+pm.Price+" "+pm.Currency)
		} else {
			*bullets = append(*bullets, "- **Price**: "+pm.Price)
		}
	}
	if pm.Availability != "" {
		*bullets = append(*bullets, "- **Availability**: "+pm.Availability)
	}
}

func wave3CycApplyProductToRecord(rec map[string]any, pm wave3CycProductMeta) {
	if pm.Brand != "" {
		rec["brand"] = pm.Brand
	}
	if pm.SKU != "" {
		rec["sku"] = pm.SKU
	}
	if pm.MPN != "" {
		rec["mpn"] = pm.MPN
	}
	if pm.GTIN != "" {
		rec["gtin"] = pm.GTIN
	}
	if pm.Price != "" {
		rec["price"] = pm.Price
	}
	if pm.Currency != "" {
		rec["currency"] = pm.Currency
	}
	if pm.Availability != "" {
		rec["availability"] = pm.Availability
	}
}

func wave3CycExtractTablesMarkdown(doc *HTMLDoc, maxTables int) (string, [][][]string) {
	if doc == nil {
		return "", nil
	}
	tables := doc.Select("table", maxTables)
	if len(tables) == 0 {
		return "", nil
	}
	var sections []string
	var parsedTables [][][]string
	for _, tbl := range tables {
		rows := tbl.TableRows()
		if len(rows) < 2 || len(rows[0]) == 0 {
			continue
		}
		cols := len(rows[0])
		if cols > 10 {
			cols = 10
		}
		headers := make([]string, cols)
		for c := 0; c < cols; c++ {
			headers[c] = SanitizeSchemaPlainField(rows[0][c], 80)
			if headers[c] == "" {
				headers[c] = fmt.Sprintf("Col %d", c+1)
			}
		}
		var dataRows [][]string
		for rIdx := 1; rIdx < len(rows) && len(dataRows) < wave3CycMaxRecords; rIdx++ {
			r := rows[rIdx]
			dr := make([]string, cols)
			nonEmpty := false
			for c := 0; c < cols; c++ {
				if c < len(r) {
					dr[c] = SanitizeSchemaPlainField(r[c], 140)
					if dr[c] != "" {
						nonEmpty = true
					}
				}
			}
			if nonEmpty {
				dataRows = append(dataRows, dr)
			}
		}
		if len(dataRows) == 0 {
			continue
		}
		sections = append(sections, formatDeclarativeGFMTable(headers, dataRows))
		parsedTables = append(parsedTables, append([][]string{headers}, dataRows...))
	}
	return strings.Join(sections, "\n\n"), parsedTables
}

func wave3CycExtractDLSpecs(doc *HTMLDoc) ([][]string, map[string]string) {
	if doc == nil {
		return nil, nil
	}
	dl := doc.DLMap("dl")
	if len(dl) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(dl))
	for k := range dl {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var rows [][]string
	clean := make(map[string]string, len(dl))
	for _, k := range keys {
		ck := SanitizeSchemaPlainField(k, 80)
		cv := SanitizeSchemaPlainField(dl[k], 240)
		if ck == "" || cv == "" {
			continue
		}
		clean[ck] = cv
		if len(rows) < wave3CycMaxRecords {
			rows = append(rows, []string{ck, cv})
		}
	}
	return rows, clean
}

func wave3CycExtractManualLinks(doc *HTMLDoc, baseURL string, extraKeywords ...string) ([]string, []string) {
	if doc == nil {
		return nil, nil
	}
	var mdLines []string
	var rawLinks []string
	seen := make(map[string]bool)
	for _, a := range doc.Select("a[href]", 150) {
		href := SanitizeSchemaHTTPSURL(a.AttrOrEmpty("href"), baseURL)
		if href == "" || seen[href] {
			continue
		}
		hl := strings.ToLower(href)
		txt := SanitizeSchemaPlainField(a.Text(), 120)
		tl := strings.ToLower(txt)
		matched := strings.Contains(hl, ".pdf") ||
			strings.Contains(hl, "manual") ||
			strings.Contains(hl, "service") ||
			strings.Contains(hl, "datasheet") ||
			strings.Contains(hl, "tech") ||
			strings.Contains(tl, "manual") ||
			strings.Contains(tl, "service guide") ||
			strings.Contains(tl, "bleed") ||
			strings.Contains(tl, "datasheet") ||
			strings.Contains(tl, "pdf")
		if !matched {
			for _, kw := range extraKeywords {
				if kw != "" && (strings.Contains(hl, kw) || strings.Contains(tl, kw)) {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}
		seen[href] = true
		rawLinks = append(rawLinks, href)
		label := txt
		if label == "" {
			label = href
		}
		mdLines = append(mdLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(label), href))
		if len(rawLinks) >= 12 {
			break
		}
	}
	return mdLines, rawLinks
}

func wave3CycExtractMainMarkdown(doc *HTMLDoc, baseURL string, selectors ...string) string {
	if doc == nil {
		return ""
	}
	for _, sel := range selectors {
		frag := doc.HTML(sel)
		if strings.TrimSpace(frag) == "" {
			continue
		}
		if md := wave3CycFragToMD(frag, baseURL); md != "" {
			return md
		}
	}
	return ""
}

func wave3CycFindAllUnique(rx *lazyRegexp, text string, limit int) []string {
	if rx == nil || text == "" || limit <= 0 {
		return nil
	}
	matches := rx.FindAllStringSubmatch(text, limit*3)
	var out []string
	seen := make(map[string]bool)
	for _, m := range matches {
		val := ""
		if len(m) >= 2 && strings.TrimSpace(m[1]) != "" {
			val = strings.TrimSpace(m[1])
		} else if len(m) >= 1 {
			val = strings.TrimSpace(m[0])
		}
		if val == "" {
			continue
		}
		key := strings.ToLower(val)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, val)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// ── #341 FOX RideFOX ─────────────────────────────────────────────────────────────────────────────

func wave3CycExtractFoxRidefoxHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycStdHTMLMaxBytes)
	if doc == nil {
		return nil
	}
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CycTitleOpts, true, false)
	if title == "" {
		return nil
	}
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(waveCommonExtractMetaDesc(rawHTML), pm.Description)

	// Extract FOX Tune ID / 4-char code from URL or page text
	tuneCode := ""
	if m := wave3CycRxFoxPathCode.FindStringSubmatch(baseURL); len(m) >= 2 {
		tuneCode = strings.ToUpper(m[1])
	}
	bodyText := doc.Text("main, article, body")
	if tuneCode == "" {
		if m := wave3CycRxFoxTuneCode.FindStringSubmatch(bodyText); len(m) >= 2 {
			tuneCode = strings.ToUpper(m[1])
		}
	}

	dlRows, dlMap := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "tune", "interval", "chart", "oil")
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".help-content", ".tech-content", ".product__description")

	if len(dlRows) == 0 && tablesMD == "" && len(manualLines) == 0 && mainMD == "" && desc == "" && tuneCode == "" {
		return nil
	}

	var bullets []string
	if tuneCode != "" {
		bullets = append(bullets, "- **FOX Tune ID**: `"+tuneCode+"`")
	}
	wave3CycAppendProductBullets(&bullets, pm)
	for _, k := range []string{"model year", "year", "chassis", "travel", "wheel size", "damper", "air spring", "rake", "offset", "service interval", "serial"} {
		if v := dlMap[k]; v != "" {
			bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Technical & Service Tables\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Service Docs & Manuals\n\n"+strings.Join(manualLines, "\n"))
	}
	if mainMD != "" && tablesMD == "" && len(dlRows) == 0 {
		blocks = append(blocks, mainMD)
	} else if mainMD != "" && len(mainMD) <= 2000 {
		blocks = append(blocks, "## Details\n\n"+mainMD)
	}

	rec := map[string]any{
		"source": "fox-ridefox",
		"title":  title,
		"url":    baseURL,
	}
	if tuneCode != "" {
		rec["tuneCode"] = tuneCode
	}
	wave3CycApplyProductToRecord(rec, pm)
	if len(dlMap) > 0 {
		rec["specs"] = dlMap
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
	}
}

// ── #342 Park Tool ───────────────────────────────────────────────────────────────────────────────

func wave3CycExtractParkToolHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycStdHTMLMaxBytes)
	if doc == nil {
		return nil
	}
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CycTitleOpts, true, false)
	if title == "" {
		return nil
	}
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(waveCommonExtractMetaDesc(rawHTML), pm.Description)

	var ldTools []string
	var ldSteps []string
	var ldTime string
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 24) {
		if !jsonLDHasType(ld, "HowTo") && !jsonLDHasType(ld, "TechArticle") && !jsonLDHasType(ld, "Article") {
			continue
		}
		if t := wave3CycPlain(ld["totalTime"], 64); t != "" && ldTime == "" {
			ldTime = t
		}
		for _, toolKey := range []string{"tool", "supply"} {
			if arr, ok := ld[toolKey].([]any); ok {
				for _, item := range arr {
					if m, okM := item.(map[string]any); okM {
						if nm := wave3CycPlain(m["name"], 120); nm != "" {
							ldTools = append(ldTools, nm)
						}
					} else if s := wave3CycPlain(item, 120); s != "" {
						ldTools = append(ldTools, s)
					}
				}
			}
		}
		if steps, ok := ld["step"].([]any); ok {
			for _, st := range steps {
				if sm, okS := st.(map[string]any); okS {
					txt := wave3CycFirstNonEmpty(wave3CycPlain(sm["text"], 500), wave3CycPlain(sm["name"], 240))
					if txt != "" {
						ldSteps = append(ldSteps, txt)
					}
				}
			}
		}
	}

	// DOM tools needed & ordered repair steps
	var domTools []string
	for _, node := range doc.Select(".tools-needed li, #tools-needed li, [data-tools] li", 30) {
		if t := SanitizeSchemaPlainField(node.Text(), 140); t != "" {
			domTools = append(domTools, t)
		}
	}
	if len(domTools) == 0 {
		domTools = ldTools
	}

	var domSteps []string
	for _, node := range doc.Select("article ol li, main ol li, .repair-steps li, .article-body ol li", 40) {
		if t := SanitizeSchemaPlainField(node.Text(), 500); t != "" {
			domSteps = append(domSteps, t)
		}
	}
	if len(domSteps) == 0 {
		domSteps = ldSteps
	}

	dlRows, _ := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "repair", "instruction")
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "article", "main", ".article-body", ".product-description")

	if len(domTools) == 0 && len(domSteps) == 0 && len(dlRows) == 0 && tablesMD == "" && mainMD == "" && desc == "" {
		return nil
	}

	var bullets []string
	wave3CycAppendProductBullets(&bullets, pm)
	if ldTime != "" {
		bullets = append(bullets, "- **Estimated Time**: "+ldTime)
	}
	if len(domTools) > 0 {
		bullets = append(bullets, fmt.Sprintf("- **Tools Needed**: %d", len(domTools)))
	}
	if len(domSteps) > 0 {
		bullets = append(bullets, fmt.Sprintf("- **Repair Steps**: %d", len(domSteps)))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(domTools) > 0 {
		var tLines []string
		for _, t := range domTools {
			tLines = append(tLines, "- "+escapeDeclMarkdownBrackets(t))
		}
		blocks = append(blocks, "## Tools Needed\n\n"+strings.Join(tLines, "\n"))
	}
	if len(domSteps) > 0 {
		var sLines []string
		for i, st := range domSteps {
			if i >= wave3CycMaxRecords {
				break
			}
			sLines = append(sLines, fmt.Sprintf("%d. %s", i+1, st))
		}
		blocks = append(blocks, "## Repair Steps\n\n"+strings.Join(sLines, "\n"))
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Specification Tables\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Manuals & Instructions\n\n"+strings.Join(manualLines, "\n"))
	}
	if len(domSteps) == 0 && mainMD != "" {
		blocks = append(blocks, mainMD)
	}

	var recs []map[string]any
	if len(domSteps) > 0 {
		for i, st := range domSteps {
			if i >= wave3CycMaxRecords {
				break
			}
			recs = append(recs, map[string]any{
				"source": "park-tool",
				"step":   i + 1,
				"text":   st,
			})
		}
	} else {
		rec := map[string]any{
			"source": "park-tool",
			"title":  title,
			"url":    baseURL,
		}
		wave3CycApplyProductToRecord(rec, pm)
		recs = append(recs, rec)
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #343 iFixit (HTML; JSON migrated to pure-data dslV2 in batch 35) ────────────────────────────

func wave3CycExtractIFixitHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycStdHTMLMaxBytes)
	if doc == nil {
		return nil
	}
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CycTitleOpts, true, false)
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	var steps []string
	for _, s := range doc.Select(".stepLines li, .step-lines li, ol.steps li, [itemprop='step'] [itemprop='text']", 40) {
		if t := SanitizeSchemaPlainField(s.Text(), 500); t != "" {
			steps = append(steps, t)
		}
	}
	var tools []string
	for _, t := range doc.Select(".tools-list li, #tools li, [itemprop='tool']", 25) {
		if txt := SanitizeSchemaPlainField(t.Text(), 140); txt != "" {
			tools = append(tools, txt)
		}
	}
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".guide-body", ".wiki-content")
	if len(steps) == 0 && len(tools) == 0 && mainMD == "" && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(tools) > 0 {
		var tl []string
		for _, t := range tools {
			tl = append(tl, "- "+escapeDeclMarkdownBrackets(t))
		}
		blocks = append(blocks, "## Tools\n\n"+strings.Join(tl, "\n"))
	}
	if len(steps) > 0 {
		var sl []string
		for i, st := range steps {
			if i >= wave3CycMaxRecords {
				break
			}
			sl = append(sl, fmt.Sprintf("%d. %s", i+1, st))
		}
		blocks = append(blocks, "## Steps\n\n"+strings.Join(sl, "\n"))
	} else if mainMD != "" {
		blocks = append(blocks, mainMD)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{{"source": "ifixit", "title": title, "url": baseURL}},
	}
}

// ── #344 E-Bike Drive Systems ────────────────────────────────────────────────────────────────────

func wave3CycExtractEBikeDriveHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CycTitleOpts, true, false)
	if title == "" {
		return nil
	}
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(waveCommonExtractMetaDesc(rawHTML), pm.Description)
	bodyText := doc.Text("main, article, body")

	torques := wave3CycFindAllUnique(wave3CycRxTorqueNm, bodyText, 6)
	batteries := wave3CycFindAllUnique(wave3CycRxBatteryWh, bodyText, 6)
	powers := wave3CycFindAllUnique(wave3CycRxMotorWatt, bodyText, 6)
	volts := wave3CycFindAllUnique(wave3CycRxDriveVolt, bodyText, 4)

	dlRows, dlMap := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "drive", "battery", "motor", "system")
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".specs", ".technical-data")

	if len(torques) == 0 && len(batteries) == 0 && len(powers) == 0 && len(dlRows) == 0 && tablesMD == "" && mainMD == "" && desc == "" {
		return nil
	}

	var bullets []string
	wave3CycAppendProductBullets(&bullets, pm)
	if len(torques) > 0 {
		bullets = append(bullets, "- **Torque**: "+strings.Join(torques, ", ")+" Nm")
	}
	if len(powers) > 0 {
		bullets = append(bullets, "- **Motor Power**: "+strings.Join(powers, ", ")+" W")
	}
	if len(batteries) > 0 {
		bullets = append(bullets, "- **Battery Capacity**: "+strings.Join(batteries, ", ")+" Wh")
	}
	if len(volts) > 0 {
		bullets = append(bullets, "- **System Voltage**: "+strings.Join(volts, ", ")+" V")
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Drive System Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Specification Tables\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Manuals & Datasheets\n\n"+strings.Join(manualLines, "\n"))
	}
	if mainMD != "" && tablesMD == "" && len(dlRows) == 0 {
		blocks = append(blocks, mainMD)
	}

	rec := map[string]any{
		"source": "ebike-drive-systems",
		"title":  title,
		"url":    baseURL,
	}
	wave3CycApplyProductToRecord(rec, pm)
	if len(torques) > 0 {
		rec["torqueNm"] = torques
	}
	if len(batteries) > 0 {
		rec["batteryWh"] = batteries
	}
	if len(powers) > 0 {
		rec["motorWatts"] = powers
	}
	if len(dlMap) > 0 {
		rec["specs"] = dlMap
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
	}
}

// ── #345 Specialized Turbo Support ───────────────────────────────────────────────────────────────

func wave3CycExtractSpecializedTurboSupportHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycStdHTMLMaxBytes)
	if doc == nil {
		return nil
	}
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CycTitleOpts, true, false)
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)

	// Extract Article / TechArticle / FAQPage JSON-LD if rendered
	var ldAuthor, ldUpdated, ldBody string
	var qaLines []string
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 24) {
		if jsonLDHasType(ld, "Article") || jsonLDHasType(ld, "TechArticle") || jsonLDHasType(ld, "WebPage") {
			if ldAuthor == "" {
				ldAuthor = extractJSONLDAuthorName(ld["author"])
			}
			if ldUpdated == "" {
				ldUpdated = wave3CycPlain(ld["dateModified"], 32)
			}
			if ldBody == "" {
				ldBody = wave3CycPlain(ld["articleBody"], 2400)
			}
		}
		if jsonLDHasType(ld, "FAQPage") {
			if mainEnt, ok := ld["mainEntity"].([]any); ok {
				for _, rq := range mainEnt {
					if qm, okQ := rq.(map[string]any); okQ {
						q := wave3CycPlain(qm["name"], 240)
						a := ""
						if am, okA := qm["acceptedAnswer"].(map[string]any); okA {
							a = wave3CycPlain(am["text"], 800)
						}
						if q != "" && a != "" {
							qaLines = append(qaLines, fmt.Sprintf("### %s\n\n%s", escapeDeclMarkdownBrackets(q), a))
						}
					}
				}
			}
		}
	}

	var breadcrumbs []string
	for _, b := range doc.Select("nav[aria-label*='breadcrumb'] a, .breadcrumb a, .breadcrumbs a", 12) {
		if bt := SanitizeSchemaPlainField(b.Text(), 64); bt != "" {
			breadcrumbs = append(breadcrumbs, bt)
		}
	}

	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "turbo", "firmware", "diagnostic", "battery")
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "article", ".kb-article", ".article-body", "main")
	if mainMD == "" && ldBody != "" {
		mainMD = ldBody
	}
	if mainMD == "" && len(qaLines) == 0 && tablesMD == "" {
		return nil
	}

	var bullets []string
	if len(breadcrumbs) > 0 {
		bullets = append(bullets, "- **Breadcrumbs**: "+strings.Join(breadcrumbs, " > "))
	}
	if ldAuthor != "" {
		bullets = append(bullets, "- **Author**: "+ldAuthor)
	}
	if ldUpdated != "" {
		bullets = append(bullets, "- **Updated**: "+ldUpdated)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if mainMD != "" {
		blocks = append(blocks, mainMD)
	}
	if len(qaLines) > 0 {
		blocks = append(blocks, "## Diagnostic Q&A\n\n"+strings.Join(qaLines, "\n\n"))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Diagnostic & Error Code Tables\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Related Manuals & Support Links\n\n"+strings.Join(manualLines, "\n"))
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        ldAuthor,
		PublishedTime: ldUpdated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{{
			"source": "specialized-turbo-support",
			"title":  title,
			"url":    baseURL,
		}},
	}
}

// ── #346 Bicycle Tire Specs (Strict ISO 5775 ETRTO Validator) ────────────────────────────────────

func wave3CycExtractValidatedETRTOTokens(text string, limit int) []string {
	if text == "" || limit <= 0 {
		return nil
	}
	matches := wave3CycRxETRTOCandidate.FindAllStringSubmatch(text, -1)
	var out []string
	seen := make(map[string]bool)
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		norm, ok := IsValidISO5775ETRTO(m[1] + "-" + m[2])
		if !ok || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func wave3CycExtractBicycleTireSpecsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(waveCommonExtractMetaDesc(rawHTML), pm.Description)
	slimHTML := wave3CycSlimHTMLForDOM(rawHTML, 512*1024)
	doc := ParseHTMLDoc(slimHTML, 512*1024)
	if doc == nil {
		return nil
	}
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CycTitleOpts, true, false)
	if title == "" {
		return nil
	}

	// Collect text from body AND data-row attributes (used by Teravail/Shopify variant tables).
	var scanBuf strings.Builder
	scanBuf.WriteString(doc.Text("main, article, body"))
	for _, rowNode := range doc.Select("[data-row]", 40) {
		if dr := SanitizeSchemaPlainField(rowNode.AttrOrEmpty("data-row"), 160); dr != "" {
			scanBuf.WriteByte(' ')
			scanBuf.WriteString(dr)
		}
	}
	scanText := scanBuf.String()
	if len(scanText) > 128*1024 {
		scanText = scanText[:128*1024]
	}

	etrtoList := wave3CycExtractValidatedETRTOTokens(scanText, 25)
	impSizes := wave3CycFindAllUnique(wave3CycRxTireSizeImp, scanText, 12)
	tpis := wave3CycFindAllUnique(wave3CycRxTPI, scanText, 8)
	weights := wave3CycFindAllUnique(wave3CycRxWeightSpec, scanText, 8)

	lowerScan := strings.ToLower(scanText)
	var compounds []string
	for _, comp := range []string{"3C MaxxTerra", "3C MaxxGrip", "3C MaxxSpeed", "ADDIX Speedgrip", "ADDIX Soft", "ADDIX Ultra Soft", "ADDIX Race", "BlackChili", "Light & Supple", "Durable", "Dual Compound", "SG2"} {
		if strings.Contains(lowerScan, strings.ToLower(comp)) {
			compounds = append(compounds, comp)
		}
	}
	var beads []string
	for _, bead := range []string{"Foldable", "Folding", "Wire", "Aramid", "Kevlar"} {
		if strings.Contains(lowerScan, strings.ToLower(bead)) {
			beads = append(beads, bead)
		}
	}
	var tubeless []string
	for _, tl := range []string{"Tubeless Ready", "TLR", "TLE", "TCS", "TR", "Hookless"} {
		if tl == "TR" {
			if strings.Contains(scanText, " TR ") || strings.Contains(scanText, "(TR)") || strings.Contains(scanText, "/TR") {
				tubeless = append(tubeless, tl)
			}
			continue
		}
		if strings.Contains(lowerScan, strings.ToLower(tl)) {
			tubeless = append(tubeless, tl)
		}
	}

	dlRows, _ := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	mainMD := ""
	if tablesMD == "" && len(dlRows) == 0 {
		mainMD = wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".product__description")
	}

	if len(etrtoList) == 0 && len(impSizes) == 0 && len(tpis) == 0 && len(dlRows) == 0 && tablesMD == "" && mainMD == "" && desc == "" {
		return nil
	}

	var bullets []string
	wave3CycAppendProductBullets(&bullets, pm)
	if len(etrtoList) > 0 {
		bullets = append(bullets, "- **ETRTO (ISO 5775)**: "+strings.Join(etrtoList, ", "))
	}
	if len(impSizes) > 0 {
		bullets = append(bullets, "- **Wheel / Tire Sizes**: "+strings.Join(impSizes, ", "))
	}
	if len(tpis) > 0 {
		bullets = append(bullets, "- **TPI**: "+strings.Join(tpis, ", "))
	}
	if len(compounds) > 0 {
		bullets = append(bullets, "- **Compound**: "+strings.Join(compounds, ", "))
	}
	if len(beads) > 0 {
		bullets = append(bullets, "- **Bead**: "+strings.Join(beads, ", "))
	}
	if len(tubeless) > 0 {
		bullets = append(bullets, "- **Tubeless**: "+strings.Join(tubeless, ", "))
	}
	if len(weights) > 0 {
		bullets = append(bullets, "- **Weights**: "+strings.Join(weights, ", "))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Tire Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Size & Spec Tables\n\n"+tablesMD)
	}
	if mainMD != "" && tablesMD == "" && len(dlRows) == 0 {
		blocks = append(blocks, mainMD)
	}

	rec := map[string]any{
		"source": "bicycle-tire-specs",
		"title":  title,
		"url":    baseURL,
	}
	wave3CycApplyProductToRecord(rec, pm)
	if len(etrtoList) > 0 {
		rec["etrtoSizes"] = etrtoList
	}
	if len(impSizes) > 0 {
		rec["tireSizes"] = impSizes
	}
	if len(tpis) > 0 {
		rec["tpi"] = tpis
	}
	if len(compounds) > 0 {
		rec["compounds"] = compounds
	}
	if len(beads) > 0 {
		rec["beads"] = beads
	}
	if len(tubeless) > 0 {
		rec["tubeless"] = tubeless
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
	}
}

// ── #347 Wheel & Hub Specs ───────────────────────────────────────────────────────────────────────

// ── #348 Bicycle Brake Docs ──────────────────────────────────────────────────────────────────────

// ── #349 Suspension & Cockpit Compatibility ──────────────────────────────────────────────────────

func wave3CycExtractComponentSpecHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	isBrake := mode == "bicycle_brake_docs_html"
	maxBytes := wave3CycMaxHTMLBytes
	if isBrake {
		maxBytes = wave3CycStdHTMLMaxBytes
	}
	doc := ParseHTMLDoc(rawHTML, maxBytes)
	if doc == nil {
		return nil
	}
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CycTitleOpts, true, false)
	if title == "" {
		return nil
	}
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(waveCommonExtractMetaDesc(rawHTML), pm.Description)
	bodyText := doc.Text("main, article, body")
	lowerText := strings.ToLower(bodyText)

	matchTokens := func(candidates []string) []string {
		var out []string
		for _, c := range candidates {
			if strings.Contains(lowerText, strings.ToLower(c)) {
				out = append(out, c)
			}
		}
		return out
	}

	var dlRows [][]string
	var dlMap map[string]string
	var tablesMD, mainMD string
	var manualLines, manualLinks []string
	var bullets []string
	wave3CycAppendProductBullets(&bullets, pm)

	sourceSlug := "wheel-hub-specs"
	dlHeading := "## Hub & Wheel Specifications"
	tblHeading := "## Technical Tables"
	manHeading := "## Service Manuals & Exploded Views"
	extraRecFields := map[string][]string{}
	hasDomainSpec := false

	if isBrake {
		sourceSlug = "bicycle-brake-docs"
		dlHeading = "## Brake Specifications"
		tblHeading = "## Rotor & Pad Compatibility Tables"
		manHeading = "## Service & Bleed Manuals"
		rotors := wave3CycFindAllUnique(wave3CycRxBrakeRotor, bodyText, 8)
		thicknesses := wave3CycFindAllUnique(wave3CycRxBrakeThick, bodyText, 4)
		pistons := wave3CycFindAllUnique(wave3CycRxBrakePistons, bodyText, 4)
		fluids := matchTokens([]string{"Mineral Oil", "Royal Blood", "DOT 5.1", "DOT 4"})
		mounts := matchTokens([]string{"Post Mount", "Flat Mount", "IS Mount", "Center Lock", "6-Bolt"})
		dlRows, dlMap = wave3CycExtractDLSpecs(doc)
		tablesMD, _ = wave3CycExtractTablesMarkdown(doc, 6)
		manualLines, manualLinks = wave3CycExtractManualLinks(doc, baseURL, "brake", "bleed", "rotor", "pad")
		mainMD = wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".product__description", ".woocommerce-product-details__short-description")
		hasDomainSpec = len(rotors) > 0 || len(fluids) > 0 || len(pistons) > 0
		if len(pistons) > 0 {
			bullets = append(bullets, "- **Caliper Pistons**: "+strings.Join(pistons, ", ")+"-piston")
			extraRecFields["pistons"] = pistons
		}
		if len(fluids) > 0 {
			bullets = append(bullets, "- **Brake Fluid**: "+strings.Join(fluids, ", "))
			extraRecFields["fluid"] = fluids
		}
		if len(rotors) > 0 {
			bullets = append(bullets, "- **Rotor Sizes**: "+strings.Join(rotors, ", ")+" mm")
			extraRecFields["rotorSizesMm"] = rotors
		}
		if len(thicknesses) > 0 {
			bullets = append(bullets, "- **Rotor Thickness**: "+strings.Join(thicknesses, ", ")+" mm")
		}
		if len(mounts) > 0 {
			bullets = append(bullets, "- **Mount Standard**: "+strings.Join(mounts, ", "))
		}
	} else {
		olds := wave3CycFindAllUnique(wave3CycRxHubOLD, bodyText, 8)
		holes := wave3CycFindAllUnique(wave3CycRxHubHoles, bodyText, 6)
		engagements := wave3CycFindAllUnique(wave3CycRxHubEngagement, bodyText, 6)
		freehubs := matchTokens([]string{"XD", "XDR", "Micro Spline", "HG", "Shimano HG", "Campagnolo", "N3W"})
		mounts := matchTokens([]string{"Center Lock", "Centerlock", "6-Bolt", "IS 6-Bolt"})
		dlRows, dlMap = wave3CycExtractDLSpecs(doc)
		tablesMD, _ = wave3CycExtractTablesMarkdown(doc, 6)
		manualLines, manualLinks = wave3CycExtractManualLinks(doc, baseURL, "hub", "wheel", "ratchet", "bearing")
		mainMD = wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".product__description", ".collection-products")
		hasDomainSpec = len(olds) > 0 || len(holes) > 0 || len(engagements) > 0 || len(freehubs) > 0
		if len(olds) > 0 {
			bullets = append(bullets, "- **Axle Spacing (O.L.D.)**: "+strings.Join(olds, ", ")+" mm")
			extraRecFields["axleSpacingMm"] = olds
		}
		if len(holes) > 0 {
			bullets = append(bullets, "- **Spoke Drilling**: "+strings.Join(holes, ", ")+"H")
		}
		if len(engagements) > 0 {
			bullets = append(bullets, "- **Engagement**: "+strings.Join(engagements, ", "))
			extraRecFields["engagement"] = engagements
		}
		if len(freehubs) > 0 {
			bullets = append(bullets, "- **Freehub Bodies**: "+strings.Join(freehubs, ", "))
			extraRecFields["freehubs"] = freehubs
		}
		if len(mounts) > 0 {
			bullets = append(bullets, "- **Rotor Mount**: "+strings.Join(mounts, ", "))
		}
	}

	if !hasDomainSpec && len(dlRows) == 0 && tablesMD == "" && mainMD == "" && desc == "" {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, dlHeading+"\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, tblHeading+"\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, manHeading+"\n\n"+strings.Join(manualLines, "\n"))
	}
	if mainMD != "" && tablesMD == "" && len(dlRows) == 0 {
		blocks = append(blocks, mainMD)
	}

	rec := map[string]any{
		"source": sourceSlug,
		"title":  title,
		"url":    baseURL,
	}
	wave3CycApplyProductToRecord(rec, pm)
	for k, v := range extraRecFields {
		rec[k] = v
	}
	if len(dlMap) > 0 {
		rec["specs"] = dlMap
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
	}
}

func wave3CycExtractSuspensionCockpitHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(waveCommonExtractMetaDesc(rawHTML), pm.Description)
	slimHTML := wave3CycSlimHTMLForDOM(rawHTML, 512*1024)
	doc := ParseHTMLDoc(slimHTML, 512*1024)
	if doc == nil {
		return nil
	}
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3CycTitleOpts, true, false)
	if title == "" {
		return nil
	}
	bodyText := doc.Text("main, article, body")
	if len(bodyText) > 128*1024 {
		bodyText = bodyText[:128*1024]
	}

	shisCodes := wave3CycFindAllUnique(wave3CycRxSHIS, bodyText, 12)
	bcds := wave3CycFindAllUnique(wave3CycRxBCD, bodyText, 8)
	shockSizes := wave3CycFindAllUnique(wave3CycRxShockSize, bodyText, 8)
	clamps := wave3CycFindAllUnique(wave3CycRxClampDiam, bodyText, 6)

	dlRows, dlMap := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 8)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "fit", "compat", "shis", "spring", "headset", "shock")
	mainMD := ""
	if tablesMD == "" && len(dlRows) == 0 {
		mainMD = wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".product__description")
	}

	hasStructuredProduct := pm.Name != "" && (pm.Price != "" || pm.Brand != "")
	shopifyProductType := ""
	if hasStructuredProduct {
		if idx := indexFoldASCIIExtract(rawHTML, "var meta"); idx >= 0 {
			if rawMeta, _, okMeta := ExtractBalancedJSONAt(rawHTML, idx+len("var meta"), 65536); okMeta {
				if metaObj, okObj := parseJSONObjectDeclHTML(rawMeta); okObj && metaObj != nil {
					if pObj, okP := metaObj["product"].(map[string]any); okP {
						shopifyProductType = wave3CycPlain(pObj["type"], 120)
					}
				}
			}
		}
	}

	if len(shisCodes) == 0 && len(bcds) == 0 && len(shockSizes) == 0 && len(clamps) == 0 && len(dlRows) == 0 && tablesMD == "" && mainMD == "" && desc == "" && !hasStructuredProduct {
		return nil
	}

	var bullets []string
	wave3CycAppendProductBullets(&bullets, pm)
	if shopifyProductType != "" {
		bullets = append(bullets, "- **Product Type**: "+shopifyProductType)
	}
	if len(shisCodes) > 0 {
		bullets = append(bullets, "- **SHIS Headset Standards**: "+strings.Join(shisCodes, ", "))
	}
	if len(bcds) > 0 {
		bullets = append(bullets, "- **Chainring Mount / BCD**: "+strings.Join(bcds, ", "))
	}
	if len(shockSizes) > 0 {
		bullets = append(bullets, "- **Shock Eye-to-Eye x Stroke**: "+strings.Join(shockSizes, ", "))
	}
	if len(clamps) > 0 {
		bullets = append(bullets, "- **Clamp / Post Diameters**: "+strings.Join(clamps, ", ")+" mm")
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Compatibility & Fitment Specs\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Compatibility Charts\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Fitment & Tuning Manuals\n\n"+strings.Join(manualLines, "\n"))
	}
	if mainMD != "" && tablesMD == "" && len(dlRows) == 0 {
		blocks = append(blocks, mainMD)
	}

	rec := map[string]any{
		"source": "suspension-cockpit-compat",
		"title":  title,
		"url":    baseURL,
	}
	wave3CycApplyProductToRecord(rec, pm)
	if shopifyProductType != "" {
		rec["productType"] = shopifyProductType
	}
	if len(shisCodes) > 0 {
		rec["shis"] = shisCodes
	}
	if len(bcds) > 0 {
		rec["bcd"] = bcds
	}
	if len(shockSizes) > 0 {
		rec["shockSizes"] = shockSizes
	}
	if len(clamps) > 0 {
		rec["diametersMm"] = clamps
	}
	if len(dlMap) > 0 {
		rec["specs"] = dlMap
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
	}
}
