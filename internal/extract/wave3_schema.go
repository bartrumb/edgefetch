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
	wave3SchemaRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|406|page\s+not\s+found|page\s+cannot\s+be\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden)(?:\b|$)`)
	wave3SchemaRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3SchemaRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3SchemaRxLoginTitle    = newLazyRegexp(`(?i)^(?:log\s*in|sign\s+in|login|authentication\s+required|sso\s+login)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)
	wave3SchemaRxCurrency3     = newLazyRegexp(`^[A-Z]{3}$`)
)

// registerBuiltinHTMLModesWave3Schema registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Schema() {
	for _, mode := range []string{
		"schema_vehicle_html",
		"schema_faq_howto_html",
		"schema_dataset_html",
		"schema_software_app_html",
		"schema_medical_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3SchemaRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3SchemaHTMLMode reports whether mode is handled by Category D Universal Schema.org extractors (#237-#241).
func IsWave3SchemaHTMLMode(mode string) bool {
	switch mode {
	case "schema_vehicle_html",
		"schema_faq_howto_html",
		"schema_dataset_html",
		"schema_software_app_html",
		"schema_medical_html":
		return true
	default:
		return false
	}
}

func wave3SchemaDefaultExtractorID(mode string) string {
	switch mode {
	case "schema_vehicle_html":
		return "schema-vehicle"
	case "schema_faq_howto_html":
		return "schema-faq-howto"
	case "schema_dataset_html":
		return "schema-dataset"
	case "schema_software_app_html":
		return "schema-software-app"
	case "schema_medical_html":
		return "schema-medical"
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
	if wave3SchemaHasNegativeShell(rawHTML, baseURL) {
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
	case "schema_vehicle_html":
		res = wave3SchemaExtractVehicle(graph, rawHTML, baseURL, extractorID)
	case "schema_faq_howto_html":
		res = wave3SchemaExtractFAQHowTo(graph, rawHTML, baseURL, extractorID)
	case "schema_dataset_html":
		res = wave3SchemaExtractDataset(graph, rawHTML, baseURL, extractorID)
	case "schema_software_app_html":
		res = wave3SchemaExtractSoftwareApp(graph, rawHTML, baseURL, extractorID)
	case "schema_medical_html":
		res = wave3SchemaExtractMedical(graph, rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

func wave3SchemaPassesModePrefilter(mode, rawHTML, _ string) bool {
	switch mode {
	case "schema_vehicle_html":
		return wave3SchemaContainsAnyFold(rawHTML,
			"vehicle",
			"car",
			"motorcycle",
			"motorizedbicycle",
			"vehicleidentificationnumber",
		)
	case "schema_faq_howto_html":
		return wave3SchemaContainsAnyFold(rawHTML, "faqpage", "howto")
	case "schema_dataset_html":
		return wave3SchemaContainsAnyFold(rawHTML, "dataset", "datacatalog")
	case "schema_software_app_html":
		return wave3SchemaContainsAnyFold(rawHTML, "softwareapplication", "webapplication", "mobileapplication")
	case "schema_medical_html":
		return wave3SchemaContainsAnyFold(rawHTML,
			"medicalcondition",
			"medicalwebpage",
			"medicalclinic",
			"physician",
			"drug",
		)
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

func wave3SchemaIsExcludedEventHost(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	switch host {
	case "eventbrite.com", "www.eventbrite.com",
		"meetup.com", "www.meetup.com",
		"lu.ma", "www.lu.ma",
		"luma.com", "www.luma.com",
		"ticketmaster.com", "www.ticketmaster.com",
		"runsignup.com", "www.runsignup.com":
		return true
	default:
		return false
	}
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

func wave3SchemaIsNegativeURL(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "error=true") ||
		strings.Contains(uLower, "error=1") ||
		strings.Contains(uLower, "404.") {
		return true
	}
	pathOnly := uLower
	if idx := strings.Index(pathOnly, "://"); idx >= 0 {
		rest := pathOnly[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pathOnly = rest[slash:]
		} else {
			pathOnly = "/"
		}
	}
	if cut := strings.IndexAny(pathOnly, "?#"); cut >= 0 {
		pathOnly = pathOnly[:cut]
	}
	return strings.HasSuffix(pathOnly, "/error") ||
		strings.Contains(pathOnly, "/error/") ||
		strings.HasSuffix(pathOnly, "/error.html") ||
		strings.HasSuffix(pathOnly, "/error.htm") ||
		strings.HasSuffix(pathOnly, "/error.aspx")
}

func wave3SchemaHasNegativeShell(rawHTML, baseURL string) bool {
	if wave3SchemaIsNegativeURL(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	lower := asciiLowerExtractString(probe)
	for _, marker := range []string{
		"cf-browser-verification",
		"challenge-platform",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"errors.edgesuite.net",
		"you don't have permission to access",
		"<title>access denied</title>",
		"<title>403 forbidden</title>",
		"window.kpsdk",
		"kp_uidz",
		"_incapsula_resource",
		"incapsula incident",
		"making sure you're not a bot!",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	title := extractTitleLinearQuick(probe)
	if title != "" && (wave3SchemaRxNotFoundTitle.MatchString(title) ||
		wave3SchemaRxMaintTitle.MatchString(title) ||
		wave3SchemaRxErrorTitle.MatchString(title)) {
		return true
	}
	if len(rawHTML) < 48*1024 {
		for _, maint := range []string{
			"scheduled maintenance",
			"down for maintenance",
			"under maintenance",
			"temporarily unavailable",
			"503 service unavailable",
		} {
			if strings.Contains(lower, maint) {
				return true
			}
		}
		if title != "" && wave3SchemaRxLoginTitle.MatchString(title) {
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
	if wave3SchemaRxCurrency3.MatchString(c) {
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

func (g *wave3SchemaGraph) formatAddress(raw any) string {
	switch x := raw.(type) {
	case string:
		return wave3SchemaPlain(x, 260)
	case map[string]any:
		addr := g.resolve(x)
		if addr == nil {
			return ""
		}
		street := wave3SchemaPlain(addr["streetAddress"], 140)
		city := wave3SchemaPlain(addr["addressLocality"], 80)
		region := wave3SchemaPlain(addr["addressRegion"], 80)
		postal := wave3SchemaPlain(addr["postalCode"], 32)
		country := ""
		switch c := addr["addressCountry"].(type) {
		case string:
			country = wave3SchemaPlain(c, 64)
		case map[string]any:
			country = wave3SchemaPlain(firstNonNilSchemaGo(c["name"], c["alternateName"]), 64)
		}
		var parts []string
		if street != "" {
			parts = append(parts, street)
		}
		cityReg := strings.TrimSpace(strings.Trim(city+", "+region, ", "))
		if postal != "" {
			if cityReg != "" {
				cityReg += " " + postal
			} else {
				cityReg = postal
			}
		}
		if cityReg != "" {
			parts = append(parts, cityReg)
		}
		if country != "" {
			parts = append(parts, country)
		}
		if len(parts) > 0 {
			return strings.Join(parts, ", ")
		}
		return wave3SchemaPlain(addr["name"], 200)
	}
	return ""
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

var wave3SchemaVehicleTypes = map[string]bool{
	"vehicle":          true,
	"car":              true,
	"motorcycle":       true,
	"motorizedbicycle": true,
}

func (g *wave3SchemaGraph) extractMileage(raw any) string {
	switch x := raw.(type) {
	case string, json.Number, float64, int:
		return wave3SchemaPlain(x, 40)
	case map[string]any:
		m := g.resolve(x)
		if m == nil {
			return ""
		}
		val := wave3SchemaPlain(m["value"], 32)
		if val == "" {
			return ""
		}
		unit := wave3SchemaPlain(firstNonNilSchemaGo(m["unitText"], m["unitCode"]), 16)
		if strings.EqualFold(unit, "SMI") {
			unit = "mi"
		} else if strings.EqualFold(unit, "KMT") {
			unit = "km"
		}
		if unit != "" {
			return val + " " + unit
		}
		return val
	}
	return ""
}

func wave3SchemaExtractVehicle(g *wave3SchemaGraph, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if wave3SchemaHasCommercePlatformMarkers(rawHTML) {
		return nil
	}
	for _, ent := range g.entities {
		if (wave3SchemaHasEntityType(ent, "product") || wave3SchemaHasEntityType(ent, "productgroup")) &&
			wave3SchemaFindMatchingType(ent, wave3SchemaVehicleTypes) == "" {
			return nil
		}
	}
	for _, ent := range g.nestedEntities {
		if (wave3SchemaHasEntityType(ent, "product") || wave3SchemaHasEntityType(ent, "productgroup")) &&
			wave3SchemaFindMatchingType(ent, wave3SchemaVehicleTypes) == "" {
			return nil
		}
	}

	type vehItem struct {
		schemaType string
		name       string
		vin        string
		make       string
		model      string
		year       string
		mileage    string
		priceText  string
		color      string
		trans      string
		seller     string
		url        string
		desc       string
	}

	var items []vehItem
	seen := make(map[string]bool)

	scanList := func(list []map[string]any) {
		for _, ent := range list {
			matchedType := wave3SchemaFindMatchingType(ent, wave3SchemaVehicleTypes)
			rawVIN := jsonScalarToString(firstNonNilSchemaGo(ent["vehicleIdentificationNumber"], ent["vin"]))
			makeVal := g.extractActorName(firstNonNilSchemaGo(ent["brand"], ent["make"]))
			modelVal := wave3SchemaPlain(ent["model"], 100)
			if modelVal == "" {
				if mm, ok := ent["model"].(map[string]any); ok {
					modelVal = wave3SchemaPlain(mm["name"], 100)
				}
			}
			if matchedType == "" {
				if rawVIN != "" && (makeVal != "" || modelVal != "") {
					matchedType = "Vehicle"
				} else {
					continue
				}
			}

			// Rule 4: strict 17-char VIN validation excluding I/O/Q; invalid VINs MUST be omitted.
			validVIN := wave2cHTValidateVIN(rawVIN)

			yearStr := ""
			if yr, okY := wave2cHTValidateYear(firstNonNilSchemaGo(ent["vehicleModelDate"], ent["modelDate"], ent["year"])); okY {
				yearStr = strconv.Itoa(yr)
			}
			name := wave3SchemaPlain(firstNonNilSchemaGo(ent["name"], ent["headline"]), 220)
			if name == "" {
				parts := []string{}
				if yearStr != "" {
					parts = append(parts, yearStr)
				}
				if makeVal != "" {
					parts = append(parts, makeVal)
				}
				if modelVal != "" {
					parts = append(parts, modelVal)
				}
				name = strings.Join(parts, " ")
			}
			if name == "" {
				continue
			}
			vURL := SanitizeSchemaHTTPSURL(ent["url"], baseURL)
			dedupe := wave3SchemaFirstNonEmpty(validVIN, vURL, name)
			if seen[dedupe] {
				continue
			}
			seen[dedupe] = true
			if len(items) >= wave3SchemaMaxRecordsCap {
				break
			}
			offer := g.extractOffer(ent["offers"], baseURL)
			items = append(items, vehItem{
				schemaType: matchedType,
				name:       name,
				vin:        validVIN,
				make:       makeVal,
				model:      modelVal,
				year:       yearStr,
				mileage:    g.extractMileage(ent["mileageFromOdometer"]),
				priceText:  offer.PriceText,
				color:      wave3SchemaPlain(ent["color"], 64),
				trans:      wave3SchemaPlain(ent["vehicleTransmission"], 64),
				seller:     wave3SchemaFirstNonEmpty(g.extractActorName(ent["seller"]), offer.Seller),
				url:        vURL,
				desc:       wave3SchemaPlain(ent["description"], 800),
			})
		}
	}
	scanList(g.entities)
	if len(items) == 0 && len(g.nestedEntities) > 0 {
		scanList(g.nestedEntities)
	}
	if len(items) == 0 {
		return nil
	}

	records := make([]map[string]any, 0, len(items))
	var links []string
	seenLink := make(map[string]bool)
	for _, it := range items {
		rec := map[string]any{
			"kind":       "Vehicle",
			"schemaType": it.schemaType,
			"name":       it.name,
		}
		if it.vin != "" {
			rec["vin"] = it.vin
		}
		if it.make != "" {
			rec["make"] = it.make
		}
		if it.model != "" {
			rec["model"] = it.model
		}
		if it.year != "" {
			rec["year"] = it.year
		}
		if it.mileage != "" {
			rec["mileage"] = it.mileage
		}
		if it.priceText != "" {
			rec["price"] = it.priceText
		}
		if it.seller != "" {
			rec["seller"] = it.seller
		}
		if it.url != "" {
			rec["url"] = it.url
			if !seenLink[it.url] {
				seenLink[it.url] = true
				links = append(links, it.url)
			}
		}
		records = append(records, rec)
	}

	var title, desc, md string
	if len(items) == 1 {
		v := items[0]
		title = v.name
		desc = v.desc
		bullets := []string{"- **Schema Type**: " + v.schemaType}
		if v.vin != "" {
			bullets = append(bullets, "- **VIN**: `"+v.vin+"`")
		}
		if v.make != "" {
			bullets = append(bullets, "- **Make**: "+escapeDeclMarkdownBrackets(v.make))
		}
		if v.model != "" {
			bullets = append(bullets, "- **Model**: "+escapeDeclMarkdownBrackets(v.model))
		}
		if v.year != "" {
			bullets = append(bullets, "- **Year**: "+v.year)
		}
		if v.mileage != "" {
			bullets = append(bullets, "- **Mileage**: "+escapeDeclMarkdownBrackets(v.mileage))
		}
		if v.priceText != "" {
			bullets = append(bullets, "- **Price**: "+v.priceText)
		}
		if v.color != "" {
			bullets = append(bullets, "- **Color**: "+escapeDeclMarkdownBrackets(v.color))
		}
		if v.trans != "" {
			bullets = append(bullets, "- **Transmission**: "+escapeDeclMarkdownBrackets(v.trans))
		}
		if v.seller != "" {
			bullets = append(bullets, "- **Seller**: "+escapeDeclMarkdownBrackets(v.seller))
		}
		if v.url != "" {
			bullets = append(bullets, "- **URL**: "+v.url)
		}
		var sections []string
		if v.desc != "" {
			sections = append(sections, escapeDeclMarkdownBlock(v.desc))
		}
		md = wave3SchemaRenderMarkdown(title, bullets, sections)
	} else {
		pageTitle := wave3SchemaPlain(extractTitleLinearQuick(rawHTML), 200)
		title = wave3SchemaFirstNonEmpty(pageTitle, fmt.Sprintf("Vehicles (%d)", len(items)))
		bullets := []string{
			"- **Schema Type**: Vehicle",
			fmt.Sprintf("- **Vehicles Extracted**: %d", len(items)),
		}
		var rows []string
		for _, v := range items {
			vinCell := "-"
			if v.vin != "" {
				vinCell = "`" + v.vin + "`"
			}
			rows = append(rows, fmt.Sprintf("| %s | %s | %s | %s |",
				escapeDeclMarkdownBrackets(v.name),
				vinCell,
				wave3SchemaFirstNonEmpty(v.mileage, "-"),
				wave3SchemaFirstNonEmpty(v.priceText, "-"),
			))
		}
		sec := "## Vehicles\n\n| Vehicle | VIN | Mileage | Price |\n|---|---|---|---|\n" + strings.Join(rows, "\n")
		md = wave3SchemaRenderMarkdown(title, bullets, []string{sec})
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

func wave3SchemaExtractDataset(g *wave3SchemaGraph, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if wave3SchemaHasCommercePlatformMarkers(rawHTML) || g.hasAnyType("product", "productgroup") {
		return nil
	}
	var ds map[string]any
	var dsType string
	for _, ent := range g.entities {
		if wave3SchemaHasEntityType(ent, "dataset") {
			ds = ent
			dsType = "Dataset"
			break
		}
	}
	if ds == nil {
		for _, ent := range g.entities {
			if wave3SchemaHasEntityType(ent, "datacatalog") {
				ds = ent
				dsType = "DataCatalog"
				break
			}
		}
	}
	if ds == nil {
		return nil
	}

	name := wave3SchemaPlain(firstNonNilSchemaGo(ds["name"], ds["headline"]), 260)
	if name == "" {
		return nil
	}
	desc := SanitizeSchemaRichMarkdown(ds["description"], baseURL, nil, 8000)
	descPlain := wave3SchemaPlain(ds["description"], 512)
	creator := g.extractActorName(firstNonNilSchemaGo(ds["creator"], ds["publisher"], ds["sourceOrganization"]))
	license := ""
	switch lv := ds["license"].(type) {
	case string:
		license = wave3SchemaPlain(lv, 400)
	case map[string]any:
		lm := g.resolve(lv)
		license = wave3SchemaPlain(firstNonNilSchemaGo(lm["name"], lm["url"]), 400)
	}
	temporal := wave3SchemaJoinStrings(ds["temporalCoverage"], 3, 120)
	spatial := wave3SchemaJoinStrings(ds["spatialCoverage"], 4, 120)
	identifier := ""
	switch iv := ds["identifier"].(type) {
	case string, json.Number, float64, int:
		identifier = wave3SchemaPlain(iv, 160)
	case map[string]any:
		identifier = wave3SchemaPlain(firstNonNilSchemaGo(iv["value"], iv["name"], iv["url"]), 160)
	case []any:
		identifier = wave3SchemaJoinStrings(iv, 3, 120)
	}

	bullets := []string{"- **Schema Type**: " + dsType}
	if creator != "" {
		bullets = append(bullets, "- **Creator**: "+escapeDeclMarkdownBrackets(creator))
	}
	if identifier != "" {
		bullets = append(bullets, "- **Identifier**: `"+identifier+"`")
	}
	if temporal != "" {
		bullets = append(bullets, "- **Temporal Coverage**: "+escapeDeclMarkdownBrackets(temporal))
	}
	if spatial != "" {
		bullets = append(bullets, "- **Spatial Coverage**: "+escapeDeclMarkdownBrackets(spatial))
	}
	if license != "" {
		bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(license))
	}

	var distRecords []map[string]any
	var distRows []string
	var links []string
	seenLink := make(map[string]bool)
	addLink := func(u string) {
		if u != "" && !seenLink[u] {
			seenLink[u] = true
			links = append(links, u)
		}
	}
	if u := SanitizeSchemaHTTPSURL(ds["url"], baseURL); u != "" {
		addLink(u)
	}

	for _, dist := range g.resolveList(ds["distribution"]) {
		if len(distRecords) >= wave3SchemaMaxRecordsCap {
			break
		}
		dURL := SanitizeSchemaHTTPSURL(firstNonNilSchemaGo(dist["contentUrl"], dist["url"]), baseURL)
		fmtStr := wave3SchemaPlain(firstNonNilSchemaGo(dist["encodingFormat"], dist["fileFormat"]), 64)
		sizeStr := wave3SchemaPlain(dist["contentSize"], 48)
		dName := wave3SchemaPlain(dist["name"], 140)
		if dURL == "" && fmtStr == "" && dName == "" {
			continue
		}
		rec := map[string]any{"kind": "DataDownload"}
		if dName != "" {
			rec["name"] = dName
		}
		if dURL != "" {
			rec["contentUrl"] = dURL
			addLink(dURL)
		}
		if fmtStr != "" {
			rec["encodingFormat"] = fmtStr
		}
		if sizeStr != "" {
			rec["contentSize"] = sizeStr
		}
		distRecords = append(distRecords, rec)
		label := wave3SchemaFirstNonEmpty(dName, fmtStr, "Download")
		urlCell := "-"
		if dURL != "" {
			urlCell = fmt.Sprintf("[%s](%s)", escapeMarkdownLinkLabelGo(label), PercentEncodeUnsafeRecordURLChars(dURL))
		} else {
			urlCell = escapeDeclMarkdownBrackets(label)
		}
		distRows = append(distRows, fmt.Sprintf("| %s | %s | %s |",
			urlCell,
			escapeDeclMarkdownBrackets(wave3SchemaFirstNonEmpty(fmtStr, "-")),
			escapeDeclMarkdownBrackets(wave3SchemaFirstNonEmpty(sizeStr, "-")),
		))
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(distRows) > 0 {
		sections = append(sections, "## Distributions\n\n| Distribution | Format | Size |\n|---|---|---|\n"+strings.Join(distRows, "\n"))
	}

	md := wave3SchemaRenderMarkdown(name, bullets, sections)
	if md == "" {
		return nil
	}
	out := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Description: descPlain,
		Author:      creator,
		Markdown:    md,
		Links:       links,
	}
	if len(distRecords) > 0 {
		out.Records = distRecords
	}
	return out
}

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

func wave3SchemaStripTagsLinear(frag string) string {
	if strings.IndexByte(frag, '<') < 0 {
		return html.UnescapeString(frag)
	}
	var sb strings.Builder
	sb.Grow(len(frag) / 2)
	pos := 0
	n := len(frag)
	var noDbl, noSgl bool
	nextStdComment := -2
	nextBangComment := -2
	for pos < n {
		rel := strings.IndexByte(frag[pos:], '<')
		if rel < 0 {
			sb.WriteString(frag[pos:])
			break
		}
		lt := pos + rel
		if lt > pos {
			sb.WriteString(frag[pos:lt])
			sb.WriteByte(' ')
		}
		if lt+3 < n && frag[lt+1] == '!' && frag[lt+2] == '-' && frag[lt+3] == '-' {
			pos = skipHTMLCommentDeclHTMLCached(frag, lt, &nextStdComment, &nextBangComment)
			continue
		}
		tag, ok := scanNextHTMLTagQuoteAwareGo(frag, lt, &noDbl, &noSgl)
		if !ok || tag.start != lt {
			sb.WriteByte(frag[lt])
			pos = lt + 1
			continue
		}
		pos = tag.end
	}
	return html.UnescapeString(sb.String())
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
			words := countWordsSchemaGo(wave3SchemaStripTagsLinear(cleaned))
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

	var sections []string
	if desc != "" {
		sections = append(sections, escapeDeclMarkdownBlock(desc))
	}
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

var wave3SchemaMedicalPriority = []string{
	"medicalcondition",
	"drug",
	"physician",
	"medicalclinic",
	"medicalwebpage",
}

func wave3SchemaExtractMedical(g *wave3SchemaGraph, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if g.hasAnyType("product", "productgroup") {
		return nil
	}

	var med map[string]any
	var medType string
	for _, target := range wave3SchemaMedicalPriority {
		for _, ent := range g.entities {
			for _, t := range normalizeSchemaTypesSchemaGo(ent["@type"]) {
				if strings.ToLower(t) == target {
					med = ent
					medType = t
					break
				}
			}
			if med != nil {
				break
			}
		}
		if med != nil {
			break
		}
	}
	if med == nil {
		return nil
	}

	name := wave3SchemaPlain(firstNonNilSchemaGo(med["name"], med["headline"]), 240)
	if name == "" {
		if about := g.resolve(med["about"]); about != nil {
			name = wave3SchemaPlain(firstNonNilSchemaGo(about["name"], about["headline"]), 240)
		}
	}
	if name == "" {
		return nil
	}

	headline := wave3SchemaPlain(med["headline"], 260)
	desc := wave3SchemaPlain(med["description"], 1200)
	specialty := wave3SchemaJoinStrings(med["medicalSpecialty"], 6, 80)
	symptoms := wave3SchemaJoinStrings(med["signOrSymptom"], 12, 100)
	treatments := wave3SchemaJoinStrings(med["possibleTreatment"], 12, 100)
	activeIng := wave3SchemaJoinStrings(med["activeIngredient"], 6, 100)
	dosageForm := wave3SchemaPlain(med["dosageForm"], 80)
	nonProp := wave3SchemaPlain(med["nonProprietaryName"], 120)
	addr := g.formatAddress(med["address"])
	tel := wave3SchemaPlain(med["telephone"], 60)
	reviewed := wave3SchemaPlain(firstNonNilSchemaGo(med["lastReviewed"], med["dateModified"], med["datePublished"]), 64)
	author := g.extractActorName(firstNonNilSchemaGo(med["author"], med["publisher"]))
	u := SanitizeSchemaHTTPSURL(med["url"], baseURL)

	bullets := []string{"- **Schema Type**: " + medType}
	if headline != "" && headline != name {
		bullets = append(bullets, "- **Headline**: "+escapeDeclMarkdownBrackets(headline))
	}
	if specialty != "" {
		bullets = append(bullets, "- **Medical Specialty**: "+escapeDeclMarkdownBrackets(specialty))
	}
	if activeIng != "" {
		bullets = append(bullets, "- **Active Ingredient**: "+escapeDeclMarkdownBrackets(activeIng))
	}
	if nonProp != "" {
		bullets = append(bullets, "- **Non-Proprietary Name**: "+escapeDeclMarkdownBrackets(nonProp))
	}
	if dosageForm != "" {
		bullets = append(bullets, "- **Dosage Form**: "+escapeDeclMarkdownBrackets(dosageForm))
	}
	if symptoms != "" {
		bullets = append(bullets, "- **Signs or Symptoms**: "+escapeDeclMarkdownBrackets(symptoms))
	}
	if treatments != "" {
		bullets = append(bullets, "- **Possible Treatments**: "+escapeDeclMarkdownBrackets(treatments))
	}
	if addr != "" {
		bullets = append(bullets, "- **Address**: "+escapeDeclMarkdownBrackets(addr))
	}
	if tel != "" {
		bullets = append(bullets, "- **Telephone**: "+escapeDeclMarkdownBrackets(tel))
	}
	if reviewed != "" {
		bullets = append(bullets, "- **Last Reviewed / Modified**: "+reviewed)
	}
	if author != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(author))
	}

	var sections []string
	if desc != "" {
		sections = append(sections, escapeDeclMarkdownBlock(desc))
	}
	var links []string
	if u != "" {
		links = append(links, u)
	}
	rec := map[string]any{
		"kind":       "MedicalEntity",
		"schemaType": medType,
		"name":       name,
	}
	if specialty != "" {
		rec["medicalSpecialty"] = specialty
	}
	if activeIng != "" {
		rec["activeIngredient"] = activeIng
	}
	if dosageForm != "" {
		rec["dosageForm"] = dosageForm
	}
	if addr != "" {
		rec["address"] = addr
	}
	if tel != "" {
		rec["telephone"] = tel
	}
	if reviewed != "" {
		rec["lastReviewed"] = reviewed
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         name,
		Description:   desc,
		Author:        author,
		PublishedTime: reviewed,
		Markdown:      wave3SchemaRenderMarkdown(name, bullets, sections),
		Links:         links,
		Records:       []map[string]any{rec},
	}
}
