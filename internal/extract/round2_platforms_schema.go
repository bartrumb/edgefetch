package extract

import (
	"net/url"
	"strconv"
	"strings"
)

// round2LD holds every JSON-LD node on a page plus an @id index for resolving references
// like `"author": {"@id": "...#/schema/person/..."}` inside Yoast/WP Recipe Maker @graph blocks.
type round2LD struct {
	nodes []map[string]any
	byID  map[string]map[string]any
}

// round2RepairJSONQuotes escapes stray double quotes inside JSON string values in one linear pass.
// A quote closes a string only when the next non-space byte is structural (`, } ] :`) or end of input;
// anything else (e.g. `Group "C" retirement`) is treated as literal text. Raw control characters in
// strings are escaped as well. Used only after strict decoding has failed.
func round2RepairJSONQuotes(raw string) string {
	var sb strings.Builder
	sb.Grow(len(raw) + 16)
	inStr := false
	n := len(raw)
	for i := 0; i < n; i++ {
		c := raw[i]
		if !inStr {
			if c == '"' {
				inStr = true
			}
			sb.WriteByte(c)
			continue
		}
		switch {
		case c == '\\' && i+1 < n:
			sb.WriteByte(c)
			sb.WriteByte(raw[i+1])
			i++
		case c == '"':
			j := i + 1
			for j < n && (raw[j] == ' ' || raw[j] == '\t' || raw[j] == '\r' || raw[j] == '\n') {
				j++
			}
			if j >= n || raw[j] == ',' || raw[j] == '}' || raw[j] == ']' || raw[j] == ':' {
				inStr = false
				sb.WriteByte('"')
			} else {
				sb.WriteString(`\"`)
			}
		case c == '\n':
			sb.WriteString(`\n`)
		case c == '\r':
			sb.WriteString(`\r`)
		case c == '\t':
			sb.WriteString(`\t`)
		case c < 0x20:
			// drop other raw control bytes
		default:
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

func round2CollectLD(rawHTML string, repair bool) *round2LD {
	out := &round2LD{byID: map[string]map[string]any{}}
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
		if parsed == nil && repair {
			parsed = parseJSONValueSchemaGo(round2RepairJSONQuotes(raw))
		}
		push(parsed, 0)
		return len(out.nodes) < 250
	})
	return out
}

// resolve follows a bare {"@id": ...} reference to the full node when the page defines it.
func (ld *round2LD) resolve(v any) any {
	if m, ok := v.(map[string]any); ok && len(m) == 1 {
		if id, ok := m["@id"].(string); ok {
			if full, ok := ld.byID[id]; ok {
				return full
			}
		}
	}
	return v
}

func round2HasType(node map[string]any, set map[string]bool) string {
	for _, t := range normalizeSchemaTypesSchemaGo(node["@type"]) {
		if set[strings.ToLower(t)] {
			return t
		}
	}
	return ""
}

func (ld *round2LD) ofType(set map[string]bool) []map[string]any {
	var out []map[string]any
	for _, n := range ld.nodes {
		if round2HasType(n, set) != "" {
			out = append(out, n)
		}
	}
	return out
}

func (ld *round2LD) nameOf(v any, maxLen int) string {
	v = ld.resolve(v)
	switch t := v.(type) {
	case []any:
		var names []string
		for _, el := range t {
			if s := ld.nameOf(el, maxLen); s != "" && len(names) < 5 {
				names = append(names, s)
			}
		}
		return strings.Join(names, ", ")
	case map[string]any:
		return round2Plain(t["name"], maxLen)
	default:
		return round2Plain(v, maxLen)
	}
}

func round2Address(v any) string {
	switch t := v.(type) {
	case []any:
		var parts []string
		for _, el := range t {
			if s := round2Address(el); s != "" && len(parts) < 5 {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "; ")
	case map[string]any:
		var parts []string
		for _, k := range []string{"streetAddress", "addressLocality", "addressRegion", "postalCode", "addressCountry"} {
			if s := round2Text(t[k], 160); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return round2Plain(v, 300)
	}
}

// round2Duration renders an ISO-8601 duration (PT1H30M, P0DT0H20M) as "1 hr 30 min".
func round2Duration(v any) string {
	s := strings.ToUpper(round2Plain(v, 40))
	if !strings.HasPrefix(s, "P") {
		return s
	}
	var out []string
	num := ""
	inTime := false
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9' || c == '.':
			num += string(c)
		case c == 'T':
			inTime = true
		default:
			if n, err := strconv.ParseFloat(num, 64); err == nil && n > 0 {
				val := strconv.FormatFloat(n, 'f', -1, 64)
				switch {
				case c == 'D':
					out = append(out, val+" day")
				case c == 'H':
					out = append(out, val+" hr")
				case c == 'M' && inTime:
					out = append(out, val+" min")
				case c == 'S':
					out = append(out, val+" sec")
				}
			}
			num = ""
		}
	}
	return strings.Join(out, " ")
}

func round2PageTitle(rawHTML string) string {
	doc := ParseHTMLDoc(rawHTML, 256*1024)
	return SanitizeSchemaPlainField(doc.Text("title"), 300)
}

// ── #234 Schema.org Recipe ───────────────────────────────────────────────────────────────────

var round2RecipeTypes = map[string]bool{"recipe": true}

func round2Instructions(ld *round2LD, v any, out *[]string, depth int) {
	if depth > 6 || len(*out) >= 60 {
		return
	}
	switch t := ld.resolve(v).(type) {
	case string:
		for _, line := range strings.Split(t, "\n") {
			if s := SanitizeSchemaPlainField(line, 1200); s != "" && len(*out) < 60 {
				*out = append(*out, s)
			}
		}
	case []any:
		for _, el := range t {
			round2Instructions(ld, el, out, depth+1)
		}
	case map[string]any:
		if items, ok := t["itemListElement"]; ok {
			if name := round2Plain(t["name"], 200); name != "" {
				*out = append(*out, "**"+name+"**")
			}
			round2Instructions(ld, items, out, depth+1)
			return
		}
		if s := round2Plain(t["text"], 1200); s != "" {
			*out = append(*out, s)
		} else if s := round2Plain(t["name"], 1200); s != "" {
			*out = append(*out, s)
		}
	}
}

func round2RunSchemaRecipe(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	ld := round2CollectLD(rawHTML, false)
	recipes := ld.ofType(round2RecipeTypes)
	if len(recipes) == 0 {
		return nil
	}
	r := recipes[0]
	name := round2Plain(r["name"], 300)
	if name == "" {
		return nil
	}
	author := ld.nameOf(r["author"], 160)
	desc := round2Plain(r["description"], 2000)
	published := round2Plain(r["datePublished"], 40)
	ingredients := round2StringList(r["recipeIngredient"], 80)
	if len(ingredients) == 0 {
		ingredients = round2StringList(r["ingredients"], 80)
	}
	var steps []string
	round2Instructions(ld, r["recipeInstructions"], &steps, 0)
	yield := strings.Join(round2StringList(r["recipeYield"], 3), " / ")
	rec := map[string]any{"name": name, "ingredients": ingredients, "instructions": steps}
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(name) + "\n\n")
	round2Bullet(&sb, "Author", round2Inline(author))
	for _, f := range []struct{ key, label string }{{"prepTime", "Prep Time"}, {"cookTime", "Cook Time"}, {"totalTime", "Total Time"}} {
		if d := round2Duration(r[f.key]); d != "" {
			round2Bullet(&sb, f.label, d)
			rec[f.key] = d
		}
	}
	round2Bullet(&sb, "Yield", round2Inline(yield))
	cat := strings.Join(round2StringList(r["recipeCategory"], 6), ", ")
	cuisine := strings.Join(round2StringList(r["recipeCuisine"], 6), ", ")
	round2Bullet(&sb, "Category", round2Inline(cat))
	round2Bullet(&sb, "Cuisine", round2Inline(cuisine))
	if ar, ok := r["aggregateRating"].(map[string]any); ok {
		rv := round2Plain(ar["ratingValue"], 10)
		rc := round2Plain(firstNonNilSchemaGo(ar["ratingCount"], ar["reviewCount"]), 12)
		if rv != "" {
			round2Bullet(&sb, "Rating", rv+" ("+rc+" ratings)")
			rec["ratingValue"] = rv
			rec["ratingCount"] = rc
		}
	}
	round2Bullet(&sb, "Published", published)
	for k, v := range map[string]string{"author": author, "yield": yield, "category": cat, "cuisine": cuisine, "description": desc, "datePublished": published} {
		if v != "" {
			rec[k] = v
		}
	}
	if desc != "" {
		sb.WriteString("\n" + round2Inline(desc) + "\n")
	}
	if len(ingredients) > 0 {
		sb.WriteString("\n## Ingredients\n\n")
		for _, ing := range ingredients {
			sb.WriteString("- " + round2Inline(ing) + "\n")
		}
	}
	if len(steps) > 0 {
		sb.WriteString("\n## Instructions\n\n")
		n := 0
		for _, s := range steps {
			if strings.HasPrefix(s, "**") {
				sb.WriteString("\n" + s + "\n\n")
				n = 0
				continue
			}
			n++
			sb.WriteString(strconv.Itoa(n) + ". " + round2Inline(s) + "\n")
		}
	}
	if nut, ok := r["nutrition"].(map[string]any); ok {
		nutRec := map[string]any{}
		var lines []string
		for _, k := range []string{"servingSize", "calories", "carbohydrateContent", "proteinContent", "fatContent", "saturatedFatContent",
			"cholesterolContent", "sodiumContent", "fiberContent", "sugarContent"} {
			if v := round2Plain(nut[k], 40); v != "" {
				nutRec[k] = v
				label := strings.TrimSuffix(k, "Content")
				lines = append(lines, "| "+round2Cell(label)+" | "+round2Cell(v)+" |")
			}
		}
		if len(lines) > 0 {
			sb.WriteString("\n## Nutrition\n\n| Nutrient | Amount |\n| --- | --- |\n" + strings.Join(lines, "\n") + "\n")
			rec["nutrition"] = nutRec
		}
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: name, Description: sliceRunesMax(desc, 300), Author: author,
		PublishedTime: published, Markdown: sb.String(), Records: []map[string]any{rec}, Total: round2Total(1), Returned: round2Total(1)}
}

