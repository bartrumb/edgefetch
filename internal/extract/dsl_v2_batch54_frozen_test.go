package extract

// Frozen copies of the Go page extractors that DSL v2 batch 54 replaced. Tests only: the parity suite compares the specs
// with them. Helpers without the b54 prefix keep their names because tests of older batches call them.

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// b54Frozen runs the old Go of one mode with the page checks its dispatcher made.
func b54Frozen(mode, rawHTML, pageURL string) *DeclarativePostFetchResult {
	u, err := url.Parse(pageURL)
	if err != nil || strings.IndexByte(rawHTML, '<') < 0 {
		return nil
	}
	ctx := &htmlExtractContextDeclHTML{u: u, baseURL: pageURL, host: strings.ToLower(u.Hostname()), path: u.Path, rawHTML: rawHTML, getCurrentMD: func() string { return b51PageMD(rawHTML, pageURL) }, htmlToMD: func(frag, base string) (string, []string) {
		ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{BaseURL: base, IncludeImages: true})
		return ext.Markdown, ext.Links
	}}
	for _, p := range strings.Split(u.Path, "/") {
		if p != "" {
			ctx.parts = append(ctx.parts, p)
		}
	}
	probeLower := asciiLowerExtractString(rawHTML[:min(len(rawHTML), 65536)])
	urlLower := asciiLowerExtractString(pageURL)
	// declines is the part all dispatchers shared: the size cut, the platform marker, then the page checks.
	declines := func(maxBytes int, opts *waveNegativeShellOpts, needles ...string) bool {
		if len(rawHTML) > maxBytes {
			rawHTML = truncateUTF8SafeFullDocGo(rawHTML, maxBytes)
		}
		marked := len(needles) == 0
		for _, n := range needles {
			marked = marked || strings.Contains(probeLower, n) || strings.Contains(urlLower, n)
		}
		return !marked || waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, opts)
	}
	var out *DeclarativePostFetchResult
	switch mode {
	case "reddit_shreddit":
		out = b54RunRedditShredditExtractorDeclHTML(ctx, "reddit-thread")
	case "changelog_roadmap_html":
		out = b54RunChangelogRoadmapHTML(ctx, "changelog-roadmap-pack")
		if out != nil && (isHelpCenterExactErrorHeading(out.Title) || waveCommonIsNegativeTitle(out.Title, &wave2bHelpCenterNegShellOpts.Title)) {
			return nil
		}
	case "ncaa_espn_html":
		if !declines(b54Wave2UpgradedMaxHTMLBytes, &wave2UpgradedNegShellOpts) {
			out = b54Wave2UpgradedExtractNcaaEspnHTML(rawHTML, pageURL, "ncaa-espn")
		}
	case "puppet_forge_html":
		if !declines(b54Wave3DevMaxHTMLBytes, &b54Wave3DevNegShellOpts, "forge.puppet.com", "__next_data__") {
			out = b54Wave3DevFinalizePostFetch(b54Wave3DevExtractPuppetForgeHTML(rawHTML, pageURL, "ansible-puppet-forge"))
		}
	case "prop65_warnings_html":
		if !declines(b54Wave3GTINMaxHTMLBytes, &b54Wave3GTINNegShellOpts, "oehha", "p65warnings", "proposition 65", "proposition-65") {
			out = b54Wave3GTINFinalizePostFetch(b54Wave3GTINExtractProp65WarningsHTML(rawHTML, pageURL, "prop65-warnings"))
		}
	case "job_boards_jsonld_html":
		if hasJSONLDScriptToken(rawHTML) && !declines(round2MaxHTMLBytes, &wave2dDevNegShellOpts) {
			out = b54Round2RunJobBoards(rawHTML, u, "job-boards-jsonld-pack")
		}
	case "schema_faq_howto_html":
		if hasJSONLDScriptToken(rawHTML) && !declines(b54Wave3SchemaMaxHTMLBytes, &wave3SchemaNegShellOpts) && wave3SchemaContainsAnyFold(rawHTML, "faqpage", "howto") {
			if entities := ExtractJSONLDObjects(rawHTML, 250); len(entities) > 0 {
				out = b54Wave3SchemaExtractFAQHowTo(wave3SchemaBuildGraph(entities), rawHTML, pageURL, "schema-faq-howto")
			}
		}
	case "musicbrainz_html":
		if !declines(wave3MediaMaxHTMLBytes, &wave3MediaNegShellOpts, "musicbrainz", "__meb_verify", "releaseheader") {
			out = b54Wave3MediaFinalizePostFetch(b54Wave3MediaExtractMusicBrainzHTML(rawHTML, pageURL, "musicbrainz-coverart"))
		}
	case "genius_lyrics_html":
		if !declines(wave3MediaMaxHTMLBytes, &wave3MediaNegShellOpts, "data-lyrics-container", "__preloaded_state__", "azlyrics.com", "editlyricsbody", "mxm-lyrics",
			"lyrics__content", "lyric-box", "musicrecording", "__next_data__", "genius.com", "musixmatch.com", "songmeanings.com") {
			out = b54Wave3MediaFinalizePostFetch(b54Wave3MediaExtractGeniusLyricsHTML(rawHTML, probeLower, pageURL, urlLower, "genius-lyrics"))
		}
	case "patreon_public_html":
		if !declines(b54Wave3SocialMaxHTMLBytes, &b54Wave3SocialNegShellOpts, "patreon", "structured-data", "__next_f") {
			out = b54Wave3SocialFinalizePostFetch(b54Wave3SocialExtractPatreonHTML(rawHTML, pageURL, "patreon-public"))
		}
	default:
		panic("no frozen Go for " + mode)
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTMLWithOpts(out, false)
}

func b54RunRedditShredditExtractorDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, 0)
	shPost := doc.First("shreddit-post")
	if shPost == nil {
		return nil
	}
	pTitle := SanitizeScrapedMeta(stdhtml.UnescapeString(shPost.AttrOrEmpty("post-title")))
	if pTitle == "" {
		return nil
	}
	author := SanitizeScrapedMeta(stdhtml.UnescapeString(shPost.AttrOrEmpty("author")))
	score := SanitizeScrapedMeta(stdhtml.UnescapeString(shPost.AttrOrEmpty("score")))
	sub := SanitizeScrapedMeta(stdhtml.UnescapeString(shPost.AttrOrEmpty("subreddit-prefixed-name")))
	bodyHTML := shPost.HTML()
	bodyMD := ""
	if bodyHTML != "" {
		md, _ := ctx.htmlToMD(bodyHTML, ctx.baseURL)
		bodyMD = strings.TrimSpace(md)
	}

	sections := []string{"# " + escapeDeclMarkdownBrackets(pTitle)}
	var meta []string
	if sub != "" {
		meta = append(meta, escapeDeclMarkdownBrackets(sub))
	}
	if author != "" {
		meta = append(meta, "u/"+escapeDeclMarkdownBrackets(author))
	}
	if score != "" {
		meta = append(meta, escapeDeclMarkdownBrackets(score)+" upvotes")
	}
	if len(meta) > 0 {
		sections = append(sections, "*"+strings.ReplaceAll(strings.Join(meta, " · "), "*", `\*`)+"*")
	}
	if bodyMD != "" {
		sections = append(sections, bodyMD)
	}

	var comments []string
	for _, cm := range doc.Select("shreddit-comment", 25) {
		cAuthor := SanitizeScrapedMeta(stdhtml.UnescapeString(cm.AttrOrEmpty("author")))
		if cAuthor == "" {
			cAuthor = "user"
		}
		cScore := escapeDeclMarkdownBrackets(SanitizeScrapedMeta(stdhtml.UnescapeString(cm.AttrOrEmpty("score"))))
		cDepth, _ := strconv.Atoi(strings.TrimSpace(cm.AttrOrEmpty("depth")))
		if cDepth < 0 {
			cDepth = 0
		}
		if cDepth > 5 {
			cDepth = 5
		}
		cHTML := cm.HTML()
		if cHTML != "" {
			rawCMd, _ := ctx.htmlToMD(cHTML, ctx.baseURL)
			cMd := strings.Join(strings.Fields(strings.TrimSpace(rawCMd)), " ")
			if cMd != "" {
				scorePart := ""
				if cScore != "" {
					scorePart = " (" + cScore + ")"
				}
				comments = append(comments, fmt.Sprintf("%s- **u/%s**%s: %s", strings.Repeat("  ", cDepth), escapeDeclMarkdownBrackets(cAuthor), scorePart, cMd))
			}
		}
	}
	if len(comments) > 0 {
		sections = append(sections, "## Comments\n\n"+strings.Join(comments, "\n"))
	}

	outAuthor := ""
	if author != "" {
		outAuthor = "u/" + author
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pTitle,
		Author:      outAuthor,
		Markdown:    strings.Join(sections, "\n\n"),
	}
}

const round2MaxRecords = 50

const round2MaxHTMLBytes = 2 * 1024 * 1024

func round2Plain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

// round2Text sanitizes a free-text value (string, number, or {name|@value|data}) for Markdown output.
func round2Text(v any, maxLen int) string {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range []string{"name", "@value", "value", "data", "text"} {
			if s := round2Text(t[k], maxLen); s != "" {
				return s
			}
		}
		return ""
	case []any:
		if len(t) > 0 {
			return round2Text(t[0], maxLen)
		}
		return ""
	default:
		return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
	}
}

// round2Cell makes a value safe inside a Markdown table cell.
func round2Cell(s string) string {
	s = escapeUnescapedMarkdownBracketsGo(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "|", `\|`)
	if s == "" {
		return "-"
	}
	return s
}

func round2Inline(s string) string {
	return escapeUnescapedMarkdownBracketsGo(strings.TrimSpace(s))
}

func round2Link(label, href string) string {
	safe := wave2dDevValidHTTPS(href)
	label = strings.TrimSpace(label)
	if safe == "" {
		return round2Cell(label)
	}
	if label == "" {
		label = "link"
	}
	return "[" + strings.ReplaceAll(round2Inline(label), "|", `\|`) + "](" + PercentEncodeUnsafeRecordURLChars(safe) + ")"
}

// round2Abs resolves href against base and returns it only when it is a safe public https URL.
func round2Abs(base *url.URL, href string) string {
	href = strings.TrimSpace(decodeBasicEntitiesSchemaGo(href))
	if href == "" || strings.HasPrefix(strings.ToLower(href), "javascript:") || strings.HasPrefix(href, "#") {
		return ""
	}
	ref, err := url.Parse(href)
	if err != nil {
		return ""
	}
	abs := base.ResolveReference(ref)
	if abs.Scheme == "http" && strings.EqualFold(abs.Hostname(), base.Hostname()) {
		abs.Scheme = "https"
	}
	return wave2dDevValidHTTPS(abs.String())
}

func round2Bullet(sb *strings.Builder, label, value string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	sb.WriteString("- **" + label + "**: " + value + "\n")
}

func round2StringList(v any, limit int) []string {
	var out []string
	add := func(s string) {
		if s != "" && len(out) < limit {
			out = append(out, s)
		}
	}
	switch t := v.(type) {
	case []any:
		for _, el := range t {
			add(round2Text(el, 200))
		}
	case string:
		for _, part := range strings.Split(t, ",") {
			add(SanitizeSchemaPlainField(part, 200))
		}
	default:
		add(round2Text(v, 200))
	}
	return out
}

func round2Total(n int) *int { return wave2dDevIntPtr(n) }

func round2TableHeader(sb *strings.Builder, cols []string) {
	sb.WriteString("| " + strings.Join(cols, " | ") + " |\n|")
	for range cols {
		sb.WriteString(" --- |")
	}
	sb.WriteString("\n")
}

func round2TableRow(sb *strings.Builder, cells []string) {
	for i := range cells {
		if cells[i] == "" {
			cells[i] = "-"
		}
	}
	sb.WriteString("| " + strings.Join(cells, " | ") + " |\n")
}

func round2Countf(format string, args ...any) string { return fmt.Sprintf(format, args...) }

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

