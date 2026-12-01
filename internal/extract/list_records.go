package extract

import (
	"math"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// ListRecord is one repeated item found by shape on a list-shaped page (search results, product grids, job lists,
// comment threads, link aggregators). Values are copied as the page shows them; absent fields stay empty.
type ListRecord struct {
	Title    string            `json:"title,omitempty"`
	URL      string            `json:"url,omitempty"`
	Text     string            `json:"text,omitempty"`
	Price    string            `json:"price,omitempty"`
	Rating   string            `json:"rating,omitempty"`
	Score    string            `json:"score,omitempty"`
	Counts   map[string]string `json:"counts,omitempty"`
	Date     string            `json:"date,omitempty"`
	Author   string            `json:"author,omitempty"`
	Image    string            `json:"image,omitempty"`
	Address  string            `json:"address,omitempty"`
	Phone    string            `json:"phone,omitempty"`
	Fields   map[string]string `json:"fields,omitempty"`
	Depth    int               `json:"depth"`
	Children []ListRecord      `json:"children,omitempty"`
}

const (
	// MaxListRecords caps the records (children included) one page can yield.
	MaxListRecords = 200
	// MaxListRecordDepth caps nested children levels (depth 0 = top-level record).
	MaxListRecordDepth = 3

	maxListRecordsOutBytes   = 512 * 1024
	maxListRecordFieldRunes  = 300
	maxListRecordTextRunes   = 1000
	maxListRecordFields      = 16
	maxListRecordSegments    = 4000
	minListGroupItems        = 3
	minListGroupAvgText      = 20
	minListGroupPageShare    = 0.2
	minListGroupLinkFraction = 0.5
)

// listScanTablesGo holds lazily built lookup tables (WASM startup memory budget: nothing allocated at init).
type listScanTablesGo struct {
	skipTags      map[string]bool
	nonItemTags   map[string]bool
	chromeTags    map[string]bool
	chromeRoles   map[string]bool
	chromeWords   map[string]bool
	stateTokens   map[string]bool
	countWords    map[string]string
	agoUnits      map[string]bool
	currencyCodes map[string]bool
	currencyRunes map[rune]bool
}

var listScanTables = sync.OnceValue(func() *listScanTablesGo {
	set := func(xs ...string) map[string]bool {
		m := make(map[string]bool, len(xs))
		for _, x := range xs {
			m[x] = true
		}
		return m
	}
	t := &listScanTablesGo{
		skipTags:    set("script", "style", "noscript", "template", "head", "title", "svg", "math", "iframe", "object", "select", "option", "datalist", "canvas"),
		nonItemTags: set("p", "span", "br", "hr", "img", "picture", "source", "h1", "h2", "h3", "h4", "h5", "h6", "td", "th", "dt", "dd", "b", "i", "em", "strong", "small", "label", "input", "button", "meta", "link", "path", "use", "blockquote", "pre", "code", "sup", "sub", "wbr", "option", "col", "colgroup", "thead", "tbody", "tfoot"),
		chromeTags:  set("nav", "header", "footer", "aside"),
		chromeRoles: set("navigation", "banner", "contentinfo", "complementary", "menu", "menubar", "toolbar", "search", "dialog", "alertdialog", "tablist"),
		chromeWords: set("nav", "navbar", "navigation", "menu", "menubar", "sidebar", "footer", "header", "breadcrumb", "breadcrumbs", "masthead", "topbar", "toolbar", "megamenu"),
		stateTokens: set("odd", "even", "first", "last", "active", "selected", "current", "is-active", "is-selected", "hover", "focus", "open", "closed", "expanded", "collapsed", "visible", "new", "read", "unread", "highlighted", "highlight"),
		countWords: map[string]string{
			"comment": "comments", "comments": "comments", "point": "points", "points": "points",
			"review": "reviews", "reviews": "reviews", "rating": "ratings", "ratings": "ratings",
			"vote": "votes", "votes": "votes", "upvote": "upvotes", "upvotes": "upvotes",
			"reply": "replies", "replies": "replies", "answer": "answers", "answers": "answers",
			"view": "views", "views": "views", "like": "likes", "likes": "likes",
			"applicant": "applicants", "applicants": "applicants", "star": "stars", "stars": "stars",
		},
		agoUnits:      set("second", "seconds", "sec", "secs", "minute", "minutes", "min", "mins", "hour", "hours", "hr", "hrs", "day", "days", "week", "weeks", "month", "months", "year", "years", "yr", "yrs"),
		currencyCodes: set("USD", "EUR", "GBP", "CAD", "AUD", "NZD", "JPY", "CNY", "INR", "CHF", "SEK", "NOK", "DKK", "PLN", "BRL", "MXN", "ZAR", "SGD", "HKD", "KRW", "TRY", "CZK", "HUF", "ILS"),
		currencyRunes: map[rune]bool{'$': true, '€': true, '£': true, '¥': true, '₹': true, '₩': true, '₽': true, '₺': true, '₪': true, '₫': true, '₱': true, '฿': true, '₦': true, '¢': true, '₴': true, '₡': true},
	}
	return t
})

// listNodeInfo is the per-element aggregate computed in one linear pass.
type listNodeInfo struct {
	node    *domNodeDOM
	parent  int32
	textLen int32 // non-space runes of visible text in the subtree
	links   int32 // <a href> elements in the subtree (self included)
	paras   int32 // <p> elements in the subtree
	heads   int32 // h1-h6 elements in the subtree
	chrome  bool  // self or an ancestor is page chrome (nav/header/footer/aside/menu)
	inMain  bool  // self or an ancestor is <main>/role=main
	sig     string
}

type listScan struct {
	tables    *listScanTablesGo
	infos     []listNodeInfo
	index     map[*domNodeDOM]int32
	hasMain   bool
	pageText  int32
	baseURL   string
	outBytes  int
	emitted   int
	tableHead map[int32][]string
}

func isHiddenListElementGo(el *domNodeDOM, t *listScanTablesGo) bool {
	if t.skipTags[el.name] {
		return true
	}
	if el.attribs == nil {
		return false
	}
	if hv, ok := el.attribs["hidden"]; ok {
		hvl := strings.ToLower(strings.TrimSpace(hv))
		if hvl != "false" && hvl != "0" {
			return true
		}
	}
	if strings.EqualFold(strings.TrimSpace(el.attribs["aria-hidden"]), "true") {
		return true
	}
	if st := el.attribs["style"]; st != "" && isHiddenInlineStyleGo(st) {
		return true
	}
	if cls := el.attribs["class"]; cls != "" {
		for _, tok := range strings.Fields(strings.ToLower(cls)) {
			if alwaysHiddenOrChromeClassesFullDocGo[tok] || tok == "d-none" || tok == "hidden" {
				return true
			}
		}
	}
	return false
}

func isChromeListElementGo(el *domNodeDOM, t *listScanTablesGo) bool {
	if t.chromeTags[el.name] {
		return true
	}
	if el.attribs == nil {
		return false
	}
	if t.chromeRoles[strings.ToLower(strings.TrimSpace(el.attribs["role"]))] {
		return true
	}
	for _, key := range [2]string{"class", "id"} {
		v := el.attribs[key]
		if v == "" || len(v) > 512 {
			continue
		}
		words := strings.FieldsFunc(strings.ToLower(v), func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
		})
		for _, w := range words {
			if t.chromeWords[w] {
				return true
			}
		}
	}
	return false
}

