package extract

import (
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// runDomRouteDeclHTML reads a page with a `mode: dom` route: it evaluates the route's variables from JSON-LD, embedded
// JSON, meta tags and CSS selectors, and renders them as Markdown. It returns nil when the page lacks what the route
// requires or holds nothing but a title.
func runDomRouteDeclHTML(
	route DeclarativeHTMLRouteSpec,
	ctx *htmlExtractContextDeclHTML,
	params map[string]string,
	extractorID string,
) *DeclarativePostFetchResult {
	p := &domRoutePage{
		route:     route,
		ctx:       ctx,
		params:    params,
		doc:       ParseHTMLDoc(ctx.rawHTML, 0),
		resolved:  make(map[string]string, len(route.Vars)),
		visiting:  make(map[string]bool),
		bodyLinks: make(map[string][]string),
	}
	if len(route.JSONLdTypes) > 0 {
		p.jsonLD = firstJSONLDOfType(ctx.rawHTML, route.JSONLdTypes)
	}
	if route.EmbeddedBalancedKey != "" {
		p.embedded = extractBalancedJSONAfterKeyLinearDeclHTML(ctx.rawHTML, route.EmbeddedBalancedKey)
	}
	for _, name := range route.RequireVars {
		if strings.TrimSpace(p.lookup(name)) == "" {
			return nil
		}
	}
	for _, name := range sortedMapKeys(route.Vars) {
		p.lookup(name)
	}

	title := titleFromTemplates(route.TitleTemplate, route.TitleWhenVar, route.TitleFallbackTemplate, p.lookup)
	md := p.markdown(title)
	if md == "" {
		return nil
	}
	result := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
		Links:       p.links(),
	}
	if route.DescriptionVar != "" {
		result.Description = p.lookup(route.DescriptionVar)
	}
	if route.AuthorVar != "" {
		result.Author = p.lookup(route.AuthorVar)
	}
	if route.PublishedTimeVar != "" {
		result.PublishedTime = p.lookup(route.PublishedTimeVar)
	}
	return result
}

// domRoutePage is one page read by a `mode: dom` route.
type domRoutePage struct {
	route  DeclarativeHTMLRouteSpec
	ctx    *htmlExtractContextDeclHTML
	params map[string]string
	doc    *HTMLDoc

	// jsonLD is the page's first JSON-LD object of a wanted type, and embedded the JSON object after the route's key.
	jsonLD, embedded map[string]any

	// withoutScripts is the page source for regexes, made on first use.
	withoutScripts *string

	resolved  map[string]string   // values of the variables evaluated so far
	visiting  map[string]bool     // variables being evaluated, so that a cycle ends
	bodyLinks map[string][]string // links in the HTML a variable was converted from
}

func firstJSONLDOfType(rawHTML string, types []string) map[string]any {
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 100) {
		objType := strings.ToLower(jsonLDTypeStringDeclHTML(obj))
		for _, want := range types {
			if strings.Contains(objType, strings.ToLower(want)) {
				return obj
			}
		}
	}
	return nil
}

// lookup returns the value of a variable, or of a URL parameter when the route has no such variable.
func (p *domRoutePage) lookup(name string) string {
	if v, done := p.resolved[name]; done {
		return v
	}
	spec, isVar := p.route.Vars[name]
	if !isVar {
		return p.params[name]
	}
	if p.visiting[name] {
		return ""
	}
	p.visiting[name] = true
	v := p.evalVar(name, spec)
	delete(p.visiting, name)
	p.resolved[name] = v
	return v
}

func (p *domRoutePage) evalVar(name string, spec DeclarativeHTMLVarSpec) string {
	val := ""
	if spec.Template == "" {
		val = p.readVar(name, spec)
	} else if templateVarsPresent(spec.WhenVars, spec.WhenAnyVars, p.lookup) {
		val = expandTemplate(spec.Template, p.lookup)
	}
	if val == "" && spec.FallbackVar != "" {
		val = p.lookup(spec.FallbackVar)
	}
	if val == "" && spec.FallbackTemplate != "" {
		val = expandTemplate(spec.FallbackTemplate, p.lookup)
	}
	if val == "" {
		val = spec.Default
	}

	val = trimAffixFoldAndSpace(val, spec.StripPrefix, spec.StripSuffix)
	if spec.ReplaceAll != nil && val != "" {
		val = strings.ReplaceAll(val, spec.ReplaceAll.From, spec.ReplaceAll.To)
	}
	switch spec.Format {
	case "strip_tags":
		val = stripTagsInlineLinear(val)
	case "strip_leading_h1":
		val = stripLeadingMarkdownH1(val)
	case "free_or_currency":
		val = p.formatPrice(val, spec.CurrencyVar)
	}
	if spec.Trim == nil || *spec.Trim {
		val = strings.TrimSpace(val)
	}
	val = stripInvisibleAndNUL(val)
	if len(val) < spec.MinLen {
		return ""
	}
	if spec.SliceMax > 0 && val != "" {
		val = sliceRunesMax(val, spec.SliceMax)
	}
	return val
}