func b54Round2HasType(node map[string]any, set map[string]bool) string {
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
		if b54Round2HasType(n, set) != "" {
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

func b54Round2Address(v any) string {
	switch t := v.(type) {
	case []any:
		var parts []string
		for _, el := range t {
			if s := b54Round2Address(el); s != "" && len(parts) < 5 {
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

var b54Round2JobTypes = map[string]bool{"jobposting": true}

func b54Round2Salary(v any) string {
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

func b54Round2RunJobBoards(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	ld := round2CollectLD(rawHTML, true)
	jobs := ld.ofType(b54Round2JobTypes)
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
				if s := b54Round2Address(pm["address"]); s != "" && len(locs) < 10 {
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
		set("salary", b54Round2Salary(j["baseSalary"]))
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

const b54Wave2UpgradedMaxHTMLBytes = 2 * 1024 * 1024

const wave2UpgradedMaxRecords = 25

var wave2UpgradedNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectErrorAspx:    true,
		ExtraURLSubstrings: []string{"productnotfoundview"},
	},
	Title: waveNegativeTitleOpts{
		ExtraNotFoundWordTokens: []string{"uh-oh", "forbidden"},
		ExtraGenericTitles: []string{
			"search", "product details", "item details",
			"target", "costco", "sam's club", "sams club",
			"opentable", "resy", "resy | right this way", "toast",
			"brokercheck", "pacer", "pacer case locator", "espn", "ncaa",
		},
	},
	GateChallengePlatform: true,
	HardBodyMarkers:       []string{"window.kpsdk", "kp_uidz", "_incapsula_resource", "incapsula incident"},
	ExtraRichBodyMarkers:  []string{"<main"},
	SPAShellMaxBytes:      8192,
}

func wave2UpgradedFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2UpgradedStringVal(v any) string {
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

func wave2UpgradedHasType(obj map[string]any, wanted ...string) bool {
	ts := strings.ToLower(jsonLDTypeStringDeclHTML(obj))
	if ts == "" {
		return false
	}
	for _, part := range strings.Split(ts, ",") {
		p := strings.TrimSpace(part)
		if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
			p = p[idx+1:]
		}
		for _, w := range wanted {
			if p == strings.ToLower(w) {
				return true
			}
		}
	}
	return false
}

func wave2UpgradedExtractNameField(v any) string {
	switch tv := v.(type) {
	case string:
		return waveCommonCleanText(tv)
	case map[string]any:
		return waveCommonCleanText(wave2UpgradedStringVal(tv["name"]))
	case []any:
		var names []string
		for _, el := range tv {
			if n := wave2UpgradedExtractNameField(el); n != "" {
				names = append(names, n)
			}
		}
		return strings.Join(names, ", ")
	default:
		return ""
	}
}

func b54Wave2UpgradedExtractBalancedJSONAfterNeedle(src, needle string, maxScan int) map[string]any {
	idx := strings.Index(src, needle)
	if idx < 0 {
		return nil
	}
	after := idx + len(needle)
	openRel := strings.IndexByte(src[after:], '{')
	if openRel < 0 {
		return nil
	}
	openIdx := after + openRel
	depth := 0
	inStr := false
	esc := false
	endCap := openIdx + maxScan
	if endCap > len(src) {
		endCap = len(src)
	}
	for i := openIdx; i < endCap; i++ {
		ch := src[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				parsed, ok := decodeJSONWithNumbers([]byte(src[openIdx : i+1]))
				if !ok {
					return nil
				}
				obj, _ := parsed.(map[string]any)
				return obj
			}
		}
	}
	return nil
}

func wave2UpgradedFragToMD(frag, baseURL string) string {
	if strings.TrimSpace(frag) == "" {
		return ""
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

func wave2UpgradedIntPtr(n int) *int {
	v := n
	return &v
}

func wave2UpgradedBoolPtr(b bool) *bool {
	v := b
	return &v
}

func b54Wave2UpgradedExtractNcaaEspnHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := waveCommonExtractH1(rawHTML)
	if waveCommonIsNegativeTitle(h1, &wave2UpgradedNegShellOpts.Title) {
		return nil
	}

	// 1. ESPN scoreboard hydration (`window['__espnfitt__']`)
	if strings.Contains(rawHTML, "__espnfitt__") {
		fitt := b54Wave2UpgradedExtractBalancedJSONAfterNeedle(rawHTML, "__espnfitt__", 512*1024)
		if fitt != nil {
			if evts, ok := getByDotPath(fitt, "page.content.scoreboard.evts").([]any); ok && len(evts) > 0 {
				title := wave2UpgradedFirstNonEmpty(h1, waveCommonCleanText(extractTitleLinearQuick(truncateUTF8SafeFullDocGo(rawHTML, 32768))), "ESPN Scoreboard")
				var records []map[string]any
				var md strings.Builder
				md.WriteString("# ")
				md.WriteString(title)
				md.WriteString("\n\n| Matchup | Score | Status | Date |\n|---|---|---|---|\n")
				total := len(evts)
				for _, rawEvt := range evts {
					if len(records) >= wave2UpgradedMaxRecords {
						break
					}
					evt, okM := rawEvt.(map[string]any)
					if !okM {
						continue
					}
					shortName := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(evt["shortName"]), wave2UpgradedStringVal(evt["name"]))
					dateStr := wave2UpgradedStringVal(evt["date"])
					statusStr := ""
					if st, okS := evt["status"].(map[string]any); okS {
						statusStr = wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(st["detail"]), wave2UpgradedStringVal(st["description"]), wave2UpgradedStringVal(st["desc"]))
					}
					var scores []string
					if comps, okC := evt["competitors"].([]any); okC {
						for _, rc := range comps {
							if cm, okCM := rc.(map[string]any); okCM {
								abbr := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(cm["abbrev"]), wave2UpgradedStringVal(cm["displayName"]), wave2UpgradedStringVal(cm["shortDisplayName"]))
								sc := wave2UpgradedStringVal(cm["score"])
								if abbr != "" && sc != "" {
									scores = append(scores, abbr+" "+sc)
								} else if abbr != "" {
									scores = append(scores, abbr)
								}
							}
						}
					}
					scoreCol := strings.Join(scores, " - ")
					if shortName == "" && scoreCol == "" {
						continue
					}
					md.WriteString(fmt.Sprintf("| %s | %s | %s | %s |\n",
						strings.ReplaceAll(shortName, "|", "/"),
						strings.ReplaceAll(scoreCol, "|", "/"),
						strings.ReplaceAll(statusStr, "|", "/"),
						strings.ReplaceAll(dateStr, "|", "/")))
					rec := map[string]any{
						"matchup": shortName,
						"score":   scoreCol,
						"status":  statusStr,
						"date":    dateStr,
					}
					if id := wave2UpgradedStringVal(evt["id"]); id != "" {
						rec["id"] = id
					}
					records = append(records, rec)
				}
				if len(records) > 0 {
					trunc := total > len(records)
					return &DeclarativePostFetchResult{
						ExtractorID: extractorID,
						Title:       title,
						Markdown:    strings.TrimSpace(md.String()),
						Records:     records,
						Total:       wave2UpgradedIntPtr(total),
						Returned:    wave2UpgradedIntPtr(len(records)),
						Truncated:   wave2UpgradedBoolPtr(trunc),
					}
				}
			}
		}
	}

	// 2. JSON-LD (`NewsArticle` / `Article` / `SportsEvent` / `WebPage`) + `turner_metadata` + article DOM
	var articleObj, eventObj, webPageObj map[string]any
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 30) {
		if articleObj == nil && wave2UpgradedHasType(obj, "NewsArticle", "Article", "ReportageNewsArticle", "BlogPosting") {
			articleObj = obj
		} else if eventObj == nil && wave2UpgradedHasType(obj, "SportsEvent", "Event") {
			eventObj = obj
		} else if webPageObj == nil && wave2UpgradedHasType(obj, "WebPage") {
			webPageObj = obj
		}
	}

	var turnerMeta map[string]any
	if strings.Contains(rawHTML, "turner_metadata") {
		turnerMeta = b54Wave2UpgradedExtractBalancedJSONAfterNeedle(rawHTML, "turner_metadata", 32*1024)
	}

	var title, desc, author, pubTime, publisher string
	if articleObj != nil {
		title = waveCommonCleanText(wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(articleObj["headline"]), wave2UpgradedStringVal(articleObj["name"])))
		desc = waveCommonCleanText(wave2UpgradedStringVal(articleObj["description"]))
		author = wave2UpgradedExtractNameField(articleObj["author"])
		pubTime = wave2UpgradedStringVal(articleObj["datePublished"])
		publisher = wave2UpgradedExtractNameField(articleObj["publisher"])
	} else if eventObj != nil {
		title = waveCommonCleanText(wave2UpgradedStringVal(eventObj["name"]))
		desc = waveCommonCleanText(wave2UpgradedStringVal(eventObj["description"]))
		pubTime = wave2UpgradedStringVal(eventObj["startDate"])
	} else if webPageObj != nil {
		title = waveCommonCleanText(wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(webPageObj["name"]), wave2UpgradedStringVal(webPageObj["headline"])))
		desc = waveCommonCleanText(wave2UpgradedStringVal(webPageObj["description"]))
	}

	if turnerMeta != nil {
		title = wave2UpgradedFirstNonEmpty(title, waveCommonCleanText(wave2UpgradedStringVal(turnerMeta["title"])))
		if pubTime == "" {
			pubTime = wave2UpgradedStringVal(turnerMeta["publishDate"])
		}
	}

	bodyMD := ""
	if frag, ok := findElementInnerLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
		cls, okC := getAttrValueLinearDeclHTML(attrStr, "class")
		return okC && strings.Contains(cls, "article-body")
	}, 0); ok {
		bodyMD = wave2UpgradedFragToMD(frag, baseURL)
	}
	if bodyMD == "" {
		if frag, ok := findElementInnerLinearDeclHTML(rawHTML, "article", nil, 0); ok {
			bodyMD = wave2UpgradedFragToMD(frag, baseURL)
		}
	}
	if bodyMD == "" {
		if frag, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
			bodyMD = wave2UpgradedFragToMD(frag, baseURL)
		}
	}

	title = wave2UpgradedFirstNonEmpty(title, h1, waveCommonExtractMetaBounded(rawHTML, "og:title"))
	desc = wave2UpgradedFirstNonEmpty(desc, waveCommonExtractMetaBounded(rawHTML, "description"), waveCommonExtractMetaBounded(rawHTML, "og:description"))
	if title == "" || waveCommonIsNegativeTitle(title, &wave2UpgradedNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2UpgradedNegShellOpts.Title) {
		return nil
	}
	if articleObj == nil && eventObj == nil && len(bodyMD) < 40 && len(desc) < 20 {
		return nil
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n")
	if publisher != "" {
		md.WriteString("- **Publisher**: ")
		md.WriteString(publisher)
		md.WriteByte('\n')
	}
	if author != "" {
		md.WriteString("- **Author**: ")
		md.WriteString(author)
		md.WriteByte('\n')
	}
	if pubTime != "" {
		md.WriteString("- **Published**: ")
		md.WriteString(pubTime)
		md.WriteByte('\n')
	}
	if desc != "" {
		md.WriteString("\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: pubTime,
		Markdown:      strings.TrimSpace(md.String()),
		Records: []map[string]any{{
			"title":         title,
			"publisher":     publisher,
			"author":        author,
			"publishedTime": pubTime,
			"url":           baseURL,
		}},
	}
}

func wave2aPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func formatMarkdownTable(headers []string, rows [][]string) string {
	if len(headers) == 0 || len(rows) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("| ")
	for i, h := range headers {
		if i > 0 {
			sb.WriteString(" | ")
		}
		sb.WriteString(strings.ReplaceAll(h, "|", "\\|"))
	}
	sb.WriteString(" |\n|")
	for range headers {
		sb.WriteString(" --- |")
	}
	for _, r := range rows {
		sb.WriteString("\n| ")
		for i := range headers {
			if i > 0 {
				sb.WriteString(" | ")
			}
			cell := "-"
			if i < len(r) && strings.TrimSpace(r[i]) != "" {
				cell = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(r[i]), "\n", " "), "|", "\\|")
			}
			sb.WriteString(cell)
		}
		sb.WriteString(" |")
	}
	return sb.String()
}

// b54SanitizeJSUndefinedOutsideStrings converts JS `:undefined` property values to `:null`
// outside string literals so Canny's `window.__data = {...}` parses as strict JSON.
func b54SanitizeJSUndefinedOutsideStrings(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	inStr := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			sb.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			sb.WriteByte(c)
			continue
		}
		if c == ':' {
			sb.WriteByte(':')
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
				j++
			}
			if strings.HasPrefix(s[j:], "undefined") {
				after := j + len("undefined")
				if after == len(s) || strings.ContainsRune(",}]\r\n \t", rune(s[after])) {
					sb.WriteString("null")
					i = after - 1
					continue
				}
			}
			continue
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

func b54RunChangelogRoadmapHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	probe := ctx.rawHTML
	if len(probe) > 150_000 {
		probe = probe[:150_000]
	}

	// 1. Beamer: NEVER emit empty `.feature.mockup` skeletons!
	if strings.Contains(probe, "Powered by Beamer") || strings.Contains(probe, "getbeamer.com") ||
		strings.Contains(probe, "feature mockup") ||
		(indexFoldASCIIExtract(probe, "data-description-id") >= 0 && reWave2bBeamerIDAttr.MatchString(probe)) {
		if ctx.getCommunityNeg() {
			return nil
		}
		if formatted, ok := formatChangelogBeamerHTML([]byte(ctx.rawHTML), ctx.baseURL, ctx.htmlToMD); ok && formatted != nil {
			return &DeclarativePostFetchResult{
				ExtractorID: extractorID,
				Title:       formatted.Title,
				Markdown:    formatted.Markdown,
				Links:       formatted.Links,
				Records:     formatted.Records,
				Total:       formatted.Total,
				Returned:    formatted.Returned,
				Truncated:   formatted.Truncated,
				NextCursor:  formatted.NextCursor,
			}
		}
		return nil
	}

	// 2. Canny (`window.__data = {...}` with `:undefined` tolerance)
	if strings.Contains(probe, "window.__data") && (strings.Contains(probe, "changelogEntries") || strings.Contains(probe, "canny.io") || strings.Contains(probe, "roadmapPosts")) {
		if ctx.getCommunityNeg() {
			return nil
		}
		if res := b54RunCannyHTML(ctx, extractorID); res != nil {
			return res
		}
	}

	// 3. Productboard Portal (`window.pbData = {...}`)
	if strings.Contains(probe, "window.pbData") || strings.Contains(probe, "portalCards") {
		if ctx.getCommunityNeg() {
			return nil
		}
		if res := b54RunProductboardHTML(ctx, extractorID); res != nil {
			return res
		}
	}

	// 4. Headway (`schema.org/BlogPosting` + `.changelogItem`)
	if strings.Contains(probe, "changelogItem") && (strings.Contains(probe, "BlogPosting") || strings.Contains(probe, "headwayapp")) {
		if ctx.getCommunityNeg() {
			return nil
		}
		if res := b54RunHeadwayHTML(ctx, extractorID); res != nil {
			return res
		}
	}

	// 5. LaunchNotes (`Built with LaunchNotes` / `.release.announcement`)
	if strings.Contains(probe, "Built with LaunchNotes") || strings.Contains(probe, "release announcement") || strings.Contains(probe, "launchnotes") {
		if ctx.getCommunityNeg() {
			return nil
		}
		if res := b54RunLaunchNotesHTML(ctx, extractorID); res != nil {
			return res
		}
	}

	return nil
}