// listSignatureGo builds "tag|sorted class tokens" with digits and per-item state tokens removed.
func listSignatureGo(el *domNodeDOM, t *listScanTablesGo) string {
	cls := ""
	if el.attribs != nil {
		cls = el.attribs["class"]
	}
	if cls == "" {
		return el.name + "|"
	}
	if len(cls) > 512 {
		cls = cls[:512]
	}
	toks := strings.Fields(strings.ToLower(cls))
	out := toks[:0]
	for _, tok := range toks {
		if t.stateTokens[tok] {
			continue
		}
		var b strings.Builder
		for i := 0; i < len(tok); i++ {
			if tok[i] < '0' || tok[i] > '9' {
				b.WriteByte(tok[i])
			}
		}
		norm := strings.Trim(b.String(), "-_")
		if norm == "" {
			continue
		}
		out = append(out, norm)
	}
	sort.Strings(out)
	// dedupe after sort
	uniq := out[:0]
	for i, tok := range out {
		if i == 0 || tok != out[i-1] {
			uniq = append(uniq, tok)
		}
	}
	return el.name + "|" + strings.Join(uniq, " ")
}

func countNonSpaceRunesGo(s string) int32 {
	var n int32
	for _, r := range s {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

// newListScan walks the bounded DOM once (iterative pre-order) and aggregates text/link counts bottom-up.
func newListScan(root *domNodeDOM, baseURL string) *listScan {
	t := listScanTables()
	s := &listScan{tables: t, index: make(map[*domNodeDOM]int32, 1024), baseURL: baseURL}
	type frame struct {
		node   *domNodeDOM
		parent int32
		chrome bool
		inMain bool
	}
	stack := []frame{{node: root, parent: -1}}
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		el := f.node
		idx := int32(-1)
		chrome, inMain := f.chrome, f.inMain
		if el.kind == nodeElementDOM {
			if isHiddenListElementGo(el, t) {
				continue
			}
			chrome = chrome || isChromeListElementGo(el, t)
			if el.name == "main" || (el.attribs != nil && strings.EqualFold(strings.TrimSpace(el.attribs["role"]), "main")) {
				inMain = true
				s.hasMain = true
			}
			idx = int32(len(s.infos))
			info := listNodeInfo{node: el, parent: f.parent, chrome: chrome, inMain: inMain, sig: listSignatureGo(el, t)}
			if el.name == "a" && el.attribs != nil && strings.TrimSpace(el.attribs["href"]) != "" {
				info.links = 1
			}
			switch el.name {
			case "p":
				info.paras = 1
			case "h1", "h2", "h3", "h4", "h5", "h6":
				info.heads = 1
			}
			s.infos = append(s.infos, info)
			s.index[el] = idx
		}
		for i := len(el.children) - 1; i >= 0; i-- {
			c := el.children[i]
			switch c.kind {
			case nodeTextDOM:
				if idx >= 0 {
					s.infos[idx].textLen += countNonSpaceRunesGo(c.data)
				}
			case nodeElementDOM:
				stack = append(stack, frame{node: c, parent: idx, chrome: chrome, inMain: inMain})
			}
		}
	}
	// Pre-order indices: every child index is greater than its parent's, so a reverse sweep sums subtrees.
	for i := len(s.infos) - 1; i >= 0; i-- {
		p := s.infos[i].parent
		if p >= 0 {
			s.infos[p].textLen += s.infos[i].textLen
			s.infos[p].links += s.infos[i].links
			s.infos[p].paras += s.infos[i].paras
			s.infos[p].heads += s.infos[i].heads
		}
	}
	for i := range s.infos {
		if s.infos[i].parent < 0 {
			s.pageText += s.infos[i].textLen
		}
	}
	return s
}

// listGroup is a set of same-shaped sibling (or cousin) elements.
type listGroup struct {
	items    []int32
	sig      string
	tagOnly  bool
	table    int32 // table element index for tr groups with a header row, else -1
	custom   bool
	score    float64
	chrome   bool
	avgText  float64
	linkFrac float64
	childSig string // signature of repeated sub-rows that become children (e.g. jobs inside department blocks)
}

func (s *listScan) sameParentGo(g *listGroup) bool {
	p := s.infos[g.items[0]].parent
	for _, it := range g.items[1:] {
		if s.infos[it].parent != p {
			return false
		}
	}
	return p >= 0
}

func (s *listScan) elementChildren(idx int32) []int32 {
	el := s.infos[idx].node
	var out []int32
	for _, c := range el.children {
		if c.kind != nodeElementDOM {
			continue
		}
		if ci, ok := s.index[c]; ok {
			out = append(out, ci)
		}
	}
	return out
}

func listDataAttrCountGo(el *domNodeDOM) int {
	n := 0
	for k, v := range el.attribs {
		if isListDataAttrGo(k, v) {
			n++
		}
	}
	return n
}

func isListDataAttrGo(k, v string) bool {
	switch k {
	case "class", "id", "style", "slot", "part", "role", "tabindex", "lang", "dir", "hidden":
		return false
	}
	if strings.HasPrefix(k, "aria-") || strings.HasPrefix(k, "on") {
		return false
	}
	v = strings.TrimSpace(v)
	return v != "" && len(v) <= 500
}

// tableHeaderGo returns header cell texts for the nearest table ancestor of a tr item, or nil when none.
func (s *listScan) tableHeaderGo(tr int32) (int32, []string) {
	tbl := s.infos[tr].parent
	for hops := 0; tbl >= 0 && hops < 3 && s.infos[tbl].node.name != "table"; hops++ {
		tbl = s.infos[tbl].parent
	}
	if tbl < 0 || s.infos[tbl].node.name != "table" {
		return -1, nil
	}
	if s.tableHead == nil {
		s.tableHead = map[int32][]string{}
	}
	if h, ok := s.tableHead[tbl]; ok {
		return tbl, h
	}
	var header []string
	// first tr (directly or inside thead/tbody) whose cells are all th
	var rows []*domNodeDOM
	for _, c := range s.infos[tbl].node.children {
		if c.kind != nodeElementDOM {
			continue
		}
		if c.name == "tr" {
			rows = append(rows, c)
		} else if c.name == "thead" || c.name == "tbody" {
			for _, cc := range c.children {
				if cc.kind == nodeElementDOM && cc.name == "tr" {
					rows = append(rows, cc)
					break
				}
			}
		}
		if len(rows) > 0 {
			break
		}
	}
	if len(rows) > 0 {
		allTh := true
		for _, cell := range rows[0].children {
			if cell.kind != nodeElementDOM {
				continue
			}
			if cell.name != "th" {
				allTh = false
				break
			}
			header = append(header, limitRunesListGo(collapseAndTrimWhitespaceDOM(plainTextListGo(cell, 2000)), 80))
		}
		if !allTh || len(header) < 2 {
			header = nil
		}
	}
	s.tableHead[tbl] = header
	return tbl, header
}

func isHeaderRowListGo(tr *domNodeDOM) bool {
	hasCell := false
	for _, c := range tr.children {
		if c.kind != nodeElementDOM {
			continue
		}
		if c.name == "td" {
			return false
		}
		if c.name == "th" {
			hasCell = true
		}
	}
	return hasCell
}

// plainTextListGo concatenates visible text under n, visiting at most maxNodes nodes.
func plainTextListGo(n *domNodeDOM, maxNodes int) string {
	var b strings.Builder
	t := listScanTables()
	stack := []*domNodeDOM{n}
	for len(stack) > 0 && maxNodes > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		maxNodes--
		if cur.kind == nodeTextDOM {
			b.WriteString(cur.data)
			continue
		}
		if cur != n && cur.kind == nodeElementDOM && isHiddenListElementGo(cur, t) {
			continue
		}
		if cur.kind == nodeElementDOM && blockBoundaryTagsDOM[cur.name] {
			b.WriteByte(' ')
		}
		for i := len(cur.children) - 1; i >= 0; i-- {
			stack = append(stack, cur.children[i])
		}
	}
	return b.String()
}

