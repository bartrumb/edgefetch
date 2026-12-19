package extract

import (
	"strings"
	"unicode/utf8"
)

// listRecordBuilder turns the walk over one record's elements into a ListRecord. Markup that names a value wins over
// text that only looks like one, so each step fills only what the steps before it left empty.
type listRecordBuilder struct {
	scan  *listScan
	group *listGroup
	item  int32
	walk  *listRecordWalkGo

	rec    ListRecord
	counts map[string]string
	fields map[string]string

	titleHeading   int32 // index in walk.headings, or -1
	titleLink      int32 // index in walk.links, or -1
	titleIsInBlock bool  // the title is only the first block of titleLink
	authorLink     int32 // index in walk.links, or -1

	snippetHint string // the longest text marked as a snippet
	metaHint    string // the longest text marked as "meta"

	// The text of each block that no title, author or marked value used. leftover keeps a <span> as a block of its own,
	// leftoverMerged counts it to the block around it.
	leftover       []strings.Builder
	leftoverMerged []strings.Builder
}

func (s *listScan) buildRecordGo(item int32, g *listGroup, depth int, companions []int32) (ListRecord, bool) {
	b := &listRecordBuilder{
		scan: s, group: g, item: item,
		walk:   s.walkRecordGo(item, g, depth < MaxListRecordDepth, companions),
		rec:    ListRecord{Depth: depth},
		counts: map[string]string{}, fields: map[string]string{},
		titleHeading: -1, titleLink: -1, authorLink: -1,
	}
	b.readElementAttributes()
	b.readHints()
	b.findTitle()
	b.findURL()
	b.findPhoneAndImage()
	b.readTextPatterns()
	b.findAuthorAfterBy()
	b.collectLeftoverText()
	b.findPriceInText()
	b.dropCountsThatAreScores()
	b.readLabelledText()
	b.findColor()
	b.chooseText()

	if len(b.counts) > 0 {
		b.rec.Counts = b.counts
	}
	if len(b.fields) > 0 {
		b.rec.Fields = b.fields
	}
	rec := b.rec
	if rec.Title == "" && rec.URL == "" && rec.Text == "" && len(rec.Fields) == 0 && rec.Price == "" {
		return rec, false
	}
	s.emitted++
	s.accountListBytesGo(&rec)
	for _, c := range b.walk.children {
		if s.emitted >= MaxListRecords || s.outBytes >= maxListRecordsOutBytes {
			break
		}
		if child, ok := s.buildRecordGo(c, g, depth+1, nil); ok {
			rec.Children = append(rec.Children, child)
		}
	}
	return rec, true
}

// setField keeps the first value of a field.
func (b *listRecordBuilder) setField(name, value string) {
	name = strings.TrimSpace(name)
	value = cleanListValueGo(value, maxListRecordFieldRunes)
	if name == "" || value == "" || len(b.fields) >= maxListRecordFields {
		return
	}
	if _, seen := b.fields[name]; !seen {
		b.fields[name] = value
	}
}

// addFieldValue joins the values of a field that occurs more than once, such as several tag links.
func (b *listRecordBuilder) addFieldValue(name, value string) {
	value = cleanListValueGo(value, maxListRecordFieldRunes)
	if !hasLetterListGo(value) && !hasDigitListGo(value) {
		return // only punctuation, such as the "()" around a nested value
	}
	before, seen := b.fields[name]
	if !seen {
		b.setField(name, value)
		return
	}
	if before == value || strings.Contains(", "+before+", ", ", "+value+", ") {
		return
	}
	b.fields[name] = limitRunesListGo(before+", "+value, maxListRecordFieldRunes)
}

// readElementAttributes reads a custom element that carries its data in attributes: <x-post post-title="..." score="5">.
func (b *listRecordBuilder) readElementAttributes() {
	el := b.scan.infos[b.item].node
	if strings.IndexByte(el.name, '-') <= 0 {
		return
	}
	for _, name := range el.attrOrder {
		if value := el.attribs[name]; isListDataAttrGo(name, value) {
			b.readElementAttribute(strings.TrimPrefix(name, "data-"), value)
		}
	}
}

