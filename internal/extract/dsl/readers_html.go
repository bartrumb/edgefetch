package dsl

import (
	"fmt"
	stdhtml "html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

const (
	maxDepthDOM                 = 128
	maxNodesDOM                 = 40_000
	maxOverflowTagEventsDOM     = 1_024
	maxDocTotalVisitsDOM        = 90_000
	maxSerializeNodesPerCallDOM = 15_000
	maxDLMapVisitsDOM           = 4_000
	maxSelectorCharsDOM         = 256
	maxSelectorGroupsDOM        = 16
	maxCombinatorStepsDOM       = 8
	maxSelectLimitDOM           = 5_000
)

type htmlReadContext struct {
	rawHTML      string
	baseURL      string
	host         string
	doc          *htmlDoc
	cleanHTML    string
	hasCleanHTML bool
	ldObj        map[string]any
	embeddedObj  map[string]any
	htmlToMD     HTMLToMarkdownFunc
	// htmlToMDNoImages and sanitizer back the P31 cssRichText field reader.
	htmlToMDNoImages HTMLToMarkdownFunc
	jsLiteralToJSON  func(string) (string, bool)
	sanitizer        *SanitizerHooks
	currentMD        string
	getCurrentMD     func() string
	currentMDReady   bool
	bodyLinksByVar   map[string][]string
	fieldLinks       []string // links of the `selectAll` being read; see preserveBodyLinksFromVar
	orderedObjKeys   map[string][]string
	lateMetaReady    bool
	lateMetaPos      int // first <meta> after maxMetaHeadScanBytes, or -1
}

func (c *htmlReadContext) addFieldLinks(links []string) {
	if room := MaxEmittedLinks - len(c.fieldLinks); room > 0 {
		c.fieldLinks = append(c.fieldLinks, links[:min(room, len(links))]...)
	}
}

func (c *htmlReadContext) getDoc() *htmlDoc {
	if c.doc == nil {
		c.doc = parseHTMLDoc(c.rawHTML, MaxHTMLBytes)
	}
	return c.doc
}

// regexCorpus is the text a regexExtract reads for a source other than raw and markup (evalRegexExtractOnPage).
func (c *htmlReadContext) regexCorpus(source string) string {
	switch source {
	case "doc_text_and_img_alts":
		doc := c.getDoc()
		imgs := doc.selectNodes("img[alt]", 80)
		alts := make([]string, 0, len(imgs))
		for _, im := range imgs {
			alts = append(alts, im.attrOrEmpty("alt"))
		}
		return doc.text() + " " + strings.Join(alts, " ")
	case "probe":
		// P29: the raw body's first 64 KiB (scripts and attributes included), as the guards see it.
		return c.rawHTML[:min(len(c.rawHTML), 65536)]
	}
	ch := c.getCleanHTML()
	return ch[:min(len(ch), 200_000)]
}

func (c *htmlReadContext) getCleanHTML() string {
	if !c.hasCleanHTML {
		c.cleanHTML = stripScriptsAndStylesLinear(c.rawHTML)
		c.hasCleanHTML = true
	}
	return c.cleanHTML
}

func (c *htmlReadContext) getMD() string {
	if c.currentMDReady {
		return c.currentMD
	}
	if c.getCurrentMD != nil {
		c.currentMD = c.getCurrentMD()
	}
	c.currentMDReady = true
	return c.currentMD
}

var (
	regexCacheMu     sync.RWMutex
	regexCache       = make(map[string]*regexp.Regexp)
	fastRegexCacheMu sync.RWMutex
	fastRegexCache   = make(map[string]*fastLiteralRegexPlan)

	reJSONLDScriptType = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)\btype[ \t\r\n]*=[ \t\r\n]*(?:["']application/ld(?:\+|&#0*43;|&#x0*2b;)json(?:[ \t]*;[^"']*)?[ \t]*["']|application/ld(?:\+|&#0*43;|&#x0*2b;)json(?:;[^ \t\r\n"'>]*)?(?:[ \t\r\n/>]|$))`)
	})
	reIETFPageFooter = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)\[Page\s+\d+\]$`)
	})
	reIETFRFCHeader = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)\b(?:January|February|March|April|May|June|July|August|September|October|November|December)\s+\d{4}$`)
	})
	reIETFSection = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(\d+(?:\.\d+){0,3})\.\s+([A-Z][^\r\n]{1,90})$`)
	})
	reJSRPublished = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^Published\s+`)
	})
	reMediaWikiGen = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)\bcontent=["']MediaWiki\b`)
	})
	reMWFenceLine = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile("^[ \t]{0,3}(`{3,}|~{3,})(.*)$")
	})
	reMWFooterHeading = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^(?:##+[ \t]+)?(?:Navigation menu|Namespaces|Views|Personal tools)\b`)
	})
	reMWChromeLine = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^(?:\[[ \t]*\]|Edit links|Links bearbeiten|Modifier les liens|Editar enlaces|Modifica link|Toggle the table of contents|Move to sidebar|hide)$`)
	})
	reMWJumpLine = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^\[(?:Jump to content|Zum Inhalt springen|Aller au contenu)\]\(#[^)]*\)$`)
	})
	reMWWikidataLine = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^\[[^\]]{1,64}\]\(https?://(?:www\.)?wikidata\.org/wiki/Special:EntityPage/[^)]*\)$`)
	})
	reMWTagline = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^(?:From Wikipedia, the free encyclopedia|Aus Wikipedia, der freien Enzyklopädie|Un article de Wikipédia, l'encyclopédie libre\.?)$`)
	})
	reMWLangCount = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^\d{1,4}[ \t]+(?:languages|language|Sprachen|langues|idiomas|lingue)$`)
	})
	reMWCheckedLine = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^(?:\*{1,2})?(?:Checked|Gesichtet|Vérifié|Revisado)(?:\*{1,2})?$`)
	})
	reMWWikidataHref = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^https?://(?:www\.)?wikidata\.org/wiki/Special:EntityPage/`)
	})
	reMWCiteHref = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^#cite_(?:note|ref)|Wikipedia:(?:Citation_needed|Please_clarify|Disputed_statement)`)
	})
	reMWCiteLabel = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?is)^(?:\d{1,4}|[a-z]|(?:note|nb|lower-alpha|upper-alpha)[ \t]*\d{1,3}|citation needed|clarification needed|when\?|who\?|dubious.{0,48})$`)
	})
	reMWFootnoteCaret = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^\[\^[a-z0-9]{1,32}\][ \t]*`)
	})
	reMWInlineEditLabel = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^\[(?:edit|Bearbeiten(?:[ \t]*\|[ \t]*Quelltext bearbeiten)?|modifier(?:[ \t]*\|[ \t]*modifier le code)?|editar|citation needed|clarification needed|when\?|who\?|dubious[ \t]*(?:–|-)[ \t]*discuss)\]$`)
	})
	reMWInlineNumNote = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^\[(?:\d{1,4}|(?:note|nb)[ \t]*\d{1,3})\]$`)
	})
)

func getCachedLinearRegex(pattern string) *regexp.Regexp {
	if pattern == "" || len(pattern) > 512 {
		return nil
	}
	regexCacheMu.RLock()
	cached, exists := regexCache[pattern]
	regexCacheMu.RUnlock()
	if exists {
		return cached
	}
	compiled, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return nil
	}
	regexCacheMu.Lock()
	if len(regexCache) < 512 {
		regexCache[pattern] = compiled
	}
	regexCacheMu.Unlock()
	return compiled
}

type fastLiteralRegexPlan struct {
	eligible  bool
	kind      uint8 // 1 = (alt1|alt2|...), 2 = (?s)^(.*?)suffix
	altsLower []string
	hasKOrS   bool
	set       *literalSet // kind 1: all alternatives, searched in one pass
}

func unescapePureASCIIRegexLiteral(raw string) (lower string, hasKOrS bool, ok bool) {
	if raw == "" {
		return "", false, false
	}
	var sb strings.Builder
	sb.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b >= 0x80 {
			return "", false, false
		}
		if b == '\\' {
			i++
			if i >= len(raw) {
				return "", false, false
			}
			c := raw[i]
			if c >= 0x80 {
				return "", false, false
			}
			switch c {
			case 't':
				b = '\t'
			case 'n':
				b = '\n'
			case 'r':
				b = '\r'
			case '.', '+', '*', '?', '(', ')', '[', ']', '{', '}', '^', '$', '\\', '/', '|', '-', ':', '=', '"', '\'', ',', ';', '<', '>', '!', '@', '#', '%', '&', '~', '`':
				b = c
			default:
				return "", false, false
			}
		} else {
			switch b {
			case '.', '+', '*', '?', '(', ')', '[', ']', '{', '}', '^', '$', '|':
				return "", false, false
			}
		}
		if b >= 'A' && b <= 'Z' {
			b += 32
		}
		if b == 'k' || b == 's' {
			hasKOrS = true
		}
		sb.WriteByte(b)
	}
	return sb.String(), hasKOrS, true
}

func splitUnescapedRegexAlternation(inner string) ([]string, bool) {
	if inner == "" {
		return nil, false
	}
	var parts []string
	start := 0
	for i := 0; i < len(inner); i++ {
		if inner[i] == '\\' {
			i++
			if i >= len(inner) {
				return nil, false
			}
			continue
		}
		if inner[i] == '|' {
			if i == start {
				return nil, false
			}
			parts = append(parts, inner[start:i])
			start = i + 1
		}
	}
	if start >= len(inner) {
		return nil, false
	}
	parts = append(parts, inner[start:])
	return parts, true
}

func buildFastLiteralRegexPlan(pattern string) *fastLiteralRegexPlan {
	rest := pattern
	dotAll := false
	for strings.HasPrefix(rest, "(?") {
		closeIdx := strings.IndexByte(rest, ')')
		if closeIdx <= 2 || closeIdx > 8 {
			break
		}
		flags := rest[2:closeIdx]
		validFlags := true
		for i := 0; i < len(flags); i++ {
			switch flags[i] {
			case 'i', 'm':
			case 's':
				dotAll = true
			default:
				validFlags = false
			}
		}
		if !validFlags {
			break
		}
		rest = rest[closeIdx+1:]
	}
	if dotAll && strings.HasPrefix(rest, "^(.*?)") {
		suffixRaw := rest[len("^(.*?)"):]
		if litLower, hasKS, ok := unescapePureASCIIRegexLiteral(suffixRaw); ok {
			return &fastLiteralRegexPlan{
				eligible:  true,
				kind:      2,
				altsLower: []string{litLower},
				hasKOrS:   hasKS,
			}
		}
	}
	if len(rest) >= 3 && rest[0] == '(' && rest[len(rest)-1] == ')' {
		rawAlts, ok := splitUnescapedRegexAlternation(rest[1 : len(rest)-1])
		if ok && len(rawAlts) <= 32 {
			alts := make([]string, 0, len(rawAlts))
			anyKS := false
			allOK := true
			for _, ra := range rawAlts {
				litLower, hasKS, okLit := unescapePureASCIIRegexLiteral(ra)
				if !okLit {
					allOK = false
					break
				}
				if hasKS {
					anyKS = true
				}
				alts = append(alts, litLower)
			}
			if allOK && len(alts) > 0 {
				fold := make([]bool, len(alts))
				for i := range fold {
					fold[i] = true
				}
				return &fastLiteralRegexPlan{
					eligible:  true,
					kind:      1,
					altsLower: alts,
					hasKOrS:   anyKS,
					set:       newLiteralSet(alts, fold),
				}
			}
		}
	}
	return &fastLiteralRegexPlan{eligible: false}
}

func getFastLiteralRegexPlan(pattern string) *fastLiteralRegexPlan {
	if pattern == "" || len(pattern) > 512 {
		return nil
	}
	fastRegexCacheMu.RLock()
	plan, ok := fastRegexCache[pattern]
	fastRegexCacheMu.RUnlock()
	if ok {
		return plan
	}
	plan = buildFastLiteralRegexPlan(pattern)
	fastRegexCacheMu.Lock()
	if len(fastRegexCache) < 512 {
		fastRegexCache[pattern] = plan
	}
	fastRegexCacheMu.Unlock()
	return plan
}

// evalCachedLinearRegexSubmatch returns group grpIdx (>= 1) of "(?i)"+pattern on corpus, using an O(N) ASCII-fold
// scan when pattern is a pure ASCII literal alternation `(lit1|lit2|...)` or `(?s)^(.*?)lit` without Unicode
// SimpleFold edge characters (U+017F `ſ` / U+212A `K`), and falling back to Go's RE2 engine otherwise.
func evalCachedLinearRegexSubmatch(pattern, corpus string, grpIdx int) (string, bool) {
	if grpIdx <= 0 {
		grpIdx = 1
	}
	re := getCachedLinearRegex(pattern)
	if re == nil {
		return "", false
	}
	if grpIdx == 1 {
		if plan := getFastLiteralRegexPlan(pattern); plan != nil && plan.eligible {
			// Unicode SimpleFold folds only U+017F (UTF-8 C5 BF) -> 's'/'S' and U+212A (UTF-8 E2 84 AA) -> 'k'/'K' into ASCII.
			canUseASCII := true
			if plan.hasKOrS && (strings.Contains(corpus, "\xc5\xbf") || strings.Contains(corpus, "\xe2\x84\xaa")) {
				canUseASCII = false
			}
			if canUseASCII {
				switch plan.kind {
				case 1:
					if len(plan.altsLower) == 1 {
						if pos := indexFoldASCII(corpus, plan.altsLower[0]); pos >= 0 {
							return corpus[pos : pos+len(plan.altsLower[0])], true
						}
						return "", false
					}
					if pos, alt := plan.set.next(corpus, 0); pos >= 0 {
						return corpus[pos : pos+len(plan.altsLower[alt])], true
					}
					return "", false
				case 2:
					pos := indexFoldASCII(corpus, plan.altsLower[0])
					if pos > 0 {
						return corpus[:pos], true
					}
					return "", false
				}
			}
		}
	}
	if plan := getAnchorWindowPlan(pattern); plan != nil {
		sub, found := plan.window(corpus)
		if !found {
			return "", false
		}
		corpus = sub
	}
	m := re.FindStringSubmatch(corpus)
	if grpIdx < len(m) && m[grpIdx] != "" {
		return m[grpIdx], true
	}
	return "", false
}

func readHTMLSource(input Input, spec *HTMLSourceSpec, opts ExecuteOptions, vc *variantEvalCache) (*stage1Result, bool) {
	return readHTMLSourceWithEmit(input, spec, EmitSpec{}, opts, vc)
}