func b54RunCannyHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	idx := strings.Index(ctx.rawHTML, "window.__data")
	if idx < 0 {
		return nil
	}
	tail := ctx.rawHTML[idx:]
	braceRel := strings.IndexByte(tail, '{')
	if braceRel < 0 || braceRel > 64 {
		return nil
	}
	rawObj, _, ok := ExtractBalancedJSONAt(tail, braceRel, 512*1024)
	if !ok {
		return nil
	}
	cleanJSON := b54SanitizeJSUndefinedOutsideStrings(rawObj)
	parsed, okP := decodeJSONWithNumbers([]byte(cleanJSON))
	if !okP {
		return nil
	}
	rootObj, okMap := parsed.(map[string]any)
	if !okMap {
		return nil
	}

	var recs []map[string]any
	var blocks []string
	total := 0

	if clMap, okCL := rootObj["changelogEntries"].(map[string]any); okCL {
		for _, v := range clMap {
			em, okE := v.(map[string]any)
			if !okE {
				continue
			}
			if nf, okNF := em["notFound"].(bool); okNF && nf {
				return nil
			}
			eTitle := SanitizeSchemaPlainField(jsonScalarToString(em["title"]), 240)
			if eTitle == "" {
				continue
			}
			total++
			if len(recs) >= wave2bStatusCMSMaxRecords {
				continue
			}
			pub := normalizeCommunityDate(jsonScalarToString(em["created"]))
			details := SanitizeSchemaPlainField(jsonScalarToString(em["details"]), 600)
			rec := map[string]any{"title": eTitle}
			if eid := wave2aPlain(em["_id"], 64); eid != "" {
				rec["id"] = eid
			}
			if pub != "" {
				rec["publishedAt"] = pub
			}
			if details != "" {
				rec["excerpt"] = SanitizeSchemaPlainField(details, 300)
			}
			recs = append(recs, rec)
			sec := "## " + escapeMarkdownBracketsOnlyGo(eTitle)
			if pub != "" {
				sec += "\n\n- **Published**: " + pub
			}
			if details != "" {
				sec += "\n\n" + details
			}
			blocks = append(blocks, sec)
		}
	}

	if len(recs) == 0 {
		for _, arrKey := range []string{"roadmapPosts", "posts"} {
			if arr, okA := rootObj[arrKey].([]any); okA {
				for _, item := range arr {
					pm, okPM := item.(map[string]any)
					if !okPM {
						continue
					}
					pTitle := SanitizeSchemaPlainField(jsonScalarToString(pm["title"]), 240)
					if pTitle == "" {
						continue
					}
					total++
					if len(recs) >= wave2bStatusCMSMaxRecords {
						continue
					}
					rec := map[string]any{"title": pTitle}
					if stat := wave2aPlain(pm["status"], 64); stat != "" {
						rec["status"] = stat
					}
					recs = append(recs, rec)
					blocks = append(blocks, "- **"+escapeMarkdownBracketsOnlyGo(pTitle)+"**")
				}
			}
		}
	}

	if len(recs) == 0 {
		return nil
	}

	doc := ParseHTMLDoc(stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML), wave2bStatusCMSMaxHTMLBytes)
	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		extractHelpCenterDocTitle(doc),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 240)
	if title == "" {
		title = "Canny Changelog"
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + strings.Join(blocks, "\n\n"),
		Records:     recs,
		Total:       wave2aIntPtr(total),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(total > len(recs)),
	}
}

func b54RunProductboardHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	idx := strings.Index(ctx.rawHTML, "window.pbData")
	if idx < 0 {
		return nil
	}
	tail := ctx.rawHTML[idx:]
	braceRel := strings.IndexByte(tail, '{')
	if braceRel < 0 || braceRel > 64 {
		return nil
	}
	rawObj, _, ok := ExtractBalancedJSONAt(tail, braceRel, 512*1024)
	if !ok {
		return nil
	}
	parsed, okP := decodeJSONWithNumbers([]byte(rawObj))
	if !okP {
		return nil
	}
	rootObj, okM := parsed.(map[string]any)
	if !okM {
		return nil
	}

	tabNames := make(map[string]string)
	if tabs, okT := rootObj["portalTabs"].([]any); okT {
		for _, rt := range tabs {
			if tm, okTM := rt.(map[string]any); okTM {
				tid := wave2aPlain(tm["id"], 64)
				tname := SanitizeSchemaPlainField(jsonScalarToString(tm["name"]), 120)
				if tid != "" && tname != "" {
					tabNames[tid] = tname
				}
			}
		}
	}

	cards, okC := rootObj["portalCards"].([]any)
	if !okC || len(cards) == 0 {
		return nil
	}

	var recs []map[string]any
	var rows [][]string
	total := 0
	for _, rc := range cards {
		cm, okCM := rc.(map[string]any)
		if !okCM {
			continue
		}
		cname := SanitizeSchemaPlainField(jsonScalarToString(cm["name"]), 220)
		if cname == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		tabName := tabNames[wave2aPlain(cm["portalTabId"], 64)]
		descMD, _ := wave2aHTMLToMD(jsonScalarToString(cm["description"]), ctx.baseURL, ctx.htmlToMD)
		rec := map[string]any{"title": cname}
		if cid := wave2aPlain(cm["id"], 64); cid != "" {
			rec["id"] = cid
		}
		if tabName != "" {
			rec["tab"] = tabName
		}
		if descMD != "" {
			rec["excerpt"] = SanitizeSchemaPlainField(descMD, 240)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{escapeMarkdownBracketsOnlyGo(cname), firstNonEmptyWave2a(escapeMarkdownBracketsOnlyGo(tabName), "-"), firstNonEmptyWave2a(SanitizeSchemaPlainField(descMD, 160), "-")})
	}
	if len(recs) == 0 {
		return nil
	}

	portalTitle := ""
	if portals, okP := rootObj["portals"].([]any); okP && len(portals) > 0 {
		if p0, okP0 := portals[0].(map[string]any); okP0 {
			portalTitle = SanitizeSchemaPlainField(jsonScalarToString(p0["name"]), 200)
		}
	}
	doc := ParseHTMLDoc(stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML), wave2bStatusCMSMaxHTMLBytes)
	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		portalTitle,
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 240)
	if title == "" {
		title = "Productboard Portal"
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + formatMarkdownTable([]string{"Feature", "Tab", "Description"}, rows),
		Records:     recs,
		Total:       wave2aIntPtr(total),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(total > len(recs)),
	}
}

func b54RunHeadwayHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML), wave2bStatusCMSMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	items := doc.Select(".changelogItem", 40)
	if len(items) == 0 {
		return nil
	}

	var recs []map[string]any
	var blocks []string
	var links []string
	seenLinks := make(map[string]bool)
	total := 0

	for _, it := range items {
		iTitle := SanitizeSchemaPlainField(firstNonEmptyWave2a(
			it.Text(`[itemprop="headline"]`),
			it.Text("h2.title"),
			it.Text("h2"),
		), 240)
		if iTitle == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		cat := SanitizeSchemaPlainField(it.Text("h3.category"), 64)
		pub := normalizeCommunityDate(firstNonEmptyWave2a(it.AttrOf("time", "datetime"), it.Text("time")))
		bodyEl := it.First(`[itemprop="articleBody"]`)
		if bodyEl == nil {
			bodyEl = it.First(".content")
		}
		var bodyMD string
		if bodyEl != nil {
			bHTML := serializeHTMLNodeExcluding(bodyEl, map[string]bool{"script": true, "style": true}, nil)
			var bLinks []string
			bodyMD, bLinks = wave2aHTMLToMD(bHTML, ctx.baseURL, ctx.htmlToMD)
			for _, lk := range bLinks {
				appendCommunityLink(&links, seenLinks, lk, ctx.baseURL)
			}
		}
		rec := map[string]any{"title": iTitle}
		if cat != "" {
			rec["category"] = cat
		}
		if pub != "" {
			rec["publishedAt"] = pub
		}
		if bodyMD != "" {
			rec["excerpt"] = SanitizeSchemaPlainField(bodyMD, 300)
		}
		recs = append(recs, rec)

		sec := "## " + escapeMarkdownBracketsOnlyGo(iTitle)
		if cat != "" || pub != "" {
			sec += "\n\n" + strings.TrimSpace(strings.Join([]string{cat, pub}, " · "))
		}
		if bodyMD != "" {
			sec += "\n\n" + strings.TrimSpace(bodyMD)
		}
		blocks = append(blocks, sec)
	}
	if len(recs) == 0 {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 240)
	if title == "" {
		title = "Headway Changelog"
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(total),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(total > len(recs)),
	}
}

func b54RunLaunchNotesHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML), wave2bStatusCMSMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	items := doc.Select(".release.announcement", 40)
	if len(items) == 0 {
		return nil
	}

	var recs []map[string]any
	var blocks []string
	var links []string
	seenLinks := make(map[string]bool)
	total := 0

	for _, it := range items {
		iTitle := SanitizeSchemaPlainField(firstNonEmptyWave2a(
			it.Text(".announcement-title-container h2"),
			it.Text("h2"),
		), 240)
		if iTitle == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		pub := normalizeCommunityDate(firstNonEmptyWave2a(
			it.AttrOf(".announcement-date-container time", "datetime"),
			it.AttrOf("time", "datetime"),
			it.Text(".announcement-date-container"),
		))
		excEl := it.First(".announcement-excerpt-container")
		var excMD string
		if excEl != nil {
			eHTML := serializeHTMLNodeExcluding(excEl, map[string]bool{"script": true, "style": true}, nil)
			var eLinks []string
			excMD, eLinks = wave2aHTMLToMD(eHTML, ctx.baseURL, ctx.htmlToMD)
			for _, lk := range eLinks {
				appendCommunityLink(&links, seenLinks, lk, ctx.baseURL)
			}
		}
		rec := map[string]any{"title": iTitle}
		if pub != "" {
			rec["publishedAt"] = pub
		}
		if excMD != "" {
			rec["excerpt"] = SanitizeSchemaPlainField(excMD, 300)
		}
		recs = append(recs, rec)

		sec := "## " + escapeMarkdownBracketsOnlyGo(iTitle)
		if pub != "" {
			sec += "\n\n- **Published**: " + pub
		}
		if excMD != "" {
			sec += "\n\n" + strings.TrimSpace(excMD)
		}
		blocks = append(blocks, sec)
	}
	if len(recs) == 0 {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 240)
	if title == "" {
		title = "LaunchNotes Releases"
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(total),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(total > len(recs)),
	}
}

var wave2dDevTitleOpts = waveNegativeTitleOpts{
	DisallowTrailingErrorSep: true,
	ExtraNotFoundWordTokens:  []string{"forbidden"},
	ExtraGenericTitles: []string{
		"sign in", "log in", "login",
		"deps.dev", "civitai", "replicate", "kaggle", "repology", "docs.rs",
	},
}

var wave2dDevNegShellOpts = waveNegativeShellOpts{
	RequireAngleBracket:   true,
	GateChallengePlatform: true,
	GateTurnstileBodyMaxB: 32768,
	CheckH1Negative:       true,
	SPAShellMaxBytes:      -1,
	URL: waveNegativeURLOpts{
		DisableDefaultURLCheck: true,
	},
	Title: wave2dDevTitleOpts,
	HardBodyMarkers: []string{
		"just a moment...",
		"challenge-platform",
		"we're unable to allow access",
		"you must be logged in",
		"sign in to view",
		"please sign in to continue",
		"geo.captcha-delivery.com",
		"datadome",
		"px-captcha",
	},
	CustomCheck: func(_ string, rawHTML, probeLower, baseURL, title string, _ bool) bool {
		hasTurnstile := strings.Contains(probeLower, "cf-turnstile")
		needSPA := !strings.Contains(probeLower, "application/ld+json") && !strings.Contains(probeLower, "__next_data__") &&
			(strings.Contains(probeLower, `id="root"`) || strings.Contains(probeLower, `id="app"`) || strings.Contains(probeLower, `id="__next"`) || strings.Contains(probeLower, "enable javascript") || waveCommonIsGenericTitle(title, &wave2dDevTitleOpts))
		isErrPath := false
		if u, err := url.Parse(baseURL); err == nil {
			p := strings.ToLower(u.Path)
			if p == "/error" || p == "/404" || p == "/not-found" || p == "/login" || p == "/signin" {
				isErrPath = true
			}
		}
		if !hasTurnstile && !needSPA && !isErrPath {
			return false
		}
		probe := rawHTML
		if len(probe) > 64*1024 {
			probe = probe[:64*1024]
		}
		doc := ParseHTMLDoc(probe, 64*1024)
		bodyText := strings.TrimSpace(doc.Text("body"))
		if hasTurnstile && (len(rawHTML) < 32*1024 || len(bodyText) < 400) {
			return true
		}
		if needSPA {
			if len(bodyText) < 80 && (strings.Contains(probeLower, `id="root"`) || strings.Contains(probeLower, `id="app"`) || strings.Contains(probeLower, `id="__next"`) || strings.Contains(probeLower, "enable javascript")) {
				return true
			}
			if len(bodyText) < 30 && waveCommonIsGenericTitle(title, &wave2dDevTitleOpts) {
				return true
			}
		}
		if isErrPath && len(bodyText) < 400 {
			return true
		}
		return false
	},
}

const b54Wave3DevMaxHTMLBytes = 2 * 1024 * 1024

var b54Wave3DevRxVersion = newLazyRegexp(`^[vV]?\d+(?:\.\d+){0,3}(?:[-+_][0-9A-Za-z._-]+)?$`)