func (b *listRecordBuilder) readElementAttribute(name, raw string) {
	rec := &b.rec
	value := cleanListValueGo(raw, maxListRecordFieldRunes)
	switch name {
	case "title", "post-title", "name", "headline", "label":
		if rec.Title == "" {
			rec.Title = value
		}
	case "url", "href", "permalink", "link", "content-href":
		if rec.URL == "" {
			rec.URL = resolveHTTPSHrefFullDocGo(raw, b.scan.baseURL, false)
		}
	case "price":
		rec.Price = value
	case "rating":
		rec.Rating = value
	case "score", "points", "votes":
		rec.Score = value
	case "comment-count", "comments", "num-comments", "commentcount":
		b.counts["comments"] = value
	case "review-count", "reviews":
		b.counts["reviews"] = value
	case "author", "user", "username":
		rec.Author = value
	case "date", "created", "created-timestamp", "timestamp", "published", "time":
		rec.Date = value
	case "image", "img", "thumbnail", "src":
		rec.Image = resolveHTTPSHrefFullDocGo(raw, b.scan.baseURL, false)
	case "address":
		rec.Address = value
	case "phone":
		rec.Phone = value
	default:
		b.setField(name, value)
	}
}

func (h *listHintGo) cleanText() string {
	return cleanListValueGo(h.text.String(), maxListRecordFieldRunes)
}

// fill sets an empty dst to value when ok, and marks the hint as used.
func (h *listHintGo) fill(dst *string, value string, ok bool) {
	if ok && *dst == "" {
		*dst = value
		h.used = true
	}
}

// readHints takes the values that the page marks with a tag, a class or an attribute.
func (b *listRecordBuilder) readHints() {
	var header []string
	if b.group.table >= 0 {
		header = b.scan.tableHead[b.group.table]
	}
	isJob := b.scan.isJobItemContextGo(b.item, b.walk.links)
	term := "" // of the last <dt>
	for _, h := range b.walk.hints {
		text := h.cleanText()
		switch h.kind {
		case "snippet":
			b.snippetHint = longerText(b.snippetHint, cleanListValueGo(h.text.String(), maxListRecordTextRunes))
		case "meta":
			if isJob && text != "" && !containsMetaSeparatorGo(text) {
				h.used = true
				b.addFieldValue("location", text)
			} else {
				b.metaHint = longerText(b.metaHint, text)
			}
		case "cell":
			if h.col < len(header) && header[h.col] != "" && text != "" {
				b.setField(header[h.col], text)
				h.used = true
			}
		case "dt":
			term = strings.TrimSuffix(text, ":")
			h.used = true
		case "dd":
			if term != "" && text != "" {
				b.setField(term, text)
				h.used = true
			}
			term = ""
		default:
			b.readValueHint(h, text)
		}
	}
}

// longerText returns the text with more characters, and a when they are equal.
func longerText(a, b string) string {
	if utf8.RuneCountInString(b) > utf8.RuneCountInString(a) {
		return b
	}
	return a
}

func (b *listRecordBuilder) readValueHint(h *listHintGo, text string) {
	rec := &b.rec
	attr := cleanListValueGo(h.attr, 80)
	switch h.kind {
	case "price":
		h.fill(&rec.Price, text, hasDigitListGo(text))
		h.fill(&rec.Price, attr, hasDigitListGo(h.attr))
	case "rating":
		h.fill(&rec.Rating, text, hasDigitListGo(text) || strings.ContainsAny(text, "★☆"))
		h.fill(&rec.Rating, attr, hasDigitListGo(h.attr))
		h.fill(&rec.Rating, h.classWord, text == "" && h.classWord != "")
	case "score":
		h.fill(&rec.Score, text, hasDigitListGo(text))
	case "date":
		h.fill(&rec.Date, text, text != "")
		h.fill(&rec.Date, attr, h.attr != "")
	case "author":
		h.fill(&rec.Author, text, text != "" && utf8.RuneCountInString(text) <= 80)
	case "address":
		h.fill(&rec.Address, text, text != "")
	case "phone":
		h.fill(&rec.Phone, text, text != "")
	case "title":
		h.fill(&rec.Title, text, hasLetterListGo(text)) // "1." in a title cell is a rank
	default:
		name, isField := strings.CutPrefix(h.kind, "field:")
		if !isField || text == "" {
			return
		}
		h.used = true
		if label, ok := strings.CutSuffix(text, ":"); ok && isListLabelGo(label) {
			return // only the label ("Tags:"); the values are in nested elements
		}
		b.addFieldValue(name, text)
	}
}

