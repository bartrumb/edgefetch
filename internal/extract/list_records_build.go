package extract

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Per-record field assembly for ExtractListRecords. Each record subtree is walked once; nested same-shape
// descendants become children and are excluded from the parent's walk, so total work stays linear.

type listSegGo struct {
	text    string
	gap     bool
	link    int32
	heading int32
	hint    int32
	block   int32
	outer   int32 // nearest non-span block (spans merged into their parent)
}

type listHintGo struct {
	kind      string // price|rating|score|date|author|address|phone|title|snippet|count|cell|dt|dd|field:<name>
	attr      string // aria-label/title/datetime/content fallback
	col       int    // table column for kind=cell
	used      bool
	text      strings.Builder
	order     int
	classWord string // rating shown only as a class token (e.g. "star-rating Three")
}

type listLinkGo struct {
	href      string
	titleAttr string
	heading   int32
	hint      int32 // nearest enclosing hint (the link's own hint included)
	text      strings.Builder
	// A card-wide link wrapping several blocks (name / colour / price) has its title in the first block only.
	firstBlock int32
	multiBlock bool
}

type listRecordWalkGo struct {
	full         strings.Builder // all visible record text, for cross-element patterns ("<b>12</b> comments")
	segs         []listSegGo
	links        []*listLinkGo
	headings     []*strings.Builder
	hints        []*listHintGo
	blocks       []*strings.Builder
	image        string
	children     []int32
	hasColorCue  bool
	swatchTitles []string
}

func listClassWordsGo(el *domNodeDOM) []string {
	if el.attribs == nil {
		return nil
	}
	splitWords := func(s string) []string {
		return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
		})
	}
	var out []string
	if v := el.attribs["class"]; v != "" && len(v) <= 512 {
		out = append(out, splitWords(v)...)
	}
	if el.name != "a" {
		for _, k := range el.attrOrder {
			lk := strings.ToLower(k)
			if strings.HasPrefix(lk, "data-") && !strings.HasPrefix(lk, "data-analytics") && len(lk) <= 40 {
				out = append(out, splitWords(lk[5:])...)
			}
		}
	}
	return out
}

func classifyListHintGo(el *domNodeDOM) (string, bool) {
	switch el.name {
	case "time":
		return "date", true
	case "address":
		return "address", true
	case "dt":
		return "dt", true
	case "dd":
		return "dd", true
	}
	if el.attribs == nil {
		return "", false
	}
	if el.name == "a" {
		href := strings.ToLower(strings.TrimSpace(el.attribs["href"]))
		if strings.HasPrefix(href, "tel:") {
			return "phone", true
		}
		if strings.Contains(" "+strings.ToLower(el.attribs["rel"])+" ", " author ") {
			return "author", true
		}
	}
	switch strings.ToLower(strings.TrimSpace(el.attribs["itemprop"])) {
	case "name", "headline":
		return "title", true
	case "price", "lowprice":
		return "price", true
	case "ratingvalue":
		return "rating", true
	case "author", "creator":
		return "author", true
	case "datepublished", "datecreated", "dateposted", "uploaddate":
		return "date", true
	case "address", "streetaddress":
		return "address", true
	case "telephone":
		return "phone", true
	case "description":
		return "snippet", true
	}
	words := listClassWordsGo(el)
	if len(words) == 0 {
		return "", false
	}
	has := func(cands ...string) bool {
		for _, w := range words {
			for _, c := range cands {
				if w == c {
					return true
				}
			}
		}
		return false
	}
	switch {
	case has("count", "num", "counter"):
		return "count", true
	case has("price", "cost", "amount"):
		return "price", true
	case has("rating", "stars"):
		return "rating", true
	case has("score", "points", "votes", "vote", "upvotes", "karma"):
		return "score", true
	case has("author", "byline", "username", "user", "poster", "submitter", "hnuser", "creator"):
		return "author", true
	case has("date", "time", "timestamp", "ago", "posted", "published", "age", "datetime"):
		return "date", true
	case has("address", "adr", "street"):
		return "address", true
	case has("phone", "tel", "telephone"):
		return "phone", true
	case has("location", "locality", "city", "region", "workplace"):
		return "field:location", true
	case has("color", "colour", "colorway"):
		return "field:color", true
	case has("variant"):
		return "field:variant", true
	case has("company", "employer", "organization", "org"):
		return "field:company", true
	case has("salary", "compensation", "wage"):
		return "field:salary", true
	case has("brand"):
		return "field:brand", true
	case has("availability", "instock", "stock"):
		return "field:availability", true
	case has("seller", "merchant", "vendor"):
		return "field:seller", true
	case has("department", "dept", "team"):
		return "field:department", true
	case has("category"):
		return "field:category", true
	case has("tags", "tag", "labels"):
		return "field:tags", true
	case has("source", "domain", "sitebit", "sitestr"):
		return "field:source", true
	case has("metadata", "meta"):
		return "meta", true
	case has("title", "headline", "name", "heading", "titleline"):
		return "title", true
	case has("snippet", "desc", "description", "summary", "excerpt", "body", "abstract", "teaser", "blurb", "comment", "commtext", "message", "md"):
		return "snippet", true
	}
	return "", false
}