var b54Wave3DevRxPkgIdent = newLazyRegexp(`^(?:@[a-zA-Z0-9._-]+/)?[a-zA-Z0-9][a-zA-Z0-9._@:/+-]{0,200}$`)

var b54Wave3DevTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"406", "429", "forbidden", "item not available",
		"extension not found", "module not found", "plugin not found",
	},
	ExtraGenericTitles: []string{
		"search", "bitbucket", "artifact hub", "chrome web store",
		"visual studio marketplace", "wordpress plugins", "puppet forge",
	},
	ExtraGenericTitlePrefixes: []string{
		"can i use... support tables", "can i use...support tables",
	},
}

var b54Wave3DevNegShellOpts = waveNegativeShellOpts{
	CheckOGURL404:    true,
	SPAShellMaxBytes: -1,
	URL: waveNegativeURLOpts{
		RejectPageNotFound: true,
		RejectError1:       true,
		RejectErrorAspx:    true,
		RejectLoginPaths:   true,
	},
	Title: b54Wave3DevTitleOpts,
	HardBodyMarkers: []string{
		"just a moment...", "error from cloudfront",
		"the request could not be satisfied", "the requested url was rejected",
		"your support id is", "geo.captcha-delivery.com", "captcha-delivery.com",
		"vercel security checkpoint", "failed to verify your browser",
		"scheduled maintenance", "down for maintenance", "temporarily unavailable",
		"packagenotfounderror", "whoops, we couldn't find that page",
		"no project found", "you are not authorized to access bug",
		"invalid bug id", "issue does not exist", "you can't view this issue",
		`id="login-form"`, "log in to jira",
		"the extension could not be found", "this item is no longer available",
		"item not available", "plugin not found", "module not found",
	},
	CustomCheck: func(mode, rawHTML, probeLower, _ string, title string, _ bool) bool {
		rawLower := probeLower
		if len(rawHTML) > len(probeLower) {
			rawLower = asciiLowerExtractString(rawHTML)
		}
		hasRealBodyMarkers := hasJSONLDScriptToken(rawLower) ||
			strings.Contains(rawLower, "<h1") ||
			strings.Contains(rawLower, "<article") ||
			strings.Contains(rawLower, "<table") ||
			strings.Contains(rawLower, "__next_data__")
		if mode != "artifact_hub_html" {
			if (strings.Contains(rawLower, "<app-root></app-root>") || strings.Contains(rawLower, "<gr-app")) && !hasRealBodyMarkers {
				return true
			}
			if wave3HasEmptyRootDivShell(rawHTML, probeLower, true) && !hasRealBodyMarkers {
				return true
			}
		} else if wave3HasEmptyRootDivShell(rawHTML, probeLower, true) && (strings.TrimSpace(title) == "" || waveCommonIsGenericTitle(title, &b54Wave3DevTitleOpts)) {
			return true
		}
		return false
	},
}

var wave3DevJSONErrorOpts = waveJSONErrorOpts{
	CheckDevCode100:      true,
	CheckTypeError:       true,
	CheckStatusFailWords: true,
	CheckMessageMaxKeys:  4,
	CustomCheck: func(obj map[string]any) bool {
		if obj["error"] != nil {
			if f, ok := jsonValueToFloat(obj["code"]); ok && f >= 100 {
				return true
			}
		}
		return false
	},
}

func b54Wave3DevFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3DevMaxRecords {
		if res.Total == nil {
			res.Total = wave3DevIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3DevMaxRecords]
		res.Returned = wave3DevIntPtr(len(res.Records))
		res.Truncated = wave3DevBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3DevNormalizeISODate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 48)
	if s == "" {
		return ""
	}
	if ymd, ok := waveCommonMatchISODatePrefix(s, false); ok {
		return ymd
	}
	return ""
}

func b54Wave3DevValidVersion(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if b54Wave3DevRxVersion.MatchString(s) {
		return s
	}
	return ""
}

func wave3DevValidPkgIdent(raw string) string {
	s := SanitizeSchemaPlainField(raw, 200)
	if s == "" {
		return ""
	}
	if b54Wave3DevRxPkgIdent.MatchString(s) {
		return s
	}
	return ""
}

func b54Wave3DevFormatPuppetForgeJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave3DevJSONErrorOpts) {
		return nil, false
	}
	name := wave3DevValidPkgIdent(wave3DevStringVal(obj["name"]))
	slug := wave3DevValidPkgIdent(wave3DevStringVal(obj["slug"]))
	if name == "" && slug == "" {
		return nil, false
	}
	var owner string
	if om := wave3DevNestedMap(obj, "owner"); om != nil {
		owner = wave3DevPlain(om["username"], 120)
	}
	title := wave3DevFirstNonEmpty(slug, name)
	if owner != "" && name != "" && !strings.Contains(title, "-") && !strings.Contains(title, "/") {
		title = owner + "-" + name
	}
	downloads := wave3DevPlain(obj["downloads"], 32)
	score := wave3DevPlain(obj["feedback_score"], 24)
	endorsement := wave3DevPlain(obj["endorsement"], 64)
	updated := wave3DevNormalizeISODate(wave3DevStringVal(obj["updated_at"]))

	var ver, summary, lic, srcURL string
	if cr := wave3DevNestedMap(obj, "current_release"); cr != nil {
		ver = b54Wave3DevValidVersion(wave3DevStringVal(cr["version"]))
		if updated == "" {
			updated = wave3DevNormalizeISODate(wave3DevStringVal(cr["created_at"]))
		}
		if mm := wave3DevNestedMap(cr, "metadata"); mm != nil {
			summary = wave3DevPlain(mm["summary"], 1200)
			lic = wave3DevPlain(mm["license"], 64)
			srcURL = SanitizeSchemaHTTPSURL(wave3DevStringVal(mm["source"]), origURL)
		}
	}

	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, wave3DevStringVal(obj["homepage_url"]), origURL)
	wave3DevAddLink(&links, seen, srcURL, origURL)

	var bullets []string
	bullets = append(bullets, "- **Module**: `"+title+"`")
	if owner != "" {
		bullets = append(bullets, "- **Owner**: "+owner)
	}
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if endorsement != "" {
		bullets = append(bullets, "- **Endorsement**: "+endorsement)
	}
	if sup, okS := obj["supported"].(bool); okS {
		bullets = append(bullets, fmt.Sprintf("- **Supported**: %t", sup))
	}
	if downloads != "" {
		bullets = append(bullets, "- **Downloads**: "+downloads)
	}
	if score != "" {
		bullets = append(bullets, "- **Feedback Score**: "+score)
	}
	if lic != "" {
		bullets = append(bullets, "- **License**: "+lic)
	}
	if updated != "" {
		bullets = append(bullets, "- **Updated**: "+updated)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if summary != "" {
		blocks = append(blocks, "## Summary\n\n"+summary)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(summary, 260),
		Author:        owner,
		PublishedTime: updated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{{
			"slug":      title,
			"version":   ver,
			"downloads": downloads,
			"license":   lic,
		}},
	}, true
}

func b54Wave3DevStreamPuppetForgeModuleFromNextData(nextDataJSON string) map[string]any {
	trimmed := strings.TrimSpace(nextDataJSON)
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()

	readObjUntilKey := func(targetKey string) bool {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if delim, ok := tok.(json.Delim); !ok || delim != '{' {
			return false
		}
		for dec.More() {
			kt, kErr := dec.Token()
			if kErr != nil {
				return false
			}
			k, okK := kt.(string)
			if !okK {
				return false
			}
			if k == targetKey {
				return true
			}
			if wave3DevSkipJSONValue(dec) != nil {
				return false
			}
		}
		return false
	}

	if !readObjUntilKey("props") || !readObjUntilKey("pageProps") || !readObjUntilKey("module") {
		return nil
	}
	tok, err := dec.Token()
	if err != nil {
		return nil
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil
	}

	mod := make(map[string]any, 12)
	for dec.More() {
		kt, kErr := dec.Token()
		if kErr != nil {
			break
		}
		k, okK := kt.(string)
		if !okK {
			break
		}
		switch k {
		case "name", "slug", "downloads", "feedback_score", "endorsement", "supported", "updated_at", "homepage_url":
			var v any
			if dec.Decode(&v) != nil {
				return mod
			}
			mod[k] = v
		case "owner":
			var om map[string]any
			if dec.Decode(&om) != nil {
				return mod
			}
			if om != nil {
				mod["owner"] = om
			}
		case "current_release":
			crTok, crErr := dec.Token()
			if crErr != nil {
				return mod
			}
			if d, okD := crTok.(json.Delim); !okD || d != '{' {
				break
			}
			cr := make(map[string]any, 4)
			for dec.More() {
				ckt, ckErr := dec.Token()
				if ckErr != nil {
					break
				}
				ck, okCK := ckt.(string)
				if !okCK {
					break
				}
				switch ck {
				case "version", "created_at":
					var v any
					if dec.Decode(&v) != nil {
						mod["current_release"] = cr
						return mod
					}
					cr[ck] = v
				case "metadata":
					var mm map[string]any
					if dec.Decode(&mm) != nil {
						mod["current_release"] = cr
						return mod
					}
					if mm != nil {
						cr["metadata"] = mm
					}
				default:
					if wave3DevSkipJSONValue(dec) != nil {
						mod["current_release"] = cr
						return mod
					}
				}
			}
			_, _ = dec.Token()
			mod["current_release"] = cr
		default:
			if wave3DevSkipJSONValue(dec) != nil {
				return mod
			}
		}
	}
	if len(mod) == 0 {
		return nil
	}
	return mod
}

func b54Wave3DevExtractPuppetForgeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if ndRaw := b54WaveCommonExtractNextDataJSON(rawHTML); ndRaw != "" {
		if mod := b54Wave3DevStreamPuppetForgeModuleFromNextData(ndRaw); mod != nil {
			if doc, ok := b54Wave3DevFormatPuppetForgeJSON(mod, baseURL); ok && doc != nil {
				md := doc.Markdown
				if len(md) > 24_576 {
					md = truncateUTF8SafeFullDocGo(md, 24_576) + "\n"
				}
				return &DeclarativePostFetchResult{
					ExtractorID:   extractorID,
					Title:         doc.Title,
					Description:   doc.Description,
					Author:        doc.Author,
					PublishedTime: doc.PublishedTime,
					Markdown:      md,
					Links:         doc.Links,
					Records:       doc.Records,
				}
			}
		}
	}
	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > 262_144 {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, 262_144)
	}
	doc := ParseHTMLDoc(slimHTML, 262_144)
	if doc == nil {
		return nil
	}
	title := waveCommonExtractDocTitle(doc, headProbe, &b54Wave3DevTitleOpts, true, false)
	desc := waveCommonExtractMetaDesc(headProbe)
	if title == "" || desc == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + desc,
	}
}

const b54Wave3GTINMaxHTMLBytes = 2 * 1024 * 1024

const wave3GTINMaxRecords = 25

const b54Wave3GTINMaxLinks = 25

var b54Wave3GTINTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{"forbidden", "upc not found", "product not found", "chemical not found"},
	ExtraGenericTitles: []string{
		"search", "login", "log in", "signin", "sign in",
		"gs1us", "gs1 us", "icecat", "upcitemdb",
		"barcodelookup", "barcode lookup", "energystar", "energy star",
		"prop65", "prop 65",
	},
}

var b54Wave3GTINNegShellOpts = waveNegativeShellOpts{
	GateChallengePlatform: true,
	GateTurnstileBodyMaxB: 1, // challenge-platform in HardBodyMarkers, cf-turnstile not blocked
	SPAShellMaxBytes:      -1,
	URL: waveNegativeURLOpts{
		RejectPageNotFound: true,
		RejectError1:       true,
		RejectErrorAspx:    true,
		RejectLoginPaths:   true,
	},
	Title: b54Wave3GTINTitleOpts,
	HardBodyMarkers: []string{
		"/_incapsula_resource", "incapsula incident id",
		"cf-mitigated", "challenge-platform", "/_fs-ch-", "/__meb_verify",
		"barcode lookup security verification", "security check | fcc id",
		"enable javascript and cookies to continue", "__next_error__",
	},
	CustomCheck: func(_, rawHTML, probeLower, _, _ string, _ bool) bool {
		if strings.Contains(probeLower, `name="robots"`) && strings.Contains(probeLower, "noindex") && strings.Contains(probeLower, "nofollow") {
			if wave3GTINVisibleBodyTextLen(rawHTML) < 40 {
				return true
			}
		}
		if strings.Contains(probeLower, "scheduled maintenance") ||
			strings.Contains(probeLower, "down for maintenance") ||
			strings.Contains(probeLower, "this site is undergoing maintenance") ||
			strings.Contains(probeLower, "temporarily unavailable") {
			if wave3GTINVisibleBodyTextLen(rawHTML) < 500 {
				return true
			}
		}
		hasHydration := strings.Contains(probeLower, "application/ld+json") || strings.Contains(probeLower, "__next_data__")
		if !hasHydration {
			isEmptyRoot := strings.Contains(probeLower, `<div id="root"></div>`) ||
				strings.Contains(probeLower, `<div id="__next"></div>`) ||
				strings.Contains(probeLower, `<div id="app"></div>`) ||
				strings.Contains(probeLower, `<app-root></app-root>`)
			if isEmptyRoot && wave3GTINVisibleBodyTextLen(rawHTML) < 80 {
				return true
			}
		}
		return false
	},
}

var b54Wave3GTINRxCASNumber = newLazyRegexp(`\b(\d{2,7}-\d{2}-\d)\b`)