// findTitle prefers a heading, then a text marked as title, then the first cell of a table row or the longest link.
func (b *listRecordBuilder) findTitle() {
	b.useTitleHeading()
	if b.rec.Title == "" || b.titleLink < 0 {
		if link := b.bestTitleLink(); link >= 0 {
			b.useTitleLink(link)
		}
	}
	b.expandCutTitle()
	if b.rec.Title == "" && b.group.table >= 0 {
		for _, h := range b.walk.hints {
			if h.kind == "cell" {
				b.rec.Title = h.cleanText()
				break
			}
		}
	}
}

func (b *listRecordBuilder) useTitleHeading() {
	for i, heading := range b.walk.headings {
		text := cleanListValueGo(heading.String(), maxListRecordFieldRunes)
		if text == "" {
			continue
		}
		if b.rec.Title == "" {
			b.rec.Title = text
		}
		b.titleHeading = int32(i)
		for j, l := range b.walk.links {
			if l.heading == b.titleHeading {
				b.titleLink = int32(j)
				break
			}
		}
		return
	}
}

// bestTitleLink returns the link whose text is the title already found, or else the link with the longest text.
func (b *listRecordBuilder) bestTitleLink() int32 {
	best, bestLen := int32(-1), 0
	for i, l := range b.walk.links {
		text := cleanListValueGo(l.text.String(), maxListRecordFieldRunes)
		if text == "" || text == b.rec.Author {
			continue
		}
		if l.hint >= 0 && b.walk.hints[l.hint].used && b.walk.hints[l.hint].kind != "title" {
			continue // the link is a tag, an author, a price or the like
		}
		if text == b.rec.Title {
			return int32(i)
		}
		if n := utf8.RuneCountInString(text); n > bestLen {
			best, bestLen = int32(i), n
		}
	}
	return best
}

func (b *listRecordBuilder) useTitleLink(link int32) {
	l := b.walk.links[link]
	text := cleanListValueGo(l.text.String(), maxListRecordFieldRunes)
	if l.multiBlock {
		if first := cleanListValueGo(b.firstBlockText(link), maxListRecordFieldRunes); first != "" {
			text = first
		}
	}
	n := utf8.RuneCountInString(text)
	if b.rec.Title == "" && (b.group.table >= 0 || n >= 10 || float64(n) >= 0.25*float64(b.scan.infos[b.item].textLen)) {
		b.rec.Title = text
		b.titleLink = link
		b.titleIsInBlock = l.multiBlock
	} else if b.rec.Title == text {
		b.titleLink = link
	}
}

func (b *listRecordBuilder) firstBlockText(link int32) string {
	var text strings.Builder
	for _, seg := range b.walk.segs {
		if seg.link == link && seg.block == b.walk.links[link].firstBlock {
			seg.appendTo(&text)
		}
	}
	return text.String()
}

func (seg *listSegGo) appendTo(sb *strings.Builder) {
	if seg.gap && sb.Len() > 0 {
		sb.WriteByte(' ')
	}
	sb.WriteString(seg.text)
}

// expandCutTitle replaces a title that the page cut off ("A Light in the ...") with the title attribute of its link.
func (b *listRecordBuilder) expandCutTitle() {
	title := b.rec.Title
	if b.titleLink < 0 || (!strings.HasSuffix(title, "...") && !strings.HasSuffix(title, "…")) {
		return
	}
	full := cleanListValueGo(b.walk.links[b.titleLink].titleAttr, maxListRecordFieldRunes)
	start := strings.TrimSpace(strings.TrimRight(strings.TrimSuffix(title, "…"), "."))
	if start != "" && strings.HasPrefix(full, start) {
		b.rec.Title = full
	}
}