func listSigTokensGo(sig string) (string, []string) {
	bar := strings.IndexByte(sig, '|')
	if bar < 0 {
		return sig, nil
	}
	return sig[:bar], strings.Fields(sig[bar+1:])
}

// isListChildMatchGo reports whether descendant d has the same shape as the record group (same tag and a shared
// class token, or both classless / tag-only groups).
func (s *listScan) isListChildMatchGo(d int32, g *listGroup) bool {
	gTag, gToks := listSigTokensGo(g.sig)
	dTag, dToks := listSigTokensGo(s.infos[d].sig)
	if gTag != dTag {
		return false
	}
	if s.infos[d].sig == g.sig || (len(gToks) == 0 && len(dToks) == 0) {
		return true
	}
	if g.tagOnly {
		// tag-only groups: only classless or identically classed descendants count as nested records
		return false
	}
	// Utility-class markup (flex, p-4, ...) shares tokens everywhere, so require most of the class set to agree.
	shared := 0
	for _, a := range gToks {
		for _, b := range dToks {
			if a == b {
				shared++
				break
			}
		}
	}
	union := len(gToks) + len(dToks) - shared
	return union > 0 && shared > 0 && float64(shared) >= 0.6*float64(union)
}

func (s *listScan) walkRecordGo(item int32, g *listGroup, allowChildren bool, companions []int32) *listRecordWalkGo {
	w := &listRecordWalkGo{}
	type frame struct {
		node                      *domNodeDOM
		exit                      bool
		link, head, hnt, blk, out int32
	}
	itemNode := s.infos[item].node
	w.blocks = append(w.blocks, &strings.Builder{})
	stack := []frame{}
	for i := len(companions) - 1; i >= 0; i-- {
		stack = append(stack, frame{node: s.infos[companions[i]].node, link: -1, head: -1, hnt: -1, blk: 0}, frame{exit: true})
	}
	stack = append(stack, frame{node: itemNode, link: -1, head: -1, hnt: -1, blk: 0})
	isRoot := func(n *domNodeDOM) bool {
		if n == itemNode {
			return true
		}
		for _, c := range companions {
			if s.infos[c].node == n {
				return true
			}
		}
		return false
	}
	pendingGap := false
	col := 0
	order := 0
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if f.exit {
			pendingGap = true
			continue
		}
		el := f.node
		if el.kind == nodeTextDOM {
			if len(w.segs) < maxListRecordSegments && strings.TrimSpace(el.data) != "" {
				w.segs = append(w.segs, listSegGo{text: el.data, gap: pendingGap, link: f.link, heading: f.head, hint: f.hnt, block: f.blk, outer: f.out})
				pendingGap = false
			}
			continue
		}
		if el.kind != nodeElementDOM {
			continue
		}
		idx, ok := s.index[el]
		if !ok { // hidden or skipped subtree
			continue
		}
		root := isRoot(el)
		if !root && (s.isListChildMatchGo(idx, g) || (g.childSig != "" && s.infos[idx].sig == g.childSig)) {
			if allowChildren {
				w.children = append(w.children, idx)
			}
			pendingGap = true
			continue
		}
		link, head, hnt, blk, out := f.link, f.head, f.hnt, f.blk, f.out
		switch el.name {
		case "h1", "h2", "h3", "h4", "h5", "h6":
			w.headings = append(w.headings, &strings.Builder{})
			head = int32(len(w.headings) - 1)
		case "img":
			if w.image == "" && el.attribs != nil && el.attribs["width"] != "1" {
				for _, k := range [4]string{"src", "data-src", "data-original", "srcset"} {
					v := strings.TrimSpace(el.attribs[k])
					if k == "srcset" {
						if fs := strings.Fields(v); len(fs) > 0 {
							v = fs[0]
						}
					}
					if v != "" && !strings.HasPrefix(strings.ToLower(v), "data:") {
						if abs := resolveHTTPSHrefFullDocGo(v, s.baseURL, false); abs != "" {
							w.image = abs
							break
						}
					}
				}
			}
		}
		if !root {
			if el.attribs != nil {
				for _, k := range [2]string{"name", "class"} {
					low := strings.ToLower(el.attribs[k])
					if strings.Contains(low, "swatch") || strings.Contains(low, "colorway") {
						w.hasColorCue = true
					}
				}
				if (el.name == "label" || el.name == "button") && len(w.swatchTitles) < 24 {
					if st := cleanListValueGo(el.attribs["title"], 80); st != "" {
						w.swatchTitles = append(w.swatchTitles, st)
					}
				}
			}
			kind, isHint := classifyListHintGo(el)
			if kind == "field:color" {
				w.hasColorCue = true
			}
			if kind == "meta" && hnt >= 0 && strings.HasPrefix(w.hints[hnt].kind, "field:") {
				isHint = false // preserve a specific enclosing field hint (e.g. department-path wrapping body--metadata)
			}
			if g.table >= 0 && (el.name == "td" || el.name == "th") && s.infos[idx].parent == item {
				kind, isHint = "cell", true
			}
			if isHint {
				h := &listHintGo{kind: kind, order: order}
				order++
				if kind == "cell" {
					h.col = col
					col++
				}
				if el.attribs != nil {
					for _, k := range [4]string{"datetime", "aria-label", "title", "content"} {
						if v := strings.TrimSpace(el.attribs[k]); v != "" {
							h.attr = v
							break
						}
					}
				}
				if kind == "rating" {
					h.classWord = ratingClassWordListGo(el)
				}
				w.hints = append(w.hints, h)
				hnt = int32(len(w.hints) - 1)
			}
			// spans are snippet blocks too (a quote or blurb often sits in its own span next to a byline span)
			if blockBoundaryTagsDOM[el.name] || el.name == "span" {
				w.blocks = append(w.blocks, &strings.Builder{})
				blk = int32(len(w.blocks) - 1)
				if el.name != "span" {
					out = blk
				}
			}
		}
		if el.name == "a" && el.attribs != nil {
			if href := strings.TrimSpace(el.attribs["href"]); href != "" {
				l := &listLinkGo{href: href, heading: head, hint: hnt, titleAttr: strings.TrimSpace(el.attribs["title"]), firstBlock: -1}
				w.links = append(w.links, l)
				link = int32(len(w.links) - 1)
			}
		}
		if blockBoundaryTagsDOM[el.name] {
			pendingGap = true
			stack = append(stack, frame{exit: true})
		}
		for i := len(el.children) - 1; i >= 0; i-- {
			stack = append(stack, frame{node: el.children[i], link: link, head: head, hnt: hnt, blk: blk, out: out})
		}
	}
	// Distribute segment text to every entity it belongs to (O(segments)).
	for _, sg := range w.segs {
		appendSeg := func(b *strings.Builder) {
			if sg.gap && b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(sg.text)
		}
		if sg.link >= 0 {
			l := w.links[sg.link]
			if l.firstBlock < 0 {
				l.firstBlock = sg.block
			} else if l.firstBlock != sg.block {
				l.multiBlock = true
			}
			appendSeg(&l.text)
		}
		if sg.heading >= 0 {
			appendSeg(w.headings[sg.heading])
		}
		if sg.hint >= 0 {
			appendSeg(&w.hints[sg.hint].text)
		}
		appendSeg(w.blocks[sg.block])
		appendSeg(&w.full)
	}
	return w
}

