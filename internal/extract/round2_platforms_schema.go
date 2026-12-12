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