// ── #235 Schema.org Event (any Event subtype) ────────────────────────────────────────────────

func round2Offers(v any) (string, string) {
	var prices []string
	link := ""
	var walk func(x any)
	walk = func(x any) {
		switch t := x.(type) {
		case []any:
			for _, el := range t {
				walk(el)
			}
		case map[string]any:
			cur := round2Plain(t["priceCurrency"], 8)
			if p := round2Plain(t["price"], 20); p != "" {
				prices = append(prices, strings.TrimSpace(p+" "+cur))
			} else if lo := round2Plain(t["lowPrice"], 20); lo != "" {
				hi := round2Plain(t["highPrice"], 20)
				s := lo
				if hi != "" && hi != lo {
					s += "–" + hi
				}
				prices = append(prices, strings.TrimSpace(s+" "+cur))
			}
			if link == "" {
				link = wave2dDevValidHTTPS(jsonScalarToString(t["url"]))
			}
		}
	}
	walk(v)
	if len(prices) > 4 {
		prices = prices[:4]
	}
	return strings.Join(prices, "; "), link
}

var round2EventExclusive = map[string]bool{"product": true, "productgroup": true, "recipe": true}

func round2RunSchemaEvent(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if wave3SchemaIsExcludedEventHost(base.String()) {
		return nil
	}
	ld := round2CollectLD(rawHTML, false)
	if len(ld.ofType(round2EventExclusive)) > 0 {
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
		name := round2Plain(e["name"], 300)
		start := round2Plain(e["startDate"], 60)
		if name == "" || start == "" {
			continue
		}
		rec := map[string]any{"name": name, "type": round2HasType(e, eventTypesSchemaGo), "startDate": start}
		set := func(k, v string) {
			if v != "" {
				rec[k] = v
			}
		}
		set("endDate", round2Plain(e["endDate"], 60))
		set("status", stripSchemaOrgURLPrefixSchemaGo(round2Plain(e["eventStatus"], 80)))
		set("attendanceMode", stripSchemaOrgURLPrefixSchemaGo(round2Plain(e["eventAttendanceMode"], 80)))
		loc := ld.resolve(e["location"])
		if arr, ok := loc.([]any); ok && len(arr) > 0 {
			loc = ld.resolve(arr[0])
		}
		if lm, ok := loc.(map[string]any); ok {
			set("venue", round2Plain(lm["name"], 200))
			set("address", round2Address(lm["address"]))
			if rec["venue"] == nil {
				set("venue", round2Plain(lm["url"], 200))
			}
		} else {
			set("venue", round2Plain(loc, 200))
		}
		set("organizer", ld.nameOf(e["organizer"], 160))
		set("performer", ld.nameOf(e["performer"], 200))
		price, ticket := round2Offers(e["offers"])
		set("price", price)
		set("ticketUrl", ticket)
		if u := round2Abs(base, jsonScalarToString(e["url"])); u != "" {
			rec["url"] = u
			links = append(links, u)
		}
		set("description", round2Plain(e["description"], 1200))
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil
	}
	get := func(r map[string]any, k string) string { s, _ := r[k].(string); return s }
	var sb strings.Builder
	title := get(recs[0], "name")
	if len(recs) > 1 {
		if pt := round2PageTitle(rawHTML); pt != "" {
			title = pt
		}
	}
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	if len(recs) == 1 {
		r := recs[0]
		for _, f := range []struct{ k, l string }{{"type", "Type"}, {"startDate", "Start"}, {"endDate", "End"}, {"venue", "Venue"},
			{"address", "Address"}, {"organizer", "Organizer"}, {"performer", "Performer"}, {"price", "Price"}, {"status", "Status"},
			{"attendanceMode", "Attendance"}} {
			round2Bullet(&sb, f.l, round2Inline(get(r, f.k)))
		}
		if t := get(r, "ticketUrl"); t != "" {
			round2Bullet(&sb, "Tickets", round2Link("Tickets", t))
		}
		if d := get(r, "description"); d != "" {
			sb.WriteString("\n" + round2Inline(d) + "\n")
		}
	} else {
		round2Bullet(&sb, "Events", round2Countf("%d", len(recs)))
		sb.WriteString("\n")
		round2TableHeader(&sb, []string{"Event", "Start", "End", "Venue", "Address", "Price"})
		for _, r := range recs {
			round2TableRow(&sb, []string{round2Link(get(r, "name"), get(r, "url")), round2Cell(get(r, "startDate")), round2Cell(get(r, "endDate")),
				round2Cell(get(r, "venue")), round2Cell(get(r, "address")), round2Cell(get(r, "price"))})
		}
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: title, Description: sliceRunesMax(get(recs[0], "description"), 300),
		PublishedTime: get(recs[0], "startDate"), Markdown: sb.String(), Links: links, Records: recs,
		Total: round2Total(len(events)), Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(len(events) > len(recs))}
}