func readHTMLSourceWithEmit(input Input, spec *HTMLSourceSpec, emit EmitSpec, opts ExecuteOptions, vc *variantEvalCache) (*stage1Result, bool) {
	var hs HTMLSourceSpec
	if spec != nil {
		hs = *spec
	}
	var host string
	if vc != nil {
		if u := vc.getURL(); u != nil {
			host = strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		}
	} else if u, err := url.Parse(input.URL); err == nil {
		host = strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	}
	var cachedDoc *htmlDoc
	if vc != nil && vc.hasDoc {
		cachedDoc = vc.doc
	}
	if hs.ReactSuspense && opts.RescueReactSuspense != nil {
		// The readers of this source see the page with its streamed slots in place, so none of the cached reads of the
		// page as sent may be used here (emitter.go keeps this document out of the variant cache too).
		input.Body = opts.RescueReactSuspense(input.Body)
		cachedDoc, vc = nil, nil
	}
	hctx := &htmlReadContext{
		rawHTML:          input.Body,
		baseURL:          input.URL,
		host:             host,
		doc:              cachedDoc,
		htmlToMD:         opts.HTMLToMarkdown,
		htmlToMDNoImages: opts.HTMLToMarkdownNoImages,
		jsLiteralToJSON:  opts.JSLiteralToJSON,
		sanitizer:        opts.Sanitizer,
		currentMD:        input.CurrentMarkdown,
		getCurrentMD:     input.GetCurrentMarkdown,
		currentMDReady:   input.CurrentMarkdown != "" || input.GetCurrentMarkdown == nil,
		bodyLinksByVar:   make(map[string][]string),
		orderedObjKeys:   make(map[string][]string),
	}

	if hs.CleanPreset != "" {
		fallbackTitle := strings.TrimSpace(expandPlainTemplate(emit.TitleTemplate, func(k string) string { return input.Params[k] }))
		doc := runCleanPresetHTML(hs.CleanPreset, hctx, fallbackTitle, opts)
		if doc == nil {
			return nil, false
		}
		return &stage1Result{
			rootObj:   map[string]any{},
			htmlCtx:   hctx,
			directDoc: doc,
		}, true
	}

	if len(hs.JSONLdTypes) > 0 {
		var ldList []map[string]any
		if vc != nil {
			ldList = vc.getJSONLD()
		} else {
			ldList = extractJSONLDObjects(input.Body, 100)
		}
		lowerTypes := make([]string, len(hs.JSONLdTypes))
		for i, t := range hs.JSONLdTypes {
			lowerTypes[i] = strings.ToLower(t)
		}
		for _, o := range ldList {
			tVal := strings.ToLower(jsonLDTypeString(o))
			for _, want := range lowerTypes {
				if strings.Contains(tVal, want) {
					hctx.ldObj = o
					break
				}
			}
			if hctx.ldObj != nil {
				break
			}
		}
	}

	if hs.EmbeddedBalancedKey != "" {
		hctx.embeddedObj = extractBalancedJSONAfterKeyLinear(input.Body, hs.EmbeddedBalancedKey)
	}

	rootObj := make(map[string]any)
	if hctx.ldObj != nil {
		rootObj["$jsonLd"] = hctx.ldObj
	}
	if hctx.embeddedObj != nil {
		rootObj["$embedded"] = hctx.embeddedObj
	}
	ldPage := newJSONLDPageCache(input.Body)
	for _, name := range sortedMapKeys(hs.JSONLd) {
		if js := hs.JSONLd[name]; js.ExactTypes {
			rootObj[name] = ldPage.readExact(js)
		} else {
			rootObj[name] = readJSONLdNamed(input.Body, js)
		}
		if list, _ := rootObj[name].([]any); len(list) == 0 && hs.JSONLd[name].Microdata {
			rootObj[name] = readMicrodataNamed(hctx, hs.JSONLd[name])
		}
	}
	flight, flightRead := "", false
	for _, name := range sortedMapKeys(hs.JSObjects) {
		src := input.Body
		if hs.JSObjects[name].NextFlight {
			if !flightRead {
				flight, flightRead = nextFlightText(src), true
			}
			src = flight
		}
		if val := readJSValueIn(src, hs.JSObjects[name], hctx.jsLiteralToJSON); val != nil {
			rootObj[name] = val
		}
	}
	for _, name := range sortedMapKeys(hs.NuxtData) {
		rootObj[name] = readNuxtDataObjects(input.Body, hs.NuxtData[name])
	}

	if len(hs.SelectAll) > 0 || len(hs.Tables) > 0 || len(hs.DLKv) > 0 {
		doc := hctx.getDoc()
		for _, name := range sortedMapKeys(hs.SelectAll) {
			hctx.fieldLinks = nil
			rootObj[name] = evalHTMLSelectAll(doc, hs.SelectAll[name], hctx)
			if len(hctx.fieldLinks) > 0 {
				hctx.bodyLinksByVar[name] = hctx.fieldLinks
			}
		}
		for _, name := range sortedMapKeys(hs.Tables) {
			val, ordKeys := evalHTMLTable(doc, hs.Tables[name])
			rootObj[name] = val
			if len(ordKeys) > 0 {
				hctx.orderedObjKeys[name] = ordKeys
			}
		}
		for _, name := range sortedMapKeys(hs.DLKv) {
			val, ordKeys := evalHTMLDLKv(doc, hs.DLKv[name])
			rootObj[name] = val
			if len(ordKeys) > 0 {
				hctx.orderedObjKeys[name] = ordKeys
			}
		}
	}

	return &stage1Result{
		rootObj: rootObj,
		htmlCtx: hctx,
	}, true
}

func evalHTMLSelectAll(doc *htmlDoc, spec HTMLSelectAllSpec, hctx *htmlReadContext) []any {
	if doc == nil || strings.TrimSpace(spec.CSS) == "" {
		return nil
	}
	capItems := spec.MaxItems
	if capItems <= 0 || capItems > MaxSelectAllItems {
		capItems = MaxSelectAllItems
	}
	scopeNode := &doc.htmlNode
	if spec.WithinCSS != nil && *spec.WithinCSS != "" {
		scopeNode = doc.first(*spec.WithinCSS)
		if scopeNode == nil {
			return []any{}
		}
	}
	nodes := scopeNode.selectNodesExcluding(spec.CSS, spec.ExcludeCSS, capItems)
	if len(nodes) == 0 {
		return []any{}
	}
	var labels []string
	if spec.LabelField != "" {
		nodes, labels = pairLabelSiblings(nodes)
	}
	var parentHeadings map[*domNodeDOM]string
	if ph := spec.ParentHeading; ph != nil && ph.ParentCSS == "" && ph.HeadingCSS != "" && ph.IntoField != "" {
		parentHeadings = precedingHeadings(scopeNode, nodes, ph.HeadingCSS)
	} else if ph != nil && ph.ParentCSS != "" && ph.HeadingCSS != "" && ph.IntoField != "" {
		pNodes := scopeNode.selectNodes(ph.ParentCSS, MaxSelectAllItems)
		if len(pNodes) > 0 {
			parentHeadings = make(map[*domNodeDOM]string, len(pNodes))
			for _, pn := range pNodes {
				if pn != nil && pn.node != nil {
					parentHeadings[pn.node] = strings.TrimSpace(pn.text(ph.HeadingCSS))
				}
			}
		}
	}
	fieldNames := sortedMapKeys(spec.Fields)
	out := make([]any, 0, len(nodes))
	for i, nd := range nodes {
		item := make(map[string]any, len(fieldNames)+1)
		hasAny := false
		if labels != nil {
			item[spec.LabelField] = labels[i]
			hasAny = labels[i] != ""
		}
		for _, fn := range fieldNames {
			fs := spec.Fields[fn]
			if fs.DLKv != nil {
				m := evalNodeDLKv(nd, *fs.DLKv)
				if len(m) > 0 {
					hasAny = true
				}
				item[fn] = m
				continue
			}
			if fs.CSSAllAttr != nil {
				v, nonEmpty := evalNodeCSSAllAttr(nd, *fs.CSSAllAttr)
				if nonEmpty {
					hasAny = true
				}
				item[fn] = v
				continue
			}
			val := readNodeField(nd, fs, hctx)
			if val != "" {
				hasAny = true
			}
			item[fn] = val
		}
		if len(parentHeadings) > 0 && nd != nil && nd.node != nil {
			if _, exists := item[spec.ParentHeading.IntoField]; !exists {
				anc := nd.node.parent
				if spec.ParentHeading.ParentCSS == "" {
					anc = nd.node // precedingHeadings keys the items themselves
				}
				for ; anc != nil; anc = anc.parent {
					if h, ok := parentHeadings[anc]; ok {
						if h != "" {
							item[spec.ParentHeading.IntoField] = h
							hasAny = true
						}
						break
					}
				}
			}
		}
		// P32 keepEmpty: keep every matched element (in document order), even when all its fields read "", so a
		// later step can tell "the element exists" from "nothing matched".
		if hasAny || len(fieldNames) == 0 || spec.KeepEmpty {
			out = append(out, item)
		}
	}
	return out
}

// pairLabelSiblings takes matched siblings two at a time and returns the second of each pair with the first one's text.
func pairLabelSiblings(nodes []*htmlNode) ([]*htmlNode, []string) {
	var values []*htmlNode
	var labels []string
	for i := 0; i+1 < len(nodes); i++ {
		if nodes[i].node.parent == nodes[i+1].node.parent {
			values = append(values, nodes[i+1])
			labels = append(labels, strings.TrimSpace(nodes[i].text()))
			i++
		}
	}
	return values, labels
}

// precedingHeadings gives each node the text of the last heading before it in scope, in one walk of the tree.
func precedingHeadings(scope *htmlNode, nodes []*htmlNode, headingCSS string) map[*domNodeDOM]string {
	headings := make(map[*domNodeDOM]*htmlNode)
	for _, h := range scope.selectNodes(headingCSS, MaxSelectAllItems) {
		headings[h.node] = h
	}
	if len(headings) == 0 {
		return nil
	}
	wanted := make(map[*domNodeDOM]bool, len(nodes))
	for _, n := range nodes {
		wanted[n.node] = true
	}
	out := make(map[*domNodeDOM]string, len(nodes))
	last := ""
	walkSubtreeElementsDOM(scope.node, scope.budget, func(el *domNodeDOM) walkDirectiveDOM {
		if h := headings[el]; h != nil {
			last = strings.TrimSpace(h.text())
		}
		if wanted[el] {
			out[el] = last
		}
		return walkContinueDOM
	})
	return out
}

func readNodeField(nd *htmlNode, fs HTMLFieldReadSpec, hctx *htmlReadContext) string {
	if fs.CSSRichText != nil {
		// P31: validation keeps cssRichText the only reader of its field; the result is returned uncut by a
		// further TrimSpace so it stays byte-identical to the legacy rich-text helpers.
		return readRichTextField(nd, *fs.CSSRichText, hctx)
	}
	val := ""
	for _, sel := range fs.CSSText {
		var txt string
		if sel == "" || sel == ":scope" {
			txt = nd.text()
		} else {
			txt = nd.text(sel)
		}
		if txt != "" {
			val = txt
			break
		}
	}
	if val == "" && fs.CSSAttr != nil {
		sel := fs.CSSAttr.Selector
		if sel == "" || sel == ":scope" {
			val = strings.TrimSpace(nd.attrOrEmpty(fs.CSSAttr.Attr))
		} else {
			val = strings.TrimSpace(nd.attrOf(sel, fs.CSSAttr.Attr))
		}
	}
	if val == "" && fs.CSSAllText != nil && fs.CSSAllText.CodeFile != "" {
		return nd.codeFileFence(*fs.CSSAllText)
	}
	if val == "" && fs.CSSAllText != nil {
		ca := fs.CSSAllText
		lim := ca.Limit
		if lim <= 0 || lim > MaxSelectAllItems {
			lim = 50
		}
		subNodes := nd.selectNodes(ca.Selector, lim)
		dedupe := ca.Dedupe == nil || *ca.Dedupe
		seen := make(map[string]bool)
		var list []string
		for _, sn := range subNodes {
			t := sn.text()
			if t == "" {
				continue
			}
			if dedupe {
				if seen[t] {
					continue
				}
				seen[t] = true
			}
			list = append(list, t)
		}
		if len(list) > 0 {
			sep := ca.Join
			if sep == "" {
				sep = ", "
			}
			val = strings.Join(list, sep)
		}
	}
	if val == "" && len(fs.CSSHTMLToMd) > 0 {
		for _, sel := range fs.CSSHTMLToMd {
			if fs.CSSHTMLToMdQuotes && hctx != nil && hctx.htmlToMD != nil {
				if val = nd.markdownWithQuotes(sel, fs.CSSHTMLToMdExclude, hctx); val != "" {
					break
				}
			}
			var inner string
			switch {
			case len(fs.CSSHTMLToMdExclude) > 0:
				inner = nd.innerHTMLExcluding(sel, fs.CSSHTMLToMdExclude)
			case sel == "" || sel == ":scope":
				inner = nd.innerHTML()
			default:
				inner = nd.innerHTML(sel)
			}
			if strings.TrimSpace(inner) == "" {
				continue
			}
			if hctx != nil && hctx.htmlToMD != nil {
				md, links := hctx.htmlToMD(inner, hctx.baseURL)
				if trimmed := strings.TrimSpace(md); trimmed != "" {
					val = trimmed
					hctx.addFieldLinks(links)
					break
				}
			}
			if plain := stripTagsInlineLinear(inner); plain != "" {
				val = plain
				break
			}
		}
	}
	if fs.StripTags && val != "" {
		val = stripTagsInlineLinear(val)
	}
	return strings.TrimSpace(val)
}

type rawTableRow struct {
	cells     []string
	firstHref string
	allHead   bool
	inHead    bool
}

func (d *htmlDoc) tablesFor(css string, withinFirst []string, limit int) []*htmlNode {
	key := strconv.Itoa(limit) + "\x00" + css + "\x00" + strings.Join(withinFirst, "\x00")
	if hits, ok := d.tableNodes[key]; ok {
		return hits
	}
	scope := &d.htmlNode
	for _, sel := range withinFirst {
		if nd := d.first(sel); nd != nil {
			scope = nd
			break
		}
	}
	hits := scope.selectNodes(css, limit)
	if d.tableNodes == nil {
		d.tableNodes = make(map[string][]*htmlNode)
	}
	d.tableNodes[key] = hits
	return hits
}

func evalHTMLTable(doc *htmlDoc, spec HTMLTableSpec) (any, []string) {
	if doc == nil {
		if spec.Mode == "kv" {
			return map[string]any{}, nil
		}
		return []any{}, nil
	}
	css := spec.CSS
	if css == "" {
		css = "table"
	}
	maxRows := spec.MaxRows
	if maxRows <= 0 || maxRows > MaxTableRows {
		maxRows = MaxTableRows
	}
	maxCols := spec.MaxCols
	if maxCols <= 0 || maxCols > MaxTableCols {
		maxCols = MaxTableCols
	}

	nth := max(spec.Nth, 1)
	pickOne := !spec.AllTables && (nth > 1 || spec.MinRows > 1)
	var targets []*htmlNode
	if spec.AllTables || pickOne {
		targets = doc.tablesFor(css, spec.WithinFirst, 100)
	} else {
		targets = doc.tablesFor(css, spec.WithinFirst, 1)
	}
	if len(targets) == 0 {
		if spec.Mode == "kv" {
			return map[string]any{}, nil
		}
		return []any{}, nil
	}

	var parsedRows []rawTableRow
	for _, target := range targets {
		if target == nil || target.node == nil {
			continue
		}
		rootIsTable := target.node.kind == nodeElementDOM && target.node.name == "table"
		tableStart := len(parsedRows)

		walkSubtreeElementsDOM(target.node, target.budget, func(el *domNodeDOM) walkDirectiveDOM {
			if rootIsTable && el != target.node && el.name == "table" {
				return walkSkipDOM
			}
			if el.name != "tr" {
				return walkContinueDOM
			}
			var cells []string
			var firstHref string
			hasNonEmpty := false
			allTH := true
			sawCell := false
			for _, child := range el.children {
				if child.kind != nodeElementDOM {
					continue
				}
				if child.name == "td" || child.name == "th" {
					if len(cells) >= maxCols {
						break
					}
					sawCell = true
					if child.name != "th" {
						allTH = false
					}
					txt := extractCleanNodeTextDOM(child, target.budget)
					if txt != "" {
						hasNonEmpty = true
					}
					cells = append(cells, txt)
					if spec.RowHrefField != "" && firstHref == "" {
						firstHref = findFirstTableCellHrefDOM(child, target.budget)
					}
				}
			}
			if sawCell && hasNonEmpty && (!spec.AllTables || len(cells) >= spec.MinCols) {
				inHead := el.parent != nil && el.parent.kind == nodeElementDOM && el.parent.name == "thead"
				parsedRows = append(parsedRows, rawTableRow{
					cells:     cells,
					firstHref: firstHref,
					allHead:   allTH,
					inHead:    inHead,
				})
				if len(parsedRows) >= maxRows+1 {
					return walkStopDOM
				}
			}
			return walkSkipDOM
		})
		if len(parsedRows)-tableStart < spec.MinRows {
			parsedRows = parsedRows[:tableStart]
		} else if pickOne && len(parsedRows) > 0 {
			nth--
			if nth == 0 {
				break
			}
			parsedRows = parsedRows[:0]
		}
		if len(parsedRows) >= maxRows+1 || (target.budget != nil && target.budget.remaining <= 0) {
			break
		}
	}

	if pickOne && nth > 0 {
		parsedRows = nil
	}

	if spec.Mode == "kv" {
		kv := make(map[string]any)
		var ordKeys []string
		step := 2
		if spec.SlidingPairs {
			step = 1
		}
		for _, r := range parsedRows {
			// Support 2-column (K, V), 4-column (K1, V1, K2, V2), and optional slidingPairs spacer-tolerant KV tables.
			for c := 0; c+1 < len(r.cells); c += step {
				k := stripTrailingColonsAndWhitespaceDOM(r.cells[c])
				if spec.NormalizeKeys {
					k = strings.ToLower(k)
				}
				v := strings.TrimSpace(r.cells[c+1])
				if k == "" || v == "" {
					continue
				}
				if _, exists := kv[k]; !exists {
					if len(ordKeys) >= maxRows {
						break
					}
					kv[k] = v
					ordKeys = append(ordKeys, k)
				}
			}
			if len(ordKeys) >= maxRows {
				break
			}
		}
		return kv, ordKeys
	}

	if len(parsedRows) == 0 {
		return []any{}, nil
	}

	var headers []string
	dataStart := 0
	if len(spec.Headers) > 0 {
		headers = spec.Headers
		if parsedRows[0].inHead || parsedRows[0].allHead {
			dataStart = 1
		}
	} else {
		useFirstAsHeader := parsedRows[0].inHead || parsedRows[0].allHead
		if spec.HasHeader != nil {
			useFirstAsHeader = *spec.HasHeader
		}
		if useFirstAsHeader && len(parsedRows) > 0 {
			headers = make([]string, len(parsedRows[0].cells))
			for i, h := range parsedRows[0].cells {
				key := strings.TrimSpace(h)
				if spec.NormalizeKeys {
					key = normalizeHeaderIdentifier(key)
				}
				if key == "" {
					key = "col" + strconv.Itoa(i)
				}
				headers[i] = key
			}
			dataStart = 1
		}
	}

	if spec.MinCols > 0 {
		colCount := len(parsedRows[0].cells)
		if len(headers) > 0 {
			colCount = len(headers)
		}
		if colCount < spec.MinCols {
			return []any{}, nil
		}
	}

	out := make([]any, 0, minInt(len(parsedRows)-dataStart, maxRows))
	for rIdx := dataStart; rIdx < len(parsedRows) && len(out) < maxRows; rIdx++ {
		r := parsedRows[rIdx]
		rowMap := make(map[string]any, len(r.cells)+1)
		for cIdx, cellVal := range r.cells {
			key := ""
			if cIdx < len(headers) && headers[cIdx] != "" {
				key = headers[cIdx]
			} else {
				key = "col" + strconv.Itoa(cIdx)
			}
			rowMap[key] = cellVal
		}
		if spec.RowHrefField != "" && r.firstHref != "" {
			if _, exists := rowMap[spec.RowHrefField]; !exists {
				rowMap[spec.RowHrefField] = r.firstHref
			}
		}
		out = append(out, rowMap)
	}
	return out, nil
}

