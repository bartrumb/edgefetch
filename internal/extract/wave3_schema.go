package extract

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3SchemaMaxHTMLBytes  = 2 * 1024 * 1024
	wave3SchemaMaxEvents     = 25
	wave3SchemaMaxListItems  = 50
	wave3SchemaMaxRecordsCap = 25
)

var (
	wave3SchemaTitleOpts = waveNegativeTitleOpts{
		ExtraNotFoundWordTokens: []string{"406", "forbidden"},
	}
	wave3SchemaNegShellOpts = waveNegativeShellOpts{
		URL: waveNegativeURLOpts{
			RejectError1:    true,
			Reject404Dot:    true,
			RejectErrorAspx: true,
		},
		Title:                   wave3SchemaTitleOpts,
		ConditionalMaintMaxB:    48 * 1024,
		CheckLoginTitleMaxBytes: 48 * 1024,
		SPAShellMaxBytes:        16384,
		ExtraSPAShellMarkers:    []string{"<ui-view></ui-view>"},
		HardBodyMarkers: []string{
			"window.kpsdk", "kp_uidz", "_incapsula_resource",
			"incapsula incident", "making sure you're not a bot!",
		},
		CustomCheck: func(_, rawHTML, lower, _, title string, _ bool) bool {
			if len(rawHTML) < 48*1024 {
				for _, maint := range []string{"scheduled maintenance", "down for maintenance", "under maintenance", "temporarily unavailable", "503 service unavailable"} {
					if strings.Contains(lower, maint) {
						return true
					}
				}
				if title != "" && waveCommonRxLoginTitle.MatchString(strings.TrimSpace(title)) {
					return true
				}
			}
			if len(rawHTML) < 16384 &&
				!strings.Contains(lower, "<h1") &&
				!strings.Contains(lower, "<article") &&
				!strings.Contains(lower, "<table") {
				for _, spa := range []string{
					`<div id="root"></div>`,
					`<div id="app"></div>`,
					`<div id="__next"></div>`,
					`<div id="__nuxt"></div>`,
					`<app-root></app-root>`,
					`<ui-view></ui-view>`,
				} {
					if strings.Contains(lower, spa) {
						return true
					}
				}
			}
			return false
		},
	}
)

// registerBuiltinHTMLModesWave3Schema registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Schema() {
	for _, mode := range []string{
		"schema_faq_howto_html",
		"schema_software_app_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3SchemaRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
	registerDSLV2DispatchHTMLModes(map[string]string{
		"schema_localbusiness_html": "schema-localbusiness",
		"schema_vehicle_html":       "schema-vehicle",
		"schema_dataset_html":       "schema-dataset",
		"schema_medical_html":       "schema-medical",
	})
	// Ticketing sites have their own adapters. The mode keeps refusing their hosts for packs that still name it.
	registerExternalHTMLModeLazyBuiltin("schema_event_html", func(rawHTML, baseURL string, getCurrentMD func() string, extractorID string) *DeclarativePostFetchResult {
		if builtInHTMLRouteExcludesHost("schema-event", baseURL) {
			return nil
		}
		return dispatchLegacyHTMLModeToDSLV2("schema-event", rawHTML, baseURL, getCurrentMD, extractorID)
	})
}

// builtInHTMLRouteExcludesHost reports whether an htmlRoute of the built-in adapter lists baseURL's host in
// `match.excludeHosts`.
func builtInHTMLRouteExcludesHost(adapterID, baseURL string) bool {
	m := LookupBuiltInManifest(adapterID)
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if m == nil || err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for _, hr := range m.HTMLRoutes {
		for _, pattern := range hr.Match.ExcludeHosts {
			if matchesHostPatternLinearGo(host, pattern) {
				return true
			}
		}
	}
	return false
}

// IsWave3SchemaHTMLMode reports whether mode is handled by Category D Universal Schema.org extractors (#237-#241).
func IsWave3SchemaHTMLMode(mode string) bool {
	switch mode {
	case "schema_faq_howto_html", "schema_software_app_html":
		return true
	default:
		return false
	}
}

func wave3SchemaDefaultExtractorID(mode string) string {
	switch mode {
	case "schema_faq_howto_html":
		return "schema-faq-howto"
	case "schema_software_app_html":
		return "schema-software-app"
	default:
		return ""
	}
}