var round2LBExtraSubtypes = map[string]bool{
	"autorepair": true, "foodestablishment": true, "bakery": true, "cafeorcoffeeshop": true,
	"barorpub": true, "dentist": true, "attorney": true, "legalservice": true,
	"realestateagent": true, "sportsactivitylocation": true, "professionalservice": true,
}

var round2LBExclusive = map[string]bool{
	"product": true, "productgroup": true, "jobposting": true, "recipe": true,
	"newsarticle": true, "blogposting": true, "article": true, "reportagenewsarticle": true,
	"car": true, "vehicle": true, "motorcycle": true, "motorizedbicycle": true,
	"course": true, "courseinstance": true, "educationaloccupationalprogram": true,
	"dataset": true, "datacatalog": true,
	"softwareapplication": true, "webapplication": true, "mobileapplication": true,
	"medicalcondition": true, "drug": true, "physician": true, "medicalclinic": true, "medicalwebpage": true,
	"menu": true, "menusection": true, "menuitem": true,
}

func round2Hours(lb map[string]any) []string {
	var out []string
	if specs, ok := lb["openingHoursSpecification"].([]any); ok {
		for _, s := range specs {
			sm, ok := s.(map[string]any)
			if !ok || len(out) >= 14 {
				continue
			}
			days := round2StringList(sm["dayOfWeek"], 7)
			for i := range days {
				days[i] = stripSchemaOrgURLPrefixSchemaGo(days[i])
			}
			opens, closes := round2Plain(sm["opens"], 10), round2Plain(sm["closes"], 10)
			if len(days) > 0 && opens != "" {
				out = append(out, strings.Join(days, ", ")+" "+opens+"–"+closes)
			}
		}
	}
	if len(out) == 0 {
		out = append(out, round2StringList(lb["openingHours"], 14)...)
	}
	return out
}