func wave3GTINVisibleBodyTextLen(rawHTML string) int {
	lower := asciiLowerExtractString(rawHTML)
	bodySrc := rawHTML
	if bIdx := strings.Index(lower, "<body"); bIdx >= 0 {
		if gt := strings.IndexByte(rawHTML[bIdx:], '>'); gt >= 0 {
			bodySrc = rawHTML[bIdx+gt+1:]
		}
	}
	stripped := stripScriptsStylesNoscriptDeclHTML(bodySrc)
	return len(waveCommonCleanText(stripped))
}

func wave3GTINFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func b54Wave3GTINFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil {
		return nil
	}
	res.Title = SanitizeSchemaPlainField(res.Title, 240)
	res.Description = SanitizeSchemaPlainField(res.Description, 600)
	res.Author = SanitizeSchemaPlainField(res.Author, 160)
	res.PublishedTime = SanitizeSchemaPlainField(res.PublishedTime, 64)
	if len(res.Records) > wave3GTINMaxRecords {
		res.Records = res.Records[:wave3GTINMaxRecords]
	}
	if len(res.Links) > b54Wave3GTINMaxLinks {
		res.Links = res.Links[:b54Wave3GTINMaxLinks]
	}
	return sanitizePostFetchResultDeclHTML(res)
}

func b54Wave3GTINExtractProp65WarningsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, b54Wave3GTINMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &b54Wave3GTINTitleOpts, true, false)
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)

	var tableHeaders []string
	var tableRows [][]string
	var dlRows [][]string
	var paras []string

	if doc != nil {
		dl := doc.DLMap("dl")
		dlKeys := make([]string, 0, len(dl))
		for k := range dl {
			dlKeys = append(dlKeys, k)
		}
		sort.Strings(dlKeys)
		for _, k := range dlKeys {
			dlRows = append(dlRows, []string{SanitizeSchemaPlainField(k, 80), SanitizeSchemaPlainField(dl[k], 200)})
			if len(dlRows) >= 15 {
				break
			}
		}
		rawTable := doc.TableRows("table")
		for idx, r := range rawTable {
			if idx == 0 && len(r) >= 2 {
				for _, h := range r {
					tableHeaders = append(tableHeaders, wave3GTINFirstNonEmpty(SanitizeSchemaPlainField(h, 60), "Column"))
				}
				continue
			}
			if len(r) >= 2 {
				var cleanRow []string
				for _, c := range r {
					cleanRow = append(cleanRow, wave3GTINFirstNonEmpty(SanitizeSchemaPlainField(c, 160), "-"))
				}
				tableRows = append(tableRows, cleanRow)
				if len(tableRows) >= wave3GTINMaxRecords {
					break
				}
			}
		}
		for _, pNode := range doc.Select("main p, article p, .field--name-body p", 10) {
			pt := SanitizeSchemaPlainField(strings.TrimSpace(waveCommonCollapseSpace(pNode.Text())), 600)
			if len(pt) >= 24 {
				paras = append(paras, pt)
			}
		}
	}

	if len(tableRows) == 0 && len(dlRows) == 0 && len(paras) == 0 {
		return nil
	}

	fullText := strings.Join(paras, " ")
	cas := ""
	if m := b54Wave3GTINRxCASNumber.FindStringSubmatch(fullText + " " + title); len(m) >= 2 {
		cas = m[1]
	}
	if cas == "" {
		for _, dr := range dlRows {
			if strings.Contains(strings.ToLower(dr[0]), "cas") {
				if m := b54Wave3GTINRxCASNumber.FindStringSubmatch(dr[1]); len(m) >= 2 {
					cas = m[1]
					break
				}
			}
		}
	}

	var records []map[string]any
	if len(tableRows) > 0 && len(tableHeaders) >= 2 {
		for _, row := range tableRows {
			rec := map[string]any{}
			for ci, val := range row {
				if ci >= len(tableHeaders) {
					break
				}
				hk := strings.ToLower(tableHeaders[ci])
				switch {
				case strings.Contains(hk, "chemical"):
					rec["chemical"] = val
				case strings.Contains(hk, "cas"):
					rec["casNumber"] = val
				case strings.Contains(hk, "toxicity") || strings.Contains(hk, "endpoint"):
					rec["toxicity"] = val
				case strings.Contains(hk, "date"):
					rec["dateListed"] = val
				case strings.Contains(hk, "mechanism"):
					rec["listingMechanism"] = val
				}
			}
			if len(rec) > 0 {
				records = append(records, rec)
			}
		}
	} else {
		rec := map[string]any{"title": title}
		if cas != "" {
			rec["casNumber"] = cas
		}
		for _, dr := range dlRows {
			lk := strings.ToLower(dr[0])
			if strings.Contains(lk, "toxicity") {
				rec["toxicity"] = dr[1]
			} else if strings.Contains(lk, "date") {
				rec["dateListed"] = dr[1]
			}
		}
		records = append(records, rec)
	}

	var bullets []string
	if cas != "" {
		bullets = append(bullets, "- **CAS Number**: `"+cas+"`")
	}
	for _, dr := range dlRows {
		bullets = append(bullets, fmt.Sprintf("- **%s**: %s", escapeDeclMarkdownBrackets(dr[0]), escapeDeclMarkdownBrackets(dr[1])))
		if len(bullets) >= 8 {
			break
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(tableRows) > 0 && len(tableHeaders) >= 2 {
		escapedHeaders := make([]string, len(tableHeaders))
		for i, h := range tableHeaders {
			escapedHeaders[i] = escapeDeclMarkdownBrackets(h)
		}
		// Pad or trim rows to match header count
		normRows := make([][]string, 0, len(tableRows))
		for _, r := range tableRows {
			nr := make([]string, len(tableHeaders))
			for i := 0; i < len(tableHeaders); i++ {
				if i < len(r) {
					nr[i] = escapeDeclMarkdownBrackets(r[i])
				} else {
					nr[i] = "-"
				}
			}
			normRows = append(normRows, nr)
		}
		blocks = append(blocks, "## Proposition 65 Chemical Data\n\n"+formatDeclarativeGFMTable(escapedHeaders, normRows))
	}
	if len(paras) > 0 {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclPlainTextPreservingNewlines(strings.Join(paras, "\n\n")))
	} else if desc != "" {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclMarkdownBlock(desc))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3GTINFirstNonEmpty(desc, sliceRunesMax(fullText, 260)),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     records,
	}
}

const wave3MediaMaxHTMLBytes = 2 * 1024 * 1024

const wave3MediaMaxRecords = 25

var b54Wave3MediaRxBRTag = newLazyRegexp(`(?i)<br\s*/?>`)

var b54Wave3MediaRxBlockEndTag = newLazyRegexp(`(?i)</(?:p|div|li|h[1-6]|tr)>`)

var b54Wave3MediaRxMultiNewline = newLazyRegexp(`\n{3,}`)

var b54Wave3MediaRxAZLyricsComment = newLazyRegexp(`(?is)(?:<div\b[^>]*>\s*<!--\s*Usage\s+of\s+azlyrics\.com\s+content[^>]*-->(.*?)</div>|<!--\s*Usage\s+of\s+azlyrics\.com\s+content[^>]*-->\s*<div\b[^>]*>(.*?)</div>)`)

var b54Wave3MediaRxPreloadedDirect = newLazyRegexp(`(?is)window\.__PRELOADED_STATE__\s*=\s*(\{.*?\})\s*;?\s*</script>`)

var b54Wave3MediaRxPreloadedParse = newLazyRegexp(`(?is)window\.__PRELOADED_STATE__\s*=\s*JSON\.parse\(\s*('(?:\\.|[^'\\])*'|"(?:\\.|[^"\\])*")\s*\)`)

var b54Wave3MediaRxGeniusTitleDash = newLazyRegexp(`(?i)\s+lyrics\s*(?:\|\s*genius(?:\s+lyrics)?.*)?$`)

var b54Wave3MediaRxAZTitleClean = newLazyRegexp(`(?i)\s+lyrics\s*(?:\|\s*azlyrics\.com.*)?$`)

var wave3MediaTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"forbidden", "blocked", "release not found", "item currently unavailable",
	},
	ExtraGenericTitles: []string{
		"welcome to steam", "search", "login", "log in", "signin", "sign in",
		"the movie database (tmdb)", "imdb datasets", "tvmaze", "musicbrainz",
		"discogs", "podcast index", "spotify", "setlist.fm", "last.fm", "igdb",
		"bandcamp", "genius", "azlyrics", "musixmatch", "songmeanings",
	},
}

var wave3MediaNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound:  true,
		RejectError1:        true,
		RejectLoginPaths:    true,
		ExtraPathSubstrings: []string{"/agecheck"},
	},
	Title:                 wave3MediaTitleOpts,
	GateChallengePlatform: true,
	CheckOGURL404:         true,
	SPAShellMaxBytes:      0,
	UseRootDivRegex:       true,
	IncludeMainContentDiv: true,
	ExtraSPAShellMarkers:  []string{`<div id="main"></div>`, `<div id="application"></div>`},
	ExtraRichBodyMarkers: []string{
		"__preloaded_state__", "data-lyrics-container", "azlyrics.com content",
		"editlyricsbody", "mxm-lyrics", "data-tralbum", "setlistheadline", "apphubappname",
	},
	HardBodyMarkers: []string{
		"cf-mitigated", "just a moment...", "checking your browser", "verifying your browser",
		"/__meb_verify", "/_fs-ch-", "fastly client challenge", "error from cloudfront",
		"the request could not be satisfied", "the requested url was rejected",
		"geo.captcha-delivery.com", "captcha-delivery.com", "vercel security checkpoint",
		"scheduled maintenance", "down for maintenance", "temporarily unavailable",
		"site maintenance", "whitelabel error page", "oops! we can't find the page",
		"we couldn't find that", "sorry, that something isn't here",
		"<error><code", "<code\x3enosuchkey", "app_agegate",
		"please enter your birth date to continue",
	},
	CustomCheck: func(mode, rawHTML, probeLower, _, title string, _ bool) bool {
		if mode == "genius_lyrics_html" && strings.EqualFold(strings.TrimSpace(title), "Genius") {
			if !strings.Contains(probeLower, "data-lyrics-container") && !strings.Contains(probeLower, "__preloaded_state__") &&
				indexFoldASCIIExtract(rawHTML, "data-lyrics-container") < 0 && indexFoldASCIIExtract(rawHTML, "__preloaded_state__") < 0 {
				return true
			}
		}
		return false
	},
}

func b54Wave3MediaIntPtr(n int) *int { return &n }

func b54Wave3MediaBoolPtr(b bool) *bool { return &b }

func b54Wave3MediaFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3MediaMaxRecords {
		if res.Total == nil {
			res.Total = b54Wave3MediaIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3MediaMaxRecords]
		res.Returned = b54Wave3MediaIntPtr(len(res.Records))
		res.Truncated = b54Wave3MediaBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func b54Wave3MediaHTMLToLines(frag string) string {
	if frag == "" {
		return ""
	}
	s := strings.ReplaceAll(frag, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = b54Wave3MediaRxBRTag.ReplaceAllString(s, "\n")
	s = b54Wave3MediaRxBlockEndTag.ReplaceAllString(s, "\n")
	if strings.IndexByte(s, '<') >= 0 {
		s = waveCommonStripHTMLTags(s, false)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	lines := strings.Split(s, "\n")
	cleaned := make([]string, 0, len(lines))
	prevBlank := false
	for _, ln := range lines {
		ln = strings.TrimSpace(b54WaveCommonCollapseHorizSpace(ln))
		if ln == "" {
			if len(cleaned) > 0 && !prevBlank {
				cleaned = append(cleaned, "")
				prevBlank = true
			}
			continue
		}
		cleaned = append(cleaned, ln)
		prevBlank = false
	}
	for len(cleaned) > 0 && cleaned[len(cleaned)-1] == "" {
		cleaned = cleaned[:len(cleaned)-1]
	}
	out := strings.Join(cleaned, "\n")
	return b54Wave3MediaRxMultiNewline.ReplaceAllString(out, "\n\n")
}

func wave3MediaStringVal(v any) string {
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

func wave3MediaPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(waveCommonCleanText(wave3MediaStringVal(v)), maxLen)
}

func wave3MediaFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3MediaNestedMap(obj map[string]any, keys ...string) map[string]any {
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

func wave3MediaNameField(v any, maxLen int) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(waveCommonCleanText(tv), maxLen)
	case map[string]any:
		return wave3MediaPlain(tv["name"], maxLen)
	case []any:
		var names []string
		for _, el := range tv {
			if n := wave3MediaNameField(el, maxLen); n != "" {
				names = append(names, n)
			}
			if len(names) >= 8 {
				break
			}
		}
		return strings.Join(names, ", ")
	}
	return ""
}

func b54Wave3MediaExtractMusicBrainzHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3MediaTitleOpts, true, false)
	if title == "" {
		return nil
	}
	var bullets []string
	var rows [][]string
	var listings []string
	if doc != nil {
		if sub := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(".releaseheader .subheader, .artistheader .subheader")), 200); sub != "" {
			// The "~" before the entity type is the site's decoration, not part of the value.
			if sub = strings.TrimSpace(strings.TrimPrefix(sub, "~")); sub != "" {
				bullets = append(bullets, "- **Details**: "+escapeDeclMarkdownBrackets(sub))
			}
		}
		listings = b54Wave3MediaMusicBrainzListings(doc)
		for _, tr := range doc.Select("table.tbl tbody tr", wave3MediaMaxRecords) {
			if len(listings) > 0 {
				break // an artist, label or release-group page lists entities; only a release page has tracks
			}
			tds := tr.Select("td", 6)
			if len(tds) >= 2 {
				pos := SanitizeSchemaPlainField(waveCommonCleanText(tds[0].Text()), 16)
				trk := SanitizeSchemaPlainField(waveCommonCleanText(tds[1].Text()), 180)
				if trk != "" {
					dur := "-"
					if len(tds) >= 3 {
						dur = wave3MediaFirstNonEmpty(SanitizeSchemaPlainField(waveCommonCleanText(tds[len(tds)-1].Text()), 24), "-")
					}
					rows = append(rows, []string{wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(pos), "-"), escapeDeclMarkdownBrackets(trk), escapeDeclMarkdownBrackets(dur)})
				}
			}
		}
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	if len(bullets) == 0 && len(rows) == 0 && len(listings) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(desc))
	}
	blocks = append(blocks, listings...)
	if len(rows) > 0 {
		blocks = append(blocks, "## Tracklist\n\n"+formatDeclarativeGFMTable([]string{"#", "Title", "Length"}, rows))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{{"title": title}},
	}
}

