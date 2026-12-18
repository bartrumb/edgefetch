package extract

import (
	"encoding/json"
	"strings"
)

const flightPushMarker = "__next_f.push("

// flightReader turns the React Server Components stream of a Next.js page into prose and parsed objects.
type flightReader struct {
	baseURL  string
	htmlToMD func(frag, base string) (string, []string)

	prose     []string
	seenProse map[string]bool
	chunks    map[string]any // payload by chunk id, the target of "$1a" references
	objects   []any
	injection injectionText
}

// ExtractNextRSCFlight extracts prose and structured records from Next.js App Router RSC Flight streams
// (`self.__next_f.push([1, "..."])`), including `$` Flight chunk reference resolution, in linear O(N) time.
func ExtractNextRSCFlight(rawHTML, baseURL string, htmlToMD func(frag, base string) (string, []string)) *HydratedFrameworkStateResult {
	boundedHTML := sliceUTF8CleanBytesSchemaGo(rawHTML, maxHTMLScanBytesHydrateGo)
	stream := joinFlightPushes(boundedHTML)
	if stream == "" {
		return nil
	}
	r := &flightReader{
		baseURL:   baseURL,
		htmlToMD:  htmlToMD,
		seenProse: make(map[string]bool),
		chunks:    make(map[string]any),
		injection: injectionText{maxDepth: 18, sawUnicodeTag: HasRawOrEncodedUnicodeTag(stream)},
	}
	r.readStringLiterals(stream)
	r.readRows(stream)

	resolved := r.objects
	if len(r.chunks) > 0 && len(r.objects) > 0 {
		resolved = resolveFlightReferencesHydrateGo(r.objects, r.chunks, 2_500)
		walkFlightProseStringsHydrateGo(resolved, func(s string) {
			if len(s) >= 80 {
				r.addProse(s, 25)
			}
		})
	}
	// Escaped strings inside parsed objects are only decoded here.
	for _, object := range r.objects {
		r.injection.walk(object, 0)
	}

	out := r.document(resolved, extractHTMLTitleLinearHydrateGo(boundedHTML))
	if out != nil {
		parts := append([]string{sliceUTF8CleanBytesSchemaGo(stream, 524_288)}, r.injection.texts()...)
		out.RawDecodedStringsForPICheck = strings.Join(parts, "\n")
	}
	return out
}

// document builds the result from the prose, the records and the specification tables, or returns nil without any.
func (r *flightReader) document(resolved []any, title string) *HydratedFrameworkStateResult {
	var records *distilledRecordsResultHydrateGo
	var specs string
	var specRecords []map[string]any
	if len(resolved) > 0 {
		records = distillRecords(resolved, r.baseURL, 250)
		specs, specRecords = extractShimanoRSCSpecsHydrateGo(resolved)
		if typedSpecs, typedRecords := extractShimanoTypenameSpecTableHydrateGo(resolved, r.chunks); typedSpecs != "" {
			if specs != "" {
				specs += "\n\n"
			}
			specs += typedSpecs
			specRecords = append(specRecords, typedRecords...)
		}
	}

	var parts []string
	if prose := strings.TrimSpace(strings.Join(r.prose, "\n\n")); countWordsSchemaGo(prose) >= 25 {
		parts = append(parts, prose)
	}
	if specs != "" {
		parts = append(parts, specs)
	}
	if records != nil {
		parts = append(parts, records.markdown)
	}
	if len(parts) == 0 {
		return nil
	}
	markdown := strings.TrimSpace(strings.Join(parts, "\n\n"))
	if title != "" && !strings.HasPrefix(markdown, "# ") {
		markdown = "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + markdown
	}
	out := &HydratedFrameworkStateResult{Title: title, Markdown: markdown, Framework: "nextjs-rsc"}
	if records != nil {
		out.addRecords(records)
	} else if len(specRecords) > 0 {
		out.Records = specRecords
		out.Total = len(specRecords)
		out.Returned = len(specRecords)
	}
	return out
}

// joinFlightPushes decodes the string argument of each `self.__next_f.push([1, "..."])` call and joins them: a row of
// the stream may span two calls.
func joinFlightPushes(html string) string {
	const maxPushes, maxChars, maxLiteral = 300, 1_500_000, 1_000_000
	var pushes []string
	total := 0
	pos := 0
	for len(pushes) < maxPushes && total < maxChars {
		rel := strings.Index(html[pos:], flightPushMarker)
		if rel < 0 {
			break
		}
		pos += rel + len(flightPushMarker)
		quote := flightPushStringStart(html, pos)
		if quote < 0 {
			continue
		}
		decoded, next, ok := ScanJSONStringLiteralAt(html, quote, min(quote+1+maxLiteral, len(html)))
		if ok && decoded != "" {
			pushes = append(pushes, decoded)
			total += len(decoded)
		}
		if ok || next > pos {
			pos = next
		}
	}
	return strings.Join(pushes, "")
}

// flightPushStringStart returns the offset of the quote that opens the string in `[1, "..."`, or -1.
func flightPushStringStart(html string, pos int) int {
	for pos < len(html) && (html[pos] <= ' ' || html[pos] == '[') {
		pos++
	}
	if pos >= len(html) || html[pos] < '0' || html[pos] > '2' {
		return -1
	}
	pos = skipControlAndSpace(html, pos+1)
	if pos >= len(html) || html[pos] != ',' {
		return -1
	}
	pos = skipControlAndSpace(html, pos+1)
	if pos >= len(html) || html[pos] != '"' {
		return -1
	}
	return pos
}

func skipControlAndSpace(s string, pos int) int {
	for pos < len(s) && s[pos] <= ' ' {
		pos++
	}
	return pos
}