func findFirstTableCellHrefDOM(cell *domNodeDOM, budget *visitBudgetDOM) string {
	var found string
	walkSubtreeElementsDOM(cell, budget, func(el *domNodeDOM) walkDirectiveDOM {
		if el.name != "a" {
			return walkContinueDOM
		}
		href, has := el.attribs["href"]
		if !has {
			return walkContinueDOM
		}
		href = strings.TrimSpace(href)
		if href == "" || strings.HasPrefix(href, "#") {
			return walkContinueDOM
		}
		low := strings.ToLower(href)
		if strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "mailto:") || strings.HasPrefix(low, "tel:") || strings.HasPrefix(low, "data:") {
			return walkContinueDOM
		}
		if extractCleanNodeTextDOM(el, budget) == "" {
			return walkContinueDOM
		}
		found = href
		return walkStopDOM
	})
	return found
}

func normalizeHeaderIdentifier(raw string) string {
	var sb strings.Builder
	prevUnderscore := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
			prevUnderscore = false
		} else if !prevUnderscore && sb.Len() > 0 {
			sb.WriteByte('_')
			prevUnderscore = true
		}
	}
	return strings.TrimSuffix(sb.String(), "_")
}

func evalHTMLDLKv(doc *htmlDoc, spec HTMLDLKvSpec) (map[string]any, []string) {
	out := make(map[string]any)
	if doc == nil {
		return out, nil
	}
	css := spec.CSS
	normKeys := spec.NormalizeKeys == nil || *spec.NormalizeKeys

	var containers []*htmlNode
	if css != "" {
		containers = doc.selectNodes(css, 200)
	} else {
		containers = []*htmlNode{&doc.htmlNode}
	}

	var ordKeys []string
	visits := 0
	seenElements := make(map[*domNodeDOM]bool)

	for _, container := range containers {
		if container == nil || container.node == nil {
			continue
		}
		if container.node.kind == nodeElementDOM && seenElements[container.node] {
			continue
		}
		pendingKey := ""
		walkSubtreeElementsDOM(container.node, doc.budget, func(el *domNodeDOM) walkDirectiveDOM {
			visits++
			if visits > maxDLMapVisitsDOM {
				return walkStopDOM
			}
			seenElements[el] = true
			switch el.name {
			case "dt":
				rawKey := extractCleanNodeTextDOM(el, doc.budget)
				if normKeys {
					rawKey = strings.ToLower(rawKey)
				}
				pendingKey = stripTrailingColonsAndWhitespaceDOM(rawKey)
				return walkSkipDOM
			case "dd":
				if pendingKey != "" {
					val := extractCleanNodeTextDOM(el, doc.budget)
					if val != "" {
						if _, exists := out[pendingKey]; !exists {
							out[pendingKey] = val
							ordKeys = append(ordKeys, pendingKey)
							if len(ordKeys) >= MaxTableRows {
								return walkStopDOM
							}
						}
					}
					pendingKey = ""
				}
				return walkSkipDOM
			default:
				return walkContinueDOM
			}
		})
		if len(ordKeys) >= MaxTableRows || visits > maxDLMapVisitsDOM || doc.budget.remaining <= 0 {
			break
		}
	}
	return out, ordKeys
}

func evalNodeCSSAllAttr(nd *htmlNode, ca CSSAllAttrSpec) (any, bool) {
	if nd == nil {
		if ca.Join != "" {
			return "", false
		}
		return []any{}, false
	}
	lim := ca.Limit
	if lim <= 0 || lim > MaxSelectAllItems {
		lim = 50
	}
	var subNodes []*htmlNode
	if ca.Selector == "" || ca.Selector == ":scope" {
		subNodes = []*htmlNode{nd}
	} else {
		subNodes = nd.selectNodes(ca.Selector, lim)
	}
	dedupe := ca.Dedupe == nil || *ca.Dedupe
	seen := make(map[string]bool)
	var strs []string
	var arr []any
	for _, sn := range subNodes {
		v := strings.TrimSpace(sn.attrOrEmpty(ca.Attr))
		if v == "" {
			continue
		}
		if dedupe {
			if seen[v] {
				continue
			}
			seen[v] = true
		}
		if ca.Join != "" {
			strs = append(strs, v)
		} else {
			arr = append(arr, v)
		}
	}
	if ca.Join != "" {
		if len(strs) == 0 {
			return "", false
		}
		return strings.Join(strs, ca.Join), true
	}
	if len(arr) == 0 {
		return []any{}, false
	}
	return arr, true
}

func evalNodeDLKv(nd *htmlNode, spec HTMLDLKvSpec) map[string]any {
	out := make(map[string]any)
	if nd == nil || nd.node == nil || nd.budget == nil {
		return out
	}
	css := spec.CSS
	normKeys := spec.NormalizeKeys == nil || *spec.NormalizeKeys

	var containers []*htmlNode
	if css != "" && css != ":scope" {
		containers = nd.selectNodes(css, 32)
	} else {
		containers = []*htmlNode{nd}
	}

	count := 0
	visits := 0
	seenElements := make(map[*domNodeDOM]bool)

	for _, container := range containers {
		if container == nil || container.node == nil {
			continue
		}
		if container.node.kind == nodeElementDOM && seenElements[container.node] {
			continue
		}
		pendingKey := ""
		walkSubtreeElementsDOM(container.node, nd.budget, func(el *domNodeDOM) walkDirectiveDOM {
			visits++
			if visits > maxDLMapVisitsDOM {
				return walkStopDOM
			}
			seenElements[el] = true
			switch el.name {
			case "dt":
				rawKey := extractCleanNodeTextDOM(el, nd.budget)
				if normKeys {
					rawKey = strings.ToLower(rawKey)
				}
				pendingKey = stripTrailingColonsAndWhitespaceDOM(rawKey)
				return walkSkipDOM
			case "dd":
				if pendingKey != "" {
					val := extractCleanNodeTextDOM(el, nd.budget)
					if val != "" {
						if _, exists := out[pendingKey]; !exists {
							out[pendingKey] = val
							count++
							if count >= MaxTableRows {
								return walkStopDOM
							}
						}
					}
					pendingKey = ""
				}
				return walkSkipDOM
			default:
				return walkContinueDOM
			}
		})
		if count >= MaxTableRows || visits > maxDLMapVisitsDOM || nd.budget.remaining <= 0 {
			break
		}
	}
	return out
}

// ── Linear HTML Tag / Meta / JSON-LD Scanners ───────────────────────────────────────────────────

type linearOpenTagMatch struct {
	index       int
	openEnd     int
	attrStr     string
	selfClosing bool
}

type scannedHTMLTag struct {
	start       int
	end         int
	tagLower    string
	attrs       string
	isClosing   bool
	selfClosing bool
}

func isHTMLTagBoundaryByte(b byte) bool {
	return b == '>' || b == '/' || b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func isHTMLWsByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func isAttrNameByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') ||
		b == '-' || b == '_' || b == ':' || b == '.'
}