func limitRunesListGo(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	n := 0
	for i := range s {
		if n == max {
			return strings.TrimSpace(s[:i]) + "…"
		}
		n++
	}
	return s
}

// collectGroups buckets element children by (grandparent, parent signature, item signature) so cousin rows
// of a grid merge into one group, then scores every bucket with >= 3 items.
func (s *listScan) collectGroups() []*listGroup {
	type key struct {
		gp     int32
		parSig string
		sig    string
	}
	buckets := map[key]*listGroup{}
	var order []key
	add := func(k key, item int32, tagOnly bool) {
		g := buckets[k]
		if g == nil {
			g = &listGroup{sig: k.sig, tagOnly: tagOnly, table: -1}
			buckets[k] = g
			order = append(order, k)
		}
		g.items = append(g.items, item)
	}
	for p := int32(0); p < int32(len(s.infos)); p++ {
		kids := s.elementChildren(p)
		if len(kids) == 0 {
			continue
		}
		gp := s.infos[p].parent
		parSig := s.infos[p].sig
		tagCount := map[string]int{}
		sigCount := map[string]int{}
		for _, c := range kids {
			tagCount[s.infos[c].node.name]++
			sigCount[s.infos[c].sig]++
		}
		maxSigForTag := map[string]int{}
		distinctSigForTag := map[string]int{}
		for sig, n := range sigCount {
			tag := sig[:strings.IndexByte(sig, '|')]
			distinctSigForTag[tag]++
			if n > maxSigForTag[tag] {
				maxSigForTag[tag] = n
			}
		}
		// A tag-only group only makes sense when class variants repeat (e.g. a few "featured" items in a list),
		// not when every child is a different part of one record (meta / body / replies).
		// It also needs one dominant variant: rows of different kinds (title row, meta row, spacer) are not one list.
		for tag, d := range distinctSigForTag {
			if d*2 > tagCount[tag] || maxSigForTag[tag]*2 < tagCount[tag] {
				maxSigForTag[tag] = tagCount[tag]
			}
		}
		for _, c := range kids {
			tag := s.infos[c].node.name
			if s.tables.nonItemTags[tag] {
				continue
			}
			add(key{gp, parSig, s.infos[c].sig}, c, false)
			if tagCount[tag] > maxSigForTag[tag] {
				add(key{gp, parSig, tag + "|*"}, c, true)
			}
		}
	}
	var groups []*listGroup
	for _, k := range order {
		g := buckets[k]
		if len(g.items) < minListGroupItems {
			continue
		}
		if s.scoreGroup(g) {
			groups = append(groups, g)
		}
	}
	return groups
}