func (b *listRecordBuilder) isInTitle(seg *listSegGo) bool {
	if b.titleHeading >= 0 && seg.heading == b.titleHeading {
		return true
	}
	return b.titleLink >= 0 && seg.link == b.titleLink &&
		(!b.titleIsInBlock || seg.block == b.walk.links[b.titleLink].firstBlock)
}

// findURL prefers the link of the title, then the record itself when it is a link, then its first other link.
func (b *listRecordBuilder) findURL() {
	if b.rec.URL != "" {
		return
	}
	var hrefs []string
	if b.titleLink >= 0 {
		hrefs = append(hrefs, b.walk.links[b.titleLink].href)
	}
	if el := b.scan.infos[b.item].node; el.name == "a" {
		hrefs = append(hrefs, el.attribs["href"])
	}
	for _, l := range b.walk.links {
		if b.rec.Author == "" || cleanListValueGo(l.text.String(), 200) != b.rec.Author {
			hrefs = append(hrefs, l.href)
		}
	}
	for _, href := range hrefs {
		if hasURLScheme(href, "tel:") || hasURLScheme(href, "mailto:") {
			continue
		}
		if resolved := resolveHTTPSHrefFullDocGo(href, b.scan.baseURL, false); resolved != "" {
			b.rec.URL = resolved
			return
		}
	}
}

func hasURLScheme(href, scheme string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(href)), scheme)
}

func (b *listRecordBuilder) findPhoneAndImage() {
	if b.rec.Phone == "" {
		for _, l := range b.walk.links {
			if hasURLScheme(l.href, "tel:") {
				b.rec.Phone = cleanListValueGo(l.text.String(), 80)
				break
			}
		}
	}
	if b.rec.Image == "" {
		b.rec.Image = b.walk.image
	}
}

// readTextPatterns reads the whole text of the record, so that "<b>12</b> comments" is found too.
func (b *listRecordBuilder) readTextPatterns() {
	var date, rating string
	scanListTextPatternsGo(b.walk.full.String(), b.counts, &date, &rating)
	if b.rec.Date == "" {
		b.rec.Date = date
	}
	if b.rec.Rating == "" {
		b.rec.Rating = rating
	}
}

// findAuthorAfterBy takes the link behind the word "by" as the author.
func (b *listRecordBuilder) findAuthorAfterBy() {
	if b.rec.Author != "" {
		return
	}
	segs := b.walk.segs
	for i := 0; i+1 < len(segs); i++ {
		next := &segs[i+1]
		if segs[i].link >= 0 || next.link < 0 || !endsInBy(segs[i].text) || b.isInTitle(next) {
			continue
		}
		if name := cleanListValueGo(b.walk.links[next.link].text.String(), 80); hasLetterListGo(name) {
			b.rec.Author, b.authorLink = name, next.link
		}
		return
	}
}

// endsInBy accepts "by" and short texts such as "Posted by".
func endsInBy(text string) bool {
	text = strings.ToLower(strings.TrimSpace(text))
	return text == "by" || (strings.HasSuffix(text, " by") && utf8.RuneCountInString(text) <= 12)
}

func (b *listRecordBuilder) isUsedByHint(seg *listSegGo) bool {
	return seg.hint >= 0 && b.walk.hints[seg.hint].used
}

func (b *listRecordBuilder) collectLeftoverText() {
	b.leftover = make([]strings.Builder, len(b.walk.blocks))
	b.leftoverMerged = make([]strings.Builder, len(b.walk.blocks))
	for i := range b.walk.segs {
		seg := &b.walk.segs[i]
		if b.isUsedByHint(seg) || b.isInTitle(seg) || (b.authorLink >= 0 && seg.link == b.authorLink) {
			continue
		}
		seg.appendTo(&b.leftover[seg.block])
		seg.appendTo(&b.leftoverMerged[seg.outer])
	}
}

func (b *listRecordBuilder) findPriceInText() {
	for i := 0; i < len(b.leftover) && b.rec.Price == ""; i++ {
		b.rec.Price = findListPriceGo(b.leftover[i].String())
	}
}