func asciiLowerString(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// indexFoldASCII returns the first ASCII-case-insensitive index of lowerNeedle in s, or -1. It hops between candidate
// first bytes with strings.IndexByte (vectorised on amd64/arm64); each case variant's next position is only searched
// again once passed, so the hops stay linear in len(s).
func indexFoldASCII(s, lowerNeedle string) int {
	m := len(lowerNeedle)
	if m == 0 {
		return 0
	}
	n := len(s)
	if m > n {
		return -1
	}
	head := s[:n-m+1] // a match can only start here
	next := func(c byte, from int) int {
		if k := strings.IndexByte(head[from:], c); k >= 0 {
			return from + k
		}
		return len(head)
	}
	c0 := lowerNeedle[0]
	lo, up := next(c0, 0), len(head)
	isLetter := c0 >= 'a' && c0 <= 'z'
	if isLetter {
		up = next(c0-32, 0)
	}
	for {
		i := min(lo, up)
		if i >= len(head) {
			return -1
		}
		k := 1
		for k < m {
			sc := s[i+k]
			if sc >= 'A' && sc <= 'Z' {
				sc += 32
			}
			if sc != lowerNeedle[k] {
				break
			}
			k++
		}
		if k == m {
			return i
		}
		if i == lo {
			lo = next(c0, i+1)
		} else {
			up = next(c0-32, i+1)
		}
	}
}

func getAttrValueLinear(attrStr, attrName string) (string, bool) {
	target := asciiLowerString(attrName)
	n := len(attrStr)
	i := 0
	for i < n {
		for i < n && isHTMLWsByte(attrStr[i]) {
			i++
		}
		if i >= n {
			break
		}
		nameStart := i
		for i < n && isAttrNameByte(attrStr[i]) {
			i++
		}
		if i == nameStart {
			i++
			continue
		}
		curName := asciiLowerString(attrStr[nameStart:i])
		for i < n && isHTMLWsByte(attrStr[i]) {
			i++
		}
		val := ""
		if i < n && attrStr[i] == '=' {
			i++
			for i < n && isHTMLWsByte(attrStr[i]) {
				i++
			}
			if i < n {
				q := attrStr[i]
				if q == '"' || q == '\'' {
					i++
					vStart := i
					closeRel := strings.IndexByte(attrStr[i:], q)
					if closeRel < 0 {
						val = attrStr[vStart:]
						i = n
					} else {
						val = attrStr[vStart : i+closeRel]
						i += closeRel + 1
					}
				} else {
					vStart := i
					for i < n && !isHTMLWsByte(attrStr[i]) && attrStr[i] != '>' {
						i++
					}
					val = attrStr[vStart:i]
				}
			}
		}
		if curName == target {
			return val, true
		}
	}
	return "", false
}

func attrHasTokenLinear(attrStr, attrName, token string) bool {
	val, ok := getAttrValueLinear(attrStr, attrName)
	if !ok || val == "" {
		return false
	}
	target := asciiLowerString(token)
	for _, f := range strings.Fields(asciiLowerString(val)) {
		if f == target {
			return true
		}
	}
	return false
}

func parseHTMLTagAttrs(attrStr string) map[string]string {
	out := make(map[string]string, 4)
	n := len(attrStr)
	i := 0
	for i < n {
		for i < n && isHTMLWsByte(attrStr[i]) {
			i++
		}
		if i >= n {
			break
		}
		nameStart := i
		for i < n && isAttrNameByte(attrStr[i]) {
			i++
		}
		if i == nameStart {
			i++
			continue
		}
		curName := asciiLowerString(attrStr[nameStart:i])
		for i < n && isHTMLWsByte(attrStr[i]) {
			i++
		}
		val := ""
		if i < n && attrStr[i] == '=' {
			i++
			for i < n && isHTMLWsByte(attrStr[i]) {
				i++
			}
			if i < n {
				q := attrStr[i]
				if q == '"' || q == '\'' {
					i++
					vStart := i
					closeRel := strings.IndexByte(attrStr[i:], q)
					if closeRel < 0 {
						val = attrStr[vStart:]
						i = n
					} else {
						val = attrStr[vStart : i+closeRel]
						i += closeRel + 1
					}
				} else {
					vStart := i
					for i < n && !isHTMLWsByte(attrStr[i]) && attrStr[i] != '>' {
						i++
					}
					val = attrStr[vStart:i]
				}
			}
		}
		if _, exists := out[curName]; !exists {
			out[curName] = val
		}
	}
	return out
}

func scanNextHTMLTagQuoteAware(src string, from int, noDbl, noSgl *bool) (scannedHTMLTag, bool) {
	n := len(src)
	pos := from
	for pos < n {
		rel := strings.IndexByte(src[pos:], '<')
		if rel < 0 {
			return scannedHTMLTag{}, false
		}
		lt := pos + rel
		if lt+1 >= n {
			return scannedHTMLTag{}, false
		}
		c1 := src[lt+1]
		if c1 == '!' {
			if lt+3 < n && src[lt+2] == '-' && src[lt+3] == '-' {
				endRel := strings.Index(src[lt+4:], "-->")
				if endRel < 0 {
					return scannedHTMLTag{}, false
				}
				pos = lt + 4 + endRel + 3
				continue
			}
			gtRel := strings.IndexByte(src[lt+2:], '>')
			if gtRel < 0 {
				return scannedHTMLTag{}, false
			}
			pos = lt + 2 + gtRel + 1
			continue
		}
		if c1 == '?' {
			gtRel := strings.IndexByte(src[lt+2:], '>')
			if gtRel < 0 {
				return scannedHTMLTag{}, false
			}
			pos = lt + 2 + gtRel + 1
			continue
		}
		isClosing := false
		nameStart := lt + 1
		if c1 == '/' {
			isClosing = true
			nameStart++
		}
		if nameStart >= n || !isASCIIAlphaDOM(src[nameStart]) {
			pos = lt + 1
			continue
		}
		p := nameStart + 1
		for p < n && !isHTMLTagBoundaryByte(src[p]) {
			p++
		}
		if p >= n {
			return scannedHTMLTag{}, false
		}
		tagLower := asciiLowerString(src[nameStart:p])
		if isClosing {
			gtRel := strings.IndexByte(src[p:], '>')
			if gtRel < 0 {
				return scannedHTMLTag{}, false
			}
			return scannedHTMLTag{
				start:     lt,
				end:       p + gtRel + 1,
				tagLower:  tagLower,
				isClosing: true,
			}, true
		}

		for {
			j := p
			var quote byte
			for j < n {
				c := src[j]
				if quote != 0 {
					if qRel := strings.IndexByte(src[j:], quote); qRel >= 0 {
						j += qRel
						quote = 0
					} else {
						j = n
						break
					}
				} else {
					if c == '"' && !*noDbl && htmlquote.OpensValue(src, j) {
						quote = '"'
					} else if c == '\'' && !*noSgl && htmlquote.OpensValue(src, j) {
						quote = '\''
					} else if c == '>' {
						break
					}
				}
				j++
			}
			if j < n && src[j] == '>' {
				selfClosing := j > p && src[j-1] == '/'
				attrEnd := j
				if selfClosing {
					attrEnd = j - 1
				}
				return scannedHTMLTag{
					start:       lt,
					end:         j + 1,
					tagLower:    tagLower,
					attrs:       src[p:attrEnd],
					selfClosing: selfClosing,
				}, true
			}
			if quote == '"' {
				*noDbl = true
				continue
			}
			if quote == '\'' {
				*noSgl = true
				continue
			}
			return scannedHTMLTag{}, false
		}
	}
	return scannedHTMLTag{}, false
}

func findOpenTagLinear(htmlSrc, tagName string, pred func(string) bool, startPos int) (linearOpenTagMatch, bool) {
	tagLower := asciiLowerString(tagName)
	tLen := len(tagLower)
	n := len(htmlSrc)
	pos := startPos
	if pos < 0 {
		pos = 0
	}
	if pos >= n {
		return linearOpenTagMatch{}, false
	}
	gtRel0 := strings.IndexByte(htmlSrc[pos:], '>')
	if gtRel0 < 0 {
		return linearOpenTagMatch{}, false
	}
	cachedGt := pos + gtRel0

	for pos < n {
		ltRel := strings.IndexByte(htmlSrc[pos:], '<')
		if ltRel < 0 {
			return linearOpenTagMatch{}, false
		}
		lt := pos + ltRel
		if lt+1+tLen >= n {
			return linearOpenTagMatch{}, false
		}
		matched := true
		for k := 0; k < tLen; k++ {
			c := htmlSrc[lt+1+k]
			if c >= 'A' && c <= 'Z' {
				c += 32
			}
			if c != tagLower[k] {
				matched = false
				break
			}
		}
		afterName := lt + 1 + tLen
		if !matched || !isHTMLTagBoundaryByte(htmlSrc[afterName]) {
			pos = lt + 1
			continue
		}
		if cachedGt < afterName {
			rel := strings.IndexByte(htmlSrc[afterName:], '>')
			if rel < 0 {
				return linearOpenTagMatch{}, false
			}
			cachedGt = afterName + rel
		}
		if nextLtRel := strings.IndexByte(htmlSrc[afterName:cachedGt], '<'); nextLtRel >= 0 {
			pos = afterName + nextLtRel
			continue
		}
		selfClosing := cachedGt > afterName && htmlSrc[cachedGt-1] == '/'
		attrEnd := cachedGt
		if selfClosing {
			attrEnd = cachedGt - 1
		}
		attrStr := htmlSrc[afterName:attrEnd]
		if pred == nil || pred(attrStr) {
			return linearOpenTagMatch{
				index:       lt,
				openEnd:     cachedGt + 1,
				attrStr:     attrStr,
				selfClosing: selfClosing,
			}, true
		}
		pos = cachedGt + 1
	}
	return linearOpenTagMatch{}, false
}

func findCloseTagLinear(htmlSrc, tagLower string, startPos int) (closeStart, closeEnd int, ok bool) {
	tLen := len(tagLower)
	n := len(htmlSrc)
	pos := startPos
	if pos < 0 {
		pos = 0
	}
	for pos < n {
		ltRel := strings.IndexByte(htmlSrc[pos:], '<')
		if ltRel < 0 {
			return 0, 0, false
		}
		lt := pos + ltRel
		if lt+2+tLen >= n {
			return 0, 0, false
		}
		if htmlSrc[lt+1] != '/' {
			pos = lt + 1
			continue
		}
		matched := true
		for k := 0; k < tLen; k++ {
			c := htmlSrc[lt+2+k]
			if c >= 'A' && c <= 'Z' {
				c += 32
			}
			if c != tagLower[k] {
				matched = false
				break
			}
		}
		if !matched {
			pos = lt + 2
			continue
		}
		p := lt + 2 + tLen
		for p < n && isHTMLWsByte(htmlSrc[p]) {
			p++
		}
		if p < n && htmlSrc[p] == '>' {
			return lt, p + 1, true
		}
		pos = lt + 2
	}
	return 0, 0, false
}

func findElementInnerLinear(htmlSrc, tagName string, pred func(string) bool, startPos int) (string, bool) {
	tagLower := asciiLowerString(tagName)
	open, ok := findOpenTagLinear(htmlSrc, tagLower, pred, startPos)
	if !ok {
		return "", false
	}
	if open.selfClosing {
		return "", true
	}
	closeStart, _, okClose := findCloseTagLinear(htmlSrc, tagLower, open.openEnd)
	if !okClose {
		return "", false
	}
	return htmlSrc[open.openEnd:closeStart], true
}

func findAllElementInnersLinear(htmlSrc, tagName string, pred func(string) bool, maxItems int) []string {
	tagLower := asciiLowerString(tagName)
	var out []string
	pos := 0
	for pos < len(htmlSrc) && len(out) < maxItems {
		open, ok := findOpenTagLinear(htmlSrc, tagLower, pred, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			out = append(out, "")
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinear(htmlSrc, tagLower, open.openEnd)
		if !okClose {
			break
		}
		out = append(out, htmlSrc[open.openEnd:closeStart])
		pos = closeEnd
	}
	return out
}

const (
	// maxMetaHeadScanBytes is how much of a page is read tag by tag for <meta>. Past it, extractLateMetaContent looks
	// only at places that name the key.
	maxMetaHeadScanBytes = 120_000
	maxLateMetaTagBytes  = 8 << 10
	maxLateMetaTries     = 16
)

func extractMetaContentLinear(rawHTML, key string) string {
	src := rawHTML[:min(len(rawHTML), maxMetaHeadScanBytes)]
	if indexFoldASCII(src, "<meta") < 0 {
		return ""
	}
	targetKey := asciiLowerString(key)
	pos := 0
	var noDbl, noSgl bool
	for pos < len(src) {
		tag, ok := scanNextHTMLTagQuoteAware(src, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		pos = tag.end
		if tag.isClosing || tag.tagLower != "meta" {
			continue
		}
		attrs := parseHTMLTagAttrs(tag.attrs)
		nameVal := attrs["name"]
		if nameVal == "" {
			nameVal = attrs["property"]
		}
		if nameVal == "" {
			nameVal = attrs["itemprop"]
		}
		if asciiLowerString(nameVal) == targetKey && attrs["content"] != "" {
			clean := strings.TrimSpace(stdhtml.UnescapeString(attrs["content"]))
			if clean != "" {
				return clean
			}
		}
	}
	return ""
}

// metaContent reads one <meta> value. The search for late tags is skipped when the page has none, which is checked once:
// specs read many keys per page, and a rescan for each would make large pages slow.
func (c *htmlReadContext) metaContent(key string) string {
	if got := extractMetaContentLinear(c.rawHTML, key); got != "" || len(c.rawHTML) <= maxMetaHeadScanBytes {
		return got
	}
	if !c.lateMetaReady {
		c.lateMetaReady = true
		from := maxMetaHeadScanBytes - maxLateMetaTagBytes // a tag may cross the limit
		c.lateMetaPos = indexFoldASCII(c.rawHTML[from:], "<meta")
		if c.lateMetaPos >= 0 {
			c.lateMetaPos += from
		}
	}
	if c.lateMetaPos < 0 {
		return ""
	}
	return extractLateMetaContent(c.rawHTML, c.lateMetaPos, key)
}

// extractLateMetaContent finds a <meta> tag that starts after a very large <head> prefix, such as inlined CSS. It visits
// at most maxLateMetaTries mentions of the key and parses one bounded tag around each, so the cost stays linear.
func extractLateMetaContent(rawHTML string, from int, key string) string {
	if key == "" {
		return ""
	}
	lowerKey := asciiLowerString(key)
	pos := from
	for range maxLateMetaTries {
		rel := indexFoldASCII(rawHTML[pos:], lowerKey)
		if rel < 0 {
			return ""
		}
		at := pos + rel
		pos = at + len(key)
		windowStart := max(0, at-maxLateMetaTagBytes)
		open := strings.LastIndexByte(rawHTML[windowStart:at], '<')
		if open < 0 {
			continue
		}
		start := windowStart + open
		tagSrc := rawHTML[start:min(len(rawHTML), start+maxLateMetaTagBytes)]
		if len(tagSrc) < 5 || !strings.EqualFold(tagSrc[:5], "<meta") {
			continue
		}
		var noDbl, noSgl bool
		tag, ok := scanNextHTMLTagQuoteAware(tagSrc, 0, &noDbl, &noSgl)
		if !ok || tag.isClosing || tag.tagLower != "meta" {
			continue
		}
		attrs := parseHTMLTagAttrs(tag.attrs)
		name := attrs["name"]
		if name == "" {
			name = attrs["property"]
		}
		if name == "" {
			name = attrs["itemprop"]
		}
		if !strings.EqualFold(name, key) {
			continue
		}
		if clean := strings.TrimSpace(stdhtml.UnescapeString(attrs["content"])); clean != "" {
			return clean
		}
	}
	return ""
}

func extractAllMetaContentsLinear(rawHTML, key string) []string {
	limit := len(rawHTML)
	if limit > 160_000 {
		limit = 160_000
	}
	src := rawHTML[:limit]
	if indexFoldASCII(src, "<meta") < 0 {
		return nil
	}
	targetKey := asciiLowerString(key)
	var out []string
	seen := make(map[string]bool)
	pos := 0
	var noDbl, noSgl bool
	for pos < len(src) {
		tag, ok := scanNextHTMLTagQuoteAware(src, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		pos = tag.end
		if tag.isClosing || tag.tagLower != "meta" {
			continue
		}
		attrs := parseHTMLTagAttrs(tag.attrs)
		nameVal := attrs["name"]
		if nameVal == "" {
			nameVal = attrs["property"]
		}
		if asciiLowerString(nameVal) == targetKey && attrs["content"] != "" {
			clean := strings.TrimSpace(stdhtml.UnescapeString(attrs["content"]))
			if clean != "" && !seen[clean] {
				seen[clean] = true
				out = append(out, clean)
			}
		}
	}
	return out
}

func extractJSONLDObjects(rawHTML string, maxEntities int) []map[string]any {
	return extractJSONLDObjectsOpts(rawHTML, maxEntities, false, "")
}

// extractJSONLDObjectsOpts is extractJSONLDObjects with the P25 options: expandItemLists also visits each
// `itemListElement` entry (its `item` when present), and scriptContains (lowercase ASCII, may be "") skips scripts
// whose text lacks it before they are decoded.
func extractJSONLDObjectsOpts(rawHTML string, maxEntities int, expandItemLists bool, scriptContains string) []map[string]any {
	if indexFoldASCII(rawHTML, "application/ld") < 0 {
		return nil
	}
	capCount := maxEntities
	if capCount <= 0 {
		capCount = 100
	}
	if capCount > 250 {
		capCount = 250
	}
	src := rawHTML
	if len(src) > MaxHTMLBytes {
		src = src[:MaxHTMLBytes]
	}
	var results []map[string]any
	var pushItem func(item any, depth int)
	pushItem = func(item any, depth int) {
		if item == nil || depth > 16 || len(results) >= capCount {
			return
		}
		switch tv := item.(type) {
		case []any:
			for _, el := range tv {
				if len(results) >= capCount {
					break
				}
				pushItem(el, depth+1)
			}
		case map[string]any:
			DecodeJSONLDListStrings(tv)
			results = append(results, tv)
			if graph, isArr := tv["@graph"].([]any); isArr {
				for _, g := range graph {
					if len(results) >= capCount {
						break
					}
					pushItem(g, depth+1)
				}
			}
			if expandItemLists {
				if items, isArr := tv["itemListElement"].([]any); isArr {
					for _, el := range items {
						if len(results) >= capCount {
							break
						}
						if elMap, ok := el.(map[string]any); ok {
							if inner, hasInner := elMap["item"]; hasInner {
								pushItem(inner, depth+1)
								continue
							}
						}
						pushItem(el, depth+1)
					}
				}
			}
		}
	}

	rxType := reJSONLDScriptType()
	pos := 0
	for pos < len(src) && len(results) < capCount {
		open, ok := findOpenTagLinear(src, "script", func(attrStr string) bool {
			return rxType.MatchString(attrStr)
		}, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinear(src, "script", open.openEnd)
		if !okClose {
			break
		}
		raw := strings.TrimSpace(src[open.openEnd:closeStart])
		pos = closeEnd
		if raw == "" || len(raw) > MaxHTMLBytes {
			continue
		}
		if scriptContains != "" && indexFoldASCII(raw, scriptContains) < 0 {
			continue
		}
		parsed, okP := decodeBoundedJSON([]byte(raw), MaxHTMLBytes, MaxJSONDepth, 0)
		if !okP && strings.IndexByte(raw, '&') >= 0 {
			parsed, okP = decodeBoundedJSON([]byte(stdhtml.UnescapeString(raw)), MaxHTMLBytes, MaxJSONDepth, 0)
		}
		if !okP {
			parsed, okP = decodeBoundedJSON([]byte(repairJSONQuotes(raw)), MaxHTMLBytes, MaxJSONDepth, 0)
		}
		if okP {
			pushItem(parsed, 0)
		}
	}
	return results
}

// repairJSONQuotes escapes, in one linear pass, the quotes and control characters that a page wrote unescaped inside its
// JSON strings. A quote ends a string only when the next character that is not a space is `,`, `}`, `]` or `:`, or when
// nothing follows. The JSON-LD reader uses it only after strict decoding failed.
func repairJSONQuotes(raw string) string {
	var sb strings.Builder
	sb.Grow(len(raw) + 16)
	inStr := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case !inStr:
			inStr = c == '"'
			sb.WriteByte(c)
		case c == '\\' && i+1 < len(raw):
			sb.WriteByte(c)
			i++
			sb.WriteByte(raw[i])
		case c == '"':
			j := i + 1
			for j < len(raw) && strings.IndexByte(" \t\r\n", raw[j]) >= 0 {
				j++
			}
			if j == len(raw) || strings.IndexByte(",}]:", raw[j]) >= 0 {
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
		case c >= 0x20:
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

func jsonLDTypeString(obj map[string]any) string {
	if obj == nil {
		return ""
	}
	switch t := obj["@type"].(type) {
	case string:
		return t
	case []any:
		var parts []string
		for _, el := range t {
			if s, ok := el.(string); ok && s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ",")
	default:
		return ""
	}
}

func extractBalancedJSONAfterKeyLinear(src, keyName string) map[string]any {
	needle := `"` + keyName + `"`
	idx := strings.Index(src, needle)
	if idx < 0 {
		return nil
	}
	afterKey := idx + len(needle)
	openRel := strings.IndexByte(src[afterKey:], '{')
	if openRel < 0 {
		return nil
	}
	openIdx := afterKey + openRel
	sliced, ok := sliceBalancedJSONLinear(src, openIdx, 120_000, MaxHydrationDepth)
	if !ok {
		return nil
	}
	parsed, okP := decodeBoundedJSON([]byte(sliced), 120_000, MaxHydrationDepth, 0)
	if !okP {
		return nil
	}
	obj, _ := parsed.(map[string]any)
	return obj
}

func stripScriptsAndStylesLinear(rawHTML string) string {
	return stripHTMLDropTagsLinear(rawHTML, map[string]bool{
		"script": true,
		"style":  true,
		"svg":    true,
		"iframe": true,
		"object": true,
		"embed":  true,
	})
}

func stripScriptsStylesNoscriptLinear(rawHTML string) string {
	return stripHTMLDropTagsLinear(rawHTML, map[string]bool{
		"script":   true,
		"style":    true,
		"noscript": true,
	})
}

func stripHTMLDropTagsLinear(rawHTML string, dropTags map[string]bool) string {
	src := rawHTML
	if len(src) > MaxHTMLBytes {
		src = src[:MaxHTMLBytes]
	}
	if len(dropTags) == 0 || strings.IndexByte(src, '<') < 0 {
		return src
	}
	var sb strings.Builder
	last := 0
	pos := 0
	var noDbl, noSgl bool
	for pos < len(src) {
		tag, ok := scanNextHTMLTagQuoteAware(src, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		if !tag.isClosing && dropTags[tag.tagLower] {
			sb.WriteString(src[last:tag.start])
			if tag.selfClosing || voidTagsDOM[tag.tagLower] {
				last = tag.end
				pos = tag.end
				continue
			}
			_, closeEnd, okClose := findCloseTagLinear(src, tag.tagLower, tag.end)
			if !okClose {
				last = len(src)
				break
			}
			last = closeEnd
			pos = closeEnd
			continue
		}
		pos = tag.end
	}
	if last == 0 {
		return src
	}
	if last < len(src) {
		sb.WriteString(src[last:])
	}
	return sb.String()
}

// ── Bounded HTML5 DOM & CSS Selector Engine (1:1 parity with internal/extract/html_dom.go) ──────

type domNodeKind uint8

const (
	nodeDocumentDOM domNodeKind = iota
	nodeElementDOM
	nodeTextDOM
)

type visitBudgetDOM struct {
	remaining int
}

type domNodeDOM struct {
	kind      domNodeKind
	name      string
	attribs   map[string]string
	attrOrder []string
	data      string

	parent   *domNodeDOM
	prev     *domNodeDOM
	next     *domNodeDOM
	children []*domNodeDOM

	rawTextCached      string
	hasRawTextCached   bool
	entityBracket      bool // text with a "]" that the page wrote as an entity
	cleanTextCached    string
	hasCleanTextCached bool
}

var strippedTextTagsDOM = map[string]bool{
	"script": true, "style": true, "noscript": true, "template": true,
	"svg": true, "xmp": true, "plaintext": true, "textarea": true,
}

var voidTagsDOM = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true,
	"hr": true, "img": true, "input": true, "keygen": true, "link": true,
	"meta": true, "param": true, "source": true, "track": true, "wbr": true,
}

var blockBoundaryTagsDOM = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "br": true,
	"caption": true, "dd": true, "details": true, "div": true, "dl": true,
	"dt": true, "fieldset": true, "figcaption": true, "figure": true, "footer": true,
	"form": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true,
	"h6": true, "header": true, "hr": true, "li": true, "main": true,
	"nav": true, "ol": true, "p": true, "pre": true, "section": true,
	"summary": true, "table": true, "tbody": true, "td": true, "tfoot": true,
	"th": true, "thead": true, "tr": true, "ul": true,
}

var rawTextSerializerParentsDOM = map[string]bool{
	"style": true, "script": true, "xmp": true, "iframe": true,
	"noembed": true, "noframes": true, "plaintext": true, "noscript": true,
}

var pCloseTriggersDOM = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true,
	"details": true, "div": true, "dl": true, "fieldset": true,
	"figcaption": true, "figure": true, "footer": true, "form": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hgroup": true, "hr": true, "main": true, "menu": true,
	"nav": true, "ol": true, "p": true, "pre": true, "section": true,
	"table": true, "ul": true,
}

var tableStructureTagsDOM = map[string]bool{
	"table": true, "thead": true, "tbody": true, "tfoot": true,
	"tr": true, "td": true, "th": true, "caption": true, "colgroup": true,
}

type attrMatcherDOM struct {
	name       string
	op         string
	value      string
	ignoreCase bool
}

type compoundStepDOM struct {
	tag        string
	hasTagName bool
	ids        []string
	classes    []string
	attrs      []attrMatcherDOM
}

type selectorStepDOM struct {
	combinatorFromPrev byte
	compound           compoundStepDOM
}

type chainMemoDOM struct {
	step []map[*domNodeDOM]bool
	anc  []map[*domNodeDOM]bool
}

type walkDirectiveDOM uint8

const (
	walkContinueDOM walkDirectiveDOM = iota
	walkSkipDOM
	walkStopDOM
)

type htmlNode struct {
	tag    string
	node   *domNodeDOM
	budget *visitBudgetDOM
}

type htmlDoc struct {
	// tableNodes keeps evalHTMLTable matches per scope and selector, so a spec that reads the first, second, ... table
	// of a page spends one scan of the visit budget instead of one per table.
	tableNodes map[string][]*htmlNode
	htmlNode
}

func isSimpleASCIIIdentCharDOM(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
		(ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == ':'
}

func isSimpleIdentCharNoColonDOM(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
		(ch >= '0' && ch <= '9') || ch == '-' || ch == '_'
}

func splitSelectorGroupsDOM(raw string) ([]string, bool) {
	var groups []string
	bracketDepth := 0
	var quoteChar byte
	start := 0
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if ch == '\\' {
			i++
			continue
		}
		if quoteChar != 0 {
			if ch == quoteChar {
				quoteChar = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quoteChar = ch
			continue
		}
		if ch == '[' {
			bracketDepth++
			continue
		}
		if ch == ']' {
			if bracketDepth == 0 {
				return nil, false
			}
			bracketDepth--
			continue
		}
		if ch == ',' && bracketDepth == 0 {
			part := strings.TrimSpace(raw[start:i])
			if part == "" {
				return nil, false
			}
			groups = append(groups, part)
			if len(groups) > maxSelectorGroupsDOM {
				return nil, false
			}
			start = i + 1
		}
	}
	if quoteChar != 0 || bracketDepth != 0 {
		return nil, false
	}
	tail := strings.TrimSpace(raw[start:])
	if tail == "" {
		return nil, false
	}
	groups = append(groups, tail)
	if len(groups) > maxSelectorGroupsDOM {
		return nil, false
	}
	return groups, true
}

func parseAttrSelectorDOM(src string, openBracketIdx int) (attrMatcherDOM, int, bool) {
	n := len(src)
	p := openBracketIdx + 1
	for p < n && src[p] <= ' ' {
		p++
	}
	nameStart := p
	for p < n && (isSimpleASCIIIdentCharDOM(src[p]) || src[p] == '.') {
		p++
	}
	if p == nameStart {
		return attrMatcherDOM{}, 0, false
	}
	attrName := asciiLowerString(src[nameStart:p])
	for p < n && src[p] <= ' ' {
		p++
	}
	if p >= n {
		return attrMatcherDOM{}, 0, false
	}
	if src[p] == ']' {
		return attrMatcherDOM{name: attrName, op: "exists"}, p + 1, true
	}
	var op string
	c0 := src[p]
	if c0 == '=' {
		op = "="
		p++
	} else if p+1 < n && src[p+1] == '=' && (c0 == '*' || c0 == '^' || c0 == '$' || c0 == '~' || c0 == '|') {
		op = src[p : p+2]
		p += 2
	}
	if op == "" {
		return attrMatcherDOM{}, 0, false
	}
	for p < n && src[p] <= ' ' {
		p++
	}
	if p >= n {
		return attrMatcherDOM{}, 0, false
	}
	var value string
	q := src[p]
	if q == '"' || q == '\'' {
		p++
		var sb strings.Builder
		closed := false
		for p < n {
			ch := src[p]
			if ch == '\\' && p+1 < n {
				sb.WriteByte(src[p+1])
				p += 2
				continue
			}
			if ch == q {
				closed = true
				p++
				break
			}
			sb.WriteByte(ch)
			p++
		}
		if !closed {
			return attrMatcherDOM{}, 0, false
		}
		value = sb.String()
	} else {
		valStart := p
		for p < n && src[p] > ' ' && src[p] != ']' {
			p++
		}
		value = src[valStart:p]
	}
	for p < n && src[p] <= ' ' {
		p++
	}
	ignoreCase := false
	if p < n && (src[p] == 'i' || src[p] == 'I') {
		afterFlag := p + 1
		if afterFlag < n && (src[afterFlag] <= ' ' || src[afterFlag] == ']') {
			ignoreCase = true
			p = afterFlag
			for p < n && src[p] <= ' ' {
				p++
			}
		}
	}
	if p >= n || src[p] != ']' {
		return attrMatcherDOM{}, 0, false
	}
	if ignoreCase {
		value = strings.ToLower(value)
	}
	return attrMatcherDOM{name: attrName, op: op, value: value, ignoreCase: ignoreCase}, p + 1, true
}

func readSimpleIdentDOM(src string, startIdx int) (string, int, bool) {
	n := len(src)
	p := startIdx
	var sb strings.Builder
	for p < n {
		ch := src[p]
		if ch == '\\' && p+1 < n {
			_, width := utf8.DecodeRuneInString(src[p+1:])
			sb.WriteString(src[p+1 : p+1+width])
			p += 1 + width
			continue
		}
		if isSimpleIdentCharNoColonDOM(ch) {
			sb.WriteByte(ch)
			p++
			continue
		}
		break
	}
	if sb.Len() == 0 {
		return "", 0, false
	}
	return sb.String(), p, true
}

func parseSingleSelectorChainDOM(groupSrc string) ([]selectorStepDOM, bool) {
	var steps []selectorStepDOM
	n := len(groupSrc)
	p := 0
	for p < n && groupSrc[p] <= ' ' {
		p++
	}
	var pendingCombinator byte
	if p < n && (groupSrc[p] == '>' || groupSrc[p] == '+') {
		if groupSrc[p] != '>' {
			return nil, false
		}
		pendingCombinator = '>'
		p++
		for p < n && groupSrc[p] <= ' ' {
			p++
		}
		if p >= n {
			return nil, false
		}
	}
	for p < n {
		var tag string
		hasTagName := false
		hasExplicitUniversal := false
		var ids []string
		var classes []string
		var attrs []attrMatcherDOM

		if groupSrc[p] == '*' {
			hasExplicitUniversal = true
			p++
		} else {
			firstCh := groupSrc[p]
			if (firstCh >= 'a' && firstCh <= 'z') || (firstCh >= 'A' && firstCh <= 'Z') {
				ident, nextIdx, ok := readSimpleIdentDOM(groupSrc, p)
				if !ok {
					return nil, false
				}
				tag = asciiLowerString(ident)
				hasTagName = true
				p = nextIdx
			}
		}
		for p < n {
			ch := groupSrc[p]
			if ch == '#' {
				idIdent, nextIdx, ok := readSimpleIdentDOM(groupSrc, p+1)
				if !ok {
					return nil, false
				}
				ids = append(ids, idIdent)
				p = nextIdx
			} else if ch == '.' {
				clsIdent, nextIdx, ok := readSimpleIdentDOM(groupSrc, p+1)
				if !ok {
					return nil, false
				}
				classes = append(classes, clsIdent)
				p = nextIdx
			} else if ch == '[' {
				m, nextIdx, ok := parseAttrSelectorDOM(groupSrc, p)
				if !ok {
					return nil, false
				}
				attrs = append(attrs, m)
				p = nextIdx
			} else {
				break
			}
		}
		if !hasTagName && !hasExplicitUniversal && len(ids) == 0 && len(classes) == 0 && len(attrs) == 0 {
			return nil, false
		}
		steps = append(steps, selectorStepDOM{
			combinatorFromPrev: pendingCombinator,
			compound: compoundStepDOM{
				tag: tag, hasTagName: hasTagName, ids: ids, classes: classes, attrs: attrs,
			},
		})
		if len(steps) > maxCombinatorStepsDOM {
			return nil, false
		}
		sawSpace := false
		for p < n && groupSrc[p] <= ' ' {
			sawSpace = true
			p++
		}
		if p >= n {
			break
		}
		combCh := groupSrc[p]
		if combCh == '>' || combCh == '+' {
			pendingCombinator = combCh
			p++
			for p < n && groupSrc[p] <= ' ' {
				p++
			}
			if p >= n {
				return nil, false
			}
		} else if sawSpace {
			pendingCombinator = ' '
		} else {
			return nil, false
		}
	}
	if len(steps) == 0 {
		return nil, false
	}
	return steps, true
}

func parseSelectorDOM(selector string) ([][]selectorStepDOM, bool) {
	trimmed := strings.TrimSpace(selector)
	if trimmed == "" || len(trimmed) > maxSelectorCharsDOM {
		return nil, false
	}
	rawGroups, ok := splitSelectorGroupsDOM(trimmed)
	if !ok {
		return nil, false
	}
	chains := make([][]selectorStepDOM, 0, len(rawGroups))
	for _, g := range rawGroups {
		chain, okChain := parseSingleSelectorChainDOM(g)
		if !okChain {
			return nil, false
		}
		chains = append(chains, chain)
	}
	return chains, true
}

func hasClassTokenDOM(classAttr, target string) bool {
	if classAttr == "" || target == "" {
		return false
	}
	tLen := len(target)
	searchFrom := 0
	for searchFrom <= len(classAttr)-tLen {
		rel := strings.Index(classAttr[searchFrom:], target)
		if rel < 0 {
			return false
		}
		pos := searchFrom + rel
		beforeOK := pos == 0 || classAttr[pos-1] <= ' '
		afterIdx := pos + tLen
		afterOK := afterIdx == len(classAttr) || classAttr[afterIdx] <= ' '
		if beforeOK && afterOK {
			return true
		}
		searchFrom = pos + 1
	}
	return false
}

func matchesAttrDOM(el *domNodeDOM, m attrMatcherDOM) bool {
	if el.attribs == nil {
		return false
	}
	rawVal, exists := el.attribs[m.name]
	if !exists {
		return false
	}
	if m.op == "exists" {
		return true
	}
	actual := rawVal
	if m.ignoreCase {
		actual = strings.ToLower(rawVal)
	}
	expected := m.value
	switch m.op {
	case "=":
		return actual == expected
	case "*=":
		return expected != "" && strings.Contains(actual, expected)
	case "^=":
		return expected != "" && strings.HasPrefix(actual, expected)
	case "$=":
		return expected != "" && strings.HasSuffix(actual, expected)
	case "~=":
		return expected != "" && hasClassTokenDOM(actual, expected)
	case "|=":
		return actual == expected || strings.HasPrefix(actual, expected+"-")
	default:
		return false
	}
}

func matchesCompoundDOM(el *domNodeDOM, c compoundStepDOM) bool {
	if c.hasTagName && el.name != c.tag {
		return false
	}
	if len(c.ids) > 0 {
		if el.attribs == nil {
			return false
		}
		elID, ok := el.attribs["id"]
		if !ok {
			return false
		}
		for _, id := range c.ids {
			if elID != id {
				return false
			}
		}
	}
	if len(c.classes) > 0 {
		if el.attribs == nil {
			return false
		}
		cls := el.attribs["class"]
		if cls == "" {
			return false
		}
		for _, token := range c.classes {
			if !hasClassTokenDOM(cls, token) {
				return false
			}
		}
	}
	for _, attr := range c.attrs {
		if !matchesAttrDOM(el, attr) {
			return false
		}
	}
	return true
}

func prevElementSiblingDOM(el *domNodeDOM) *domNodeDOM {
	cur := el.prev
	for cur != nil {
		if cur.kind == nodeElementDOM {
			return cur
		}
		cur = cur.prev
	}
	return nil
}

func hasMatchingAncestorDOM(el *domNodeDOM, steps []selectorStepDOM, prevStepIdx int, scopeRoot *domNodeDOM, memo *chainMemoDOM) bool {
	p := el.parent
	if p == nil || p == scopeRoot.parent || p.kind != nodeElementDOM {
		return false
	}
	ancMap := memo.anc[prevStepIdx]
	if hit, ok := ancMap[p]; ok {
		return hit
	}
	var path []*domNodeDOM
	res := false
	for p != nil && p != scopeRoot.parent && p.kind == nodeElementDOM {
		if cached, ok := ancMap[p]; ok {
			res = cached
			break
		}
		path = append(path, p)
		if p == scopeRoot {
			break
		}
		p = p.parent
	}
	for i := len(path) - 1; i >= 0; i-- {
		node := path[i]
		if !res {
			res = matchesChainAtStepDOM(node, steps, prevStepIdx, scopeRoot, memo)
		}
		ancMap[node] = res
	}
	return res
}

func matchesChainAtStepDOM(el *domNodeDOM, steps []selectorStepDOM, stepIdx int, scopeRoot *domNodeDOM, memo *chainMemoDOM) bool {
	if len(steps) == 1 {
		// The walk visits each element once, so a single-step chain can never hit the memo: skip the map writes.
		return matchesCompoundDOM(el, steps[0].compound) && (steps[0].combinatorFromPrev != '>' || el.parent == scopeRoot)
	}
	stepMap := memo.step[stepIdx]
	if existing, ok := stepMap[el]; ok {
		return existing
	}
	step := steps[stepIdx]
	if !matchesCompoundDOM(el, step.compound) {
		stepMap[el] = false
		return false
	}
	if stepIdx == 0 {
		ok := true
		if step.combinatorFromPrev == '>' {
			ok = el.parent == scopeRoot
		}
		stepMap[el] = ok
		return ok
	}
	switch step.combinatorFromPrev {
	case '>':
		parent := el.parent
		if parent == nil || parent == scopeRoot.parent || parent.kind != nodeElementDOM {
			stepMap[el] = false
			return false
		}
		ok := matchesChainAtStepDOM(parent, steps, stepIdx-1, scopeRoot, memo)
		stepMap[el] = ok
		return ok
	case '+':
		prev := prevElementSiblingDOM(el)
		if prev == nil {
			stepMap[el] = false
			return false
		}
		ok := matchesChainAtStepDOM(prev, steps, stepIdx-1, scopeRoot, memo)
		stepMap[el] = ok
		return ok
	default:
		ok := hasMatchingAncestorDOM(el, steps, stepIdx-1, scopeRoot, memo)
		stepMap[el] = ok
		return ok
	}
}

func isASCIIOrUnicodeWhitespaceRuneDOM(r rune) bool {
	return r <= 0x20 || r == 0x00A0 || r == 0x1680 || (r >= 0x2000 && r <= 0x200A) ||
		r == 0x2028 || r == 0x2029 || r == 0x202F || r == 0x205F || r == 0x3000 || r == 0xFEFF
}

func stripTrailingColonsAndWhitespaceDOM(s string) string {
	end := len(s)
	for end > 0 {
		r, width := utf8.DecodeLastRuneInString(s[:end])
		if r == ':' || r == '：' || isASCIIOrUnicodeWhitespaceRuneDOM(r) {
			end -= width
		} else {
			break
		}
	}
	start := 0
	for start < end {
		r, width := utf8.DecodeRuneInString(s[start:end])
		if isASCIIOrUnicodeWhitespaceRuneDOM(r) {
			start += width
		} else {
			break
		}
	}
	return s[start:end]
}

func collapseAndTrimWhitespaceDOM(raw string) string {
	if raw == "" {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(raw))
	inSpace := true
	chunkStart := -1
	i := 0
	for i < len(raw) {
		b := raw[i]
		if b < 0x80 {
			if b <= 0x20 {
				if chunkStart >= 0 {
					if sb.Len() > 0 {
						sb.WriteByte(' ')
					}
					sb.WriteString(raw[chunkStart:i])
					chunkStart = -1
				}
				inSpace = true
			} else if inSpace {
				chunkStart = i
				inSpace = false
			}
			i++
			continue
		}
		r, width := utf8.DecodeRuneInString(raw[i:])
		if isASCIIOrUnicodeWhitespaceRuneDOM(r) {
			if chunkStart >= 0 {
				if sb.Len() > 0 {
					sb.WriteByte(' ')
				}
				sb.WriteString(raw[chunkStart:i])
				chunkStart = -1
			}
			inSpace = true
		} else if inSpace {
			chunkStart = i
			inSpace = false
		}
		i += width
	}
	if chunkStart >= 0 {
		if sb.Len() > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(raw[chunkStart:])
	}
	return sb.String()
}

func isSimpleLeafTextElementDOM(node *domNodeDOM) bool {
	if node.kind != nodeElementDOM || strippedTextTagsDOM[node.name] {
		return false
	}
	for _, child := range node.children {
		if child.kind != nodeTextDOM {
			return false
		}
	}
	return true
}

func leafTextContentDOM(node *domNodeDOM) string {
	if len(node.children) == 0 {
		return ""
	}
	if len(node.children) == 1 {
		return node.children[0].data
	}
	var sb strings.Builder
	for _, ch := range node.children {
		sb.WriteString(ch.data)
	}
	return sb.String()
}

type textEvalFrameDOM struct {
	target   *domNodeDOM
	childIdx int
	chunks   []string
}

const maxCachedNodeTextBytesDOM = 16384

func computeRawNodeTextCachedDOM(node *domNodeDOM, budget *visitBudgetDOM) string {
	if node.hasRawTextCached {
		return node.rawTextCached
	}
	if node.kind == nodeElementDOM && strippedTextTagsDOM[node.name] {
		node.rawTextCached = ""
		node.hasRawTextCached = true
		return ""
	}
	var rootResult string
	stack := []textEvalFrameDOM{{target: node, childIdx: 0}}
	for len(stack) > 0 {
		topIdx := len(stack) - 1
		top := &stack[topIdx]
		children := top.target.children
		if top.childIdx >= len(children) || budget.remaining <= 0 {
			joined := ""
			if len(top.chunks) == 1 {
				joined = top.chunks[0]
			} else if len(top.chunks) > 1 {
				joined = strings.Join(top.chunks, "")
				budget.remaining -= len(joined) / 512
			}
			finishedTarget := top.target
			if len(joined) <= maxCachedNodeTextBytesDOM {
				finishedTarget.rawTextCached = joined
				finishedTarget.hasRawTextCached = true
			}
			stack = stack[:topIdx]
			if len(stack) == 0 {
				rootResult = joined
			} else {
				parentFrame := &stack[len(stack)-1]
				isBlock := finishedTarget.kind == nodeElementDOM && blockBoundaryTagsDOM[finishedTarget.name]
				if isBlock {
					parentFrame.chunks = append(parentFrame.chunks, " ")
				}
				if joined != "" {
					parentFrame.chunks = append(parentFrame.chunks, joined)
				}
				if isBlock {
					parentFrame.chunks = append(parentFrame.chunks, " ")
				}
			}
			continue
		}
		budget.remaining--
		child := children[top.childIdx]
		top.childIdx++
		if child.kind == nodeTextDOM {
			if child.data != "" {
				top.chunks = append(top.chunks, child.data)
			}
			continue
		}
		if child.kind != nodeElementDOM {
			continue
		}
		tagLower := child.name
		if strippedTextTagsDOM[tagLower] {
			continue
		}
		if tagLower == "br" || tagLower == "hr" {
			top.chunks = append(top.chunks, " ")
			continue
		}
		if child.hasRawTextCached {
			isBlock := blockBoundaryTagsDOM[tagLower]
			if isBlock {
				top.chunks = append(top.chunks, " ")
			}
			if child.rawTextCached != "" {
				top.chunks = append(top.chunks, child.rawTextCached)
			}
			if isBlock {
				top.chunks = append(top.chunks, " ")
			}
			continue
		}
		stack = append(stack, textEvalFrameDOM{target: child, childIdx: 0})
	}
	return rootResult
}

func extractCleanNodeTextDOM(node *domNodeDOM, budget *visitBudgetDOM) string {
	if node.hasCleanTextCached {
		return node.cleanTextCached
	}
	if budget.remaining <= 0 {
		return ""
	}
	if node.kind == nodeElementDOM && strippedTextTagsDOM[node.name] {
		node.cleanTextCached = ""
		node.hasCleanTextCached = true
		return ""
	}
	var clean string
	if isSimpleLeafTextElementDOM(node) {
		budget.remaining--
		clean = collapseAndTrimWhitespaceDOM(leafTextContentDOM(node))
	} else {
		raw := computeRawNodeTextCachedDOM(node, budget)
		if raw != "" {
			clean = collapseAndTrimWhitespaceDOM(raw)
		}
	}
	if len(clean) <= maxCachedNodeTextBytesDOM {
		node.cleanTextCached = clean
		node.hasCleanTextCached = true
	}
	return clean
}

func stripNULAndZeroEntitiesDOM(s string) string {
	hasNUL := strings.IndexByte(s, 0) >= 0
	hasNumEnt := strings.Contains(s, "&#")
	if !hasNUL && !hasNumEnt {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	i := 0
	n := len(s)
	for i < n {
		c := s[i]
		if c == 0 {
			i++
			continue
		}
		if c == '&' && i+3 < n && s[i+1] == '#' {
			p := i + 2
			if s[p] == 'x' || s[p] == 'X' {
				p++
				zStart := p
				for p < n && s[p] == '0' {
					p++
				}
				if p > zStart && p < n && s[p] == ';' {
					i = p + 1
					continue
				}
			} else if s[p] == '0' {
				for p < n && s[p] == '0' {
					p++
				}
				if p < n && s[p] == ';' {
					i = p + 1
					continue
				}
			}
		}
		sb.WriteByte(c)
		i++
	}
	return sb.String()
}

func decodeHTMLEntitiesSafeDOM(s string) string {
	if strings.IndexByte(s, '&') < 0 {
		return s
	}
	dec := stdhtml.UnescapeString(s)
	if strings.IndexByte(dec, 0) >= 0 {
		dec = strings.ReplaceAll(dec, "\x00", "")
	}
	return dec
}

// decodeHTMLAttrDOM decodes the entities of an attribute value. As in browsers, a name without its ";" counts only when
// no letter, digit or "=" follows: "?v=1&currentTime=45&section=2" is a query, not "¤tTime" and "§ion".
func decodeHTMLAttrDOM(s string) string {
	if strings.IndexByte(s, '&') < 0 {
		return s
	}
	var sb strings.Builder
	from := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '&' {
			continue
		}
		end := i + 1
		for end < len(s) && isEntityNameByteDOM(s[end]) {
			end++
		}
		if end == i+1 {
			continue // "&#39;" or a bare "&"
		}
		named := end < len(s) && s[end] == ';' || (end == len(s) || s[end] != '=') && utf8.RuneCountInString(stdhtml.UnescapeString(s[i:end])) == 1
		if !named {
			sb.WriteString(decodeHTMLEntitiesSafeDOM(s[from:i]))
			sb.WriteString(s[i:end])
			from = end
		}
		i = end - 1
	}
	sb.WriteString(decodeHTMLEntitiesSafeDOM(s[from:]))
	return sb.String()
}

func isEntityNameByteDOM(b byte) bool {
	return isASCIIAlphaDOM(b) || b >= '0' && b <= '9'
}

func isTagNameBoundaryDOM(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' || b == '\v' || b == '/' || b == '>'
}

func isHTMLSpaceDOM(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func isASCIIAlphaDOM(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func appendChildLinearDOM(parent, child *domNodeDOM) {
	siblings := parent.children
	var prev *domNodeDOM
	if len(siblings) > 0 {
		prev = siblings[len(siblings)-1]
	}
	child.parent = parent
	child.prev = prev
	child.next = nil
	if prev != nil {
		prev.next = child
	}
	parent.children = append(siblings, child)
}

func isInForeignContextDOM(stack []*domNodeDOM) bool {
	for i := len(stack) - 1; i >= 1; i-- {
		nm := stack[i].name
		if nm == "svg" || nm == "math" {
			return true
		}
	}
	return false
}

func shouldAutoCloseTopTagDOM(topTag, newTag string) bool {
	if topTag == "p" && pCloseTriggersDOM[newTag] {
		return true
	}
	switch newTag {
	case "li":
		return topTag == "li"
	case "dt", "dd":
		return topTag == "dt" || topTag == "dd" || topTag == "p"
	case "td":
		return topTag == "td" || topTag == "th" || topTag == "thead" || topTag == "p"
	case "th":
		return topTag == "th" || topTag == "td" || topTag == "p"
	case "tr":
		return topTag == "tr" || topTag == "th" || topTag == "td" || topTag == "p"
	case "thead", "tbody", "tfoot":
		return topTag == "td" || topTag == "th" || topTag == "tr" ||
			topTag == "thead" || topTag == "tbody" || topTag == "tfoot" || topTag == "p"
	case "option":
		return topTag == "option"
	case "optgroup":
		return topTag == "option" || topTag == "optgroup"
	case "rt", "rp":
		return topTag == "rt" || topTag == "rp"
	default:
		return false
	}
}

func autoCloseImplicitOpenTagsDOM(stack *[]*domNodeDOM, newTag string) {
	for len(*stack) > 1 {
		top := (*stack)[len(*stack)-1].name
		if !shouldAutoCloseTopTagDOM(top, newTag) {
			break
		}
		*stack = (*stack)[:len(*stack)-1]
	}
}

func scanRawElementCloseDOM(html string, from int, tagLower string) (innerEnd int, afterClose int) {
	n := len(html)
	tLen := len(tagLower)
	pos := from
	for pos < n {
		rel := strings.IndexByte(html[pos:], '<')
		if rel < 0 {
			return n, n
		}
		lt := pos + rel
		if lt+2+tLen >= n || html[lt+1] != '/' {
			pos = lt + 1
			continue
		}
		matched := true
		for k := 0; k < tLen; k++ {
			c := html[lt+2+k]
			if c >= 'A' && c <= 'Z' {
				c += 32
			}
			if c != tagLower[k] {
				matched = false
				break
			}
		}
		afterName := lt + 2 + tLen
		if !matched || !isTagNameBoundaryDOM(html[afterName]) {
			pos = lt + 2
			continue
		}
		gtRel := strings.IndexByte(html[afterName:], '>')
		if gtRel < 0 {
			return lt, n
		}
		return lt, afterName + gtRel + 1
	}
	return n, n
}

func parseOpenTagAttribsDOM(html string, p int) (attribs map[string]string, order []string, selfClosing bool, afterGt int, ok bool) {
	n := len(html)
	for p < n {
		for p < n && isHTMLSpaceDOM(html[p]) {
			p++
		}
		if p >= n {
			return nil, nil, false, n, false
		}
		if html[p] == '>' {
			return attribs, order, false, p + 1, true
		}
		if html[p] == '/' {
			p++
			if p < n && html[p] == '>' {
				return attribs, order, true, p + 1, true
			}
			continue
		}
		nameStart := p
		for p < n && !isHTMLSpaceDOM(html[p]) && html[p] != '=' && html[p] != '>' && html[p] != '/' {
			p++
		}
		if p == nameStart {
			p++
			continue
		}
		attrName := asciiLowerString(html[nameStart:p])
		for p < n && isHTMLSpaceDOM(html[p]) {
			p++
		}
		attrVal := ""
		if p < n && html[p] == '=' {
			p++
			for p < n && isHTMLSpaceDOM(html[p]) {
				p++
			}
			if p >= n {
				return nil, nil, false, n, false
			}
			q := html[p]
			if q == '"' || q == '\'' {
				p++
				valStart := p
				closeRel := strings.IndexByte(html[p:], q)
				if closeRel < 0 {
					return nil, nil, false, n, false
				}
				attrVal = decodeHTMLAttrDOM(html[valStart : p+closeRel])
				p += closeRel + 1
			} else {
				valStart := p
				for p < n && !isHTMLSpaceDOM(html[p]) && html[p] != '>' {
					p++
				}
				if p >= n {
					return nil, nil, false, n, false
				}
				attrVal = decodeHTMLAttrDOM(html[valStart:p])
			}
		}
		if attribs == nil {
			attribs = make(map[string]string, 4)
		}
		if _, exists := attribs[attrName]; !exists {
			attribs[attrName] = attrVal
			order = append(order, attrName)
		}
	}
	return nil, nil, false, n, false
}

func buildBoundedDocumentDOM(html string) *domNodeDOM {
	root := &domNodeDOM{kind: nodeDocumentDOM}
	stack := []*domNodeDOM{root}
	nodeCount := 0
	overflowDepth := 0
	overflowEvents := 0
	overflowInForeign := false
	halted := false
	var coalescedBufs map[*domNodeDOM][]byte
	var coalescedOrder []*domNodeDOM

	emitText := func(raw string, decode bool) {
		if halted || raw == "" {
			return
		}
		txt := raw
		if decode {
			txt = decodeHTMLEntitiesSafeDOM(raw)
		}
		if txt == "" {
			return
		}
		entityBracket := len(txt) != len(raw) && strings.Count(txt, "]") > strings.Count(raw, "]")
		parent := stack[len(stack)-1]
		siblings := parent.children
		if len(siblings) > 0 && siblings[len(siblings)-1].kind == nodeTextDOM {
			last := siblings[len(siblings)-1]
			if coalescedBufs == nil {
				coalescedBufs = make(map[*domNodeDOM][]byte)
			}
			buf, exists := coalescedBufs[last]
			if !exists {
				buf = make([]byte, 0, len(last.data)+len(txt)+64)
				buf = append(buf, last.data...)
				coalescedOrder = append(coalescedOrder, last)
			}
			coalescedBufs[last] = append(buf, txt...)
			last.entityBracket = last.entityBracket || entityBracket
			return
		}
		if nodeCount >= maxNodesDOM {
			halted = true
			return
		}
		appendChildLinearDOM(parent, &domNodeDOM{kind: nodeTextDOM, data: txt, entityBracket: entityBracket})
		nodeCount++
	}

	n := len(html)
	i := 0
	nextStdCommentClose := -2
	nextBangCommentClose := -2
	nextCDATAClose := -2

	for i < n && !halted {
		ltRel := strings.IndexByte(html[i:], '<')
		if ltRel < 0 {
			emitText(html[i:], true)
			break
		}
		if ltRel > 0 {
			emitText(html[i:i+ltRel], true)
			if halted {
				break
			}
		}
		lt := i + ltRel
		if lt+1 >= n {
			emitText("<", false)
			break
		}
		c1 := html[lt+1]
		if c1 == '!' {
			if lt+3 < n && html[lt+2] == '-' && html[lt+3] == '-' {
				bodyStart := lt + 4
				if bodyStart < n && html[bodyStart] == '>' {
					i = bodyStart + 1
					continue
				}
				if bodyStart+1 < n && html[bodyStart] == '-' && html[bodyStart+1] == '>' {
					i = bodyStart + 2
					continue
				}
				if nextStdCommentClose != -1 && nextStdCommentClose < bodyStart {
					rel := strings.Index(html[bodyStart:], "-->")
					if rel < 0 {
						nextStdCommentClose = -1
					} else {
						nextStdCommentClose = bodyStart + rel
					}
				}
				if nextBangCommentClose != -1 && nextBangCommentClose < bodyStart {
					rel := strings.Index(html[bodyStart:], "--!>")
					if rel < 0 {
						nextBangCommentClose = -1
					} else {
						nextBangCommentClose = bodyStart + rel
					}
				}
				if nextStdCommentClose < 0 && nextBangCommentClose < 0 {
					break
				}
				if nextStdCommentClose >= 0 && (nextBangCommentClose < 0 || nextStdCommentClose <= nextBangCommentClose) {
					i = nextStdCommentClose + 3
				} else {
					i = nextBangCommentClose + 4
				}
				continue
			}
			if lt+9 <= n && strings.HasPrefix(html[lt+2:], "[CDATA[") {
				bodyStart := lt + 9
				if nextCDATAClose != -1 && nextCDATAClose < bodyStart {
					rel := strings.Index(html[bodyStart:], "]]>")
					if rel < 0 {
						nextCDATAClose = -1
					} else {
						nextCDATAClose = bodyStart + rel
					}
				}
				if nextCDATAClose < 0 {
					if isInForeignContextDOM(stack) {
						emitText(html[bodyStart:], false)
					}
					break
				}
				if isInForeignContextDOM(stack) {
					emitText(html[bodyStart:nextCDATAClose], false)
				}
				i = nextCDATAClose + 3
				continue
			}
			gtRel := strings.IndexByte(html[lt+2:], '>')
			if gtRel < 0 {
				break
			}
			i = lt + 2 + gtRel + 1
			continue
		}
		if c1 == '?' {
			gtRel := strings.IndexByte(html[lt+2:], '>')
			if gtRel < 0 {
				break
			}
			i = lt + 2 + gtRel + 1
			continue
		}
		if c1 == '/' {
			if lt+2 >= n {
				emitText("</", false)
				break
			}
			if html[lt+2] == '>' {
				i = lt + 3
				continue
			}
			if !isASCIIAlphaDOM(html[lt+2]) {
				gtRel := strings.IndexByte(html[lt+2:], '>')
				if gtRel < 0 {
					break
				}
				i = lt + 2 + gtRel + 1
				continue
			}
			nameStart := lt + 2
			p := nameStart + 1
			for p < n && !isTagNameBoundaryDOM(html[p]) {
				p++
			}
			if p >= n {
				break
			}
			closeName := asciiLowerString(html[nameStart:p])
			gtRel := strings.IndexByte(html[p:], '>')
			if gtRel < 0 {
				break
			}
			i = p + gtRel + 1

			isVoid := voidTagsDOM[closeName] || (closeName == "image" && !isInForeignContextDOM(stack))
			if overflowDepth > 0 {
				if !isVoid {
					overflowDepth--
				}
				continue
			}
			if isVoid {
				if closeName == "br" && nodeCount < maxNodesDOM && len(stack)-1 < maxDepthDOM {
					appendChildLinearDOM(stack[len(stack)-1], &domNodeDOM{kind: nodeElementDOM, name: "br"})
					nodeCount++
				}
				continue
			}
			isTableTag := tableStructureTagsDOM[closeName]
			foundIdx := -1
			for sIdx := len(stack) - 1; sIdx >= 1; sIdx-- {
				curName := stack[sIdx].name
				if curName == closeName {
					foundIdx = sIdx
					break
				}
				if !isTableTag && (curName == "table" || curName == "td" || curName == "th" || curName == "template") {
					break
				}
			}
			if foundIdx >= 1 {
				stack = stack[:foundIdx]
			}
			continue
		}
		if !isASCIIAlphaDOM(c1) {
			k := lt + 1
			for k < n && html[k] == '<' {
				if k+1 < n {
					nxt := html[k+1]
					if isASCIIAlphaDOM(nxt) || nxt == '/' || nxt == '!' || nxt == '?' {
						break
					}
				}
				k++
			}
			emitText(html[lt:k], false)
			i = k
			continue
		}

		nameStart := lt + 1
		p := nameStart + 1
		for p < n && !isTagNameBoundaryDOM(html[p]) {
			p++
		}
		if p >= n {
			break
		}
		tagName := asciiLowerString(html[nameStart:p])
		inForeign := isInForeignContextDOM(stack)
		if tagName == "image" && !inForeign {
			tagName = "img"
		}
		isVoid := voidTagsDOM[tagName]

		if overflowDepth > 0 || len(stack)-1 >= maxDepthDOM {
			if overflowDepth == 0 {
				overflowInForeign = inForeign
			}
			_, _, selfClosing, afterGt, ok := parseOpenTagAttribsDOM(html, p)
			if !ok {
				break
			}
			i = afterGt
			if isVoid {
				continue
			}
			if !(selfClosing && overflowInForeign) {
				overflowDepth++
			}
			overflowEvents++
			if overflowEvents >= maxOverflowTagEventsDOM {
				halted = true
				break
			}
			continue
		}

		attribs, order, selfClosing, afterGt, ok := parseOpenTagAttribsDOM(html, p)
		if !ok {
			break
		}
		i = afterGt

		autoCloseImplicitOpenTagsDOM(&stack, tagName)
		if nodeCount >= maxNodesDOM {
			halted = true
			break
		}
		el := &domNodeDOM{
			kind:      nodeElementDOM,
			name:      tagName,
			attribs:   attribs,
			attrOrder: order,
		}
		appendChildLinearDOM(stack[len(stack)-1], el)
		nodeCount++

		if isVoid || (selfClosing && (inForeign || tagName == "svg" || tagName == "math")) {
			continue
		}
		stack = append(stack, el)

		switch tagName {
		case "plaintext":
			if i < n {
				emitText(html[i:], false)
			}
			i = n
		case "script", "style", "xmp":
			innerEnd, afterClose := scanRawElementCloseDOM(html, i, tagName)
			if innerEnd > i {
				emitText(html[i:innerEnd], false)
			}
			i = afterClose
			if len(stack) > 1 && stack[len(stack)-1] == el {
				stack = stack[:len(stack)-1]
			}
		case "textarea", "title":
			innerEnd, afterClose := scanRawElementCloseDOM(html, i, tagName)
			if innerEnd > i {
				emitText(html[i:innerEnd], true)
			}
			i = afterClose
			if len(stack) > 1 && stack[len(stack)-1] == el {
				stack = stack[:len(stack)-1]
			}
		}
	}

	for _, tn := range coalescedOrder {
		tn.data = string(coalescedBufs[tn])
	}
	return root
}

func walkSubtreeElementsDOM(root *domNodeDOM, budget *visitBudgetDOM, visit func(el *domNodeDOM) walkDirectiveDOM) {
	if budget.remaining <= 0 {
		return
	}
	stack := make([]*domNodeDOM, 0, len(root.children))
	for i := len(root.children) - 1; i >= 0; i-- {
		stack = append(stack, root.children[i])
	}
	for len(stack) > 0 {
		if budget.remaining <= 0 {
			return
		}
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur.kind != nodeElementDOM {
			continue
		}
		budget.remaining--
		dir := visit(cur)
		if dir == walkStopDOM {
			return
		}
		if dir == walkSkipDOM {
			continue
		}
		for i := len(cur.children) - 1; i >= 0; i-- {
			stack = append(stack, cur.children[i])
		}
	}
}

func chargeSerializeBudgetDOM(nodes []*domNodeDOM, budget *visitBudgetDOM) bool {
	if budget.remaining <= 0 {
		return false
	}
	stack := make([]*domNodeDOM, 0, len(nodes))
	for i := len(nodes) - 1; i >= 0; i-- {
		stack = append(stack, nodes[i])
	}
	count := 0
	for len(stack) > 0 {
		if budget.remaining <= 0 || count >= maxSerializeNodesPerCallDOM {
			return false
		}
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		budget.remaining--
		count++
		if cur.kind == nodeElementDOM || cur.kind == nodeDocumentDOM {
			for i := len(cur.children) - 1; i >= 0; i-- {
				stack = append(stack, cur.children[i])
			}
		}
	}
	return true
}

type serializeStepDOM struct {
	node       *domNodeDOM
	closingTag string
}

// linkGapDOM says what stands between the last "]" of the text written so far and the next character.
type linkGapDOM uint8

const (
	noLinkGapDOM linkGapDOM = iota
	afterBracketDOM
	spaceAfterBracketDOM
)

// writeTextDOM writes escaped page text. A page that writes "&#93;(" wants to show a bracket, but the parsed text reads
// "](", which Markdown takes for a link. So the place of each "]" before a "(" goes into brackets when the page wrote an
// entity there. The gap carries over to the next text node ("<a>&#91;x&#93;</a>(https://...)"). After a space only
// "(http" counts: "f[i] (see below)" is prose. With plain set, every "]" counts, not only an entity.
func writeTextDOM(sb *strings.Builder, node *domNodeDOM, gap linkGapDOM, brackets *[]int, plain bool) linkGapDOM {
	text := node.data
	last := -1
	if gap != noLinkGapDOM {
		last = (*brackets)[len(*brackets)-1]
		*brackets = (*brackets)[:len(*brackets)-1]
	}
	if plain && typedHeadingDOM(node) {
		i := strings.IndexByte(text, '#')
		sb.WriteString(text[:i])
		sb.WriteByte('\\')
		text = text[i:]
	}
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == '(' && (gap == afterBracketDOM || gap == spaceAfterBracketDOM && indexFoldASCII(text[i+1:min(len(text), i+24)], "http") >= 0) {
			*brackets = append(*brackets, last)
		}
		switch {
		case c == ']' && (plain || node.entityBracket):
			gap, last = afterBracketDOM, sb.Len()
		case gap != noLinkGapDOM && (c == ' ' || c == '\t' || c == '\r' || c == '\n'):
			gap = spaceAfterBracketDOM
		default:
			gap = noLinkGapDOM
		}
		switch c {
		case '&':
			sb.WriteString("&amp;")
		case '<':
			sb.WriteString("&lt;")
		case '>':
			sb.WriteString("&gt;")
		default:
			sb.WriteByte(c)
		}
	}
	if gap != noLinkGapDOM {
		*brackets = append(*brackets, last) // still open: the next text decides
	}
	return gap
}

// typedHeadingDOM reports whether a text outside code starts with the mark of a Markdown heading ("# Title").
func typedHeadingDOM(node *domNodeDOM) bool {
	text := strings.TrimLeft(node.data, " \t\r\n")
	rest := strings.TrimLeft(text, "#")
	if n := len(text) - len(rest); n == 0 || n > 6 || strings.TrimSpace(rest) == "" || strings.IndexByte(" \t\r\n", rest[0]) < 0 {
		return false
	}
	for p := node.parent; p != nil; p = p.parent {
		if p.name == "pre" || p.name == "code" {
			return false
		}
	}
	return true
}

// encodeBracketsDOM writes the "]" at each position as an entity, which the Markdown conversion escapes. With plain set
// the "[" before it is written the same way.
func encodeBracketsDOM(out string, at []int, plain bool) string {
	if len(at) == 0 {
		return out
	}
	var sb strings.Builder
	sb.Grow(len(out) + 4*len(at))
	pos := 0
	for _, p := range at {
		if open := strings.LastIndexByte(out[pos:p], '['); plain && open >= 0 {
			sb.WriteString(out[pos : pos+open])
			sb.WriteString("&#91;")
			pos += open + 1
		}
		sb.WriteString(out[pos:p])
		sb.WriteString("&#93;")
		pos = p + 1
	}
	sb.WriteString(out[pos:])
	return sb.String()
}

func serializeNodesDOM(nodes []*domNodeDOM) string {
	return serializeNodesSkipDOM(nodes, nil)
}

// serializeNodesSkipDOM serializes nodes like serializeNodesDOM but leaves out every node in skip (with its subtree).
func serializeNodesSkipDOM(nodes []*domNodeDOM, skip map[*domNodeDOM]bool) string {
	return serializeNodesReplaceDOM(nodes, skip, nil, false)
}

// serializeNodesReplaceDOM also writes the given HTML in place of each element in replace. plain is for text that
// people typed into a page: Markdown link and heading syntax in it stays text.
func serializeNodesReplaceDOM(nodes []*domNodeDOM, skip map[*domNodeDOM]bool, replace map[*domNodeDOM]string, plain bool) string {
	var sb strings.Builder
	var brackets []int
	linkGap := noLinkGapDOM
	stack := make([]serializeStepDOM, 0, len(nodes))
	for i := len(nodes) - 1; i >= 0; i-- {
		stack = append(stack, serializeStepDOM{node: nodes[i]})
	}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur.closingTag != "" {
			sb.WriteString("</")
			sb.WriteString(cur.closingTag)
			sb.WriteByte('>')
			continue
		}
		nd := cur.node
		if skip[nd] {
			continue
		}
		if r, ok := replace[nd]; ok {
			sb.WriteString(r)
			continue
		}
		switch nd.kind {
		case nodeDocumentDOM:
			for i := len(nd.children) - 1; i >= 0; i-- {
				stack = append(stack, serializeStepDOM{node: nd.children[i]})
			}
		case nodeTextDOM:
			if nd.parent != nil && nd.parent.kind == nodeElementDOM && rawTextSerializerParentsDOM[nd.parent.name] {
				sb.WriteString(nd.data)
			} else {
				linkGap = writeTextDOM(&sb, nd, linkGap, &brackets, plain)
			}
		case nodeElementDOM:
			sb.WriteByte('<')
			sb.WriteString(nd.name)
			for _, k := range nd.attrOrder {
				v := nd.attribs[k]
				sb.WriteByte(' ')
				sb.WriteString(k)
				sb.WriteString(`="`)
				for i := 0; i < len(v); i++ {
					switch v[i] {
					case '&':
						sb.WriteString("&amp;")
					case '"':
						sb.WriteString("&quot;")
					default:
						sb.WriteByte(v[i])
					}
				}
				sb.WriteByte('"')
			}
			sb.WriteByte('>')
			if voidTagsDOM[nd.name] {
				continue
			}
			stack = append(stack, serializeStepDOM{closingTag: nd.name})
			for i := len(nd.children) - 1; i >= 0; i-- {
				stack = append(stack, serializeStepDOM{node: nd.children[i]})
			}
		}
	}
	if linkGap != noLinkGapDOM {
		brackets = brackets[:len(brackets)-1]
	}
	return encodeBracketsDOM(sb.String(), brackets, plain)
}

func (n *htmlNode) selectNodes(selector string, limit int) []*htmlNode {
	return n.selectNodesExcluding(selector, nil, limit)
}

func (n *htmlNode) selectNodesExcluding(selector string, exclude []string, limit int) []*htmlNode {
	if n == nil || n.node == nil || limit <= 0 || n.budget == nil || n.budget.remaining <= 0 {
		return nil
	}
	cappedLimit := limit
	if cappedLimit > maxSelectLimitDOM {
		cappedLimit = maxSelectLimitDOM
	}
	chains, ok := parseSelectorDOM(selector)
	if !ok {
		return nil
	}
	var skip map[*domNodeDOM]bool
	if len(exclude) > 0 {
		skip = make(map[*domNodeDOM]bool)
		for _, ex := range exclude {
			for _, hit := range n.selectNodes(ex, maxSelectLimitDOM) {
				if hit.node != n.node {
					skip[hit.node] = true
				}
			}
		}
	}
	memosByChain := make([]chainMemoDOM, len(chains))
	for g, c := range chains {
		stepMaps := make([]map[*domNodeDOM]bool, len(c))
		ancMaps := make([]map[*domNodeDOM]bool, len(c))
		for sIdx := range c {
			stepMaps[sIdx] = make(map[*domNodeDOM]bool)
			ancMaps[sIdx] = make(map[*domNodeDOM]bool)
		}
		memosByChain[g] = chainMemoDOM{step: stepMaps, anc: ancMaps}
	}
	results := make([]*htmlNode, 0, 8)
	walkSubtreeElementsDOM(n.node, n.budget, func(el *domNodeDOM) walkDirectiveDOM {
		if skip[el] {
			return walkSkipDOM
		}
		for g, steps := range chains {
			if matchesChainAtStepDOM(el, steps, len(steps)-1, n.node, &memosByChain[g]) {
				results = append(results, &htmlNode{tag: el.name, node: el, budget: n.budget})
				if len(results) >= cappedLimit {
					return walkStopDOM
				}
				break
			}
		}
		return walkContinueDOM
	})
	return results
}

func (n *htmlNode) first(selector string) *htmlNode {
	hits := n.selectNodes(selector, 1)
	if len(hits) > 0 {
		return hits[0]
	}
	return nil
}

func (n *htmlNode) text(subSelector ...string) string {
	if n == nil || n.node == nil || n.budget == nil {
		return ""
	}
	if len(subSelector) > 0 {
		target := n.first(subSelector[0])
		if target == nil {
			return ""
		}
		return target.text()
	}
	return extractCleanNodeTextDOM(n.node, n.budget)
}

func (n *htmlNode) innerHTML(subSelector ...string) string {
	if n == nil || n.node == nil || n.budget == nil {
		return ""
	}
	if len(subSelector) > 0 {
		target := n.first(subSelector[0])
		if target == nil {
			return ""
		}
		return target.innerHTML()
	}
	if len(n.node.children) == 0 {
		return ""
	}
	if !chargeSerializeBudgetDOM(n.node.children, n.budget) {
		return ""
	}
	return tableInnerHTML(n.node, serializeNodesDOM(n.node.children))
}

// tableInnerHTML puts the <table> tag back around a table's inner HTML. Without it the rows lose their cells in the
// Markdown conversion ("XS S M" instead of "| XS | S | M |").
func tableInnerHTML(node *domNodeDOM, inner string) string {
	if node.name != "table" || inner == "" {
		return inner
	}
	return "<table>" + inner + "</table>"
}

// innerHTMLExcluding returns the inner HTML of the first element matching selector, leaving out every descendant that
// matches any of the exclude selectors (site chrome such as "Jump To" menus or share bars inside <main>). The matched
// element itself is never excluded. Matching shares the document's visit budget, like every other selector read.
func (n *htmlNode) innerHTMLExcluding(selector string, exclude []string) string {
	if len(exclude) == 0 {
		return n.innerHTML(selector)
	}
	target := n
	if selector != "" && selector != ":scope" {
		target = n.first(selector)
	}
	if target == nil || target.node == nil || len(target.node.children) == 0 {
		return ""
	}
	skip := make(map[*domNodeDOM]bool)
	for _, ex := range exclude {
		for _, hit := range target.selectNodes(ex, maxSelectLimitDOM) {
			if hit.node != target.node {
				skip[hit.node] = true
			}
		}
	}
	if !chargeSerializeBudgetDOM(target.node.children, target.budget) {
		return ""
	}
	return tableInnerHTML(target.node, serializeNodesSkipDOM(target.node.children, skip))
}

func (n *htmlNode) attrOrEmpty(name string) string {
	if n == nil || n.node == nil || n.node.kind != nodeElementDOM || name == "" || n.node.attribs == nil {
		return ""
	}
	return n.node.attribs[asciiLowerString(name)]
}

func (n *htmlNode) attrOf(subSelector, name string) string {
	target := n.first(subSelector)
	if target == nil {
		return ""
	}
	return target.attrOrEmpty(name)
}

func parseHTMLDoc(rawHTML string, maxChars int) *htmlDoc {
	effectiveMax := MaxHTMLBytes
	if maxChars > 0 && maxChars < effectiveMax {
		effectiveMax = maxChars
	}
	safeHTML := rawHTML
	if len(safeHTML) > effectiveMax {
		cut := effectiveMax
		floor := effectiveMax - 3
		if floor < 0 {
			floor = 0
		}
		for cut > floor && (safeHTML[cut]&0xC0) == 0x80 {
			cut--
		}
		safeHTML = safeHTML[:cut]
	}
	safeHTML = stripNULAndZeroEntitiesDOM(safeHTML)
	root := buildBoundedDocumentDOM(safeHTML)
	return &htmlDoc{
		htmlNode: htmlNode{
			node:   root,
			budget: &visitBudgetDOM{remaining: maxDocTotalVisitsDOM},
		},
	}
}

// ── Markdown Clean Presets (`ietf_rfc`, `jsr_io`, `mediawiki`) ──────────────────────────────────

func stripTagsPreservingNewlinesLinear(s string) string {
	if strings.IndexByte(s, '<') < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	i := 0
	n := len(s)
	for i < n {
		if s[i] != '<' {
			sb.WriteByte(s[i])
			i++
			continue
		}
		gtRel := strings.IndexByte(s[i+1:], '>')
		if gtRel < 0 {
			sb.WriteString(s[i:])
			break
		}
		i += 1 + gtRel + 1
	}
	return sb.String()
}

func collapseExcessBlankLines(s string) string {
	if !strings.Contains(s, "\n\n\n") {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	nlRun := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			nlRun++
			if nlRun <= 2 {
				sb.WriteByte('\n')
			}
			continue
		}
		nlRun = 0
		sb.WriteByte(s[i])
	}
	return sb.String()
}

func stripMediaWikiInlineLinks(ln string) string {
	if !strings.Contains(ln, "](") || strings.IndexByte(ln, ')') < 0 {
		return ln
	}
	if !strings.Contains(ln, "wikidata.org/wiki/Special:EntityPage/") &&
		!strings.Contains(ln, "action=edit") &&
		!strings.Contains(ln, "#cite_note") &&
		!strings.Contains(ln, "#cite_ref") &&
		!strings.Contains(ln, "Wikipedia:Citation_needed") &&
		!strings.Contains(ln, "Wikipedia:Please_clarify") &&
		!strings.Contains(ln, "Wikipedia:Disputed_statement") {
		return ln
	}

	var out strings.Builder
	lastEmit := 0
	searchPos := 0
	n := len(ln)
	rxWiki := reMWWikidataHref()
	rxCiteHref := reMWCiteHref()
	rxCiteLbl := reMWCiteLabel()

	for searchPos < n {
		midRel := strings.Index(ln[searchPos:], "](")
		if midRel < 0 {
			break
		}
		mid := searchPos + midRel
		scanCap := mid + 2050
		if scanCap > n {
			scanCap = n
		}
		parenDepth := 1
		endParen := -1
		nextMid := -1
		for p := mid + 2; p < scanCap; p++ {
			ch := ln[p]
			if ch == ']' && p+1 < n && ln[p+1] == '(' {
				nextMid = p
				break
			}
			if ch == '(' {
				parenDepth++
			} else if ch == ')' {
				parenDepth--
				if parenDepth == 0 {
					endParen = p
					break
				}
			}
		}
		if nextMid >= 0 {
			searchPos = nextMid
			continue
		}
		if endParen < 0 {
			if scanCap >= n {
				break
			}
			searchPos = scanCap
			continue
		}

		isDoubleClose := mid > lastEmit && ln[mid-1] == ']'
		lblEnd := mid
		if isDoubleClose {
			lblEnd = mid - 1
		}
		minBack := lblEnd - 66
		if minBack < lastEmit {
			minBack = lastEmit
		}
		openBr := -1
		for b := lblEnd - 1; b >= minBack; b-- {
			bc := ln[b]
			if bc == '[' {
				openBr = b
				break
			}
			if bc == ']' {
				break
			}
		}

		if openBr >= 0 && lblEnd > openBr {
			hasDoubleOpen := isDoubleClose && openBr > lastEmit && ln[openBr-1] == '['
			if !isDoubleClose || hasDoubleOpen {
				openStart := openBr
				if hasDoubleOpen {
					openStart = openBr - 1
				}
				label := ln[openBr+1 : lblEnd]
				href := ln[mid+2 : endParen]
				lowHref := asciiLowerString(href)
				isWikidataSitelink := !hasDoubleOpen && rxWiki.MatchString(href)
				isActionEdit := strings.Contains(lowHref, "?action=edit") || strings.Contains(lowHref, "&action=edit")
				isCiteLink := rxCiteHref.MatchString(href) && rxCiteLbl.MatchString(label)
				if isWikidataSitelink || isActionEdit || isCiteLink {
					cutStart := openStart
					if isWikidataSitelink || isActionEdit {
						for cutStart > lastEmit && (ln[cutStart-1] == ' ' || ln[cutStart-1] == '\t') {
							cutStart--
						}
					}
					out.WriteString(ln[lastEmit:cutStart])
					lastEmit = endParen + 1
					searchPos = endParen + 1
					continue
				}
			}
		}
		searchPos = endParen + 1
	}
	if lastEmit == 0 {
		return ln
	}
	out.WriteString(ln[lastEmit:])
	return out.String()
}

func stripMediaWikiUnlinkedBrackets(ln string) string {
	var sb strings.Builder
	sb.Grow(len(ln))
	n := len(ln)
	last := 0
	i := 0
	rxEdit := reMWInlineEditLabel()
	rxNum := reMWInlineNumNote()
	for i < n {
		rel := strings.IndexByte(ln[i:], '[')
		if rel < 0 {
			break
		}
		openIdx := i + rel
		closeRel := strings.IndexByte(ln[openIdx+1:], ']')
		if closeRel < 0 {
			break
		}
		closeIdx := openIdx + 1 + closeRel
		if innerOpen := strings.IndexByte(ln[openIdx+1:closeIdx], '['); innerOpen >= 0 {
			i = openIdx + 1 + innerOpen
			continue
		}
		afterIdx := closeIdx + 1
		followedByLink := afterIdx < n && (ln[afterIdx] == '(' || ln[afterIdx] == ':')
		token := ln[openIdx:afterIdx]
		innerTrimmed := strings.Trim(ln[openIdx+1:closeIdx], " \t")
		if !followedByLink {
			if innerTrimmed == "" || rxEdit.MatchString(token) {
				cutStart := openIdx
				for cutStart > last && (ln[cutStart-1] == ' ' || ln[cutStart-1] == '\t') {
					cutStart--
				}
				sb.WriteString(ln[last:cutStart])
				last = afterIdx
				i = afterIdx
				continue
			}
			if rxNum.MatchString(token) {
				sb.WriteString(ln[last:openIdx])
				last = afterIdx
				i = afterIdx
				continue
			}
		}
		i = afterIdx
	}
	if last == 0 {
		return ln
	}
	sb.WriteString(ln[last:])
	return sb.String()
}

func cleanMediaWikiMarkdown(rawMD string) string {
	bounded := rawMD
	if len(bounded) > MaxHTMLBytes {
		bounded = bounded[:MaxHTMLBytes]
	}
	lines := strings.Split(bounded, "\n")
	out := make([]string, 0, len(lines))
	inFence := false
	var fenceChar byte
	fenceLen := 0
	rxFence := reMWFenceLine()
	rxFooter := reMWFooterHeading()
	rxChrome := reMWChromeLine()
	rxJump := reMWJumpLine()
	rxWikiLn := reMWWikidataLine()
	rxTagline := reMWTagline()
	rxLang := reMWLangCount()
	rxChecked := reMWCheckedLine()
	rxFnCaret := reMWFootnoteCaret()

	for i, rawLn := range lines {
		ln := rawLn
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" {
			out = append(out, "")
			continue
		}
		if len(ln) <= 4096 {
			if fm := rxFence.FindStringSubmatch(ln); len(fm) == 3 {
				ticks := fm[1]
				rest := fm[2]
				if !inFence {
					if !(ticks[0] == '`' && strings.IndexByte(rest, '`') >= 0) {
						inFence = true
						fenceChar = ticks[0]
						fenceLen = len(ticks)
						out = append(out, ln)
						continue
					}
				} else if ticks[0] == fenceChar && len(ticks) >= fenceLen && strings.Trim(rest, " \t") == "" {
					inFence = false
					fenceChar = 0
					fenceLen = 0
					out = append(out, ln)
					continue
				}
			}
		}
		if inFence {
			out = append(out, ln)
			continue
		}
		if len(trimmed) <= 256 && rxFooter.MatchString(trimmed) {
			break
		}
		if !strings.HasPrefix(trimmed, "|") && len(trimmed) <= 512 {
			if rxChrome.MatchString(trimmed) ||
				rxJump.MatchString(trimmed) ||
				rxWikiLn.MatchString(trimmed) ||
				rxTagline.MatchString(trimmed) ||
				rxLang.MatchString(trimmed) ||
				(i < 40 && rxChecked.MatchString(trimmed)) {
				continue
			}
		}
		if strings.IndexByte(ln, '[') >= 0 && strings.IndexByte(ln, ']') >= 0 {
			ln = stripMediaWikiInlineLinks(ln)
			ln = stripMediaWikiUnlinkedBrackets(ln)
		}
		retrimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(retrimmed, "^") {
			caretIdx := strings.IndexByte(ln, '^')
			p := caretIdx + 1
			for p < len(ln) && (ln[p] == ' ' || ln[p] == '\t') {
				p++
			}
			if p > caretIdx+1 {
				restAfterCaret := ln[p:]
				if fnLoc := rxFnCaret.FindStringIndex(restAfterCaret); fnLoc != nil {
					ln = "^ " + restAfterCaret[fnLoc[1]:]
				} else {
					k := 0
					letterCount := 0
					for k+1 < len(restAfterCaret) {
						lc := restAfterCaret[k] | 32
						sc := restAfterCaret[k+1]
						if lc >= 'a' && lc <= 'z' && (sc == ' ' || sc == '\t') {
							letterCount++
							k += 2
							for k < len(restAfterCaret) && (restAfterCaret[k] == ' ' || restAfterCaret[k] == '\t') {
								k++
							}
						} else {
							break
						}
					}
					if letterCount >= 2 {
						ln = "^ " + restAfterCaret[k:]
					}
				}
			}
		}
		if trimmed != "" && strings.TrimSpace(ln) == "" {
			continue
		}
		out = append(out, ln)
	}
	return strings.TrimSpace(collapseExcessBlankLines(strings.Join(out, "\n")))
}

func runCleanPresetHTML(preset string, ctx *htmlReadContext, fallbackTitle string, opts ExecuteOptions) *Document {
	hooks := opts.Sanitizer
	switch preset {
	case "html_document":
		trimmed := strings.TrimLeft(ctx.rawHTML, " \t\r\n")
		if trimmed == "" || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") || strings.IndexByte(trimmed, '<') < 0 {
			return nil
		}
		var doc *Document
		if opts.ExtractMainDocument != nil {
			doc = opts.ExtractMainDocument(ctx.rawHTML, ctx.baseURL)
		} else if opts.HTMLToMarkdown != nil {
			md, links := opts.HTMLToMarkdown(ctx.rawHTML, ctx.baseURL)
			rawTitle, _ := findElementInnerLinear(ctx.rawHTML, "title", nil, 0)
			doc = &Document{
				Title:    sanitizeMetaField(stripTagsInlineLinear(rawTitle), hooks),
				Markdown: md,
				Links:    links,
			}
		}
		if doc == nil || strings.TrimSpace(doc.Markdown) == "" {
			return nil
		}
		if strings.TrimSpace(doc.Title) == "" {
			doc.Title = fallbackTitle
		}
		return doc

	case "ietf_rfc":
		preBlocks := findAllElementInnersLinear(ctx.rawHTML, "pre", func(a string) bool {
			return attrHasTokenLinear(a, "class", "newpage")
		}, 400)
		var sourceText string
		if len(preBlocks) > 0 {
			parts := make([]string, len(preBlocks))
			for i, inner := range preBlocks {
				parts[i] = stdhtml.UnescapeString(stripTagsPreservingNewlinesLinear(inner))
			}
			sourceText = strings.Join(parts, "\n")
		} else {
			sourceText = ctx.getMD()
		}
		if len(strings.TrimSpace(sourceText)) < 80 {
			return nil
		}
		norm := strings.ReplaceAll(strings.ReplaceAll(sourceText, "\r\n", "\n"), "\f", "\n")
		cleanedLines := make([]string, 0, 512)
		rxFooter := reIETFPageFooter()
		rxHeader := reIETFRFCHeader()
		rxSec := reIETFSection()
		for _, rawLine := range strings.Split(norm, "\n") {
			rTrim := strings.TrimRight(rawLine, " \t\r")
			if strings.HasSuffix(rTrim, "]") && rxFooter.MatchString(rTrim) {
				continue
			}
			fullTrim := strings.TrimLeft(rTrim, " \t")
			if strings.HasPrefix(fullTrim, "RFC ") && strings.Contains(fullTrim, "  ") && rxHeader.MatchString(fullTrim) {
				continue
			}
			if rawLine == fullTrim && len(fullTrim) > 2 && fullTrim[0] >= '0' && fullTrim[0] <= '9' {
				if secMatch := rxSec.FindStringSubmatch(fullTrim); len(secMatch) == 3 {
					safeSecTitle := escapeMarkdownBrackets(sanitizeMetaField(secMatch[2], hooks))
					depth := strings.Count(secMatch[1], ".") + 2
					if depth > 4 {
						depth = 4
					}
					cleanedLines = append(cleanedLines, fmt.Sprintf("\n%s %s. %s\n", strings.Repeat("#", depth), secMatch[1], safeSecTitle))
					continue
				}
			}
			safeLine := escapeUnescapedMarkdownBrackets(rawLine)
			safeLine = escapeDangerousRawHTMLInLine(safeLine)
			trimmedSafe := strings.TrimLeft(safeLine, " \t")
			if strings.HasPrefix(trimmedSafe, "#") {
				leadingLen := len(safeLine) - len(trimmedSafe)
				safeLine = safeLine[:leadingLen] + `\` + trimmedSafe
			}
			cleanedLines = append(cleanedLines, safeLine)
		}
		md := strings.TrimSpace(collapseExcessBlankLines(strings.Join(cleanedLines, "\n")))
		rawTitle, _ := findElementInnerLinear(ctx.rawHTML, "title", nil, 0)
		title := sanitizeMetaField(stripTagsInlineLinear(rawTitle), hooks)
		if title != "" && !strings.HasPrefix(md, "# ") {
			md = "# " + escapeMarkdownBrackets(title) + "\n\n" + md
		}
		return &Document{Title: title, Markdown: md}

	case "jsr_io":
		curMD := ctx.getMD()
		if curMD == "" {
			return nil
		}
		body := curMD
		skipIdx := strings.Index(strings.ToLower(body), "skip to main content")
		if skipIdx != -1 && skipIdx < 1500 {
			if h1Rel := strings.Index(body[skipIdx:], "\n# "); h1Rel != -1 {
				h1Idx := skipIdx + h1Rel
				lineStart := strings.LastIndexByte(body[:skipIdx], '\n')
				if lineStart == -1 {
					body = body[h1Idx:]
				} else {
					body = body[:lineStart] + body[h1Idx:]
				}
			}
		}
		var outLines []string
		rxPub := reJSRPublished()
		for _, ln := range strings.Split(body, "\n") {
			tr := strings.TrimSpace(ln)
			if rxPub.MatchString(tr) {
				continue
			}
			if (strings.HasPrefix(tr, "[Overview](") || strings.HasPrefix(tr, "Overview")) &&
				(strings.Contains(tr, "Docs") || strings.Contains(tr, "Versions") || strings.Contains(tr, "Score")) {
				continue
			}
			outLines = append(outLines, ln)
		}
		cleaned := strings.TrimSpace(collapseExcessBlankLines(strings.Join(outLines, "\n")))
		if cleaned != "" && cleaned != strings.TrimSpace(curMD) {
			return &Document{Markdown: cleaned}
		}
		return nil

	case "mediawiki":
		headSlice := ctx.rawHTML
		if len(headSlice) > 4000 {
			headSlice = headSlice[:4000]
		}
		if !strings.HasSuffix(ctx.host, ".wikipedia.org") &&
			ctx.host != "wiki.archlinux.org" &&
			!reMediaWikiGen().MatchString(headSlice) {
			return nil
		}
		curMD := ctx.getMD()
		cleaned := cleanMediaWikiMarkdown(curMD)
		if cleaned != "" && (len(cleaned) != len(curMD) || cleaned != strings.TrimSpace(curMD)) {
			return &Document{Markdown: cleaned}
		}
		return nil
	default:
		return nil
	}
}