// trimAffixFoldAndSpace removes a prefix and a suffix in any letter case, with the space next to each.
func trimAffixFoldAndSpace(s, prefix, suffix string) string {
	if prefix != "" && len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		s = strings.TrimSpace(s[len(prefix):])
	}
	if suffix != "" && len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix) {
		s = strings.TrimSpace(s[:len(s)-len(suffix)])
	}
	return s
}

func (p *domRoutePage) formatPrice(amount, currencyVar string) string {
	if amount == "" {
		return ""
	}
	currency := ""
	if currencyVar != "" {
		currency = p.lookup(currencyVar)
	}
	if currency == "" {
		currency = "USD"
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(amount), 64); err == nil && f == 0 {
		return "Free"
	}
	return currency + " " + amount
}

// readVar returns the first value that the variable's sources give, in a fixed order from structured data to text.
func (p *domRoutePage) readVar(name string, spec DeclarativeHTMLVarSpec) string {
	if v := firstJSONText(p.embedded, spec.EmbeddedPaths, spec); v != "" {
		return v
	}
	if len(spec.CSSHTMLToMd) == 0 {
		if v := firstJSONText(p.jsonLD, spec.JSONLdPaths, spec); v != "" {
			return v
		}
	}
	if spec.AllMetaKey != "" {
		limit := spec.Limit
		if limit <= 0 {
			limit = 20
		}
		if v := joinFirst(extractAllMetaContentsDeclHTML(p.ctx.rawHTML, spec.AllMetaKey), limit, spec.Join); v != "" {
			return v
		}
	}
	if v := p.metaText(spec); v != "" {
		return v
	}
	for _, selector := range spec.CSSText {
		if v := p.doc.Text(selector); v != "" {
			return v
		}
	}
	if spec.CSSAttr != nil {
		if v := strings.TrimSpace(p.doc.AttrOf(spec.CSSAttr.Selector, spec.CSSAttr.Attr)); v != "" {
			return v
		}
	}
	if v := p.allText(spec); v != "" {
		return v
	}
	if v := p.markdownFragment(name, spec); v != "" {
		return v
	}
	return p.regexMatch(spec)
}

func firstJSONText(obj map[string]any, paths []string, spec DeclarativeHTMLVarSpec) string {
	if obj == nil {
		return ""
	}
	for _, path := range paths {
		if v := strings.TrimSpace(formatDomRawDeclHTML(getByDotPath(obj, path), spec)); v != "" {
			return v
		}
	}
	return ""
}

// joinFirst joins at most limit values with sep, or with ", " when sep is empty.
func joinFirst(values []string, limit int, sep string) string {
	if len(values) > limit {
		values = values[:limit]
	}
	if sep == "" {
		sep = ", "
	}
	return strings.Join(values, sep)
}

func (p *domRoutePage) metaText(spec DeclarativeHTMLVarSpec) string {
	for _, key := range spec.MetaKeys {
		v := extractMetaContentDeclHTML(p.ctx.rawHTML, key)
		if v != "" && spec.StripRegexSuffix != "" {
			if re := getCachedLinearRegexDeclHTML(spec.StripRegexSuffix); re != nil {
				if loc := re.FindStringIndex(v); loc != nil {
					v = strings.TrimSpace(v[:loc[0]])
				}
			}
		}
		if v != "" {
			return v
		}
	}
	return ""
}

// allText joins the text of every element that a selector matches.
func (p *domRoutePage) allText(spec DeclarativeHTMLVarSpec) string {
	all := spec.CSSAllText
	if all == nil {
		return ""
	}
	maxNodes := all.Limit
	if maxNodes <= 0 {
		maxNodes = 50
	}
	dedupe := all.Dedupe == nil || *all.Dedupe
	seen := make(map[string]bool)
	var texts []string
	for _, node := range p.doc.Select(all.Selector, maxNodes) {
		text := node.Text()
		if text == "" || (dedupe && seen[text]) {
			continue
		}
		seen[text] = true
		texts = append(texts, text)
	}
	limit := len(texts)
	if spec.Limit > 0 {
		limit = spec.Limit
	}
	return joinFirst(texts, limit, all.Join)
}