func (b *listRecordBuilder) dropCountsThatAreScores() {
	for name, count := range b.counts {
		if count == b.rec.Score || count == b.rec.Rating {
			delete(b.counts, name)
		}
	}
}

// readLabelledText reads "Label: value", also when label and value are in two elements.
func (b *listRecordBuilder) readLabelledText() {
	label := ""
	for i := range b.walk.segs {
		seg := &b.walk.segs[i]
		if b.isUsedByHint(seg) || seg.heading >= 0 || b.isInTitle(seg) {
			label = ""
			continue
		}
		text := collapseAndTrimWhitespaceDOM(seg.text)
		if label != "" {
			b.setField(label, text)
			label = ""
			continue
		}
		if before, ok := strings.CutSuffix(text, ":"); ok && isListLabelGo(before) {
			label = before
			continue
		}
		name, value, ok := strings.Cut(text, ": ")
		if !ok || !isListLabelGo(name) ||
			containsMetaSeparatorGo(collapseAndTrimWhitespaceDOM(b.leftoverMerged[seg.outer].String())) {
			continue
		}
		if value = strings.TrimSpace(value); utf8.RuneCountInString(value) <= 120 {
			b.setField(name, value)
		}
	}
}

// findColor finds the colour that a product card shows as plain text under its title. The card must have colour
// swatches, or the text must be in the link of the title.
func (b *listRecordBuilder) findColor() {
	if b.fields["color"] != "" || (!b.walk.hasColorCue && len(b.walk.swatchTitles) == 0) {
		return
	}
	for block := range b.leftover {
		text := cleanListValueGo(b.leftover[block].String(), 80)
		n := utf8.RuneCountInString(text)
		if n < 2 || n > 60 || text == b.rec.Title || text == b.rec.Price || !hasLetterListGo(text) || findListPriceGo(text) != "" {
			continue
		}
		if b.isSwatchTitle(text) || (b.walk.hasColorCue && b.isLaterBlockOfTitleLink(int32(block))) {
			b.setField("color", text)
			return
		}
	}
}

func (b *listRecordBuilder) isSwatchTitle(text string) bool {
	text = strings.ToLower(text)
	for _, title := range b.walk.swatchTitles {
		title = strings.ToLower(title)
		if title == text || strings.HasPrefix(title, text+" ") {
			return true
		}
	}
	return false
}

func (b *listRecordBuilder) isLaterBlockOfTitleLink(block int32) bool {
	if b.titleLink < 0 || !b.walk.links[b.titleLink].multiBlock || block <= b.walk.links[b.titleLink].firstBlock {
		return false
	}
	for _, seg := range b.walk.segs {
		if seg.block == block && seg.link == b.titleLink {
			return true
		}
	}
	return false
}

// chooseText takes the text marked as a snippet, or else the longest text that is nothing else in the record.
func (b *listRecordBuilder) chooseText() {
	rec := &b.rec
	used := map[string]bool{rec.Title: true, rec.Price: true, rec.Date: true, rec.Author: true, rec.Rating: true, rec.Score: true}
	if color := b.fields["color"]; color != "" {
		used[color] = true
	}
	if used[b.fields["title"]] {
		delete(b.fields, "title")
	}
	if !used[b.snippetHint] && utf8.RuneCountInString(b.snippetHint) >= 15 {
		rec.Text = b.snippetHint
		return
	}
	text, merged := longestUnusedText(b.leftover, used), longestUnusedText(b.leftoverMerged, used)
	// A <span> alone is the text only when little stands beside it, such as a short byline after a quote.
	if 5*utf8.RuneCountInString(text) < 4*utf8.RuneCountInString(merged) {
		text = merged
	}
	if text == "" && !used[b.metaHint] {
		text = b.metaHint
	}
	rec.Text = limitRunesListGo(text, maxListRecordTextRunes)
}

func longestUnusedText(blocks []strings.Builder, used map[string]bool) string {
	longest := ""
	for i := range blocks {
		text := collapseAndTrimWhitespaceDOM(blocks[i].String())
		if utf8.RuneCountInString(text) >= 25 && !used[text] {
			longest = longerText(longest, text)
		}
	}
	return longest
}
