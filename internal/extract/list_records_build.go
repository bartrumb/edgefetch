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
}

type listHintGo struct {
	kind  string // price|rating|score|date|author|address|phone|title|snippet|count|cell|dt|dd|field:<name>
	attr  string // aria-label/title/datetime/content fallback
	col   int    // table column for kind=cell
	used  bool
	text  strings.Builder
	order int
}

type listLinkGo struct {
	href    string
	author  bool
	heading int32
	text    strings.Builder
}

type listRecordWalkGo struct {
	segs     []listSegGo
	links    []*listLinkGo
	headings []*strings.Builder
	hints    []*listHintGo
	blocks   []*strings.Builder
	image    string
	children []int32
}

func listClassWordsGo(el *domNodeDOM) []string {
	if el.attribs == nil {
		return nil
	}
	v := el.attribs["class"]
	if v == "" || len(v) > 512 {
		return nil
	}
	return strings.FieldsFunc(strings.ToLower(v), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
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
	case has("location", "locality", "city"):
		return "field:location", true
	case has("company", "employer", "organization", "org"):
		return "field:company", true
	case has("salary", "compensation", "wage"):
		return "field:salary", true
	case has("brand"):
		return "field:brand", true
	case has("seller", "merchant", "vendor"):
		return "field:seller", true
	case has("category", "department", "team"):
		return "field:category", true
	case has("tags", "tag", "labels"):
		return "field:tags", true
	case has("source", "domain", "sitebit", "sitestr"):
		return "field:source", true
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
	if g.tagOnly || (len(gToks) == 0 && len(dToks) == 0) {
		return true
	}
	for _, a := range gToks {
		if a == "*" {
			return true
		}
		for _, b := range dToks {
			if a == b {
				return true
			}
		}
	}
	return false
}

func (s *listScan) walkRecordGo(item int32, g *listGroup, allowChildren bool) *listRecordWalkGo {
	w := &listRecordWalkGo{}
	type frame struct {
		node                 *domNodeDOM
		exit                 bool
		link, head, hnt, blk int32
	}
	itemNode := s.infos[item].node
	w.blocks = append(w.blocks, &strings.Builder{})
	stack := []frame{{node: itemNode, link: -1, head: -1, hnt: -1, blk: 0}}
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
				w.segs = append(w.segs, listSegGo{text: el.data, gap: pendingGap, link: f.link, heading: f.head, hint: f.hnt, block: f.blk})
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
		if el != itemNode && s.isListChildMatchGo(idx, g) {
			if allowChildren {
				w.children = append(w.children, idx)
			}
			pendingGap = true
			continue
		}
		link, head, hnt, blk := f.link, f.head, f.hnt, f.blk
		if el.name == "a" && el.attribs != nil {
			if href := strings.TrimSpace(el.attribs["href"]); href != "" {
				l := &listLinkGo{href: href, heading: head}
				w.links = append(w.links, l)
				link = int32(len(w.links) - 1)
			}
		}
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
		if el != itemNode {
			kind, isHint := classifyListHintGo(el)
			if g.table >= 0 && f.node != nil && (el.name == "td" || el.name == "th") && s.infos[idx].parent == item {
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
				w.hints = append(w.hints, h)
				hnt = int32(len(w.hints) - 1)
			}
			if blockBoundaryTagsDOM[el.name] {
				w.blocks = append(w.blocks, &strings.Builder{})
				blk = int32(len(w.blocks) - 1)
			}
		}
		if blockBoundaryTagsDOM[el.name] {
			pendingGap = true
			stack = append(stack, frame{exit: true})
		}
		for i := len(el.children) - 1; i >= 0; i-- {
			stack = append(stack, frame{node: el.children[i], link: link, head: head, hnt: hnt, blk: blk})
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
			appendSeg(&w.links[sg.link].text)
		}
		if sg.heading >= 0 {
			appendSeg(w.headings[sg.heading])
		}
		if sg.hint >= 0 {
			appendSeg(&w.hints[sg.hint].text)
		}
		appendSeg(w.blocks[sg.block])
	}
	return w
}