// b54Wave3MediaMusicBrainzListings renders the entity tables of a MusicBrainz page (`table.tbl` whose thead names two or
// more columns) with their own columns, one section per table. Tables with a Year column are the artist's discography,
// grouped under the preceding heading (Album, Single, ...). A release's medium table has one thead cell ("CD 1") and is
// not a listing.
func b54Wave3MediaMusicBrainzListings(doc *HTMLDoc) []string {
	var blocks []string
	heading, inDiscography, total := "", false, 0
	for _, n := range doc.Select("h2, h3, table.tbl", 200) {
		if n.Tag() != "table" {
			heading = SanitizeSchemaPlainField(waveCommonCleanText(n.Text()), 120)
			continue
		}
		ths := n.Select("thead th", 12)
		type column struct {
			idx  int
			name string
		}
		var cols []column
		hasYear := false
		for i, th := range ths {
			if name := SanitizeSchemaPlainField(waveCommonCleanText(th.Text()), 60); name != "" { // checkbox columns have no name
				cols = append(cols, column{i, name})
				hasYear = hasYear || strings.EqualFold(name, "Year")
			}
		}
		if len(cols) < 2 || cols[0].name == "#" {
			continue
		}
		var rows [][]string
		for _, tr := range n.Select("tbody tr", wave3MediaMaxRecords) {
			if total >= wave3MediaMaxRecords {
				break
			}
			tds := tr.Select("td", 12)
			if len(tds) != len(ths) {
				continue
			}
			row, filled := make([]string, len(cols)), false
			for i, c := range cols {
				v := SanitizeSchemaPlainField(waveCommonCleanText(tds[c.idx].Text()), 180)
				filled = filled || v != ""
				row[i] = wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(v), "-")
			}
			if filled {
				rows, total = append(rows, row), total+1
			}
		}
		if len(rows) == 0 {
			continue
		}
		names := make([]string, len(cols))
		for i, c := range cols {
			names[i] = escapeDeclMarkdownBrackets(c.name)
		}
		table := formatDeclarativeGFMTable(names, rows)
		switch {
		case !hasYear:
			table = "## " + escapeDeclMarkdownBrackets(wave3MediaFirstNonEmpty(heading, "Listing")) + "\n\n" + table
		case heading != "" && !strings.EqualFold(heading, "Discography"):
			table = "### " + escapeDeclMarkdownBrackets(heading) + "\n\n" + table
		}
		if hasYear && !inDiscography {
			table = "## Discography\n\n" + table
		}
		inDiscography = hasYear
		blocks = append(blocks, table)
	}
	return blocks
}

func b54Wave3MediaExtractGeniusPreloaded(rawHTML string) map[string]any {
	if indexFoldASCIIExtract(rawHTML, "__preloaded_state__") < 0 {
		return nil
	}
	if m := b54Wave3MediaRxPreloadedParse.FindStringSubmatch(rawHTML); len(m) >= 2 {
		quoted := m[1]
		var unescaped string
		if strings.HasPrefix(quoted, `'`) && len(quoted) >= 2 {
			inner := quoted[1 : len(quoted)-1]
			inner = strings.ReplaceAll(inner, `\'`, `'`)
			inner = strings.ReplaceAll(inner, `\"`, `"`)
			inner = strings.ReplaceAll(inner, `\\`, `\`)
			unescaped = inner
		} else if err := json.Unmarshal([]byte(quoted), &unescaped); err != nil {
			unescaped = ""
		}
		unescaped = strings.TrimSpace(unescaped)
		if strings.HasPrefix(unescaped, "{") {
			if parsed, ok := decodeJSONWithNumbers([]byte(unescaped)); ok {
				if obj, okObj := parsed.(map[string]any); okObj {
					return obj
				}
			}
		}
	}
	if m := b54Wave3MediaRxPreloadedDirect.FindStringSubmatch(rawHTML); len(m) >= 2 {
		raw := strings.TrimSpace(m[1])
		if strings.HasPrefix(raw, "{") {
			if parsed, ok := decodeJSONWithNumbers([]byte(raw)); ok {
				if obj, okObj := parsed.(map[string]any); okObj {
					return obj
				}
			}
		}
	}
	return nil
}

func b54Wave3MediaExtractGeniusLyricsHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	var title, artist, album, releaseDate, lyrics string
	var annotations []string

	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	for _, obj := range ldObjs {
		if waveCommonHasJSONLDType(obj, "MusicRecording", "CreativeWork") {
			if t := wave3MediaPlain(obj["name"], 220); t != "" && title == "" {
				title = t
			}
			if a := wave3MediaNameField(obj["byArtist"], 160); a != "" && artist == "" {
				artist = a
			}
			if al := wave3MediaNameField(obj["inAlbum"], 180); al != "" && album == "" {
				album = al
			}
			if dp := wave3MediaPlain(obj["datePublished"], 32); dp != "" && releaseDate == "" {
				releaseDate = dp
			}
			if txt := b54Wave3MediaHTMLToLines(wave3MediaStringVal(obj["text"])); txt != "" && lyrics == "" {
				lyrics = txt
			}
		}
	}

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			doc = ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
		}
		return doc
	}

	// 1. AZLyrics comment-anchored unclassed <div>
	if strings.Contains(urlLower, "azlyrics.com") || (indexFoldASCIIExtract(rawHTML, "azlyrics.com content") >= 0) {
		searchSlice := rawHTML
		if idx := indexFoldASCIIExtract(rawHTML, "azlyrics.com content"); idx >= 0 {
			start := idx - 256
			if start < 0 {
				start = 0
			}
			end := idx + 32*1024
			if end > len(rawHTML) {
				end = len(rawHTML)
			}
			searchSlice = rawHTML[start:end]
		}
		// Both alternatives of the regex contain the literal `azlyrics.com`; without it in the page (only in the URL)
		// the regex cannot match, so it is not run over the whole page.
		if indexFoldASCIIExtract(searchSlice, "azlyrics.com") < 0 {
			searchSlice = ""
		}
		if m := b54Wave3MediaRxAZLyricsComment.FindStringSubmatch(searchSlice); searchSlice != "" && len(m) >= 2 {
			rawLyrics := m[1]
			if rawLyrics == "" && len(m) >= 3 {
				rawLyrics = m[2]
			}
			if l := b54Wave3MediaHTMLToLines(rawLyrics); l != "" {
				lyrics = l
			}
		}
		if d := ensureDoc(); d != nil {
			if h := SanitizeSchemaPlainField(waveCommonCleanText(d.Text(".lyricsh h2, .lyricsh b")), 140); h != "" && artist == "" {
				artist = strings.TrimSuffix(h, " Lyrics")
			}
			if al := SanitizeSchemaPlainField(waveCommonCleanText(d.Text(".songinalbum_title b, .album-panel .album-title")), 160); al != "" && album == "" {
				album = strings.Trim(al, `"`)
			}
			if bTitle := SanitizeSchemaPlainField(waveCommonCleanText(d.Text(".ringtone + b, div.col-xs-12 > b")), 200); bTitle != "" && title == "" {
				title = strings.Trim(bTitle, `"`)
			}
		}
		if title == "" {
			if rawT := waveCommonExtractTitleBounded(rawHTML); rawT != "" {
				cleanT := b54Wave3MediaRxAZTitleClean.ReplaceAllString(rawT, "")
				if parts := strings.SplitN(cleanT, " - ", 2); len(parts) == 2 {
					if artist == "" {
						artist = SanitizeSchemaPlainField(parts[0], 140)
					}
					title = SanitizeSchemaPlainField(parts[1], 200)
				} else {
					title = SanitizeSchemaPlainField(cleanT, 200)
				}
			}
		}
	}

	// 2. Genius (`[data-lyrics-container="true"]` + `__PRELOADED_STATE__`)
	if strings.Contains(urlLower, "genius.com") || (indexFoldASCIIExtract(rawHTML, "data-lyrics-container") >= 0) || (indexFoldASCIIExtract(rawHTML, "__preloaded_state__") >= 0) {
		if d := ensureDoc(); d != nil {
			containers := d.Select(`[data-lyrics-container="true"]`, 16)
			if len(containers) > 0 {
				var parts []string
				for _, c := range containers {
					inner := c.HTML()
					if inner == "" {
						inner = c.Text()
					}
					if ln := b54Wave3MediaHTMLToLines(inner); ln != "" {
						parts = append(parts, ln)
					}
				}
				if len(parts) > 0 {
					lyrics = strings.Join(parts, "\n\n")
				}
			}
			if title == "" {
				title = SanitizeSchemaPlainField(waveCommonCleanText(d.Text(`[class*="SongHeader"][class*="Title"], h1[class*="SongHeader"], h1`)), 220)
			}
			if artist == "" {
				artist = SanitizeSchemaPlainField(waveCommonCleanText(d.Text(`[class*="HeaderArtistAndTracklist"] a, [class*="SongHeader"] a[href*="/artists/"]`)), 160)
			}
		}
		if pre := b54Wave3MediaExtractGeniusPreloaded(rawHTML); pre != nil {
			if songPage := wave3MediaNestedMap(pre, "songPage"); songPage != nil {
				songID := wave3MediaStringVal(songPage["song"])
				if entities := wave3MediaNestedMap(pre, "entities"); entities != nil {
					if songsMap := wave3MediaNestedMap(entities, "songs"); songsMap != nil {
						if songObj := wave3MediaNestedMap(songsMap, songID); songObj != nil {
							if t := wave3MediaPlain(songObj["title"], 220); t != "" && title == "" {
								title = t
							}
							if a := wave3MediaPlain(songObj["artistNames"], 160); a != "" && artist == "" {
								artist = a
							}
							if a2 := wave3MediaPlain(songObj["artist_names"], 160); a2 != "" && artist == "" {
								artist = a2
							}
							if rd := wave3MediaPlain(songObj["releaseDateForDisplay"], 40); rd != "" && releaseDate == "" {
								releaseDate = rd
							}
							if alb := wave3MediaPlain(wave3MediaNestedMap(songObj, "album")["name"], 180); alb != "" && album == "" {
								album = alb
							}
						}
					}
					if refsMap := wave3MediaNestedMap(entities, "referents"); refsMap != nil {
						for _, rawRef := range refsMap {
							if len(annotations) >= 10 {
								break
							}
							if rm, okRM := rawRef.(map[string]any); okRM {
								frag := wave3MediaPlain(rm["fragment"], 120)
								var annText string
								if annArr, okA := rm["annotations"].([]any); okA && len(annArr) > 0 {
									if am, okAM := annArr[0].(map[string]any); okAM {
										if bm := wave3MediaNestedMap(am, "body"); bm != nil {
											annText = wave3MediaFirstNonEmpty(wave3MediaPlain(bm["plain"], 320), wave3MediaPlain(bm["html"], 320))
										} else {
											annText = wave3MediaPlain(am["body"], 320)
										}
									}
								}
								if annText == "" {
									annText = wave3MediaPlain(rm["annotationText"], 320)
								}
								if annText != "" {
									annotations = append(annotations, fmt.Sprintf("%s: %s", wave3MediaFirstNonEmpty(frag, "Note"), annText))
								}
							}
						}
					}
				}
			}
			// Direct flat song object fallback inside __PRELOADED_STATE__
			if songObj := wave3MediaNestedMap(pre, "song"); songObj != nil {
				if t := wave3MediaPlain(songObj["title"], 220); t != "" && title == "" {
					title = t
				}
				if a := wave3MediaFirstNonEmpty(wave3MediaPlain(songObj["artist_names"], 160), wave3MediaPlain(wave3MediaNestedMap(songObj, "primary_artist")["name"], 160)); a != "" && artist == "" {
					artist = a
				}
				if alb := wave3MediaPlain(wave3MediaNestedMap(songObj, "album")["name"], 180); alb != "" && album == "" {
					album = alb
				}
				if lyr := b54Wave3MediaHTMLToLines(wave3MediaStringVal(songObj["lyrics"])); lyr != "" && lyrics == "" {
					lyrics = lyr
				}
			}
		}
		if d := ensureDoc(); d != nil && len(annotations) == 0 {
			for _, an := range d.Select(`[class*="Annotation__Container"], [class*="SongDescription__Container"]`, 6) {
				if txt := SanitizeSchemaPlainField(waveCommonCleanText(an.Text()), 360); txt != "" {
					annotations = append(annotations, txt)
				}
			}
		}
	}

	// 3. Musixmatch (`__NEXT_DATA__` / `.mxm-lyrics__content` / `span.lyrics__content__ok`)
	if strings.Contains(urlLower, "musixmatch.com") || (indexFoldASCIIExtract(rawHTML, "mxm-lyrics") >= 0) || (indexFoldASCIIExtract(rawHTML, "lyrics__content__ok") >= 0) {
		if nextObj := waveCommonExtractNextDataObj(rawHTML); nextObj != nil {
			if dataObj := wave3MediaNestedMap(nextObj, "props", "pageProps", "data", "trackInfo", "data"); dataObj != nil {
				if trk := wave3MediaNestedMap(dataObj, "track"); trk != nil {
					if t := wave3MediaPlain(trk["name"], 220); t != "" && title == "" {
						title = t
					}
					if a := wave3MediaPlain(trk["artistName"], 160); a != "" && artist == "" {
						artist = a
					}
					if al := wave3MediaPlain(trk["albumName"], 180); al != "" && album == "" {
						album = al
					}
				}
				if lyr := wave3MediaNestedMap(dataObj, "lyrics"); lyr != nil {
					if body := b54Wave3MediaHTMLToLines(wave3MediaStringVal(lyr["body"])); body != "" && lyrics == "" {
						lyrics = body
					}
				}
			}
		}
		if lyrics == "" {
			if d := ensureDoc(); d != nil {
				var parts []string
				for _, node := range d.Select(".mxm-lyrics__content, span.lyrics__content__ok", 20) {
					inner := node.HTML()
					if inner == "" {
						inner = node.Text()
					}
					if ln := b54Wave3MediaHTMLToLines(inner); ln != "" {
						parts = append(parts, ln)
					}
				}
				if len(parts) > 0 {
					lyrics = strings.Join(parts, "\n")
				}
				if title == "" {
					title = SanitizeSchemaPlainField(waveCommonCleanText(d.Text(".mxm-track-title__track, h1")), 220)
				}
				if artist == "" {
					artist = SanitizeSchemaPlainField(waveCommonCleanText(d.Text(".mxm-track-title__artist")), 160)
				}
			}
		}
	}

	// 4. SongMeanings (`textarea[name="editLyricsBody"]`, `.lyric-box`, `#lyrics-body`, meanings/comments)
	if strings.Contains(urlLower, "songmeanings.com") || (indexFoldASCIIExtract(rawHTML, "editlyricsbody") >= 0) || (indexFoldASCIIExtract(rawHTML, "lyric-box") >= 0) {
		if d := ensureDoc(); d != nil {
			if lyrics == "" {
				if ta := d.First(`textarea[name="editLyricsBody"], #editLyricsBody`); ta != nil {
					if ln := b54Wave3MediaHTMLToLines(ta.HTML()); ln != "" {
						lyrics = ln
					} else if ln := b54Wave3MediaHTMLToLines(ta.Text()); ln != "" {
						lyrics = ln
					}
				}
			}
			if lyrics == "" {
				if box := d.First(`.lyric-box, #lyrics-body`); box != nil {
					inner := box.HTML()
					if inner == "" {
						inner = box.Text()
					}
					if ln := b54Wave3MediaHTMLToLines(inner); ln != "" {
						lyrics = ln
					}
				}
			}
			for _, cm := range d.Select(`.comment-body, .meaning-body, #comments .text`, 8) {
				if txt := SanitizeSchemaPlainField(waveCommonCleanText(cm.Text()), 360); txt != "" {
					annotations = append(annotations, txt)
				}
			}
		}
	}

	if title == "" {
		rawT := waveCommonExtractDocTitle(ensureDoc(), rawHTML, &wave3MediaTitleOpts, true, false)
		rawT = b54Wave3MediaRxGeniusTitleDash.ReplaceAllString(rawT, "")
		title = SanitizeSchemaPlainField(rawT, 220)
	}
	if title == "" || strings.TrimSpace(lyrics) == "" {
		return nil
	}

	docTitle := title
	if artist != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(artist)) {
		docTitle = artist + " - " + title
	}

	var bullets []string
	bullets = append(bullets, "- **Title**: "+escapeDeclMarkdownBrackets(title))
	if artist != "" {
		bullets = append(bullets, "- **Artist**: "+escapeDeclMarkdownBrackets(artist))
	}
	if album != "" {
		bullets = append(bullets, "- **Album**: "+escapeDeclMarkdownBrackets(album))
	}
	if releaseDate != "" {
		bullets = append(bullets, "- **Release Date**: "+escapeDeclMarkdownBrackets(releaseDate))
	}

	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(docTitle),
		strings.Join(bullets, "\n"),
		"## Lyrics\n\n" + escapeDeclPlainTextPreservingNewlines(lyrics),
	}
	if len(annotations) > 0 {
		var annBullets []string
		for _, a := range annotations {
			annBullets = append(annBullets, "- "+escapeDeclMarkdownBrackets(a))
		}
		blocks = append(blocks, "## Annotations & Meanings\n\n"+strings.Join(annBullets, "\n"))
	}

	rec := map[string]any{
		"title":  title,
		"lyrics": sliceRunesMax(lyrics, 4000),
	}
	if artist != "" {
		rec["artist"] = artist
	}
	if album != "" {
		rec["album"] = album
	}
	if releaseDate != "" {
		rec["releaseDate"] = releaseDate
	}
	if len(annotations) > 0 {
		rec["annotations"] = annotations
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         docTitle,
		Author:        artist,
		PublishedTime: releaseDate,
		Description:   sliceRunesMax(strings.ReplaceAll(lyrics, "\n", " "), 240),
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
	}
}