// markdownFragment converts the first element with content to Markdown and remembers its links. Pages that load the
// body later often carry its HTML in JSON-LD, so that is tried next.
func (p *domRoutePage) markdownFragment(name string, spec DeclarativeHTMLVarSpec) string {
	if len(spec.CSSHTMLToMd) == 0 {
		return ""
	}
	convert := func(fragment string) string {
		if strings.TrimSpace(fragment) == "" {
			return ""
		}
		md, links := p.ctx.htmlToMD(fragment, p.ctx.baseURL)
		md = strings.TrimSpace(md)
		if md != "" {
			p.bodyLinks[name] = links
		}
		return md
	}
	for _, selector := range spec.CSSHTMLToMd {
		if md := convert(p.doc.HTML(selector)); md != "" {
			return md
		}
	}
	if p.jsonLD == nil {
		return ""
	}
	for _, path := range spec.JSONLdPaths {
		fragment, _ := getByDotPath(p.jsonLD, path).(string)
		if md := convert(fragment); md != "" {
			return md
		}
	}
	return ""
}

func (p *domRoutePage) regexMatch(spec DeclarativeHTMLVarSpec) string {
	rule := spec.RegexExtract
	if rule == nil {
		return ""
	}
	re := getCachedLinearRegexDeclHTML(rule.Pattern)
	if re == nil {
		return ""
	}
	group := rule.Group
	if group <= 0 {
		group = 1
	}
	match := re.FindStringSubmatch(p.regexInput(rule.Source))
	if group >= len(match) {
		return ""
	}
	switch rule.Transform {
	case "upper":
		return strings.ToUpper(match[group])
	case "lower":
		return strings.ToLower(match[group])
	}
	return match[group]
}

func (p *domRoutePage) regexInput(source string) string {
	if source == "doc_text_and_img_alts" {
		images := p.doc.Select("img[alt]", 80)
		alts := make([]string, 0, len(images))
		for _, img := range images {
			alts = append(alts, img.AttrOrEmpty("alt"))
		}
		return p.doc.Text() + " " + strings.Join(alts, " ")
	}
	const maxRegexInput = 200_000
	if p.withoutScripts == nil {
		clean := stripScriptsAndStylesDeclHTML(p.ctx.rawHTML)
		clean = clean[:min(len(clean), maxRegexInput)]
		p.withoutScripts = &clean
	}
	return *p.withoutScripts
}

// markdown renders the page, or returns "" when there is nothing to show apart from the title.
func (p *domRoutePage) markdown(title string) string {
	route := &p.route
	expand := func(tmpl string) string { return expandDomBulletTemplate(tmpl, p.lookup) }
	bullets := renderLabelled(route.Bullets, "- ", p.lookup, expand)
	if len(route.RequireBulletsOrVars) > 0 && len(bullets) == 0 && !p.anyVarSet(route.RequireBulletsOrVars) {
		return ""
	}
	body := ""
	if route.BodyVar != "" {
		body = strings.TrimSpace(p.lookup(route.BodyVar))
		if body != "" {
			body = ConvertEmbeddedHTMLInMarkdownDoc(dsl.NormalizeBlankLineBeforeFences(body))
		}
	}
	heading := ""
	if title != "" {
		heading = "# " + escapeDeclMarkdownBrackets(title)
	}

	var blocks []string
	add := func(block string) {
		if block != "" {
			blocks = append(blocks, block)
		}
	}
	quote := ""
	if route.BlockquoteTemplate != "" && varHolds(route.BlockquoteWhenVar, "", p.lookup) {
		quote = expand(route.BlockquoteTemplate)
	}
	// Under a blockquote, a body with its own H1 keeps that one.
	if quote == "" || !strings.HasPrefix(body, "# ") {
		add(heading)
	}
	add(quote)
	if route.MetaItalicTemplate != "" && varHolds(route.MetaItalicWhenVar, "", p.lookup) {
		if meta := expand(route.MetaItalicTemplate); meta != "" {
			add("*" + strings.ReplaceAll(meta, "*", `\*`) + "*")
		}
	}
	if route.IntroVar != "" {
		add(p.blockText(route.IntroVar))
	}
	add(strings.Join(bullets, "\n"))
	if body != "" && !strings.HasPrefix(body, "#") {
		add(underHeading(route.BodyFallbackHeading, body))
	} else {
		add(body)
	}
	for _, sec := range route.Sections {
		if text := p.blockText(sec.TextVar); text != "" {
			add("## " + sec.Heading + "\n\n" + text)
		}
	}
	add(p.unreadMarkdown())

	if len(blocks) == 0 || (len(blocks) == 1 && blocks[0] == heading) {
		return ""
	}
	return strings.TrimSpace(strings.Join(blocks, "\n\n"))
}