func cleanListValueGo(s string, max int) string {
	return limitRunesListGo(collapseAndTrimWhitespaceDOM(s), max)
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
	if len(toks) > 400 {
		toks = toks[:400]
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
	var out []ListRecord
	for _, it := range g.items {
		if s.emitted >= MaxListRecords || s.outBytes >= maxListRecordsOutBytes {
			break
		}
		if rec, ok := s.buildRecordGo(it, g, 0); ok {
			out = append(out, rec)
		}
	}
	if len(out) < minListGroupItems {
		return nil
	}
	return out
}

func (s *listScan) buildRecordGo(item int32, g *listGroup, depth int) (ListRecord, bool) {
	w := s.walkRecordGo(item, g, depth < MaxListRecordDepth)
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
	var pendingDT string
	var snippetHint string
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
			take(&rec.Title, txt != "")
		case "snippet":
			full := cleanListValueGo(h.text.String(), maxListRecordTextRunes)
			if utf8.RuneCountInString(full) > utf8.RuneCountInString(snippetHint) {
				snippetHint = full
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
				setField(strings.TrimPrefix(h.kind, "field:"), txt)
				h.used = true
			}
		}
	}

	// Title: heading > hinted title > first link of a table row > longest substantive link.
	titleHeading, titleLink := int32(-1), int32(-1)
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
			if rec.Title == "" && (g.table >= 0 || n >= 10 || float64(n) >= 0.25*float64(s.infos[item].textLen)) {
				rec.Title = t
				titleLink = best
			} else if rec.Title == t {
				titleLink = best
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

	// Text patterns over full block texts (counts, relative dates, star ratings, prices, label: value).
	var dateP, ratingP string
	for _, b := range w.blocks {
		scanListTextPatternsGo(b.String(), counts, &dateP, &ratingP)
	}
	for _, l := range w.links {
		scanListTextPatternsGo(l.text.String(), counts, &dateP, &ratingP)
	}
	if rec.Date == "" {
		rec.Date = dateP
	}
	if rec.Rating == "" {
		rec.Rating = ratingP
	}
	// Leftover text per block: segments not already consumed by the title or a labelled field.
	leftover := make([]strings.Builder, len(w.blocks))
	for _, sg := range w.segs {
		if (sg.hint >= 0 && w.hints[sg.hint].used) || (titleHeading >= 0 && sg.heading == titleHeading) || (titleLink >= 0 && sg.link == titleLink) {
			continue
		}
		b := &leftover[sg.block]
		if sg.gap && b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(sg.text)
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
		if (sg.hint >= 0 && w.hints[sg.hint].used) || sg.heading >= 0 || (titleLink >= 0 && sg.link == titleLink) {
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
		if c := strings.Index(t, ": "); c > 0 && isListLabelGo(t[:c]) {
			if v := strings.TrimSpace(t[c+2:]); v != "" && utf8.RuneCountInString(v) <= 120 {
				setField(t[:c], v)
			}
		}
	}

	// Snippet: hinted snippet, else the longest block of leftover (non-title, non-field) text.
	primary := map[string]bool{rec.Title: true, rec.Price: true, rec.Date: true, rec.Author: true, rec.Rating: true, rec.Score: true}
	if snippetHint != "" && !primary[snippetHint] && utf8.RuneCountInString(snippetHint) >= 15 {
		rec.Text = snippetHint
	} else {
		best := ""
		for i := range leftover {
			t := collapseAndTrimWhitespaceDOM(leftover[i].String())
			if utf8.RuneCountInString(t) >= 25 && !primary[t] && len(t) > len(best) {
				best = t
			}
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
		if child, ok := s.buildRecordGo(c, g, depth+1); ok {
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
