package extract

// Frozen copy of the Go behind the Schema.org modes that DSL v2 batch 46 retired (wave3_schema.go and
// round2_platforms_schema.go after v2.8.51), used only to compare the dslV2 specs against. Lines marked "b46 patch" hold
// the intended differences, so the comparison can require byte equality everywhere else:
//   - a blank or unusable first candidate (name "", an object where text is expected) no longer hides the next one;
//   - JSON numbers lose trailing zeros (4.50 reads 4.5), as everywhere else in DSL v2;
//   - URLs over 2048 characters, or with "<" hidden in an entity, are dropped by the shared link gate;
//   - a bare number is not a name, a country or a license, and a list inside a list of names is skipped;
//   - an http link to the page's own host becomes https for every type, as events and businesses already did;
//   - a "|" inside a table cell is escaped, so it no longer splits the cell, and cell text over 180 characters is cut
//     (the record keeps it whole);
//   - a title or link label that already holds an escaped bracket is not escaped twice;
//   - brackets in a medical review date are escaped like every other value;
//   - a page titled "Sign in" is refused at any size, not only under 48 KB;
//   - a data set's own link follows the links of its files;
//   - vehicles with a VIN are listed first, duplicates are matched on the raw page values, a year alone is not a vehicle name,
//     only the first offer is read, and a link cut off inside a mileage unit is neutralized;
//   - a "@graph" that holds one object instead of a list is read (events and businesses already did);
//   - in events and businesses: true/false is not text, {} and [] are not contact details, a list inside a list is
//     skipped, references inside an address list are followed, opening days may hold 400 characters in all, the first of
//     several map points is used, and a paragraph that starts with "#" does not become a heading;
//   - events and businesses: error and sign-in pages are recognized at any size by path, heading or title instead of by
//     the length of their text, and hosts of the ticketing sites are excluded by the route (excludeHosts);
//   - object keys are walked in sorted order; the Go iterated maps in random order.

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

var b46LegacyIDs = map[string]string{
	"schema_medical_html":       "schema-medical",
	"schema_dataset_html":       "schema-dataset",
	"schema_vehicle_html":       "schema-vehicle",
	"schema_event_html":         "schema-event",
	"schema_localbusiness_html": "schema-localbusiness",
}

// b46Scalar renders a JSON number as DSL v2 does.
func b46Scalar(v any) any {
	if n, ok := v.(json.Number); ok {
		return dsl.ScalarToString(n)
	}
	return v
}

// b46FirstScalar returns the first non-empty string or number.
func b46FirstScalar(vals ...any) any {
	for _, v := range vals {
		switch t := v.(type) {
		case string:
			if t != "" {
				return t
			}
		case json.Number, float64, int, int64:
			return v
		}
	}
	return nil
}

// b46FirstText returns the first non-empty string.
func b46FirstText(vals ...any) any {
	for _, v := range vals {
		if t, ok := v.(string); ok && t != "" {
			return t
		}
	}
	return nil
}

// b46Cell escapes brackets and pipes in a table cell and applies the DSL's 180-character cell cap.
func b46Cell(s string) string {
	s = strings.ReplaceAll(escapeDeclMarkdownBrackets(s), "|", `\|`)
	if r := []rune(s); len(r) > 180 {
		return sliceRunesMax(s, 179) + "…"
	}
	return s
}

// b46VehicleMakeFields are the spellings of brand and make that can stand in for a missing vehicle name.
var b46VehicleMakeFields = []string{
	"brand", "brand.name", "brand.alternateName", "brand[0]", "brand[0].name", "brand[0].alternateName",
	"make", "make.name", "make.alternateName", "make[0]", "make[0].name", "make[0].alternateName",
}

// b46VehicleRefs copies ent with the references in brand and make resolved.
func b46VehicleRefs(g *b46LegacyGraph, ent map[string]any) map[string]any {
	out := maps.Clone(ent)
	for _, k := range []string{"brand", "make"} {
		switch v := out[k].(type) {
		case map[string]any:
			if m := g.resolve(v); m != nil {
				out[k] = m
			}
		case []any:
			list := slices.Clone(v)
			for i, el := range list {
				if m, ok := el.(map[string]any); ok {
					if r := g.resolve(m); r != nil {
						list[i] = r
					}
				}
			}
			out[k] = list
		}
	}
	return out
}

// b46VehicleNamed reports whether ent has a name, a model or a make in one of the spellings the spec reads.
func b46VehicleNamed(ent map[string]any) bool {
	has := func(numbers bool, keys ...string) bool {
		for _, k := range keys {
			switch v := dsl.GetByDotPath(ent, k).(type) {
			case string:
				if strings.TrimSpace(v) != "" {
					return true
				}
			case json.Number, float64:
				if numbers {
					return true
				}
			}
		}
		return false
	}
	return has(true, "name", "headline", "model", "model.name") || has(false, b46VehicleMakeFields...)
}

// b46VehicleKey names a vehicle by its VIN, else by the first raw identifying field.
func b46VehicleKey(ent map[string]any, vin string) string {
	if vin != "" {
		return "vin:" + vin
	}
	for _, k := range append([]string{"url", "name", "headline", "model", "model.name"}, b46VehicleMakeFields...) {
		if s := strings.TrimSpace(dsl.ScalarToString(dsl.GetByDotPath(ent, k))); s != "" {
			return s
		}
	}
	return ""
}

func b46URL(raw any, baseURL string) string {
	text, _ := raw.(string)
	if u := dslEncodedHTTPSURLHookGo(text, baseURL); isSafePublicHTTPSFeedURL(u) {
		return u
	}
	return ""
}