func round2RunSchemaLocalBusiness(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if wave3SchemaHasCommercePlatformMarkers(rawHTML) {
		return nil
	}
	ld := round2CollectLD(rawHTML, false)
	if len(ld.ofType(round2LBExclusive)) > 0 || len(ld.ofType(eventTypesSchemaGo)) > 0 {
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
		t := round2HasType(n, localBusinessTypesSchemaGo)
		if t == "" {
			t = round2HasType(n, round2LBExtraSubtypes)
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
		hasContactOrHours := n["address"] != nil || n["telephone"] != nil || n["openingHours"] != nil || n["openingHoursSpecification"] != nil || n["geo"] != nil
		if t != "" && round2Plain(n["name"], 10) != "" && hasContactOrHours {
			lb, lbType = n, t
			break
		}
	}
	if lb == nil {
		return nil
	}
	name := round2Plain(lb["name"], 300)
	rec := map[string]any{"name": name, "type": lbType}
	set := func(k, v string) {
		if v != "" {
			rec[k] = v
		}
	}
	addr := round2Address(ld.resolve(lb["address"]))
	set("address", addr)
	set("telephone", round2Plain(lb["telephone"], 40))
	set("priceRange", round2Plain(lb["priceRange"], 20))
	set("description", round2Plain(lb["description"], 1500))
	set("servesCuisine", strings.Join(round2StringList(lb["servesCuisine"], 6), ", "))
	website := round2Abs(base, jsonScalarToString(lb["url"]))
	if website == "" {
		website = round2Abs(base, base.String())
	}
	set("url", website)
	if geo, ok := ld.resolve(lb["geo"]).(map[string]any); ok {
		lat, lon := round2Plain(geo["latitude"], 20), round2Plain(geo["longitude"], 20)
		if lat != "" && lon != "" {
			rec["geo"] = map[string]any{"latitude": lat, "longitude": lon}
		}
	}
	hours := round2Hours(lb)
	if len(hours) > 0 {
		rec["hours"] = hours
	}
	if ar, ok := lb["aggregateRating"].(map[string]any); ok {
		set("ratingValue", round2Plain(ar["ratingValue"], 10))
		set("ratingCount", round2Plain(firstNonNilSchemaGo(ar["ratingCount"], ar["reviewCount"]), 12))
	}
	amenities := round2StringList(lb["makesOffer"], 25)
	if len(amenities) > 0 {
		rec["amenities"] = amenities
	}
	get := func(k string) string { s, _ := rec[k].(string); return s }
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(name) + "\n\n")
	round2Bullet(&sb, "Type", lbType)
	round2Bullet(&sb, "Address", round2Inline(addr))
	round2Bullet(&sb, "Phone", round2Inline(get("telephone")))
	if g, ok := rec["geo"].(map[string]any); ok {
		round2Bullet(&sb, "Coordinates", g["latitude"].(string)+", "+g["longitude"].(string))
	}
	round2Bullet(&sb, "Price Range", round2Inline(get("priceRange")))
	round2Bullet(&sb, "Cuisine", round2Inline(get("servesCuisine")))
	if rv := get("ratingValue"); rv != "" {
		round2Bullet(&sb, "Rating", rv+" ("+get("ratingCount")+" reviews)")
	}
	if website != "" {
		round2Bullet(&sb, "Website", round2Link(website, website))
	}
	if len(hours) > 0 {
		sb.WriteString("\n## Hours\n\n")
		for _, h := range hours {
			sb.WriteString("- " + round2Inline(h) + "\n")
		}
	}
	if len(amenities) > 0 {
		sb.WriteString("\n## Amenities\n\n" + round2Inline(strings.Join(amenities, ", ")) + "\n")
	}
	if d := get("description"); d != "" {
		sb.WriteString("\n## About\n\n" + round2Inline(d) + "\n")
	}
	var links []string
	if website != "" {
		links = append(links, website)
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: name, Description: sliceRunesMax(get("description"), 300),
		Markdown: sb.String(), Links: links, Records: []map[string]any{rec}, Total: round2Total(1), Returned: round2Total(1)}
}