// ratingClassWordListGo returns a rating carried only as a class token on a rating element, e.g. "Three" in
// class="star-rating Three" or "4" in class="stars stars-4"; "" when there is none.
func ratingClassWordListGo(el *domNodeDOM) string {
	if el.attribs == nil {
		return ""
	}
	cls := el.attribs["class"]
	if len(cls) > 512 {
		return ""
	}
	for _, tok := range strings.Fields(cls) {
		switch strings.ToLower(tok) {
		case "zero", "one", "two", "three", "four", "five":
			return tok
		}
		if i := strings.LastIndexAny(tok, "-_"); i >= 0 && i+1 < len(tok) && isNumericTokenListGo(tok[i+1:]) && len(tok)-i-1 <= 3 {
			low := strings.ToLower(tok[:i])
			if strings.Contains(low, "star") || strings.Contains(low, "rating") {
				return tok[i+1:]
			}
		}
	}
	return ""
}

func cleanListValueGo(s string, max int) string {
	return limitRunesListGo(collapseAndTrimWhitespaceDOM(s), max)
}

func hasLetterListGo(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

func hasDigitListGo(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			return true
		}
	}
	return false
}

func isNumericTokenListGo(tok string) bool {
	if tok == "" {
		return false
	}
	digits := 0
	for i, r := range tok {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == ',' || r == '.':
		case (r == 'k' || r == 'K' || r == 'm' || r == 'M') && i == len(tok)-1 && digits > 0:
		default:
			return false
		}
	}
	return digits > 0
}

func trimListPunctGo(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsPunct(r) && r != '%' })
}

// scanListTextPatternsGo finds "N comments"-style counts, "N units ago" dates, and "X out of Y" ratings.
func scanListTextPatternsGo(text string, counts map[string]string, date, rating *string) {
	t := listScanTables()
	toks := strings.Fields(text)
	if len(toks) > 2000 {
		toks = toks[:2000]
	}
	for i := 0; i+1 < len(toks); i++ {
		num := trimListPunctGo(toks[i])
		next := strings.ToLower(trimListPunctGo(toks[i+1]))
		if isNumericTokenListGo(num) {
			if key, ok := t.countWords[next]; ok && counts != nil {
				if _, seen := counts[key]; !seen && len(counts) < 8 {
					counts[key] = num + " " + trimListPunctGo(toks[i+1])
				}
			}
			if i+3 < len(toks) && rating != nil && *rating == "" && strings.EqualFold(toks[i+1], "out") && strings.EqualFold(toks[i+2], "of") && isNumericTokenListGo(trimListPunctGo(toks[i+3])) {
				*rating = strings.Join(toks[i:i+4], " ")
			}
		}
		if date != nil && *date == "" && i+2 < len(toks) && t.agoUnits[next] && strings.EqualFold(trimListPunctGo(toks[i+2]), "ago") &&
			(isNumericTokenListGo(num) || strings.EqualFold(num, "a") || strings.EqualFold(num, "an")) {
			*date = num + " " + toks[i+1] + " " + trimListPunctGo(toks[i+2])
		}
	}
	if rating != nil && *rating == "" {
		if i := strings.IndexAny(text, "★☆"); i >= 0 {
			j := i
			for j < len(text) {
				r, sz := utf8.DecodeRuneInString(text[j:])
				if r != '★' && r != '☆' {
					break
				}
				j += sz
			}
			*rating = text[i:j]
		}
	}
}