const b54Wave3SchemaMaxHTMLBytes = 2 * 1024 * 1024

const b54Wave3SchemaMaxListItems = 50

var b54Wave3SchemaTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{"406", "forbidden"},
}

var wave3SchemaNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectError1:    true,
		Reject404Dot:    true,
		RejectErrorAspx: true,
	},
	Title:                   b54Wave3SchemaTitleOpts,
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

func wave3SchemaContainsAnyFold(haystack string, needles ...string) bool {
	for _, n := range needles {
		if indexFoldASCIIExtract(haystack, n) >= 0 {
			return true
		}
	}
	return false
}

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

func b54Wave3SchemaHasEntityType(ent map[string]any, targetLower string) bool {
	for _, t := range normalizeSchemaTypesSchemaGo(ent["@type"]) {
		if strings.ToLower(t) == targetLower {
			return true
		}
	}
	return false
}

func wave3SchemaPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(v, maxLen)
}

func b54Wave3SchemaFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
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

func b54Wave3SchemaValidatePrice(raw any) (string, bool) {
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

func b54Wave3SchemaValidateCurrency(raw string) string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if waveCommonIsCurrency3(c, false) {
		return c
	}
	return ""
}

type b54Wave3SchemaOfferInfo struct {
	PriceText string
	Price     string
	Currency  string
	URL       string
	Seller    string
}

func (g *wave3SchemaGraph) extractOffer(raw any, baseURL string) b54Wave3SchemaOfferInfo {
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
		return b54Wave3SchemaOfferInfo{}
	}
	var info b54Wave3SchemaOfferInfo
	priceRaw := firstNonNilSchemaGo(offerMap["price"], offerMap["lowPrice"])
	if p, ok := b54Wave3SchemaValidatePrice(priceRaw); ok {
		info.Price = p
		info.Currency = b54Wave3SchemaValidateCurrency(wave3SchemaPlain(offerMap["priceCurrency"], 10))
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

func b54Wave3SchemaExtractFAQHowTo(g *wave3SchemaGraph, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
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
		if faqEnt == nil && b54Wave3SchemaHasEntityType(ent, "faqpage") {
			faqEnt = ent
		}
		if howToEnt == nil && b54Wave3SchemaHasEntityType(ent, "howto") {
			howToEnt = ent
		}
	}

	if faqEnt != nil {
		if res := b54Wave3SchemaBuildFAQResult(g, faqEnt, rawHTML, baseURL, extractorID); res != nil {
			return res
		}
	}
	if howToEnt != nil {
		if res := b54Wave3SchemaBuildHowToResult(g, howToEnt, baseURL, extractorID); res != nil {
			return res
		}
	}
	return nil
}

func b54Wave3SchemaBuildFAQResult(g *wave3SchemaGraph, faq map[string]any, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	qNodes := g.resolveList(firstNonNilSchemaGo(faq["mainEntity"], faq["hasPart"]))
	if len(qNodes) == 0 {
		for _, ent := range g.entities {
			if b54Wave3SchemaHasEntityType(ent, "question") && (ent["acceptedAnswer"] != nil || ent["suggestedAnswer"] != nil) {
				qNodes = append(qNodes, ent)
			}
		}
	}
	if len(qNodes) == 0 {
		return nil
	}

	var records []map[string]any
	var qaBlocks []string
	for i := 0; i < len(qNodes) && len(records) < b54Wave3SchemaMaxListItems; i++ {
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

	title := b54Wave3SchemaFirstNonEmpty(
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

func b54Wave3SchemaBuildHowToResult(g *wave3SchemaGraph, howto map[string]any, baseURL, extractorID string) *DeclarativePostFetchResult {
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
		if raw == nil || len(stepRecords) >= b54Wave3SchemaMaxListItems {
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
				pushStep(subItems, b54Wave3SchemaFirstNonEmpty(secTitle, sectionName))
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
				stepLines = append(stepLines, fmt.Sprintf("%d. %s", pos, escapeDeclMarkdownBrackets(b54Wave3SchemaFirstNonEmpty(stepText, stepTitle))))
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

const b54Wave3SocialMaxHTMLBytes = 2 * 1024 * 1024

const wave3SocialMaxRecords = 25

var b54Wave3SocialRxPatreonSuffix = newLazyRegexp(`(?i)\s*\|\s*Patreon\s*$`)

var b54Wave3SocialRxJSLink = newLazyRegexp(`(?i)(?:javascript|vbscript|data|file|blob):`)

var b54Wave3SocialTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"forbidden", "blocked", "event not found", "note not found",
		"post not found", "profile not found", "user not found",
		"content isn't available", "content isnt available",
	},
	ExtraGenericTitles: []string{
		"search", "login", "log in", "signin", "sign in", "signup", "sign up",
		"threads", "threads \u2022 log in", "threads | log in", "threads - log in",
		"threads \u2022 login", "threads | login", "threads - login",
		"tumblr", "farcaster", "producthunt", "product hunt", "substack", "patreon", "njump",
	},
}

var b54Wave3SocialNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound:  true,
		RejectError1:        true,
		RejectErrorAspx:     true,
		RejectLoginPaths:    true,
		RejectSigninSignup:  true,
		RejectSignupPath:    true,
		ExtraPathSubstrings: []string{"/__challenge/"},
	},
	Title:                 b54Wave3SocialTitleOpts,
	GateChallengePlatform: true,
	SPAShellMaxBytes:      -1, // handled in CustomCheck with og:title / og:description exemption
	HardBodyMarkers: []string{
		"/__challenge/challenge.js", "hashcash_config", "cf-mitigated",
		"just a moment...", "checking your browser", "sorry, you have been blocked",
		"error from cloudfront", "the request could not be satisfied",
		"the requested url was rejected", "your support id is",
		"geo.captcha-delivery.com", "captcha-delivery.com",
		"vercel security checkpoint", "failed to verify your browser",
		"scheduled maintenance", "down for maintenance", "temporarily unavailable",
		"site maintenance", "sorry, this content isn't available",
		"log in to patreon", "log in to threads", `id="login_form"`, `name="login_form"`,
	},
	CustomCheck: func(_, rawHTML, probeLower, _, title string, _ bool) bool {
		hasRichPayload := indexFoldASCIIExtract(rawHTML, "application/ld+json") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "___initial_state___") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "preloads-json") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "window._preloads") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "__next_data__") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "__next_f") >= 0 ||
			indexFoldASCIIExtract(rawHTML, `itemprop="articlebody"`) >= 0 ||
			indexFoldASCIIExtract(rawHTML, `itemprop='articlebody'`) >= 0
		if !hasRichPayload && (strings.Contains(probeLower, "cf-turnstile") ||
			strings.Contains(probeLower, "challenges.cloudflare.com") ||
			strings.Contains(probeLower, `id="challenge-platform"`) ||
			strings.Contains(probeLower, `id='challenge-platform'`)) {
			return true
		}
		if len(rawHTML) < 32*1024 && !hasRichPayload {
			ogTitle := waveCommonExtractMetaBounded(rawHTML, "og:title")
			ogDesc := waveCommonExtractMetaBounded(rawHTML, "og:description")
			isSpaShell := strings.Contains(probeLower, `<div id="root"></div>`) ||
				strings.Contains(probeLower, `<div id='root'></div>`) ||
				strings.Contains(probeLower, `<div id="app"></div>`) ||
				strings.Contains(probeLower, `<div id='app'></div>`) ||
				strings.Contains(probeLower, `<div id="__next"></div>`) ||
				strings.Contains(probeLower, `<div id="entry"></div>`) ||
				strings.Contains(probeLower, `<div id="mount_0_0"></div>`) ||
				strings.Contains(probeLower, `<div id="splash-screen"></div>`) ||
				strings.Contains(probeLower, `<div id="renderpagecontentwrapper"></div>`) ||
				strings.Contains(probeLower, `<app-root></app-root>`)
			if isSpaShell && ogDesc == "" && (ogTitle == "" || waveCommonIsGenericTitle(ogTitle, &b54Wave3SocialTitleOpts)) {
				return true
			}
			if (waveCommonIsGenericTitle(title, &b54Wave3SocialTitleOpts) || title == "") && ogDesc == "" && ogTitle == "" &&
				!strings.Contains(probeLower, "<article") {
				plainBody := waveCommonCleanText(stripInvisibleAndNUL(rawHTML))
				if len(plainBody) < 80 {
					return true
				}
			}
		}
		return false
	},
}

func wave3SocialPlain(v any, maxLen int) string {
	s := jsonScalarToString(v)
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = stripTagsInlineLinear(s)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	return SanitizeSchemaPlainField(s, maxLen)
}