// addProse keeps a string that reads like text, rather than a URL, a class list or a message template.
func (r *flightReader) addProse(raw string, minWords int) {
	text := strings.TrimSpace(StripInvisibleSchemaChars(raw))
	if len(text) < 80 || !containsWhitespaceHydrateGo(text[:80]) {
		return
	}
	start := strings.ToLower(text[:16])
	if strings.HasPrefix(start, "http://") || strings.HasPrefix(start, "https://") || strings.HasPrefix(start, "/_next/") {
		return
	}
	if strings.IndexByte(text, '<') >= 0 && reHydrateHTMLTagHydrateGo.MatchString(text) {
		text = convertHTMLFragmentHydrateGo(text, r.baseURL, r.htmlToMD)
	} else {
		isTemplate := strings.IndexByte(text, '{') >= 0 && strings.IndexByte(text, '`') < 0 && reI18nPlaceholderHydrateGo.MatchString(text)
		if isTemplate || looksLikeStyleOrClassTokensHydrateGo(text) {
			return
		}
	}
	text = neutralizeAllUnsafeMarkdownLinksLinearGo(StripInvisibleSchemaChars(text))
	text = escapeDangerousAngleBracketsSchemaGo(text)
	if countWordsSchemaGo(text) >= minWords && !r.seenProse[text] {
		r.seenProse[text] = true
		r.prose = append(r.prose, text)
	}
}

// readStringLiterals reads every JSON string of the stream, also those in rows that do not parse as a whole.
func (r *flightReader) readStringLiterals(stream string) {
	const maxLiterals = 30_000
	read := 0
	start := -1 // offset of the opening quote, -1 outside a string
	for i := 0; i < len(stream) && read < maxLiterals; i++ {
		switch {
		case stream[i] == '\\':
			i++
		case stream[i] != '"':
		case start < 0:
			start = i
		default:
			if r.readStringLiteral(stream[start : i+1]) {
				read++
			}
			start = -1
		}
	}
}

// readStringLiteral reports whether the literal was worth decoding. The raw stream is inspected as well, so a short
// string without an escape or an entity adds nothing.
func (r *flightReader) readStringLiteral(literal string) bool {
	if len(literal) < 10 || len(literal) > 250_002 {
		return false
	}
	if len(literal) < 82 && strings.IndexByte(literal, '\\') < 0 && strings.IndexByte(literal, '&') < 0 {
		return false
	}
	var text string
	if err := json.Unmarshal([]byte(literal), &text); err == nil {
		r.injection.add(text)
		if len(text) >= 80 {
			r.addProse(text, 25)
		}
	}
	return true
}

// readRows reads the `<id>:T<hex>,<prose>`, `<id>:"..."`, `<id>:{...}` and `<id>:[...]` rows of the stream.
func (r *flightReader) readRows(stream string) {
	const maxRows = 3_000
	pos := 0
	for rows := 0; pos < len(stream) && rows < maxRows; rows++ {
		// A text row states its length and has no trailing newline: reading to the next one would swallow later rows.
		if id, body, next, ok := scanFlightTextRowHydrateGo(stream, pos); ok {
			pos = next
			r.addText(id, body)
			continue
		}
		line, rest, _ := strings.Cut(stream[pos:], "\n")
		pos = len(stream) - len(rest)
		if line = strings.TrimSpace(line); line != "" {
			r.readRow(line)
		}
	}
}

func (r *flightReader) addText(id, body string) {
	if id != "" {
		r.chunks[id] = body
	}
	r.injection.add(body)
	r.addProse(body, 30)
}

func (r *flightReader) readRow(line string) {
	id, payload := "", line
	if colon := strings.IndexByte(line, ':'); colon > 0 && colon <= 12 && isFlightChunkIDHydrateGo(line[:colon]) {
		id, payload = line[:colon], line[colon+1:]
	}
	if strings.HasPrefix(payload, "T") || strings.HasPrefix(payload, "t") {
		if comma := strings.IndexByte(payload, ','); comma > 1 && comma <= 10 {
			r.addText(id, payload[comma+1:])
			return
		}
	}
	if id != "" && len(payload) >= 2 && payload[0] == '"' && len(payload) <= 250_002 {
		var text string
		if err := json.Unmarshal([]byte(payload), &text); err == nil {
			r.chunks[id] = text
			if len(text) >= 80 {
				r.addProse(text, 25)
			}
			return
		}
	}
	if r.readObject(id, payload) {
		return
	}
	if len(line) >= 80 && strings.IndexByte(line, '<') >= 0 && reHydrateHTMLTagHydrateGo.MatchString(line) {
		r.injection.add(line)
		r.addProse(line, 25)
	}
}

// readObject parses a JSON payload. It reports false for anything else, also for a broken payload of which only the
// product specifications could be recovered.
func (r *flightReader) readObject(id, payload string) bool {
	if len(r.objects) >= 120 || len(payload) < 2 || len(payload) > 512_000 || (payload[0] != '[' && payload[0] != '{') {
		return false
	}
	var object any
	if err := json.Unmarshal([]byte(payload), &object); err == nil && object != nil {
		if id != "" {
			r.chunks[id] = object
		}
		if len(payload) >= 40 || id != "" {
			r.objects = append(r.objects, object)
		}
		return true
	}
	if strings.Contains(payload, `"TableSpecContents":`) || strings.Contains(payload, `"SpecContent":`) {
		if recovered := recoverShimanoRSCChunkObjectHydrateGo(payload); recovered != nil {
			r.objects = append(r.objects, recovered)
		}
	}
	return false
}