// findListPriceGo returns the first currency amount in text as written ("$19.99", "19,99 €", "120 USD").
func findListPriceGo(text string) string {
	t := listScanTables()
	rs := []rune(text)
	if len(rs) > 4000 {
		rs = rs[:4000]
	}
	isNum := func(r rune) bool { return r >= '0' && r <= '9' }
	numEnd := func(i int) int {
		for i < len(rs) && (isNum(rs[i]) || ((rs[i] == ',' || rs[i] == '.') && i+1 < len(rs) && isNum(rs[i+1]))) {
			i++
		}
		return i
	}
	for i, r := range rs {
		if t.currencyRunes[r] {
			start := i
			for start > 0 && i-start < 3 && rs[start-1] >= 'A' && rs[start-1] <= 'Z' {
				start--
			}
			j := i + 1
			if j < len(rs) && rs[j] == ' ' {
				j++
			}
			if j < len(rs) && isNum(rs[j]) {
				return string(rs[start:numEnd(j)])
			}
			// trailing symbol: "19,99 €"
			k := i - 1
			if k >= 0 && rs[k] == ' ' {
				k--
			}
			if k >= 0 && isNum(rs[k]) {
				b := k
				for b > 0 && (isNum(rs[b-1]) || rs[b-1] == ',' || rs[b-1] == '.') {
					b--
				}
				return string(rs[b : i+1])
			}
		}
		if isNum(r) && (i == 0 || !isNum(rs[i-1]) && rs[i-1] != ',' && rs[i-1] != '.') {
			e := numEnd(i)
			j := e
			if j < len(rs) && rs[j] == ' ' {
				j++
			}
			if j+3 <= len(rs) && t.currencyCodes[string(rs[j:j+3])] && (j+3 == len(rs) || !unicode.IsLetter(rs[j+3])) {
				return string(rs[i : j+3])
			}
		}
	}
	return ""
}

func isListLabelGo(s string) bool {
	n := utf8.RuneCountInString(s)
	if n < 2 || n > 30 {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && r != ' ' && r != '-' && r != '/' && r != '&' {
			return false
		}
	}
	return true
}

func (s *listScan) accountListBytesGo(r *ListRecord) {
	n := len(r.Title) + len(r.URL) + len(r.Text) + len(r.Price) + len(r.Rating) + len(r.Score) + len(r.Date) +
		len(r.Author) + len(r.Image) + len(r.Address) + len(r.Phone) + 64
	for k, v := range r.Counts {
		n += len(k) + len(v)
	}
	for k, v := range r.Fields {
		n += len(k) + len(v)
	}
	s.outBytes += n
}

func (s *listScan) buildGroupRecords(g *listGroup) []ListRecord {
	g.childSig = s.detectChildRowSigGo(g)
	companions := s.companionsGo(g)
	var out []ListRecord
	for _, it := range g.items {
		if s.emitted >= MaxListRecords || s.outBytes >= maxListRecordsOutBytes {
			break
		}
		if rec, ok := s.buildRecordGo(it, g, 0, companions[it]); ok {
			out = append(out, rec)
		}
	}
	if len(out) < minListGroupItems {
		return nil
	}
	s.splitConsistentJobMetaLinesGo(out, g)
	return out
}

func hasJobKeywordTokenGo(s string) bool {
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	for _, w := range words {
		switch w {
		case "job", "jobs", "role", "roles", "position", "positions", "opening", "openings", "career", "careers", "vacancy", "vacancies":
			return true
		}
	}
	return false
}

func (s *listScan) isJobItemContextGo(item int32, links []*listLinkGo) bool {
	if hasJobKeywordTokenGo(s.baseURL) {
		return true
	}
	for _, l := range links {
		if hasJobKeywordTokenGo(l.href) {
			return true
		}
	}
	for cur := item; cur >= 0; cur = s.infos[cur].parent {
		nd := s.infos[cur].node
		if nd != nil && nd.attribs != nil {
			if hasJobKeywordTokenGo(nd.attribs["class"]) || hasJobKeywordTokenGo(nd.attribs["id"]) {
				return true
			}
		}
	}
	return false
}