// Wave3SchemaRunHTML executes a Category D Universal Schema.org HTML extractor.
func Wave3SchemaRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3SchemaHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3SchemaMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3SchemaMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	if !hasJSONLDScriptToken(rawHTML) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, "", baseURL, &wave3SchemaNegShellOpts) {
		return nil
	}
	if !wave3SchemaPassesModePrefilter(mode, rawHTML, baseURL) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3SchemaDefaultExtractorID(mode)
	}

	entities := ExtractJSONLDObjects(rawHTML, 250)
	if len(entities) == 0 {
		return nil
	}
	graph := wave3SchemaBuildGraph(entities)

	var res *DeclarativePostFetchResult
	switch mode {
	case "schema_faq_howto_html":
		res = wave3SchemaExtractFAQHowTo(graph, rawHTML, baseURL, extractorID)
	case "schema_software_app_html":
		res = wave3SchemaExtractSoftwareApp(graph, rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

func wave3SchemaPassesModePrefilter(mode, rawHTML, _ string) bool {
	switch mode {
	case "schema_faq_howto_html":
		return wave3SchemaContainsAnyFold(rawHTML, "faqpage", "howto")
	case "schema_software_app_html":
		return wave3SchemaContainsAnyFold(rawHTML, "softwareapplication", "webapplication", "mobileapplication")
	default:
		return false
	}
}

func wave3SchemaContainsAnyFold(haystack string, needles ...string) bool {
	for _, n := range needles {
		if indexFoldASCIIExtract(haystack, n) >= 0 {
			return true
		}
	}
	return false
}

func wave3SchemaHasCommercePlatformMarkers(rawHTML string) bool {
	return wave3SchemaContainsAnyFold(rawHTML,
		"shopify.shop",
		"myshopify.com",
		"cdn.shopify.com",
		"woocommerce-",
		"squarespace",
		"wixstatic",
	)
}

// ── Shared JSON-LD Graph & Field Helpers ────────────────────────────────────────────────────────

type wave3SchemaGraph struct {
	entities       []map[string]any
	nestedEntities []map[string]any
	byID           map[string]map[string]any
	allTypes       map[string]bool
}

func wave3SchemaBuildGraph(entities []map[string]any) *wave3SchemaGraph {
	g := &wave3SchemaGraph{
		entities: entities,
		byID:     make(map[string]map[string]any, len(entities)*2),
		allTypes: make(map[string]bool, len(entities)*2),
	}
	visited := 0
	var walk func(node any, depth int, isTop bool)
	walk = func(node any, depth int, isTop bool) {
		if node == nil || depth > 6 || visited > 500 {
			return
		}
		switch v := node.(type) {
		case []any:
			for _, el := range v {
				if visited > 500 {
					break
				}
				walk(el, depth+1, false)
			}
		case map[string]any:
			visited++
			if !isTop {
				g.nestedEntities = append(g.nestedEntities, v)
			}
			if id, ok := v["@id"].(string); ok {
				if tid := strings.TrimSpace(id); tid != "" {
					existing, exists := g.byID[tid]
					isRich := len(v) > 1 && (v["@type"] != nil || v["name"] != nil || v["text"] != nil || v["streetAddress"] != nil || v["latitude"] != nil)
					existingRich := len(existing) > 1 && (existing["@type"] != nil || existing["name"] != nil || existing["text"] != nil || existing["streetAddress"] != nil || existing["latitude"] != nil)
					if !exists || (!existingRich && isRich) {
						g.byID[tid] = v
					}
				}
			}
			for _, t := range normalizeSchemaTypesSchemaGo(v["@type"]) {
				g.allTypes[strings.ToLower(t)] = true
			}
			for k, child := range v {
				if k == "@id" || k == "@type" || k == "@context" {
					continue
				}
				switch child.(type) {
				case map[string]any, []any:
					walk(child, depth+1, false)
				}
			}
		}
	}
	for _, ent := range entities {
		walk(ent, 0, true)
	}
	return g
}

func (g *wave3SchemaGraph) hasAnyType(types ...string) bool {
	for _, t := range types {
		if g.allTypes[strings.ToLower(t)] {
			return true
		}
	}
	return false
}

func (g *wave3SchemaGraph) resolve(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return nil
	}
	if id, hasID := m["@id"].(string); hasID {
		if target, found := g.byID[strings.TrimSpace(id)]; found && target != nil {
			// Prefer the resolved graph node when the reference object only carries `@id` (or minimal wrapper keys).
			if len(m) <= 2 && m["@type"] == nil && m["name"] == nil && m["text"] == nil && m["streetAddress"] == nil && m["latitude"] == nil {
				return target
			}
		}
	}
	return m
}

func (g *wave3SchemaGraph) resolveList(v any) []map[string]any {
	switch x := v.(type) {
	case map[string]any:
		if r := g.resolve(x); r != nil {
			return []map[string]any{r}
		}
	case []any:
		out := make([]map[string]any, 0, len(x))
		for _, el := range x {
			if r := g.resolve(el); r != nil {
				out = append(out, r)
			}
		}
		return out
	}
	return nil
}

func wave3SchemaHasEntityType(ent map[string]any, targetLower string) bool {
	for _, t := range normalizeSchemaTypesSchemaGo(ent["@type"]) {
		if strings.ToLower(t) == targetLower {
			return true
		}
	}
	return false
}

func wave3SchemaFindMatchingType(ent map[string]any, allowed map[string]bool) string {
	for _, t := range normalizeSchemaTypesSchemaGo(ent["@type"]) {
		if allowed[strings.ToLower(t)] {
			return t
		}
	}
	return ""
}

func wave3SchemaPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(v, maxLen)
}