// ── Job-board pack: JobPosting JSON-LD (CareerArc, Nexxt, Reed, Alljobs) ─────────────────────

var round2JobTypes = map[string]bool{"jobposting": true}

func round2Salary(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return round2Plain(v, 80)
	}
	cur := round2Plain(m["currency"], 8)
	val := m["value"]
	if vm, ok := val.(map[string]any); ok {
		unit := strings.ToLower(round2Plain(vm["unitText"], 20))
		lo, hi := round2Plain(vm["minValue"], 20), round2Plain(vm["maxValue"], 20)
		single := round2Plain(vm["value"], 20)
		s := single
		if lo != "" {
			s = lo
			if hi != "" && hi != lo {
				s += "–" + hi
			}
		}
		if s == "" {
			return ""
		}
		out := strings.TrimSpace(cur + " " + s)
		if unit != "" {
			out += " per " + unit
		}
		return out
	}
	if s := round2Plain(val, 20); s != "" {
		return strings.TrimSpace(cur + " " + s)
	}
	return ""
}

func round2RunJobBoards(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	ld := round2CollectLD(rawHTML, true)
	jobs := ld.ofType(round2JobTypes)
	if len(jobs) == 0 {
		return nil
	}
	var recs []map[string]any
	var links []string
	for _, j := range jobs {
		if len(recs) >= round2MaxRecords {
			break
		}
		title := round2Plain(j["title"], 300)
		if title == "" {
			continue
		}
		rec := map[string]any{"title": title, "source": base.Hostname()}
		set := func(k, v string) {
			if v != "" {
				rec[k] = v
			}
		}
		set("company", ld.nameOf(j["hiringOrganization"], 200))
		set("datePosted", round2Plain(j["datePosted"], 40))
		set("validThrough", round2Plain(j["validThrough"], 40))
		set("employmentType", strings.Join(round2StringList(j["employmentType"], 4), ", "))
		var locs []string
		locVal := ld.resolve(j["jobLocation"])
		appendLoc := func(x any) {
			if pm, ok := ld.resolve(x).(map[string]any); ok {
				if s := round2Address(pm["address"]); s != "" && len(locs) < 10 {
					locs = append(locs, s)
				}
			}
		}
		if arr, ok := locVal.([]any); ok {
			for _, el := range arr {
				appendLoc(el)
			}
		} else {
			appendLoc(locVal)
		}
		if strings.EqualFold(round2Plain(j["jobLocationType"], 20), "TELECOMMUTE") {
			locs = append(locs, "Remote")
		}
		set("location", strings.Join(locs, "; "))
		set("salary", round2Salary(j["baseSalary"]))
		if id, ok := j["identifier"].(map[string]any); ok {
			set("jobId", round2Plain(id["value"], 60))
		}
		set("industry", round2Plain(j["industry"], 120))
		set("description", round2Plain(j["description"], 3000))
		u := round2Abs(base, jsonScalarToString(j["url"]))
		if u == "" {
			u = round2Abs(base, base.String())
		}
		set("url", u)
		if u != "" {
			links = append(links, u)
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil
	}
	get := func(r map[string]any, k string) string { s, _ := r[k].(string); return s }
	var sb strings.Builder
	title := get(recs[0], "title")
	if c := get(recs[0], "company"); c != "" && len(recs) == 1 {
		title += " — " + c
	}
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	if len(recs) == 1 {
		r := recs[0]
		for _, f := range []struct{ k, l string }{{"company", "Company"}, {"location", "Location"}, {"employmentType", "Employment Type"},
			{"salary", "Salary"}, {"datePosted", "Posted"}, {"validThrough", "Apply By"}, {"jobId", "Job ID"}, {"industry", "Industry"}} {
			round2Bullet(&sb, f.l, round2Inline(get(r, f.k)))
		}
		round2Bullet(&sb, "Source", "`"+base.Hostname()+"`")
		if d := get(r, "description"); d != "" {
			sb.WriteString("\n## Description\n\n" + round2Inline(d) + "\n")
		}
	} else {
		round2Bullet(&sb, "Jobs", round2Countf("%d", len(recs)))
		sb.WriteString("\n")
		round2TableHeader(&sb, []string{"Title", "Company", "Location", "Salary", "Posted"})
		for _, r := range recs {
			round2TableRow(&sb, []string{round2Link(get(r, "title"), get(r, "url")), round2Cell(get(r, "company")), round2Cell(get(r, "location")),
				round2Cell(get(r, "salary")), round2Cell(get(r, "datePosted"))})
		}
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: title, Description: sliceRunesMax(get(recs[0], "description"), 300),
		Author: get(recs[0], "company"), PublishedTime: get(recs[0], "datePosted"), Markdown: sb.String(), Links: links, Records: recs,
		Total: round2Total(len(jobs)), Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(len(jobs) > len(recs))}
}