func wave3SocialSanitizeUntrustedContent(raw string, maxRunes int) string {
	if raw == "" {
		return ""
	}
	s := stripInvisibleAndNUL(raw)
	if strings.IndexByte(s, '<') >= 0 {
		s = stripTagsInlineLinear(s)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	s = b54Wave3SocialRxJSLink.ReplaceAllString(s, "blocked:")
	s = SanitizeScrapedMarkdown(s)
	s = strings.TrimSpace(s)
	if maxRunes > 0 {
		s = sliceRunesMax(s, maxRunes)
	}
	return s
}

func wave3SocialFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3SocialAddLink(links *[]string, seen map[string]bool, raw, baseURL string) {
	u := SanitizeSchemaHTTPSURL(raw, baseURL)
	if u == "" || seen[u] {
		return
	}
	seen[u] = true
	*links = append(*links, u)
}

func wave3SocialTableCell(s string, maxRunes int) string {
	c := wave3SocialSanitizeUntrustedContent(s, maxRunes)
	c = escapeDeclMarkdownBrackets(c)
	c = strings.ReplaceAll(c, "\r", " ")
	c = strings.ReplaceAll(c, "\n", " ")
	c = strings.ReplaceAll(c, "|", "\\|")
	return strings.TrimSpace(waveCommonCollapseSpace(c))
}

func b54Wave3SocialFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil {
		return nil
	}
	if len(res.Records) > wave3SocialMaxRecords {
		res.Records = res.Records[:wave3SocialMaxRecords]
		tr := true
		res.Truncated = &tr
	}
	if len(res.Records) > 0 && res.Returned == nil {
		ret := len(res.Records)
		res.Returned = &ret
	}
	return sanitizePostFetchResultDeclHTML(res)
}

func b54Wave3SocialExtractBalancedJSON(src string, startIdx int) (string, int, bool) {
	if startIdx < 0 || startIdx >= len(src) {
		return "", -1, false
	}
	open := src[startIdx]
	var closeCh byte
	if open == '{' {
		closeCh = '}'
	} else if open == '[' {
		closeCh = ']'
	} else {
		return "", -1, false
	}
	depth := 0
	inStr := false
	escaped := false
	for i := startIdx; i < len(src); i++ {
		c := src[i]
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			continue
		}
		if c == open {
			depth++
		} else if c == closeCh {
			depth--
			if depth == 0 {
				return src[startIdx : i+1], i + 1, true
			}
		}
	}
	return "", -1, false
}

func b54Wave3SocialExtractPatreonRSC(rawHTML string) (creatorName, creationName, patronCount, summary string, posts []map[string]string) {
	if !strings.Contains(rawHTML, "__next_f") {
		return
	}
	const needle = `__next_f.push(`
	pos := 0
	scannedChunks := 0
	var combined strings.Builder
	for pos < len(rawHTML) && scannedChunks < 64 {
		rel := strings.Index(rawHTML[pos:], needle)
		if rel < 0 {
			break
		}
		arrStart := pos + rel + len(needle)
		if arrStart >= len(rawHTML) || rawHTML[arrStart] != '[' {
			pos = arrStart + 1
			continue
		}
		arrJSON, nextPos, ok := b54Wave3SocialExtractBalancedJSON(rawHTML, arrStart)
		if !ok {
			pos = arrStart + 1
			continue
		}
		pos = nextPos
		scannedChunks++
		var pair []any
		if err := json.Unmarshal([]byte(arrJSON), &pair); err == nil && len(pair) >= 2 {
			if chunk, okStr := pair[1].(string); okStr && chunk != "" {
				combined.WriteString(chunk)
				combined.WriteByte('\n')
				if combined.Len() > 512*1024 {
					break
				}
			}
		}
	}
	payload := combined.String()
	if payload == "" {
		return
	}

	extractJSONStrField := func(src, key string) string {
		pat := `"` + key + `":"`
		idx := strings.Index(src, pat)
		if idx < 0 {
			return ""
		}
		valStart := idx + len(pat) - 1
		escaped := false
		for i := valStart + 1; i < len(src) && i-valStart < 2048; i++ {
			c := src[i]
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				var out string
				if err := json.Unmarshal([]byte(src[valStart:i+1]), &out); err == nil {
					return waveCommonCleanText(stripInvisibleAndNUL(out))
				}
				return ""
			}
		}
		return ""
	}
	extractJSONIntField := func(src, key string) string {
		pat := `"` + key + `":`
		idx := strings.Index(src, pat)
		if idx < 0 {
			return ""
		}
		vStart := idx + len(pat)
		end := vStart
		for end < len(src) && end-vStart < 20 && src[end] >= '0' && src[end] <= '9' {
			end++
		}
		if end > vStart {
			return src[vStart:end]
		}
		return ""
	}

	creatorName = wave3SocialFirstNonEmpty(extractJSONStrField(payload, "vanity"), extractJSONStrField(payload, "name"))
	creationName = extractJSONStrField(payload, "creation_name")
	patronCount = wave3SocialFirstNonEmpty(extractJSONIntField(payload, "patron_count"), extractJSONIntField(payload, "paid_member_count"))
	summary = extractJSONStrField(payload, "summary")

	// Extract up to 10 public posts from RSC `"post_type"` / `"title"` blocks if present
	scan := 0
	for len(posts) < 10 && scan < len(payload) {
		rel := strings.Index(payload[scan:], `"published_at":"`)
		if rel < 0 {
			break
		}
		winStart := scan + rel - 400
		if winStart < scan {
			winStart = scan
		}
		winEnd := scan + rel + 500
		if winEnd > len(payload) {
			winEnd = len(payload)
		}
		window := payload[winStart:winEnd]
		pTitle := extractJSONStrField(window, "title")
		pDate := extractJSONStrField(window, "published_at")
		pURL := extractJSONStrField(window, "url")
		if pTitle != "" {
			posts = append(posts, map[string]string{
				"title": pTitle,
				"date":  pDate,
				"url":   pURL,
			})
		}
		scan = scan + rel + 16
	}
	return
}

func b54Wave3SocialExtractPatreonHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	ogTitle := b54Wave3SocialRxPatreonSuffix.ReplaceAllString(SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240), "")
	ogDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:description"), 1600)
	titleTag := b54Wave3SocialRxPatreonSuffix.ReplaceAllString(waveCommonExtractTitleBounded(rawHTML), "")

	var creatorName, creatorDesc, creatorURL, memberCount string
	var links []string
	seenLinks := make(map[string]bool)

	for _, ld := range ldObjs {
		tp := wave3SocialPlain(ld["@type"], 48)
		if tp == "ProfilePage" || tp == "Person" || tp == "Organization" || tp == "Article" || tp == "CreativeWork" {
			target := ld
			if me, ok := ld["mainEntity"].(map[string]any); ok {
				target = me
			}
			creatorName = wave3SocialFirstNonEmpty(creatorName, wave3SocialPlain(target["name"], 200), wave3SocialPlain(ld["headline"], 200))
			creatorDesc = wave3SocialFirstNonEmpty(creatorDesc, wave3SocialPlain(target["description"], 1600), wave3SocialPlain(ld["description"], 1600))
			if u := SanitizeSchemaHTTPSURL(jsonScalarToString(target["url"]), baseURL); u != "" {
				creatorURL = u
				wave3SocialAddLink(&links, seenLinks, u, baseURL)
			}
			if stats, ok := target["interactionStatistic"].([]any); ok {
				for _, rs := range stats {
					if sm, ok := rs.(map[string]any); ok {
						if uc := wave3SocialPlain(sm["userInteractionCount"], 32); uc != "" {
							memberCount = uc
							break
						}
					}
				}
			}
		}
	}

	rscName, rscCreation, rscPatrons, rscSummary, rscPosts := b54Wave3SocialExtractPatreonRSC(rawHTML)
	creatorName = wave3SocialFirstNonEmpty(creatorName, rscName, ogTitle, titleTag)
	if creatorName != "" && (waveCommonIsNegativeTitle(creatorName, &b54Wave3SocialTitleOpts) || waveCommonIsGenericTitle(creatorName, &b54Wave3SocialTitleOpts)) {
		creatorName = ""
	}
	creatorDesc = wave3SocialFirstNonEmpty(creatorDesc, rscSummary, ogDesc)
	memberCount = wave3SocialFirstNonEmpty(memberCount, rscPatrons)

	if creatorName == "" || (creatorDesc == "" && rscCreation == "" && len(rscPosts) == 0) {
		return nil
	}

	var recs []map[string]any
	var postRows [][]string
	for _, p := range rscPosts {
		rec := map[string]any{"title": p["title"]}
		if p["date"] != "" {
			rec["publishedAt"] = p["date"]
		}
		if pu := SanitizeSchemaHTTPSURL(p["url"], baseURL); pu != "" {
			rec["url"] = pu
			wave3SocialAddLink(&links, seenLinks, pu, baseURL)
		}
		recs = append(recs, rec)
		postRows = append(postRows, []string{
			wave3SocialTableCell(p["title"], 120),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(p["date"]), "-"),
		})
	}
	if len(recs) == 0 {
		rec := map[string]any{"creator": creatorName}
		if rscCreation != "" {
			rec["creating"] = rscCreation
		}
		if memberCount != "" {
			rec["members"] = memberCount
		}
		if creatorDesc != "" {
			rec["description"] = sliceRunesMax(creatorDesc, 400)
		}
		if creatorURL != "" {
			rec["url"] = creatorURL
		}
		recs = append(recs, rec)
	}

	var bullets []string
	if rscCreation != "" {
		bullets = append(bullets, "- **Creating**: "+escapeDeclMarkdownBrackets(rscCreation))
	}
	if memberCount != "" {
		bullets = append(bullets, "- **Members / Patrons**: "+escapeDeclMarkdownBrackets(memberCount))
	}
	if creatorURL != "" {
		bullets = append(bullets, "- **URL**: "+escapeDeclMarkdownBrackets(creatorURL))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(creatorName)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if creatorDesc != "" {
		blocks = append(blocks, "## About\n\n"+escapeDeclPlainTextPreservingNewlines(creatorDesc))
	}
	if len(postRows) > 0 {
		blocks = append(blocks, "## Public Posts\n\n"+formatDeclarativeGFMTable([]string{"Post", "Published"}, postRows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       creatorName,
		Description: sliceRunesMax(wave3SocialFirstNonEmpty(creatorDesc, rscCreation), 260),
		Author:      creatorName,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// b54WaveCommonCollapseHorizSpace is the exact O(N) linear equivalent of `[ \t]+.ReplaceAllString(s, " ")`.
func b54WaveCommonCollapseHorizSpace(s string) string {
	if s == "" {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(s))
	inSpace := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' {
			if !inSpace {
				sb.WriteByte(' ')
				inSpace = true
			}
		} else {
			sb.WriteByte(c)
			inSpace = false
		}
	}
	return sb.String()
}

func waveCommonIsCurrency3(s string, allowLower bool) bool {
	if len(s) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			continue
		}
		if allowLower && c >= 'a' && c <= 'z' {
			continue
		}
		return false
	}
	return true
}

func waveCommonExtractMetaDesc(rawHTML string) string {
	if og := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:description"), 600); og != "" {
		return og
	}
	return SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "description"), 600)
}

func waveCommonExtractDocTitle(doc *HTMLDoc, rawHTML string, titleOpts *waveNegativeTitleOpts, checkNeg, fallbackH2 bool) string {
	okTitle := func(s string) bool {
		if s == "" || waveCommonIsGenericTitle(s, titleOpts) {
			return false
		}
		if checkNeg && waveCommonIsNegativeTitle(s, titleOpts) {
			return false
		}
		return true
	}
	if doc != nil {
		if h1 := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 240); okTitle(h1) {
			return h1
		}
	}
	if og := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240); okTitle(og) {
		return og
	}
	if t := SanitizeSchemaPlainField(waveCommonExtractTitleBounded(rawHTML), 240); okTitle(t) {
		return t
	}
	if fallbackH2 && doc != nil {
		if h2 := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h2")), 240); okTitle(h2) {
			return h2
		}
	}
	return ""
}

func b54WaveCommonExtractNextDataJSON(rawHTML string) string {
	if indexFoldASCIIExtract(rawHTML, "__next_data__") < 0 {
		return ""
	}
	pos := 0
	for pos < len(rawHTML) {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "script", func(attrStr string) bool {
			idVal, hasID := getAttrValueLinearDeclHTML(attrStr, "id")
			return hasID && strings.EqualFold(strings.TrimSpace(idVal), "__NEXT_DATA__")
		}, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinearDeclHTML(rawHTML, "script", open.openEnd)
		if !okClose {
			break
		}
		if closeStart > open.openEnd {
			return strings.TrimSpace(rawHTML[open.openEnd:closeStart])
		}
		pos = closeEnd
	}
	return ""
}

func waveCommonExtractNextDataObj(rawHTML string) map[string]any {
	raw := b54WaveCommonExtractNextDataJSON(rawHTML)
	if raw == "" || len(raw) > 2*1024*1024 || raw[0] != '{' {
		return nil
	}
	parsed, ok := decodeJSONWithNumbers([]byte(raw))
	if !ok {
		return nil
	}
	obj, _ := parsed.(map[string]any)
	return obj
}

func waveCommonHasJSONLDType(obj map[string]any, wanted ...string) bool {
	for _, w := range wanted {
		if jsonLDHasType(obj, w) {
			return true
		}
	}
	return false
}

var (
	wave3GTINJSONErrorOpts = waveJSONErrorOpts{
		CheckMessageMaxKeys:    4,
		ExtraMessageSubstrings: []string{"access denied"},
	}
	wave3GTINFinalizeOpts = waveFinalizeOpts{
		PlainFieldsOnly: true,
		MaxRecords:      wave3GTINMaxRecords,
		MaxLinks:        b54Wave3GTINMaxLinks,
	}
)

var wave3MediaFinalizeOpts = waveFinalizeOpts{MaxRecords: wave3MediaMaxRecords}

var wave3SocialFinalizeOpts = waveFinalizeOpts{
	MaxRecords:  wave3SocialMaxRecords,
	SocialStyle: true,
}