func b46SortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (g *b46LegacyGraph) extractFirstActorName(vals ...any) string {
	for _, v := range vals {
		if s := g.extractActorName(v); s != "" {
			return s
		}
	}
	return ""
}

const (
	b46LegacyMaxHTMLBytes  = 2 * 1024 * 1024
	b46LegacyMaxRecordsCap = 25
)

var (
	b46LegacyTitleOpts = waveNegativeTitleOpts{
		ExtraNotFoundWordTokens: []string{"406", "forbidden"},
	}
	b46LegacyNegShellOpts = waveNegativeShellOpts{
		URL: waveNegativeURLOpts{
			RejectError1:    true,
			Reject404Dot:    true,
			RejectErrorAspx: true,
		},
		Title:                   b46LegacyTitleOpts,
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
			}
			if title != "" && waveCommonRxLoginTitle.MatchString(strings.TrimSpace(title)) { // b46 patch: any page size
				return true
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

func b46LegacyRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > b46LegacyMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, b46LegacyMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	if !hasJSONLDScriptToken(rawHTML) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, "", baseURL, &b46LegacyNegShellOpts) {
		return nil
	}
	if !b46LegacyPassesModePrefilter(mode, rawHTML, baseURL) {
		return nil
	}
	if extractorID == "" {
		extractorID = b46LegacyIDs[mode]
	}

	entities := b46ObjectGraphs(ExtractJSONLDObjects(rawHTML, 250)) // b46 patch
	if len(entities) == 0 {
		return nil
	}
	graph := b46LegacyBuildGraph(entities)

	var res *DeclarativePostFetchResult
	switch mode {
	case "schema_vehicle_html":
		res = b46LegacyExtractVehicle(graph, rawHTML, baseURL, extractorID)
	case "schema_dataset_html":
		res = b46LegacyExtractDataset(graph, rawHTML, baseURL, extractorID)
	case "schema_medical_html":
		res = b46LegacyExtractMedical(graph, rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

func b46LegacyPassesModePrefilter(mode, rawHTML, _ string) bool {
	switch mode {
	case "schema_vehicle_html":
		return b46LegacyContainsAnyFold(rawHTML,
			"vehicle",
			"car",
			"motorcycle",
			"motorizedbicycle",
			"vehicleidentificationnumber",
		)
	case "schema_dataset_html":
		return b46LegacyContainsAnyFold(rawHTML, "dataset", "datacatalog")
	case "schema_medical_html":
		return b46LegacyContainsAnyFold(rawHTML,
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

func b46LegacyContainsAnyFold(haystack string, needles ...string) bool {
	for _, n := range needles {
		if indexFoldASCIIExtract(haystack, n) >= 0 {
			return true
		}
	}
	return false
}

func b46LegacyHasCommercePlatformMarkers(rawHTML string) bool {
	return b46LegacyContainsAnyFold(rawHTML,
		"shopify.shop",
		"myshopify.com",
		"cdn.shopify.com",
		"woocommerce-",
		"squarespace",
		"wixstatic",
	)
}

type b46LegacyGraph struct {
	entities       []map[string]any
	nestedEntities []map[string]any
	byID           map[string]map[string]any
	allTypes       map[string]bool
}

func b46LegacyBuildGraph(entities []map[string]any) *b46LegacyGraph {
	g := &b46LegacyGraph{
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
			for _, k := range b46SortedKeys(v) { // b46 patch: was random map order
				child := v[k]
				if _, isObj := child.(map[string]any); k == "@id" || k == "@type" || k == "@context" || (k == "@graph" && isObj) {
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

func (g *b46LegacyGraph) hasAnyType(types ...string) bool {
	for _, t := range types {
		if g.allTypes[strings.ToLower(t)] {
			return true
		}
	}
	return false
}

func (g *b46LegacyGraph) resolve(v any) map[string]any {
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

func (g *b46LegacyGraph) resolveList(v any) []map[string]any {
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

func b46LegacyHasEntityType(ent map[string]any, targetLower string) bool {
	for _, t := range normalizeSchemaTypesSchemaGo(ent["@type"]) {
		if strings.ToLower(t) == targetLower {
			return true
		}
	}
	return false
}

func b46LegacyFindMatchingType(ent map[string]any, allowed map[string]bool) string {
	for _, t := range normalizeSchemaTypesSchemaGo(ent["@type"]) {
		if allowed[strings.ToLower(t)] {
			return t
		}
	}
	return ""
}

func b46LegacyPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(b46Scalar(v), maxLen)
}

func b46LegacyFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func b46LegacyJoinStrings(v any, maxItems, maxItemLen int) string {
	switch x := v.(type) {
	case string, json.Number, float64, int, int64:
		return b46LegacyPlain(x, maxItemLen)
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
				s = b46LegacyPlain(b46FirstScalar(em["name"], em["text"], em["value"]), maxItemLen)
			default:
				s = b46LegacyPlain(el, maxItemLen)
			}
			if s != "" && !seen[s] {
				seen[s] = true
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		return b46LegacyPlain(b46FirstScalar(x["name"], x["text"], x["value"]), maxItemLen)
	}
	return ""
}

func (g *b46LegacyGraph) extractActorName(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return b46LegacyPlain(x, 180)
	case map[string]any:
		r := g.resolve(x)
		return b46LegacyPlain(b46FirstText(r["name"], r["alternateName"]), 180) // b46 patch: text only
	case []any:
		var parts []string
		for i := 0; i < len(x) && len(parts) < 5; i++ {
			if _, list := x[i].([]any); list {
				continue // b46 patch: no list inside a list
			}
			if n := g.extractActorName(x[i]); n != "" {
				parts = append(parts, n)
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

func b46LegacyValidatePrice(raw any) (string, bool) {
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

func b46LegacyValidateCurrency(raw string) string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if waveCommonIsCurrency3(c, false) {
		return c
	}
	return ""
}

type b46LegacyOfferInfo struct {
	PriceText string
	Price     string
	Currency  string
	URL       string
	Seller    string
}

func (g *b46LegacyGraph) extractOffer(raw any, baseURL string) b46LegacyOfferInfo {
	var offerMap map[string]any
	switch x := raw.(type) {
	case map[string]any:
		offerMap = g.resolve(x)
	case []any:
		for _, el := range x {
			offerMap = g.resolve(el)
			break // b46 patch: the first entry or nothing
		}
	}
	if offerMap == nil {
		return b46LegacyOfferInfo{}
	}
	var info b46LegacyOfferInfo
	priceRaw := b46FirstScalar(offerMap["price"], offerMap["lowPrice"])
	if p, ok := b46LegacyValidatePrice(priceRaw); ok {
		info.Price = p
		info.Currency = b46LegacyValidateCurrency(b46LegacyPlain(offerMap["priceCurrency"], 10))
		if info.Currency != "" {
			info.PriceText = info.Price + " " + info.Currency
		} else {
			info.PriceText = info.Price
		}
	}
	info.URL = b46URL(offerMap["url"], baseURL)
	info.Seller = g.extractActorName(offerMap["seller"])
	return info
}

func (g *b46LegacyGraph) formatAddress(raw any) string {
	switch x := raw.(type) {
	case string:
		return b46LegacyPlain(x, 260)
	case map[string]any:
		addr := g.resolve(x)
		if addr == nil {
			return ""
		}
		street := b46LegacyPlain(addr["streetAddress"], 140)
		city := b46LegacyPlain(addr["addressLocality"], 80)
		region := b46LegacyPlain(addr["addressRegion"], 80)
		postal := b46LegacyPlain(addr["postalCode"], 32)
		country := ""
		switch c := addr["addressCountry"].(type) {
		case string:
			country = b46LegacyPlain(c, 64)
		case map[string]any:
			country = b46LegacyPlain(b46FirstText(c["name"], c["alternateName"]), 64)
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
		return b46LegacyPlain(addr["name"], 200)
	}
	return ""
}

func b46LegacyRenderMarkdown(title string, bullets, sections []string) string {
	var blocks []string
	if title != "" {
		blocks = append(blocks, "# "+escapeUnescapedMarkdownBracketsGo(title))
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

var b46LegacyVehicleTypes = map[string]bool{
	"vehicle":          true,
	"car":              true,
	"motorcycle":       true,
	"motorizedbicycle": true,
}

func (g *b46LegacyGraph) extractMileage(raw any) string {
	switch x := raw.(type) {
	case string, json.Number, float64, int:
		return b46LegacyPlain(x, 40)
	case map[string]any:
		m := g.resolve(x)
		if m == nil {
			return ""
		}
		val := b46LegacyPlain(m["value"], 32)
		if val == "" {
			return ""
		}
		unit := b46LegacyPlain(b46FirstScalar(m["unitText"], m["unitCode"]), 16)
		if strings.EqualFold(unit, "SMI") {
			unit = "mi"
		} else if strings.EqualFold(unit, "KMT") {
			unit = "km"
		}
		if unit != "" {
			return val + " " + strings.Replace(unit, "](https://", "](#)", 1) // b46 patch: a cut-off link is neutralized
		}
		return val
	}
	return ""
}

func b46LegacyExtractVehicle(g *b46LegacyGraph, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if b46LegacyHasCommercePlatformMarkers(rawHTML) {
		return nil
	}
	for _, ent := range g.entities {
		if (b46LegacyHasEntityType(ent, "product") || b46LegacyHasEntityType(ent, "productgroup")) &&
			b46LegacyFindMatchingType(ent, b46LegacyVehicleTypes) == "" {
			return nil
		}
	}
	for _, ent := range g.nestedEntities {
		if (b46LegacyHasEntityType(ent, "product") || b46LegacyHasEntityType(ent, "productgroup")) &&
			b46LegacyFindMatchingType(ent, b46LegacyVehicleTypes) == "" {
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
			matchedType := b46LegacyFindMatchingType(ent, b46LegacyVehicleTypes)
			rawVIN := jsonScalarToString(b46FirstScalar(ent["vehicleIdentificationNumber"], ent["vin"]))
			makeVal := g.extractFirstActorName( /* b46 patch */ ent["brand"], ent["make"])
			modelVal := b46LegacyPlain(ent["model"], 100)
			if modelVal == "" {
				if mm, ok := ent["model"].(map[string]any); ok {
					modelVal = b46LegacyPlain(mm["name"], 100)
				}
			}
			if matchedType == "" {
				if strings.TrimSpace(rawVIN) != "" && (makeVal != "" || modelVal != "") {
					matchedType = "Vehicle"
				} else {
					continue
				}
			}

			// Rule 4: strict 17-char VIN validation excluding I/O/Q; invalid VINs MUST be omitted.
			validVIN := wave2cHTValidateVIN(rawVIN)

			yearStr := ""
			if yr, okY := wave2cHTValidateYear(b46FirstScalar(ent["vehicleModelDate"], ent["modelDate"], ent["year"])); okY {
				yearStr = strconv.Itoa(yr)
			}
			name := b46LegacyPlain(b46FirstScalar(ent["name"], ent["headline"]), 220)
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
			if name == "" || !b46VehicleNamed(b46VehicleRefs(g, ent)) { // b46 patch: a year alone is not a name
				continue
			}
			vURL := b46URL(ent["url"], baseURL)
			dedupe := b46VehicleKey(b46VehicleRefs(g, ent), validVIN) // b46 patch: raw values
			if seen[dedupe] {
				continue
			}
			seen[dedupe] = true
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
				color:      b46LegacyPlain(ent["color"], 64),
				trans:      b46LegacyPlain(ent["vehicleTransmission"], 64),
				seller:     b46LegacyFirstNonEmpty(g.extractActorName(ent["seller"]), offer.Seller),
				url:        vURL,
				desc:       b46LegacyPlain(ent["description"], 800),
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

	sort.SliceStable(items, func(i, j int) bool { return items[i].vin != "" && items[j].vin == "" }) // b46 patch: VINs first
	if len(items) > b46LegacyMaxRecordsCap {
		items = items[:b46LegacyMaxRecordsCap]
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
		md = b46LegacyRenderMarkdown(title, bullets, sections)
	} else {
		pageTitle := b46LegacyPlain(extractTitleLinearQuick(rawHTML), 200)
		title = b46LegacyFirstNonEmpty(pageTitle, fmt.Sprintf("Vehicles (%d)", len(items)))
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
				b46Cell(v.name),
				vinCell,
				b46Cell(b46LegacyFirstNonEmpty(v.mileage, "-")),
				b46LegacyFirstNonEmpty(v.priceText, "-"),
			))
		}
		sec := "## Vehicles\n\n| Vehicle | VIN | Mileage | Price |\n|---|---|---|---|\n" + strings.Join(rows, "\n")
		md = b46LegacyRenderMarkdown(title, bullets, []string{sec})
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

func b46LegacyExtractDataset(g *b46LegacyGraph, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if b46LegacyHasCommercePlatformMarkers(rawHTML) || g.hasAnyType("product", "productgroup") {
		return nil
	}
	var ds map[string]any
	var dsType string
	for _, ent := range g.entities {
		if b46LegacyHasEntityType(ent, "dataset") {
			ds = ent
			dsType = "Dataset"
			break
		}
	}
	if ds == nil {
		for _, ent := range g.entities {
			if b46LegacyHasEntityType(ent, "datacatalog") {
				ds = ent
				dsType = "DataCatalog"
				break
			}
		}
	}
	if ds == nil {
		return nil
	}

	name := b46LegacyPlain(b46FirstScalar(ds["name"], ds["headline"]), 260)
	if name == "" {
		return nil
	}
	desc := SanitizeSchemaRichMarkdown(ds["description"], baseURL, nil, 8000)
	descPlain := b46LegacyPlain(ds["description"], 512)
	creator := g.extractFirstActorName( /* b46 patch */ ds["creator"], ds["publisher"], ds["sourceOrganization"])
	license := ""
	switch lv := ds["license"].(type) {
	case string:
		license = b46LegacyPlain(lv, 400)
	case map[string]any:
		lm := g.resolve(lv)
		license = b46LegacyPlain(b46FirstText(lm["name"], lm["url"]), 400)
	}
	temporal := b46LegacyJoinStrings(ds["temporalCoverage"], 3, 120)
	spatial := b46LegacyJoinStrings(ds["spatialCoverage"], 4, 120)
	identifier := ""
	switch iv := ds["identifier"].(type) {
	case string, json.Number, float64, int:
		identifier = b46LegacyPlain(iv, 160)
	case map[string]any:
		identifier = b46LegacyPlain(b46FirstScalar(iv["value"], iv["name"], iv["url"]), 160)
	case []any:
		identifier = b46LegacyJoinStrings(iv, 3, 120)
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

	for _, dist := range g.resolveList(ds["distribution"]) {
		if len(distRecords) >= b46LegacyMaxRecordsCap {
			break
		}
		dURL := b46URL(b46FirstScalar(dist["contentUrl"], dist["url"]), baseURL)
		fmtStr := b46LegacyPlain(b46FirstScalar(dist["encodingFormat"], dist["fileFormat"]), 64)
		sizeStr := b46LegacyPlain(dist["contentSize"], 48)
		dName := b46LegacyPlain(dist["name"], 140)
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
		label := b46LegacyFirstNonEmpty(dName, fmtStr, "Download")
		urlCell := "-"
		if dURL != "" {
			urlCell = fmt.Sprintf("[%s](%s)", escapeDeclMarkdownBrackets(label), PercentEncodeUnsafeRecordURLChars(dURL))
		} else {
			urlCell = escapeDeclMarkdownBrackets(label)
		}
		distRows = append(distRows, fmt.Sprintf("| %s | %s | %s |",
			strings.ReplaceAll(urlCell, "|", `\|`),
			b46Cell(b46LegacyFirstNonEmpty(fmtStr, "-")),
			b46Cell(b46LegacyFirstNonEmpty(sizeStr, "-")),
		))
	}

	addLink(b46URL(ds["url"], baseURL)) // b46 patch: the page's own link follows the file links
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(distRows) > 0 {
		sections = append(sections, "## Distributions\n\n| Distribution | Format | Size |\n|---|---|---|\n"+strings.Join(distRows, "\n"))
	}

	md := b46LegacyRenderMarkdown(name, bullets, sections)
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

var b46LegacyMedicalPriority = []string{
	"medicalcondition",
	"drug",
	"physician",
	"medicalclinic",
	"medicalwebpage",
}

func b46LegacyExtractMedical(g *b46LegacyGraph, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if g.hasAnyType("product", "productgroup") {
		return nil
	}

	var med map[string]any
	var medType string
	for _, target := range b46LegacyMedicalPriority {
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

	name := b46LegacyPlain(b46FirstScalar(med["name"], med["headline"]), 240)
	if name == "" {
		if about := g.resolve(med["about"]); about != nil {
			name = b46LegacyPlain(b46FirstScalar(about["name"], about["headline"]), 240)
		}
	}
	if name == "" {
		return nil
	}

	headline := b46LegacyPlain(med["headline"], 260)
	desc := b46LegacyPlain(med["description"], 1200)
	specialty := b46LegacyJoinStrings(med["medicalSpecialty"], 6, 80)
	symptoms := b46LegacyJoinStrings(med["signOrSymptom"], 12, 100)
	treatments := b46LegacyJoinStrings(med["possibleTreatment"], 12, 100)
	activeIng := b46LegacyJoinStrings(med["activeIngredient"], 6, 100)
	dosageForm := b46LegacyPlain(med["dosageForm"], 80)
	nonProp := b46LegacyPlain(med["nonProprietaryName"], 120)
	addr := g.formatAddress(med["address"])
	tel := b46LegacyPlain(med["telephone"], 60)
	reviewed := b46LegacyPlain(b46FirstScalar(med["lastReviewed"], med["dateModified"], med["datePublished"]), 64)
	author := g.extractFirstActorName( /* b46 patch */ med["author"], med["publisher"])
	u := b46URL(med["url"], baseURL)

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
		bullets = append(bullets, "- **Last Reviewed / Modified**: "+escapeDeclMarkdownBrackets(reviewed))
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
		Markdown:      b46LegacyRenderMarkdown(name, bullets, sections),
		Links:         links,
		Records:       []map[string]any{rec},
	}
}

type b46LegacyR2LD struct {
	nodes []map[string]any
	byID  map[string]map[string]any
}

func b46LegacyR2CollectLD(rawHTML string, repair bool) *b46LegacyR2LD {
	out := &b46LegacyR2LD{byID: map[string]map[string]any{}}
	if rawHTML == "" || !hasJSONLDScriptToken(rawHTML) {
		return out
	}
	var push func(v any, depth int)
	push = func(v any, depth int) {
		if v == nil || depth > 12 || len(out.nodes) >= 250 {
			return
		}
		switch t := v.(type) {
		case []any:
			for _, el := range t {
				push(el, depth+1)
			}
		case map[string]any:
			out.nodes = append(out.nodes, t)
			if id, ok := t["@id"].(string); ok && id != "" && len(t) > 1 {
				if _, dup := out.byID[id]; !dup {
					out.byID[id] = t
				}
			}
			if g, ok := t["@graph"]; ok {
				push(g, depth+1)
			}
		}
	}
	scanScriptBlocksLinearSchemaGo(rawHTML, maxHTMLScanBytesSchemaGo, func(attrStr, inner string) bool {
		if !IsJSONLDScriptAttr(attrStr) {
			return true
		}
		raw := strings.TrimSpace(inner)
		if raw == "" {
			return true
		}
		parsed := parseJSONValueSchemaGo(raw)
		if parsed == nil && strings.IndexByte(raw, '&') >= 0 {
			parsed = parseJSONValueSchemaGo(decodeBasicEntitiesSchemaGo(raw))
		}
		push(parsed, 0)
		return len(out.nodes) < 250
	})
	return out
}

func (ld *b46LegacyR2LD) resolve(v any) any {
	if m, ok := v.(map[string]any); ok && len(m) == 1 {
		if id, ok := m["@id"].(string); ok {
			if full, ok := ld.byID[id]; ok {
				return full
			}
		}
	}
	return v
}

func b46LegacyR2HasType(node map[string]any, set map[string]bool) string {
	for _, t := range normalizeSchemaTypesSchemaGo(node["@type"]) {
		if set[strings.ToLower(t)] {
			return t
		}
	}
	return ""
}

func (ld *b46LegacyR2LD) ofType(set map[string]bool) []map[string]any {
	var out []map[string]any
	for _, n := range ld.nodes {
		if b46LegacyR2HasType(n, set) != "" {
			out = append(out, n)
		}
	}
	return out
}

func (ld *b46LegacyR2LD) nameOf(v any, maxLen int) string {
	v = ld.resolve(v)
	switch t := v.(type) {
	case []any:
		var names []string
		for _, el := range t {
			if _, nested := el.([]any); nested {
				continue // b46 patch: no list inside a list
			}
			if s := ld.nameOf(el, maxLen); s != "" && len(names) < 5 {
				names = append(names, s)
			}
		}
		return strings.Join(names, ", ")
	case map[string]any:
		return b46R2Plain(t["name"], maxLen)
	default:
		return b46R2Plain(v, maxLen)
	}
}

func b46LegacyR2Address(v any) string {
	switch t := v.(type) {
	case []any:
		var parts []string
		for _, el := range t {
			if _, nested := el.([]any); nested {
				continue // b46 patch: no list inside a list
			}
			if s := b46LegacyR2Address(el); s != "" && len(parts) < 5 {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "; ")
	case map[string]any:
		var parts []string
		for _, k := range []string{"streetAddress", "addressLocality", "addressRegion", "postalCode", "addressCountry"} {
			if s := b46R2Text(t[k], 160); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return b46R2Plain(v, 300)
	}
}

func b46LegacyR2PageTitle(rawHTML string) string {
	doc := ParseHTMLDoc(rawHTML, 256*1024)
	return SanitizeSchemaPlainField(doc.Text("title"), 300)
}

func b46LegacyR2Offers(v any, pageURL string) (string, string) {
	var prices []string
	link := ""
	var walk func(x any)
	walk = func(x any) {
		switch t := x.(type) {
		case []any:
			for _, el := range t {
				if _, nested := el.([]any); !nested { // b46 patch: no list inside a list
					walk(el)
				}
			}
		case map[string]any:
			cur := b46R2Plain(t["priceCurrency"], 8)
			if p := b46R2Plain(t["price"], 20); p != "" {
				prices = append(prices, strings.TrimSpace(p+" "+cur))
			} else if lo := b46R2Plain(t["lowPrice"], 20); lo != "" {
				hi := b46R2Plain(t["highPrice"], 20)
				s := lo
				if hi != "" && hi != lo {
					s += "–" + hi
				}
				prices = append(prices, strings.TrimSpace(s+" "+cur))
			}
			if link == "" {
				link = b46URL(t["url"], pageURL) // b46 patch: relative links resolve
			}
		}
	}
	walk(v)
	if len(prices) > 4 {
		prices = prices[:4]
	}
	return strings.Join(prices, "; "), link
}

var b46LegacyR2EventExclusive = map[string]bool{"product": true, "productgroup": true, "recipe": true}

func b46LegacyR2RunSchemaEvent(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	ld := b46LegacyR2CollectLD(rawHTML, false)
	if len(ld.ofType(b46LegacyR2EventExclusive)) > 0 {
		return nil
	}
	events := ld.ofType(eventTypesSchemaGo)
	if len(events) == 0 {
		return nil
	}
	var recs []map[string]any
	var links []string
	for _, e := range events {
		if len(recs) >= round2MaxRecords {
			break
		}
		name := b46R2Plain(e["name"], 300)
		start := b46R2Plain(e["startDate"], 60)
		if name == "" || start == "" {
			continue
		}
		rec := map[string]any{"name": name, "type": b46LegacyR2HasType(e, eventTypesSchemaGo), "startDate": start}
		set := func(k, v string) {
			if v != "" {
				rec[k] = v
			}
		}
		set("endDate", b46R2Plain(e["endDate"], 60))
		set("status", stripSchemaOrgURLPrefixSchemaGo(b46R2Plain(e["eventStatus"], 80)))
		set("attendanceMode", stripSchemaOrgURLPrefixSchemaGo(b46R2Plain(e["eventAttendanceMode"], 80)))
		loc := ld.resolve(e["location"])
		if arr, ok := loc.([]any); ok && len(arr) > 0 {
			loc = ld.resolve(arr[0])
		}
		if lm, ok := loc.(map[string]any); ok {
			set("venue", b46R2Plain(lm["name"], 200))
			set("address", b46LegacyR2Address(lm["address"]))
			if rec["venue"] == nil {
				set("venue", b46R2Plain(lm["url"], 200))
			}
		} else {
			set("venue", b46R2Plain(loc, 200))
		}
		set("organizer", ld.nameOf(e["organizer"], 160))
		set("performer", ld.nameOf(e["performer"], 200))
		price, ticket := b46LegacyR2Offers(e["offers"], base.String())
		set("price", price)
		set("ticketUrl", ticket)
		if u := b46URL(e["url"], base.String()); u != "" {
			rec["url"] = u
			links = append(links, u)
		}
		set("description", b46R2Plain(e["description"], 1200))
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil
	}
	get := func(r map[string]any, k string) string { s, _ := r[k].(string); return s }
	var sb strings.Builder
	title := get(recs[0], "name")
	if len(recs) > 1 {
		if pt := b46LegacyR2PageTitle(rawHTML); pt != "" {
			title = pt
		}
	}
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	if len(recs) == 1 {
		r := recs[0]
		for _, f := range []struct{ k, l string }{{"type", "Type"}, {"startDate", "Start"}, {"endDate", "End"}, {"venue", "Venue"},
			{"address", "Address"}, {"organizer", "Organizer"}, {"performer", "Performer"}, {"price", "Price"}, {"status", "Status"},
			{"attendanceMode", "Attendance"}} {
			round2Bullet(&sb, f.l, b46Inline(get(r, f.k)))
		}
		if t := get(r, "ticketUrl"); t != "" {
			round2Bullet(&sb, "Tickets", round2Link("Tickets", t))
		}
		if d := get(r, "description"); d != "" {
			sb.WriteString("\n" + b46Block(d) + "\n")
		}
	} else {
		round2Bullet(&sb, "Events", round2Countf("%d", len(recs)))
		sb.WriteString("\n")
		round2TableHeader(&sb, []string{"Event", "Start", "End", "Venue", "Address", "Price"})
		for _, r := range recs {
			round2TableRow(&sb, []string{b46R2Link(get(r, "name"), get(r, "url")), b46R2Cell(get(r, "startDate")), b46R2Cell(get(r, "endDate")),
				b46R2Cell(get(r, "venue")), b46R2Cell(get(r, "address")), b46R2Cell(get(r, "price"))})
		}
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: title, Description: sliceRunesMax(get(recs[0], "description"), 300),
		PublishedTime: get(recs[0], "startDate"), Markdown: sb.String(), Links: links, Records: recs,
		Total: round2Total(len(events)), Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(len(events) > len(recs))}
}

var b46LegacyR2LBExtraSubtypes = map[string]bool{
	"autorepair": true, "foodestablishment": true, "bakery": true, "cafeorcoffeeshop": true,
	"barorpub": true, "dentist": true, "attorney": true, "legalservice": true,
	"realestateagent": true, "sportsactivitylocation": true, "professionalservice": true,
}

var b46LegacyR2LBExclusive = map[string]bool{
	"product": true, "productgroup": true, "jobposting": true, "recipe": true,
	"newsarticle": true, "blogposting": true, "article": true, "reportagenewsarticle": true,
	"car": true, "vehicle": true, "motorcycle": true, "motorizedbicycle": true,
	"course": true, "courseinstance": true, "educationaloccupationalprogram": true,
	"dataset": true, "datacatalog": true,
	"softwareapplication": true, "webapplication": true, "mobileapplication": true,
	"medicalcondition": true, "drug": true, "physician": true, "medicalclinic": true, "medicalwebpage": true,
	"menu": true, "menusection": true, "menuitem": true,
}

func b46LegacyR2Hours(lb map[string]any) []string {
	var out []string
	if specs, ok := lb["openingHoursSpecification"].([]any); ok {
		for _, s := range specs {
			sm, ok := s.(map[string]any)
			if !ok || len(out) >= 14 {
				continue
			}
			days := b46Days(sm["dayOfWeek"]) // b46 patch: 400 characters in all
			opens, closes := b46R2Plain(sm["opens"], 10), b46R2Plain(sm["closes"], 10)
			if days != "" && opens != "" {
				out = append(out, days+" "+opens+"–"+closes)
			}
		}
	}
	if len(out) == 0 {
		out = append(out, b46R2StringList(lb["openingHours"], 14)...)
	}
	return out
}

func b46LegacyR2RunSchemaLocalBusiness(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if b46LegacyHasCommercePlatformMarkers(rawHTML) {
		return nil
	}
	ld := b46LegacyR2CollectLD(rawHTML, false)
	if len(ld.ofType(b46LegacyR2LBExclusive)) > 0 || len(ld.ofType(eventTypesSchemaGo)) > 0 {
		return nil
	}
	for _, n := range ld.nodes {
		if m, ok := n["hasMenu"].(map[string]any); ok && len(m) > 0 {
			return nil
		}
		if arr, ok := n["hasMenu"].([]any); ok && len(arr) > 0 {
			return nil
		}
	}
	var lb map[string]any
	lbType := ""
	for _, n := range ld.nodes {
		t := b46LegacyR2HasType(n, localBusinessTypesSchemaGo)
		if t == "" {
			t = b46LegacyR2HasType(n, b46LegacyR2LBExtraSubtypes)
		}
		if t == "" {
			for _, raw := range normalizeSchemaTypesSchemaGo(n["@type"]) {
				low := strings.ToLower(raw)
				if strings.HasSuffix(low, "store") || strings.HasSuffix(low, "business") || strings.HasSuffix(low, "dealer") {
					t = raw
					break
				}
			}
		}
		hasContactOrHours := b46Present(n["address"], n["telephone"], n["openingHours"], n["openingHoursSpecification"], n["geo"])
		if t != "" && b46R2Plain(n["name"], 10) != "" && hasContactOrHours {
			lb, lbType = n, t
			break
		}
	}
	if lb == nil {
		return nil
	}
	name := b46R2Plain(lb["name"], 300)
	rec := map[string]any{"name": name, "type": lbType}
	set := func(k, v string) {
		if v != "" {
			rec[k] = v
		}
	}
	addr := b46LegacyR2Address(ld.resolveList(lb["address"]))
	set("address", addr)
	set("telephone", b46R2Plain(lb["telephone"], 40))
	set("priceRange", b46R2Plain(lb["priceRange"], 20))
	set("description", b46R2Plain(lb["description"], 1500))
	set("servesCuisine", strings.Join(b46R2StringList(lb["servesCuisine"], 6), ", "))
	website := b46URL(lb["url"], base.String())
	if website == "" {
		website = b46URL(base.String(), base.String())
	}
	set("url", website)
	rawGeo := lb["geo"]
	if list, ok := rawGeo.([]any); ok && len(list) > 0 {
		rawGeo = list[0] // b46 patch: the first point of a list
	}
	if geo, ok := ld.resolve(rawGeo).(map[string]any); ok {
		lat, lon := b46R2Plain(geo["latitude"], 20), b46R2Plain(geo["longitude"], 20)
		if lat != "" && lon != "" {
			rec["geo"] = map[string]any{"latitude": lat, "longitude": lon}
		}
	}
	hours := b46LegacyR2Hours(lb)
	if len(hours) > 0 {
		rec["hours"] = hours
	}
	if ar, ok := lb["aggregateRating"].(map[string]any); ok {
		set("ratingValue", b46R2Plain(ar["ratingValue"], 10))
		set("ratingCount", b46R2Plain(b46FirstScalar(ar["ratingCount"], ar["reviewCount"]), 12))
	}
	amenities := b46R2StringList(lb["makesOffer"], 25)
	if len(amenities) > 0 {
		rec["amenities"] = amenities
	}
	get := func(k string) string { s, _ := rec[k].(string); return s }
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(name) + "\n\n")
	round2Bullet(&sb, "Type", lbType)
	round2Bullet(&sb, "Address", b46Inline(addr))
	round2Bullet(&sb, "Phone", b46Inline(get("telephone")))
	if g, ok := rec["geo"].(map[string]any); ok {
		round2Bullet(&sb, "Coordinates", b46Inline(g["latitude"].(string)+", "+g["longitude"].(string)))
	}
	round2Bullet(&sb, "Price Range", b46Inline(get("priceRange")))
	round2Bullet(&sb, "Cuisine", b46Inline(get("servesCuisine")))
	if rv := get("ratingValue"); rv != "" {
		round2Bullet(&sb, "Rating", b46Inline(rv+" ("+get("ratingCount")+" reviews)"))
	}
	if website != "" {
		round2Bullet(&sb, "Website", round2Link(website, website))
	}
	if len(hours) > 0 {
		sb.WriteString("\n## Hours\n\n")
		for _, h := range hours {
			sb.WriteString("- " + b46HoursLine(h) + "\n")
		}
	}
	if len(amenities) > 0 {
		sb.WriteString("\n## Amenities\n\n" + b46Block(strings.Join(amenities, ", ")) + "\n")
	}
	if d := get("description"); d != "" {
		sb.WriteString("\n## About\n\n" + b46Block(d) + "\n")
	}
	var links []string
	if website != "" {
		links = append(links, website)
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: name, Description: sliceRunesMax(get("description"), 300),
		Markdown: sb.String(), Links: links, Records: []map[string]any{rec}, Total: round2Total(1), Returned: round2Total(1)}
}

// resolveList is resolve, also for each element of a list (b46 patch).
func (ld *b46LegacyR2LD) resolveList(v any) any {
	list, ok := v.([]any)
	if !ok {
		return ld.resolve(v)
	}
	out := make([]any, len(list))
	for i, el := range list {
		out[i] = ld.resolve(el)
	}
	return out
}

// b46R2Plain is round2Plain without booleans: a bare true is not text.
func b46R2Plain(v any, maxLen int) string { return SanitizeSchemaPlainField(b46Scalar(v), maxLen) }

// b46R2Text reads text or the text inside {name|@value|value|data|text}, of the value or of the first list element.
func b46R2Text(v any, maxLen int) string {
	if s := b46R2Plain(v, maxLen); s != "" {
		return s
	}
	if m, ok := v.(map[string]any); ok {
		for _, k := range []string{"name", "@value", "value", "data", "text"} {
			if s := b46R2Plain(m[k], maxLen); s != "" {
				return s
			}
		}
	}
	if t, ok := v.([]any); ok && len(t) > 0 { // b46 patch: one level, not any depth
		if m, isMap := t[0].(map[string]any); isMap {
			return b46R2Plain(m["name"], maxLen)
		}
		return b46R2Plain(t[0], maxLen)
	}
	return ""
}

func b46R2StringList(v any, limit int) (out []string) {
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
		if s, isText := v.(string); isText {
			list = list[:0]
			for _, part := range strings.Split(s, ",") {
				list = append(list, part)
			}
		}
	}
	for _, el := range list {
		if _, nested := el.([]any); nested {
			continue // b46 patch: no list inside a list
		}
		if s := b46R2Text(el, 200); s != "" && len(out) < limit {
			out = append(out, s)
		}
	}
	return out
}

// b46R2ShellOpts is wave2dDevNegShellOpts without its visible-text length checks (b46 patch).
var b46R2ShellOpts = func() waveNegativeShellOpts {
	o := wave2dDevNegShellOpts
	o.CustomCheck = func(_, rawHTML, probeLower, baseURL, _ string, _ bool) bool {
		if strings.Contains(probeLower, "cf-turnstile") && len(rawHTML) < 32*1024 {
			return true
		}
		if h1 := waveCommonExtractH1Bounded(rawHTML); h1 != "" && waveCommonIsNegativeTitle(h1, &wave2dDevTitleOpts) {
			return true // b46 patch: wherever the heading is, not only in the first 64 KB
		}
		u, err := url.Parse(baseURL)
		return err == nil && slices.Contains([]string{"/error", "/404", "/not-found", "/login", "/signin"}, strings.ToLower(u.Path))
	}
	return o
}()

// b46HoursLine escapes one opening-hours line.
func b46HoursLine(s string) string {
	return strings.NewReplacer("](", `\]\(`, "[", `\[`, "]", `\]`).Replace(strings.TrimSpace(s))
}

// b46Present reports whether a contact field holds anything (b46 patch: {} and [] do not count).
func b46Present(vals ...any) bool {
	for _, v := range vals {
		switch t := v.(type) {
		case nil:
		case string:
			if strings.TrimSpace(t) != "" {
				return true
			}
		case []any:
			if len(t) > 0 {
				return true
			}
		case map[string]any:
			if len(t) > 0 {
				return true
			}
		default:
			return true
		}
	}
	return false
}

func b46Days(v any) string {
	list, ok := v.([]any)
	if _, flag := v.(bool); !ok && !flag {
		list = []any{v}
	}
	var days []string
	for _, el := range list {
		switch el.(type) {
		case string, json.Number, float64, bool:
			if s := strings.TrimSpace(dsl.ScalarToString(el)); s != "" {
				days = append(days, s)
			}
		}
	}
	s := strings.NewReplacer("https://schema.org/", "", "http://schema.org/", "").Replace(strings.Join(days, ", "))
	var parts []string
	for _, p := range strings.Split(SanitizeSchemaPlainField(s, 400), ",") {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

func b46Inline(s string) string { return escapeDeclMarkdownBrackets(strings.TrimSpace(s)) }

// b46Block escapes a paragraph; a leading "#" must not start a heading.
func b46Block(s string) string {
	if s = b46Inline(s); strings.HasPrefix(s, "#") {
		return `\`[:1] + s
	}
	return s
}

func b46R2Cell(s string) string {
	if s = strings.TrimSpace(s); s == "" {
		return "-"
	}
	return b46Cell(s)
}

func b46R2Link(label, href string) string {
	if href == "" {
		return b46R2Cell(label)
	}
	return "[" + strings.ReplaceAll(b46Inline(b46R2Plain(label, 170)), "|", "\\|") + "](" + href + ")"
}

func b46LegacyRound2RunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n"+round2BOM)
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > round2MaxHTMLBytes {
		rawHTML = rawHTML[:round2MaxHTMLBytes]
	}
	if !hasJSONLDScriptToken(rawHTML) {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &b46R2ShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = b46LegacyIDs[mode]
	}
	var out *DeclarativePostFetchResult
	switch mode {
	case "schema_event_html":
		out = b46LegacyR2RunSchemaEvent(rawHTML, u, extractorID)
	case "schema_localbusiness_html":
		out = b46LegacyR2RunSchemaLocalBusiness(rawHTML, u, extractorID)
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// b46ObjectGraphs adds the node of every "@graph" that is one object instead of a list (b46 patch: the Go missed it).
func b46ObjectGraphs(nodes []map[string]any) (out []map[string]any) {
	for _, n := range nodes {
		out = append(out, n)
		if g, ok := n["@graph"].(map[string]any); ok {
			out = append(out, g)
		}
	}
	return out
}