func wave3SchemaFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3SchemaJoinStrings(v any, maxItems, maxItemLen int) string {
	switch x := v.(type) {
	case string, json.Number, float64, int, int64:
		return wave3SchemaPlain(x, maxItemLen)
	case []any:
		var parts []string
		seen := make(map[string]bool)
		for _, el := range x {
			if len(parts) >= maxItems {
				break
			}
			var s string
			switch em := el.(type) {
			case map[string]any:
				s = wave3SchemaPlain(firstNonNilSchemaGo(em["name"], em["text"], em["value"]), maxItemLen)
			default:
				s = wave3SchemaPlain(el, maxItemLen)
			}
			if s != "" && !seen[s] {
				seen[s] = true
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		return wave3SchemaPlain(firstNonNilSchemaGo(x["name"], x["text"], x["value"]), maxItemLen)
	}
	return ""
}

func (g *wave3SchemaGraph) extractActorName(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return wave3SchemaPlain(x, 180)
	case map[string]any:
		r := g.resolve(x)
		return wave3SchemaPlain(firstNonNilSchemaGo(r["name"], r["alternateName"]), 180)
	case []any:
		var parts []string
		for i := 0; i < len(x) && len(parts) < 5; i++ {
			if n := g.extractActorName(x[i]); n != "" {
				parts = append(parts, n)
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

func wave3SchemaValidatePrice(raw any) (string, bool) {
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

func wave3SchemaValidateCurrency(raw string) string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if waveCommonIsCurrency3(c, false) {
		return c
	}
	return ""
}

type wave3SchemaOfferInfo struct {
	PriceText string
	Price     string
	Currency  string
	URL       string
	Seller    string
}

func (g *wave3SchemaGraph) extractOffer(raw any, baseURL string) wave3SchemaOfferInfo {
	var offerMap map[string]any
	switch x := raw.(type) {
	case map[string]any:
		offerMap = g.resolve(x)
	case []any:
		for _, el := range x {
			if m := g.resolve(el); m != nil {
				offerMap = m
				break
			}
		}
	}
	if offerMap == nil {
		return wave3SchemaOfferInfo{}
	}
	var info wave3SchemaOfferInfo
	priceRaw := firstNonNilSchemaGo(offerMap["price"], offerMap["lowPrice"])
	if p, ok := wave3SchemaValidatePrice(priceRaw); ok {
		info.Price = p
		info.Currency = wave3SchemaValidateCurrency(wave3SchemaPlain(offerMap["priceCurrency"], 10))
		if info.Currency != "" {
			info.PriceText = info.Price + " " + info.Currency
		} else {
			info.PriceText = info.Price
		}
	}
	info.URL = SanitizeSchemaHTTPSURL(offerMap["url"], baseURL)
	info.Seller = g.extractActorName(offerMap["seller"])
	return info
}

func wave3SchemaExtractRating(raw any) string {
	m, ok := raw.(map[string]any)
	if !ok || m == nil {
		return ""
	}
	val := wave3SchemaPlain(m["ratingValue"], 24)
	if val == "" {
		return ""
	}
	best := wave3SchemaPlain(m["bestRating"], 16)
	cnt := wave3SchemaPlain(firstNonNilSchemaGo(m["ratingCount"], m["reviewCount"]), 24)
	out := val
	if best != "" {
		out += " / " + best
	} else {
		out += " / 5"
	}
	if cnt != "" {
		out += " (" + cnt + " reviews)"
	}
	return out
}

// wave3SchemaDedupeBullets keeps the first `- **Label**: value` bullet per label (case-insensitive) so a structured
// field never renders twice; non-labelled bullets dedupe on their exact text.
func wave3SchemaDedupeBullets(bullets []string) []string {
	out := make([]string, 0, len(bullets))
	seen := make(map[string]bool, len(bullets))
	for _, b := range bullets {
		key := strings.TrimSpace(b)
		if rest, ok := strings.CutPrefix(key, "- **"); ok {
			if end := strings.Index(rest, "**"); end > 0 {
				key = "label:" + strings.ToLower(strings.TrimSpace(rest[:end]))
			}
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, b)
	}
	return out
}

// wave3SchemaSoftwareAppBodyMaxRunes bounds the page main body appended under a SoftwareApplication card.
const wave3SchemaSoftwareAppBodyMaxRunes = 20_000

// wave3SchemaMainBodyMarkdown returns the page's own main-content Markdown (universal extractors skipped, so this
// never re-enters the adapter sweep) with a leading H1 equal to title removed, since the card already renders it.
func wave3SchemaMainBodyMarkdown(rawHTML, baseURL, title string) string {
	ext := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	body := strings.TrimSpace(ext.Markdown)
	if first, rest, ok := strings.Cut(body, "\n"); ok || strings.HasPrefix(body, "# ") {
		if h := strings.TrimSpace(strings.TrimPrefix(first, "# ")); strings.HasPrefix(first, "# ") && strings.EqualFold(h, strings.TrimSpace(title)) {
			body = strings.TrimSpace(rest)
		}
	}
	return sliceRunesMax(body, wave3SchemaSoftwareAppBodyMaxRunes)
}

func wave3SchemaRenderMarkdown(title string, bullets, sections []string) string {
	var blocks []string
	if title != "" {
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	for _, sec := range sections {
		if t := strings.TrimSpace(sec); t != "" {
			blocks = append(blocks, t)
		}
	}
	return strings.TrimSpace(strings.Join(blocks, "\n\n"))
}

// ── #234 schema-recipe ──────────────────────────────────────────────────────────────────────────

// ── #237 schema-vehicle ─────────────────────────────────────────────────────────────────────────

// ── #238 schema-faq-howto ───────────────────────────────────────────────────────────────────────

func wave3SchemaExtractFAQHowTo(g *wave3SchemaGraph, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	// CRITICAL YIELD (`f` < `r`): must yield when domain-specific vertical Schema.org types are present.
	if g.hasAnyType(
		"recipe",
		"product", "productgroup",
		"jobposting",
		"course", "courseinstance", "educationaloccupationalprogram",
		"softwareapplication", "webapplication", "mobileapplication",
		"medicalwebpage", "medicalcondition", "drug", "physician", "medicalclinic",
		"dataset", "datacatalog",
		"vehicle", "car", "motorcycle", "motorizedbicycle",
		"event", "sportsevent", "musicevent", "educationevent", "businessevent", "socialevent", "theaterevent", "festival",
	) {
		return nil
	}

	var faqEnt map[string]any
	var howToEnt map[string]any
	for _, ent := range g.entities {
		if faqEnt == nil && wave3SchemaHasEntityType(ent, "faqpage") {
			faqEnt = ent
		}
		if howToEnt == nil && wave3SchemaHasEntityType(ent, "howto") {
			howToEnt = ent
		}
	}

	if faqEnt != nil {
		if res := wave3SchemaBuildFAQResult(g, faqEnt, rawHTML, baseURL, extractorID); res != nil {
			return res
		}
	}
	if howToEnt != nil {
		if res := wave3SchemaBuildHowToResult(g, howToEnt, baseURL, extractorID); res != nil {
			return res
		}
	}
	return nil
}

func wave3SchemaBuildFAQResult(g *wave3SchemaGraph, faq map[string]any, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	qNodes := g.resolveList(firstNonNilSchemaGo(faq["mainEntity"], faq["hasPart"]))
	if len(qNodes) == 0 {
		for _, ent := range g.entities {
			if wave3SchemaHasEntityType(ent, "question") && (ent["acceptedAnswer"] != nil || ent["suggestedAnswer"] != nil) {
				qNodes = append(qNodes, ent)
			}
		}
	}
	if len(qNodes) == 0 {
		return nil
	}

	var records []map[string]any
	var qaBlocks []string
	for i := 0; i < len(qNodes) && len(records) < wave3SchemaMaxListItems; i++ {
		q := g.resolve(qNodes[i])
		if q == nil {
			continue
		}
		qText := wave3SchemaPlain(firstNonNilSchemaGo(q["name"], q["headline"], q["text"]), 400)
		if qText == "" {
			continue
		}
		ansRaw := q["acceptedAnswer"]
		if ansRaw == nil {
			if arr, ok := q["suggestedAnswer"].([]any); ok && len(arr) > 0 {
				ansRaw = arr[0]
			} else {
				ansRaw = q["suggestedAnswer"]
			}
		}
		var ansSrc any
		if ansObj := g.resolve(ansRaw); ansObj != nil {
			ansSrc = firstNonNilSchemaGo(ansObj["text"], ansObj["articleBody"], ansObj["name"])
		} else {
			ansSrc = firstNonNilSchemaGo(ansRaw, q["answer"])
		}
		ansPlain := wave3SchemaPlain(ansSrc, 2000)
		if ansPlain == "" {
			continue
		}
		rec := map[string]any{
			"kind":     "Question",
			"position": len(records) + 1,
			"question": qText,
			"answer":   ansPlain,
		}
		if qURL := SanitizeSchemaHTTPSURL(q["url"], baseURL); qURL != "" {
			rec["url"] = qURL
		}
		records = append(records, rec)
		qaBlocks = append(qaBlocks, fmt.Sprintf("### %s\n\n%s", escapeDeclMarkdownBrackets(qText), escapeDeclMarkdownBlock(ansPlain)))
	}
	if len(records) == 0 {
		return nil
	}

	title := wave3SchemaFirstNonEmpty(
		wave3SchemaPlain(firstNonNilSchemaGo(faq["name"], faq["headline"]), 220),
		wave3SchemaPlain(extractTitleLinearQuick(rawHTML), 220),
		"FAQ",
	)
	desc := wave3SchemaPlain(faq["description"], 800)
	bullets := []string{
		"- **Schema Type**: FAQPage",
		fmt.Sprintf("- **Questions**: %d", len(records)),
	}
	var sections []string
	if desc != "" {
		sections = append(sections, escapeDeclMarkdownBlock(desc))
	}
	sections = append(sections, "## Questions & Answers\n\n"+strings.Join(qaBlocks, "\n\n"))
	var links []string
	if u := SanitizeSchemaHTTPSURL(faq["url"], baseURL); u != "" {
		links = append(links, u)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    wave3SchemaRenderMarkdown(title, bullets, sections),
		Links:       links,
		Records:     records,
	}
}

func wave3SchemaBuildHowToResult(g *wave3SchemaGraph, howto map[string]any, baseURL, extractorID string) *DeclarativePostFetchResult {
	title := wave3SchemaPlain(firstNonNilSchemaGo(howto["name"], howto["headline"]), 240)
	if title == "" {
		return nil
	}
	desc := wave3SchemaPlain(howto["description"], 1000)
	totalTime := wave3SchemaPlain(firstNonNilSchemaGo(howto["totalTime"], howto["performTime"]), 60)

	collectNamed := func(raw any) []string {
		var out []string
		switch x := raw.(type) {
		case string:
			if s := wave3SchemaPlain(x, 180); s != "" {
				out = append(out, s)
			}
		case map[string]any:
			if s := wave3SchemaPlain(firstNonNilSchemaGo(x["name"], x["text"]), 180); s != "" {
				out = append(out, s)
			}
		case []any:
			for _, el := range x {
				if len(out) >= 40 {
					break
				}
				switch em := el.(type) {
				case string:
					if s := wave3SchemaPlain(em, 180); s != "" {
						out = append(out, s)
					}
				case map[string]any:
					if s := wave3SchemaPlain(firstNonNilSchemaGo(em["name"], em["text"]), 180); s != "" {
						out = append(out, s)
					}
				}
			}
		}
		return out
	}

	supplies := collectNamed(howto["supply"])
	tools := collectNamed(howto["tool"])

	var stepRecords []map[string]any
	var stepLines []string
	var pushStep func(raw any, sectionName string)
	pushStep = func(raw any, sectionName string) {
		if raw == nil || len(stepRecords) >= wave3SchemaMaxListItems {
			return
		}
		switch st := raw.(type) {
		case string:
			txt := wave3SchemaPlain(st, 1500)
			if txt == "" {
				return
			}
			pos := len(stepRecords) + 1
			rec := map[string]any{"kind": "HowToStep", "position": pos, "text": txt}
			if sectionName != "" {
				rec["section"] = sectionName
			}
			stepRecords = append(stepRecords, rec)
			stepLines = append(stepLines, fmt.Sprintf("%d. %s", pos, escapeDeclMarkdownBrackets(txt)))
		case []any:
			for _, sub := range st {
				pushStep(sub, sectionName)
			}
		case map[string]any:
			m := g.resolve(st)
			if m == nil {
				return
			}
			if subItems, ok := m["itemListElement"].([]any); ok && len(subItems) > 0 && m["text"] == nil {
				secTitle := wave3SchemaPlain(m["name"], 180)
				if secTitle != "" {
					stepLines = append(stepLines, "### "+escapeDeclMarkdownBrackets(secTitle))
				}
				pushStep(subItems, wave3SchemaFirstNonEmpty(secTitle, sectionName))
				return
			}
			stepTitle := wave3SchemaPlain(m["name"], 200)
			stepText := wave3SchemaPlain(firstNonNilSchemaGo(m["text"], m["description"]), 1500)
			if stepText == "" && stepTitle == "" {
				return
			}
			pos := len(stepRecords) + 1
			rec := map[string]any{"kind": "HowToStep", "position": pos}
			if sectionName != "" {
				rec["section"] = sectionName
			}
			if stepTitle != "" {
				rec["title"] = stepTitle
			}
			if stepText != "" {
				rec["text"] = stepText
			}
			if su := SanitizeSchemaHTTPSURL(m["url"], baseURL); su != "" {
				rec["url"] = su
			}
			stepRecords = append(stepRecords, rec)
			if stepTitle != "" && stepTitle != stepText && stepText != "" {
				stepLines = append(stepLines, fmt.Sprintf("%d. **%s** — %s", pos, escapeDeclMarkdownBrackets(stepTitle), escapeDeclMarkdownBrackets(stepText)))
			} else {
				stepLines = append(stepLines, fmt.Sprintf("%d. %s", pos, escapeDeclMarkdownBrackets(wave3SchemaFirstNonEmpty(stepText, stepTitle))))
			}
		}
	}
	pushStep(firstNonNilSchemaGo(howto["step"], howto["steps"]), "")

	if len(stepRecords) == 0 && desc == "" {
		return nil
	}

	bullets := []string{"- **Schema Type**: HowTo"}
	if totalTime != "" {
		bullets = append(bullets, "- **Total Time**: "+totalTime)
	}
	if len(supplies) > 0 {
		bullets = append(bullets, "- **Supplies**: "+escapeDeclMarkdownBrackets(strings.Join(supplies, ", ")))
	}
	if len(tools) > 0 {
		bullets = append(bullets, "- **Tools**: "+escapeDeclMarkdownBrackets(strings.Join(tools, ", ")))
	}
	if len(stepRecords) > 0 {
		bullets = append(bullets, fmt.Sprintf("- **Steps**: %d", len(stepRecords)))
	}

	var sections []string
	if desc != "" {
		sections = append(sections, escapeDeclMarkdownBlock(desc))
	}
	if len(stepLines) > 0 {
		sections = append(sections, "## Steps\n\n"+strings.Join(stepLines, "\n"))
	}
	var links []string
	if u := SanitizeSchemaHTTPSURL(howto["url"], baseURL); u != "" {
		links = append(links, u)
	}
	out := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    wave3SchemaRenderMarkdown(title, bullets, sections),
		Links:       links,
	}
	if len(stepRecords) > 0 {
		out.Records = stepRecords
	}
	return out
}

// ── #239 schema-dataset ─────────────────────────────────────────────────────────────────────────

// ── #240 schema-software-app ────────────────────────────────────────────────────────────────────

var wave3SchemaSoftwareTypes = map[string]bool{
	"softwareapplication": true,
	"webapplication":      true,
	"mobileapplication":   true,
}

const wave3SchemaSoftwareAppArticleMinWords = 200

var wave3SchemaNonProseDropTags = map[string]bool{
	"script":   true,
	"style":    true,
	"noscript": true,
	"svg":      true,
	"iframe":   true,
	"object":   true,
	"embed":    true,
	"nav":      true,
	"aside":    true,
	"header":   true,
	"footer":   true,
	"form":     true,
}

func wave3SchemaNormalizeHostPort(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	host = strings.TrimPrefix(host, "www.")
	port := u.Port()
	if port != "" && !((strings.EqualFold(u.Scheme, "https") && port == "443") || (strings.EqualFold(u.Scheme, "http") && port == "80")) {
		return host + ":" + port
	}
	return host
}

func wave3SchemaSamePageURL(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if wave3SchemaNormalizeHostPort(a) != wave3SchemaNormalizeHostPort(b) {
		return false
	}
	pathA := strings.TrimRight(a.Path, "/")
	pathB := strings.TrimRight(b.Path, "/")
	return pathA == pathB && a.RawQuery == b.RawQuery
}

func wave3SchemaExtractCanonicalURL(rawHTML string, base *url.URL) *url.URL {
	if base == nil {
		return nil
	}
	pos := 0
	for i := 0; i < 64 && pos < len(rawHTML); i++ {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "link", nil, pos)
		if !ok {
			break
		}
		pos = open.openEnd
		rel, _ := getAttrValueLinearDeclHTML(open.attrStr, "rel")
		if !strings.EqualFold(strings.TrimSpace(rel), "canonical") {
			continue
		}
		href, okH := getAttrValueLinearDeclHTML(open.attrStr, "href")
		if !okH {
			continue
		}
		ref, err := url.Parse(strings.TrimSpace(href))
		if err != nil {
			continue
		}
		resolved := base.ResolveReference(ref)
		if resolved.Host != "" && (strings.EqualFold(resolved.Scheme, "https") || strings.EqualFold(resolved.Scheme, "http")) {
			resolved.Fragment = ""
			resolved.RawFragment = ""
			return resolved
		}
	}
	return nil
}

func wave3SchemaBalancedElementInners(rawHTML, tagLower string, maxItems int) []string {
	var out []string
	var noDbl, noSgl bool
	pos := 0
	n := len(rawHTML)
	for pos < n && len(out) < maxItems {
		openTag, ok := scanNextHTMLTagQuoteAwareGo(rawHTML, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		if openTag.tagLower != tagLower || openTag.isClosing {
			pos = openTag.end
			continue
		}
		if openTag.selfClosing {
			pos = openTag.end
			continue
		}
		bodyStart := openTag.end
		depth := 1
		scanPos := bodyStart
		closed := false
		for scanPos < n {
			innerTag, okInner := scanNextHTMLTagQuoteAwareGo(rawHTML, scanPos, &noDbl, &noSgl)
			if !okInner {
				break
			}
			if innerTag.tagLower == tagLower {
				if innerTag.isClosing {
					depth--
					if depth == 0 {
						out = append(out, rawHTML[bodyStart:innerTag.start])
						pos = innerTag.end
						closed = true
						break
					}
				} else if !innerTag.selfClosing {
					depth++
				}
			}
			scanPos = innerTag.end
		}
		if !closed {
			out = append(out, rawHTML[bodyStart:])
			break
		}
	}
	return out
}

func wave3SchemaMainOrArticleWords(rawHTML string) int {
	maxWords := 0
	for _, tag := range []struct {
		name  string
		limit int
	}{
		{"article", 8},
		{"main", 4},
	} {
		for _, frag := range wave3SchemaBalancedElementInners(rawHTML, tag.name, tag.limit) {
			cleaned := stripHTMLDropTagsDeclHTML(frag, wave3SchemaNonProseDropTags)
			words := countWordsSchemaGo(html.UnescapeString(waveCommonStripHTMLTags(stripHtmlCommentsLinearGo(cleaned, false), true)))
			if words > maxWords {
				maxWords = words
				if maxWords >= wave3SchemaSoftwareAppArticleMinWords {
					return maxWords
				}
			}
		}
	}
	return maxWords
}

// wave3SchemaIsSiteWideSoftwareAppOnArticle reports whether app describes the site (or another URL)
// rather than this page while the page itself is a deep content article with substantial prose.
func wave3SchemaIsSiteWideSoftwareAppOnArticle(app map[string]any, rawHTML string, pageU, canonU *url.URL, cachedMainWords *int) bool {
	if pageU == nil || pageU.Host == "" || strings.Trim(pageU.Path, "/") == "" {
		return false
	}
	targetRaw := strings.TrimSpace(jsonScalarToString(app["url"]))
	if targetRaw == "" {
		idRaw := strings.TrimSpace(jsonScalarToString(app["@id"]))
		if idRaw != "" && !strings.HasPrefix(idRaw, "#") {
			targetRaw = idRaw
		}
	}
	if targetRaw == "" {
		return false
	}
	refU, err := url.Parse(targetRaw)
	if err != nil {
		return false
	}
	appU := pageU.ResolveReference(refU)
	if appU.Host == "" || (!strings.EqualFold(appU.Scheme, "https") && !strings.EqualFold(appU.Scheme, "http")) {
		return false
	}
	appU.Fragment = ""
	appU.RawFragment = ""

	if wave3SchemaSamePageURL(appU, pageU) || (canonU != nil && wave3SchemaSamePageURL(appU, canonU)) {
		return false
	}

	// JSON-LD url/@id resolves either to the site root on the same registrable host or to a URL other than this page.
	if *cachedMainWords < 0 {
		*cachedMainWords = wave3SchemaMainOrArticleWords(rawHTML)
	}
	return *cachedMainWords >= wave3SchemaSoftwareAppArticleMinWords
}

func wave3SchemaExtractSoftwareApp(g *wave3SchemaGraph, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if wave3SchemaHasCommercePlatformMarkers(rawHTML) || g.hasAnyType("product", "productgroup") {
		return nil
	}
	var pageU, canonU *url.URL
	if parsed, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && parsed.Host != "" {
		pageU = parsed
		if strings.Trim(pageU.Path, "/") != "" {
			canonU = wave3SchemaExtractCanonicalURL(rawHTML, pageU)
		}
	}
	cachedMainWords := -1

	var app map[string]any
	var appType string
	for _, ent := range g.entities {
		if mt := wave3SchemaFindMatchingType(ent, wave3SchemaSoftwareTypes); mt != "" {
			if wave3SchemaIsSiteWideSoftwareAppOnArticle(ent, rawHTML, pageU, canonU, &cachedMainWords) {
				continue
			}
			app = ent
			appType = mt
			break
		}
	}
	if app == nil {
		return nil
	}

	name := wave3SchemaPlain(firstNonNilSchemaGo(app["name"], app["headline"]), 220)
	if name == "" {
		return nil
	}
	version := wave3SchemaPlain(firstNonNilSchemaGo(app["softwareVersion"], app["version"]), 64)
	osList := wave3SchemaJoinStrings(app["operatingSystem"], 8, 64)
	category := wave3SchemaJoinStrings(app["applicationCategory"], 4, 80)
	subCategory := wave3SchemaPlain(app["applicationSubCategory"], 80)
	author := g.extractActorName(firstNonNilSchemaGo(app["author"], app["publisher"], app["creator"]))
	offer := g.extractOffer(app["offers"], baseURL)
	rating := wave3SchemaExtractRating(app["aggregateRating"])
	downloadURL := SanitizeSchemaHTTPSURL(firstNonNilSchemaGo(app["downloadUrl"], app["installUrl"]), baseURL)
	appURL := SanitizeSchemaHTTPSURL(app["url"], baseURL)
	desc := wave3SchemaPlain(app["description"], 1200)

	bullets := []string{"- **Schema Type**: " + appType}
	if version != "" {
		bullets = append(bullets, "- **Version**: `"+version+"`")
	}
	if osList != "" {
		bullets = append(bullets, "- **Operating System**: "+escapeDeclMarkdownBrackets(osList))
	}
	if category != "" {
		catText := category
		if subCategory != "" && subCategory != category {
			catText += " (" + subCategory + ")"
		}
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(catText))
	}
	if offer.PriceText != "" {
		bullets = append(bullets, "- **Price**: "+offer.PriceText)
	}
	if rating != "" {
		bullets = append(bullets, "- **Rating**: "+rating)
	}
	if author != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(author))
	}
	if downloadURL != "" {
		bullets = append(bullets, "- **Download URL**: "+downloadURL)
	}

	// Keep the page's own main body alongside the structured card (#6: the edgefetch.dev homepage collapsed to a
	// 55-word card). The JSON-LD description is dropped when the body already carries it.
	body := wave3SchemaMainBodyMarkdown(rawHTML, baseURL, name)
	var sections []string
	if desc != "" && !strings.Contains(body, desc) {
		sections = append(sections, escapeDeclMarkdownBlock(desc))
	}
	if body != "" {
		sections = append(sections, body)
	}
	bullets = wave3SchemaDedupeBullets(bullets)
	var links []string
	seenLink := make(map[string]bool)
	for _, cand := range []string{downloadURL, appURL, offer.URL} {
		if cand != "" && !seenLink[cand] {
			seenLink[cand] = true
			links = append(links, cand)
		}
	}

	rec := map[string]any{
		"kind":       "SoftwareApplication",
		"schemaType": appType,
		"name":       name,
	}
	if version != "" {
		rec["version"] = version
	}
	if osList != "" {
		rec["operatingSystem"] = osList
	}
	if category != "" {
		rec["applicationCategory"] = category
	}
	if offer.PriceText != "" {
		rec["price"] = offer.PriceText
	}
	if author != "" {
		rec["author"] = author
	}
	if downloadURL != "" {
		rec["downloadUrl"] = downloadURL
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Description: desc,
		Author:      author,
		Markdown:    wave3SchemaRenderMarkdown(name, bullets, sections),
		Links:       links,
		Records:     []map[string]any{rec},
	}
}

// ── #241 schema-medical ─────────────────────────────────────────────────────────────────────────