func (p *domRoutePage) anyVarSet(names []string) bool {
	for _, name := range names {
		if strings.TrimSpace(p.lookup(name)) != "" {
			return true
		}
	}
	return false
}

// blockText returns a variable as a block of text, escaped unless it was converted from HTML.
func (p *domRoutePage) blockText(name string) string {
	text := strings.TrimSpace(p.lookup(name))
	if text != "" && !isHTMLVarMarkdown(p.route.Vars, name, 0) {
		text = escapeDeclMarkdownBlock(text)
	}
	return text
}

func isHTMLVarMarkdown(vars map[string]DeclarativeHTMLVarSpec, name string, depth int) bool {
	if name == "" || depth > 4 {
		return false
	}
	spec := vars[name]
	return len(spec.CSSHTMLToMd) > 0 || isHTMLVarMarkdown(vars, spec.FallbackVar, depth+1)
}

// unreadMarkdown returns the page's general Markdown when it is so much longer than the route's own text that the route
// must have missed part of the page.
func (p *domRoutePage) unreadMarkdown() string {
	rule := p.route.AppendCurrentMdDelta
	if rule == nil {
		return ""
	}
	md := p.ctx.getMD()
	if md == "" {
		return ""
	}
	known := 0
	if rule.BaseVar != "" {
		known = len(p.lookup(rule.BaseVar))
	}
	if len(md) <= known+rule.MinExtraChars {
		return ""
	}
	return strings.TrimSpace(stripLeadingMarkdownH1(md))
}

func (p *domRoutePage) links() []string {
	var links []string
	seen := make(map[string]bool)
	add := func(link string) {
		link = strings.TrimSpace(link)
		if isSafePublicHTTPSFeedURL(link) && !seen[link] {
			seen[link] = true
			links = append(links, link)
		}
	}
	if from := p.route.PreserveBodyLinksFromVar; from != "" {
		for _, link := range p.bodyLinks[from] {
			add(link)
		}
	}
	for _, tmpl := range p.route.LinkTemplates {
		add(expandTemplate(tmpl, p.lookup))
	}
	return links
}

// expandDomBulletTemplate fills a Markdown template with page values. Inside `code` spans only backticks are unsafe;
// elsewhere brackets are escaped too, so that a value cannot start a link.
func expandDomBulletTemplate(tmpl string, lookup func(string) string) string {
	var sb strings.Builder
	for tmpl != "" {
		before, rest, hasTick := strings.Cut(tmpl, "`")
		code, after, closed := strings.Cut(rest, "`")
		if !hasTick || !closed {
			// A single backtick is plain text, but the text after it is a segment of its own.
			sb.WriteString(expandDomPlainSegment(before, lookup))
			if hasTick {
				sb.WriteByte('`')
			}
			tmpl = rest
			continue
		}
		sb.WriteString(expandDomPlainSegment(before, lookup))
		code = expandTemplate(code, func(name string) string { return sanitizeDeclInlineCodeVal(lookup(name)) })
		sb.WriteByte('`')
		sb.WriteString(sanitizeDeclInlineCodeVal(code))
		sb.WriteByte('`')
		tmpl = after
	}
	return strings.TrimSpace(sb.String())
}

func expandDomPlainSegment(seg string, lookup func(string) string) string {
	var sb strings.Builder
	for {
		open := strings.IndexByte(seg, '{')
		if open < 0 {
			break
		}
		length := strings.IndexByte(seg[open+1:], '}')
		if length < 0 {
			break
		}
		before, name, after := seg[:open], seg[open+1:open+1+length], seg[open+length+2:]
		sb.WriteString(before)
		if strings.HasSuffix(before, "](") && strings.HasPrefix(after, ")") {
			sb.WriteString(sanitizeDeclLinkURLVal(lookup(name)))
		} else {
			sb.WriteString(escapeDeclMarkdownBrackets(lookup(name)))
		}
		seg = after
	}
	sb.WriteString(seg)
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(sb.String())
}