func (s *listScan) scoreGroup(g *listGroup) bool {
	first := s.infos[g.items[0]].node
	tag := first.name
	if tag == "tr" {
		tbl, header := s.tableHeaderGo(g.items[0])
		if header == nil {
			tbl = -1 // layout table (e.g. a link aggregator): rows must pass the regular list rules below
		}
		kept := g.items[:0]
		for _, it := range g.items {
			if !isHeaderRowListGo(s.infos[it].node) {
				kept = append(kept, it)
			}
		}
		g.items = kept
		if len(g.items) < minListGroupItems {
			return false
		}
		g.table = tbl
	}
	n := float64(len(g.items))
	var text, withLink, substantive, withData, withHeading float64
	var totalParas int64
	for _, it := range g.items {
		inf := s.infos[it]
		text += float64(inf.textLen)
		if inf.links > 0 {
			withLink++
		}
		if inf.heads > 0 {
			withHeading++
		}
		totalParas += int64(inf.paras)
		if inf.textLen >= 12 {
			substantive++
		}
		if strings.IndexByte(tag, '-') > 0 && listDataAttrCountGo(inf.node) >= 2 {
			withData++
		}
	}
	g.avgText = text / n
	g.linkFrac = withLink / n
	g.chrome = s.infos[g.items[0]].chrome
	g.custom = withData/n >= 0.6
	pageShare := 0.0
	if s.pageText > 0 {
		pageShare = text / float64(s.pageText)
	}
	switch {
	case g.custom:
		// data lives in attributes; text may be empty
	case g.table >= 0:
		if g.avgText < 10 || pageShare < minListGroupPageShare {
			return false
		}
	default:
		if g.avgText < minListGroupAvgText || substantive/n < 0.6 || g.linkFrac < minListGroupLinkFraction || pageShare < minListGroupPageShare {
			return false
		}
		// Article sections (a heading followed by several long paragraphs) repeat too, but they are prose, not records.
		if withHeading/n >= 0.5 && float64(totalParas)/n >= 1.5 && g.avgText > 400 {
			return false
		}
	}
	density := math.Sqrt(math.Min(math.Max(g.avgText, 10), 1000))
	region := 1.0
	if s.hasMain && !s.infos[g.items[0]].inMain {
		region = 0.5
	}
	g.score = math.Min(n, MaxListRecords) * density * (0.5 + g.linkFrac) * region
	if g.tagOnly {
		g.score *= 0.95
	}
	return true
}