func looksLikeLocationOrWorkplaceGo(v string) bool {
	low := strings.ToLower(v)
	for _, kw := range []string{"remote", "hybrid", "onsite", "on-site", "in-office", "office", "anywhere", "worldwide"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	if comma := strings.IndexByte(v, ','); comma > 1 && comma+2 < len(v) && utf8.RuneCountInString(v) <= 60 {
		return true
	}
	return false
}

func containsMetaSeparatorGo(s string) bool {
	if strings.ContainsRune(s, '•') {
		return true
	}
	for _, sep := range [3]string{" · ", " | ", " — "} {
		if strings.Contains(s, sep) {
			return true
		}
	}
	return false
}

// splitConsistentJobMetaLinesGo splits job-board meta lines such as "Account Management • Hybrid - Be close to an office"
// into fields.department and fields.location when the same 2-part separator pattern holds across every record in the group.
func (s *listScan) splitConsistentJobMetaLinesGo(recs []ListRecord, g *listGroup) {
	if len(recs) < minListGroupItems {
		return
	}
	jobCtx := hasJobKeywordTokenGo(s.baseURL)
	if !jobCtx && len(g.items) > 0 {
		jobCtx = s.isJobItemContextGo(g.items[0], nil)
	}
	if !jobCtx {
		urlHits := 0
		for _, r := range recs {
			if hasJobKeywordTokenGo(r.URL) {
				urlHits++
			}
		}
		jobCtx = 2*urlHits >= len(recs)
	}
	for _, sep := range [5]string{" • ", "•", " · ", " | ", " / "} {
		parts := make([][2]string, len(recs))
		allMatch := true
		locLike := 0
		for i, r := range recs {
			if !strings.Contains(r.Text, sep) {
				allMatch = false
				break
			}
			sp := strings.Split(r.Text, sep)
			if len(sp) != 2 {
				allMatch = false
				break
			}
			left := cleanListValueGo(sp[0], maxListRecordFieldRunes)
			right := cleanListValueGo(sp[1], maxListRecordFieldRunes)
			ln, rn := utf8.RuneCountInString(left), utf8.RuneCountInString(right)
			if ln < 2 || ln > 80 || rn < 2 || rn > 120 || !hasLetterListGo(left) || !hasLetterListGo(right) || strings.HasSuffix(right, ".") {
				allMatch = false
				break
			}
			if looksLikeLocationOrWorkplaceGo(right) {
				locLike++
			}
			parts[i] = [2]string{left, right}
		}
		if !allMatch || (!jobCtx && 2*locLike < len(recs)) {
			continue
		}
		for i := range recs {
			if recs[i].Fields == nil {
				recs[i].Fields = make(map[string]string, 2)
			}
			if recs[i].Fields["department"] == "" && len(recs[i].Fields) < maxListRecordFields {
				recs[i].Fields["department"] = parts[i][0]
				s.outBytes += len("department") + len(parts[i][0])
			}
			if recs[i].Fields["location"] == "" && len(recs[i].Fields) < maxListRecordFields {
				recs[i].Fields["location"] = parts[i][1]
				s.outBytes += len("location") + len(parts[i][1])
			}
		}
		return
	}
}

func (s *listScan) buildRecordGo(item int32, g *listGroup, depth int, companions []int32) (ListRecord, bool) {
	w := s.walkRecordGo(item, g, depth < MaxListRecordDepth, companions)
	el := s.infos[item].node
	rec := ListRecord{Depth: depth}
	counts := map[string]string{}
	fields := map[string]string{}
	setField := func(k, v string) {
		k = strings.TrimSpace(k)
		v = cleanListValueGo(v, maxListRecordFieldRunes)
		if k == "" || v == "" || len(fields) >= maxListRecordFields {
			return
		}
		if _, seen := fields[k]; !seen {
			fields[k] = v
		}
	}
	// addFieldValue appends repeated class-labelled values (several tag links) instead of keeping only the first.
	addFieldValue := func(k, v string) {
		v = cleanListValueGo(v, maxListRecordFieldRunes)
		if !hasLetterListGo(v) && !hasDigitListGo(v) {
			return // punctuation-only wrappers such as "()" around a nested value
		}
		prev, seen := fields[k]
		if !seen {
			setField(k, v)
			return
		}
		if prev == v || strings.Contains(", "+prev+", ", ", "+v+", ") {
			return
		}
		fields[k] = limitRunesListGo(prev+", "+v, maxListRecordFieldRunes)
	}

	// Custom elements carrying their data in attributes.
	if strings.IndexByte(el.name, '-') > 0 {
		for _, k := range el.attrOrder {
			v := el.attribs[k]
			if !isListDataAttrGo(k, v) {
				continue
			}
			key := strings.TrimPrefix(k, "data-")
			val := cleanListValueGo(v, maxListRecordFieldRunes)
			switch key {
			case "title", "post-title", "name", "headline", "label":
				if rec.Title == "" {
					rec.Title = val
				}
			case "url", "href", "permalink", "link", "content-href":
				if rec.URL == "" {
					rec.URL = resolveHTTPSHrefFullDocGo(v, s.baseURL, false)
				}
			case "price":
				rec.Price = val
			case "rating":
				rec.Rating = val
			case "score", "points", "votes":
				rec.Score = val
			case "comment-count", "comments", "num-comments", "commentcount":
				counts["comments"] = val
			case "review-count", "reviews":
				counts["reviews"] = val
			case "author", "user", "username":
				rec.Author = val
			case "date", "created", "created-timestamp", "timestamp", "published", "time":
				rec.Date = val
			case "image", "img", "thumbnail", "src":
				rec.Image = resolveHTTPSHrefFullDocGo(v, s.baseURL, false)
			case "address":
				rec.Address = val
			case "phone":
				rec.Phone = val
			default:
				setField(key, val)
			}
		}
	}

	hintText := func(h *listHintGo) string { return cleanListValueGo(h.text.String(), maxListRecordFieldRunes) }
	var header []string
	if g.table >= 0 {
		header = s.tableHead[g.table]
	}
	isJobItem := s.isJobItemContextGo(item, w.links)
	var pendingDT string
	var snippetHint string
	var metaHint string
	for _, h := range w.hints {
		txt := hintText(h)
		take := func(dst *string, ok bool) {
			if ok && *dst == "" {
				*dst = txt
				h.used = true
			}
		}
		switch h.kind {
		case "price":
			take(&rec.Price, hasDigitListGo(txt))
			if rec.Price == "" && hasDigitListGo(h.attr) {
				rec.Price, h.used = cleanListValueGo(h.attr, 80), true
			}
		case "rating":
			if rec.Rating == "" {
				if hasDigitListGo(txt) || strings.ContainsAny(txt, "★☆") {
					rec.Rating, h.used = txt, true
				} else if hasDigitListGo(h.attr) {
					rec.Rating, h.used = cleanListValueGo(h.attr, 80), true
				} else if txt == "" && h.classWord != "" {
					rec.Rating, h.used = h.classWord, true
				}
			}
		case "score":
			take(&rec.Score, hasDigitListGo(txt))
		case "date":
			if rec.Date == "" {
				if txt != "" {
					rec.Date, h.used = txt, true
				} else if h.attr != "" {
					rec.Date, h.used = cleanListValueGo(h.attr, 80), true
				}
			}
		case "author":
			take(&rec.Author, txt != "" && utf8.RuneCountInString(txt) <= 80)
		case "address":
			take(&rec.Address, txt != "")
		case "phone":
			take(&rec.Phone, txt != "")
		case "title":
			take(&rec.Title, hasLetterListGo(txt)) // a "title" cell holding only a rank ("1.") is not the title
		case "snippet":
			full := cleanListValueGo(h.text.String(), maxListRecordTextRunes)
			if utf8.RuneCountInString(full) > utf8.RuneCountInString(snippetHint) {
				snippetHint = full
			}
		case "meta":
			if txt != "" {
				if isJobItem && !containsMetaSeparatorGo(txt) {
					h.used = true
					addFieldValue("location", txt)
				} else if utf8.RuneCountInString(txt) > utf8.RuneCountInString(metaHint) {
					metaHint = txt
				}
			}
		case "cell":
			if h.col < len(header) && header[h.col] != "" && txt != "" {
				setField(header[h.col], txt)
				h.used = true
			}
		case "dt":
			pendingDT = strings.TrimSuffix(txt, ":")
			h.used = true
		case "dd":
			if pendingDT != "" && txt != "" {
				setField(pendingDT, txt)
				h.used = true
			}
			pendingDT = ""
		default:
			if strings.HasPrefix(h.kind, "field:") && txt != "" {
				h.used = true
				if strings.HasSuffix(txt, ":") && isListLabelGo(strings.TrimSuffix(txt, ":")) {
					continue // just the label ("Tags:"); the values sit in nested elements
				}
				addFieldValue(strings.TrimPrefix(h.kind, "field:"), txt)
			}
		}
	}

	// Title: heading > hinted title > first link of a table row > longest substantive link.
	titleHeading, titleLink := int32(-1), int32(-1)
	titleFirstBlockOnly := false
	inTitle := func(sg listSegGo) bool {
		if titleHeading >= 0 && sg.heading == titleHeading {
			return true
		}
		return titleLink >= 0 && sg.link == titleLink && (!titleFirstBlockOnly || sg.block == w.links[titleLink].firstBlock)
	}
	for i, hb := range w.headings {
		if t := cleanListValueGo(hb.String(), maxListRecordFieldRunes); t != "" {
			if rec.Title == "" {
				rec.Title = t
			}
			titleHeading = int32(i)
			break
		}
	}
	if titleHeading >= 0 {
		for i, l := range w.links {
			if l.heading == titleHeading {
				titleLink = int32(i)
				break
			}
		}
	}
	if rec.Title == "" || titleLink < 0 {
		best, bestLen := int32(-1), 0
		for i, l := range w.links {
			t := cleanListValueGo(l.text.String(), maxListRecordFieldRunes)
			n := utf8.RuneCountInString(t)
			if t == "" || (rec.Author != "" && t == rec.Author) {
				continue
			}
			if l.hint >= 0 && w.hints[l.hint].used && w.hints[l.hint].kind != "title" {
				continue // a tag, author, price or other labelled field link is never the record title
			}
			if rec.Title != "" && t == rec.Title {
				best = int32(i)
				break
			}
			if n > bestLen {
				best, bestLen = int32(i), n
			}
		}
		if best >= 0 {
			t := cleanListValueGo(w.links[best].text.String(), maxListRecordFieldRunes)
			n := utf8.RuneCountInString(t)
			if l := w.links[best]; l.multiBlock {
				var fb strings.Builder
				for _, sg := range w.segs {
					if sg.link == best && sg.block == l.firstBlock {
						if sg.gap && fb.Len() > 0 {
							fb.WriteByte(' ')
						}
						fb.WriteString(sg.text)
					}
				}
				if first := cleanListValueGo(fb.String(), maxListRecordFieldRunes); first != "" {
					t, n = first, utf8.RuneCountInString(first)
				}
			}
			if rec.Title == "" && (g.table >= 0 || n >= 10 || float64(n) >= 0.25*float64(s.infos[item].textLen)) {
				rec.Title = t
				titleLink = best
				titleFirstBlockOnly = w.links[best].multiBlock
			} else if rec.Title == t {
				titleLink = best
			}
		}
	}
	// A visibly truncated link title ("A Light in the ...") is expanded from the same link's title attribute.
	if titleLink >= 0 && rec.Title != "" {
		if full := cleanListValueGo(w.links[titleLink].titleAttr, maxListRecordFieldRunes); full != "" && full != rec.Title {
			prefix := strings.TrimSpace(strings.TrimRight(strings.TrimSuffix(rec.Title, "…"), "."))
			if (strings.HasSuffix(rec.Title, "...") || strings.HasSuffix(rec.Title, "…")) && prefix != "" && strings.HasPrefix(full, prefix) {
				rec.Title = full
			}
		}
	}
	if rec.Title == "" && g.table >= 0 {
		for _, h := range w.hints {
			if h.kind == "cell" {
				rec.Title = hintText(h)
				break
			}
		}
	}

	// URL: title link > the item itself when it is a link > first non-author, non-tel link.
	if rec.URL == "" {
		cands := []string{}
		if titleLink >= 0 {
			cands = append(cands, w.links[titleLink].href)
		}
		if el.name == "a" && el.attribs != nil {
			cands = append(cands, el.attribs["href"])
		}
		for _, l := range w.links {
			lt := cleanListValueGo(l.text.String(), 200)
			if rec.Author != "" && lt == rec.Author {
				continue
			}
			cands = append(cands, l.href)
		}
		for _, c := range cands {
			lc := strings.ToLower(strings.TrimSpace(c))
			if strings.HasPrefix(lc, "tel:") || strings.HasPrefix(lc, "mailto:") {
				continue
			}
			if abs := resolveHTTPSHrefFullDocGo(c, s.baseURL, false); abs != "" {
				rec.URL = abs
				break
			}
		}
	}
	if rec.Phone == "" {
		for _, l := range w.links {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(l.href)), "tel:") {
				rec.Phone = cleanListValueGo(l.text.String(), 80)
				break
			}
		}
	}
	if rec.Image == "" {
		rec.Image = w.image
	}

	// Text patterns over the whole record text, so values split across elements ("<b>12</b> comments") still match.
	var dateP, ratingP string
	scanListTextPatternsGo(w.full.String(), counts, &dateP, &ratingP)
	if rec.Date == "" {
		rec.Date = dateP
	}
	if rec.Rating == "" {
		rec.Rating = ratingP
	}
	// "by <a>name</a>" with no author markup: the link right after a "by" text is the author.
	authorLink := int32(-1)
	if rec.Author == "" {
		for i := 0; i+1 < len(w.segs); i++ {
			lt := strings.ToLower(strings.TrimSpace(w.segs[i].text))
			nx := w.segs[i+1]
			if w.segs[i].link < 0 && (lt == "by" || (strings.HasSuffix(lt, " by") && utf8.RuneCountInString(lt) <= 12)) && nx.link >= 0 && !inTitle(nx) {
				if name := cleanListValueGo(w.links[nx.link].text.String(), 80); hasLetterListGo(name) {
					rec.Author, authorLink = name, nx.link
				}
				break
			}
		}
	}
	// Leftover text per block: segments not already consumed by the title or a labelled field. Two views: spans as
	// their own blocks (a quote apart from its byline) and spans merged into their parent block.
	leftover := make([]strings.Builder, len(w.blocks))
	leftoverOuter := make([]strings.Builder, len(w.blocks))
	for _, sg := range w.segs {
		if (sg.hint >= 0 && w.hints[sg.hint].used) || inTitle(sg) || (authorLink >= 0 && sg.link == authorLink) {
			continue
		}
		for _, b := range [2]*strings.Builder{&leftover[sg.block], &leftoverOuter[sg.outer]} {
			if sg.gap && b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(sg.text)
		}
	}
	if rec.Price == "" {
		for i := range leftover {
			if p := findListPriceGo(leftover[i].String()); p != "" {
				rec.Price = p
				break
			}
		}
	}
	for k, v := range counts {
		if v == rec.Score || v == rec.Rating {
			delete(counts, k)
		}
	}
	pendingLabel := ""
	for _, sg := range w.segs {
		if (sg.hint >= 0 && w.hints[sg.hint].used) || sg.heading >= 0 || inTitle(sg) {
			pendingLabel = ""
			continue
		}
		t := collapseAndTrimWhitespaceDOM(sg.text)
		if pendingLabel != "" {
			if t != "" {
				setField(pendingLabel, t)
			}
			pendingLabel = ""
			continue
		}
		if strings.HasSuffix(t, ":") && isListLabelGo(strings.TrimSuffix(t, ":")) {
			pendingLabel = strings.TrimSuffix(t, ":")
			continue
		}
		if c := strings.Index(t, ": "); c > 0 && isListLabelGo(t[:c]) && !containsMetaSeparatorGo(collapseAndTrimWhitespaceDOM(leftoverOuter[sg.outer].String())) {
			if v := strings.TrimSpace(t[c+2:]); v != "" && utf8.RuneCountInString(v) <= 120 {
				setField(t[:c], v)
			}
		}
	}

	// Short colourway / swatch value slot under the title on product cards (e.g. "<p>Natural Black</p>" paired with
	// swatch labels or a data-product-colorway slot).
	if fields["color"] == "" && (w.hasColorCue || len(w.swatchTitles) > 0) {
		matchesSwatch := func(val string) bool {
			vl := strings.ToLower(val)
			for _, st := range w.swatchTitles {
				sl := strings.ToLower(st)
				if sl == vl || strings.HasPrefix(sl, vl+" ") || strings.HasPrefix(sl, vl+" (") {
					return true
				}
			}
			return false
		}
		inTitleLinkBlock := func(blk int32) bool {
			if titleLink < 0 || !w.links[titleLink].multiBlock || blk <= w.links[titleLink].firstBlock {
				return false
			}
			for _, sg := range w.segs {
				if sg.block == blk && sg.link == titleLink {
					return true
				}
			}
			return false
		}
		for b := range leftover {
			val := cleanListValueGo(leftover[b].String(), 80)
			rn := utf8.RuneCountInString(val)
			if rn < 2 || rn > 60 || val == rec.Title || val == rec.Price || !hasLetterListGo(val) || findListPriceGo(val) != "" {
				continue
			}
			if matchesSwatch(val) || (w.hasColorCue && inTitleLinkBlock(int32(b))) {
				setField("color", val)
				break
			}
		}
	}

	// Snippet: hinted snippet, else the longest block of leftover (non-title, non-field) text.
	primary := map[string]bool{rec.Title: true, rec.Price: true, rec.Date: true, rec.Author: true, rec.Rating: true, rec.Score: true}
	if cVal := fields["color"]; cVal != "" {
		primary[cVal] = true
	}
	if snippetHint != "" && !primary[snippetHint] && utf8.RuneCountInString(snippetHint) >= 15 {
		rec.Text = snippetHint
	} else {
		longest := func(bs []strings.Builder) string {
			best := ""
			for i := range bs {
				t := collapseAndTrimWhitespaceDOM(bs[i].String())
				if utf8.RuneCountInString(t) >= 25 && !primary[t] && utf8.RuneCountInString(t) > utf8.RuneCountInString(best) {
					best = t
				}
			}
			return best
		}
		best, merged := longest(leftover), longest(leftoverOuter)
		// Keep the span-level block only when it holds nearly all of its parent's text (a quote beside a short byline),
		// not when it drops a sibling span such as "Department • Location".
		if 5*utf8.RuneCountInString(best) < 4*utf8.RuneCountInString(merged) {
			best = merged
		}
		if best == "" && metaHint != "" && !primary[metaHint] {
			best = metaHint
		}
		rec.Text = limitRunesListGo(best, maxListRecordTextRunes)
	}
	for k, v := range fields {
		if primary[v] && (k == "title") {
			delete(fields, k)
		}
	}
	if len(counts) > 0 {
		rec.Counts = counts
	}
	if len(fields) > 0 {
		rec.Fields = fields
	}
	if rec.Title == "" && rec.URL == "" && rec.Text == "" && len(rec.Fields) == 0 && rec.Price == "" {
		return rec, false
	}
	s.emitted++
	s.accountListBytesGo(&rec)
	for _, c := range w.children {
		if s.emitted >= MaxListRecords || s.outBytes >= maxListRecordsOutBytes {
			break
		}
		if child, ok := s.buildRecordGo(c, g, depth+1, nil); ok {
			rec.Children = append(rec.Children, child)
		}
	}
	return rec, true
}

// ListRecordsToMaps converts records to generic maps (the shape of `records` on scrape results).
func ListRecordsToMaps(recs []ListRecord) []map[string]any {
	if len(recs) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		m := map[string]any{"depth": r.Depth}
		for k, v := range map[string]string{"title": r.Title, "url": r.URL, "text": r.Text, "price": r.Price, "rating": r.Rating,
			"score": r.Score, "date": r.Date, "author": r.Author, "image": r.Image, "address": r.Address, "phone": r.Phone} {
			if v != "" {
				m[k] = v
			}
		}
		if len(r.Counts) > 0 {
			c := make(map[string]any, len(r.Counts))
			for k, v := range r.Counts {
				c[k] = v
			}
			m["counts"] = c
		}
		if len(r.Fields) > 0 {
			f := make(map[string]any, len(r.Fields))
			for k, v := range r.Fields {
				f[k] = v
			}
			m["fields"] = f
		}
		if kids := ListRecordsToMaps(r.Children); len(kids) > 0 {
			m["children"] = kids
		}
		out = append(out, m)
	}
	return out
}