// ExtractListRecords finds the page's repeating records by shape (never by site) and returns them, or nil when no
// repeated group qualifies (callers then fall back to normal Markdown). Work is linear in the bounded DOM
// (ParseHTMLDoc caps: 2 MiB input, 40k nodes, depth 128) and output is capped at MaxListRecords records.
func ExtractListRecords(rawHTML, baseURL string) []ListRecord {
	if len(rawHTML) < 32 || strings.IndexByte(rawHTML, '<') < 0 {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, 0)
	s := newListScan(doc.node, strings.TrimSpace(baseURL))
	groups := s.collectGroups()
	var best *listGroup
	for _, pass := range [2]bool{false, true} { // main content first; chrome (menus/sidebars) only as fallback
		for _, g := range groups {
			if g.chrome != pass {
				continue
			}
			if best == nil || g.score > best.score {
				best = g
			}
		}
		if best != nil {
			break
		}
	}
	if best == nil {
		return nil
	}
	// A record split across sibling rows (title row + meta row, as in table-layout link aggregators) shows up as
	// several interleaved groups under one parent; the record starts at the earliest of them.
	if s.sameParentGo(best) {
		for _, g := range groups {
			if g != best && g.chrome == best.chrome && s.sameParentGo(g) && s.infos[g.items[0]].parent == s.infos[best.items[0]].parent &&
				absIntListGo(len(g.items)-len(best.items)) <= 1 && g.items[0] < best.items[0] {
				best = g
			}
		}
	}
	return s.buildGroupRecords(best)
}

func absIntListGo(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// companionsGo maps each item to the non-item element siblings that follow it (up to 3, before the next item) when
// that pattern is consistent across the group, so a record split over sibling rows is read as one record.
func (s *listScan) companionsGo(g *listGroup) map[int32][]int32 {
	if !s.sameParentGo(g) {
		return nil
	}
	isItem := make(map[int32]bool, len(g.items))
	for _, it := range g.items {
		isItem[it] = true
	}
	out := map[int32][]int32{}
	var cur int32 = -1
	for _, c := range s.elementChildren(s.infos[g.items[0]].parent) {
		if isItem[c] {
			cur = c
			continue
		}
		if cur >= 0 && len(out[cur]) < 3 {
			out[cur] = append(out[cur], c)
		}
	}
	freq := map[int]int{}
	for _, it := range g.items {
		freq[len(out[it])]++
	}
	k, best := 0, 0
	for kk, f := range freq {
		if f > best || (f == best && kk < k) {
			k, best = kk, f
		}
	}
	if k == 0 || float64(best) < 0.6*float64(len(g.items)) {
		return nil
	}
	return out
}

// detectChildRowSigGo finds a repeated sub-row shape inside the group's items (e.g. job rows inside department
// blocks): present in >= 60% of items, >= 1.5 per item on average, linked, and carrying most of the items' text.
// It returns "" when items already nest same-shape records (threads) or nothing qualifies. Items are disjoint, so the
// scan is linear.
func (s *listScan) detectChildRowSigGo(g *listGroup) string {
	type agg struct {
		count, items int
		text         int64
		lastItem     int32
	}
	stats := map[string]*agg{}
	var order []string
	var itemText int64
	for _, it := range g.items {
		itemText += int64(s.infos[it].textLen)
		// Same order as the former element-by-element loop; appending to a fresh slice copies, so popping never
		// touches the DOM's own children slice.
		stack := append([]*domNodeDOM{}, s.infos[it].node.children...)
		for len(stack) > 0 {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if n.kind != nodeElementDOM {
				continue
			}
			d, ok := s.index[n]
			if !ok {
				continue
			}
			if s.isListChildMatchGo(d, g) {
				return ""
			}
			inf := s.infos[d]
			if !s.tables.nonItemTags[n.name] && n.name != "a" && inf.links > 0 && inf.textLen >= 10 {
				a := stats[inf.sig]
				if a == nil {
					a = &agg{lastItem: -1}
					stats[inf.sig] = a
					order = append(order, inf.sig)
				}
				a.count++
				a.text += int64(inf.textLen)
				if a.lastItem != it {
					a.items++
					a.lastItem = it
				}
			}
			stack = append(stack, n.children...)
		}
	}
	bestSig, bestCount := "", 0
	n := len(g.items)
	for _, sig := range order {
		a := stats[sig]
		if float64(a.items) >= 0.6*float64(n) && float64(a.count) >= 1.5*float64(n) && 2*a.text >= itemText && a.count > bestCount {
			bestSig, bestCount = sig, a.count
		}
	}
	return bestSig
}
