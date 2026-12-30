package extract

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type distilledRecordsResultHydrate struct {
	records    []map[string]any
	markdown   string
	returned   int
	total      int
	hasTotal   bool
	truncated  bool
	nextCursor string
}

// addRecords copies the records and their paging data into the page result.
func (out *HydratedFrameworkStateResult) addRecords(found *distilledRecordsResultHydrate) {
	out.Records = found.records
	out.Returned = found.returned
	if found.hasTotal {
		out.Total = found.total
	}
	out.Truncated = found.truncated
	out.NextCursor = found.nextCursor
}

// distillRecords finds the array in page state that most looks like the page's list of things, and returns it as records
// and a table. It returns nil when no array has at least three usable items.
func distillRecords(root any, baseURL string, maxRecords int) *distilledRecordsResultHydrate {
	if maxRecords <= 0 {
		maxRecords = 250
	}
	search := recordSearch{maxRecords: min(maxRecords, 500)}
	search.walk(root, nil, "", 0)
	if search.items == nil {
		return nil
	}
	var records []map[string]any
	var table recordTable
	for _, item := range search.items {
		if row, ok := readRecordRow(item, baseURL); ok {
			records = append(records, row.record())
			table.add(row)
		}
	}
	if len(records) < 3 {
		return nil
	}
	found := &distilledRecordsResultHydrate{records: records, returned: len(records)}
	found.readPaging(search.parent)
	if search.rawLen > len(search.items) {
		found.truncated = true
		if !found.hasTotal || search.rawLen > found.total {
			found.total, found.hasTotal = search.rawLen, true
		}
	}
	found.markdown = table.markdown() + found.pagingNote()
	return found
}

// recordSearch walks page state for the best-scoring array of objects.
type recordSearch struct {
	maxRecords int
	visited    int

	score  int
	rawLen int
	items  []map[string]any
	parent map[string]any // object that holds the array, which may carry paging data
}

func (s *recordSearch) walk(node any, parent map[string]any, key string, depth int) {
	if depth > 12 || s.visited > 2_500 {
		return
	}
	switch node.(type) {
	case []any, map[string]any:
	default:
		return
	}
	s.visited++
	switch typed := node.(type) {
	case []any:
		s.consider(typed, parent, key)
		for _, item := range typed[:min(len(typed), 30)] {
			s.walk(item, nil, key, depth+1)
		}
	case map[string]any:
		for _, k := range sortedMapKeysSchema(typed) {
			if !unsafeObjectKeysHydrate[k] && !skipWalkKeysHydrate[strings.ToLower(k)] {
				s.walk(typed[k], typed, k, depth+1)
			}
		}
	}
}

func (s *recordSearch) consider(items []any, parent map[string]any, key string) {
	score, ok := scoreRecordList(items, key)
	if !ok || s.items != nil && score <= s.score {
		return
	}
	s.score, s.parent, s.rawLen = score, parent, len(items)
	s.items = unwrapRecords(items[:min(len(items), s.maxRecords)])
}

func unwrapRecords(items []any) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if u := unwrapRelayNodeHydrate(item); u != nil {
			out = append(out, u)
		}
	}
	return out
}

// scoreRecordList judges a sample of the array. Records have a title, and most also have a link or some metadata.
func scoreRecordList(items []any, key string) (score int, ok bool) {
	if len(items) < 3 || reNavContainerKeyHydrate.MatchString(key) {
		return 0, false
	}
	sampleCount := min(len(items), 25)
	sample := unwrapRecords(items[:sampleCount])
	if len(sample) < int(math.Ceil(float64(sampleCount)*0.8)) {
		return 0, false
	}

	titles, links, withMeta, withSubstantive, titleChars, maxKeys := 0, 0, 0, 0, 0, 0
	for _, item := range sample {
		keys := 0
		for k := range item {
			if !unsafeObjectKeysHydrate[k] {
				keys++
			}
		}
		maxKeys = max(maxKeys, keys)
		if keys < 2 {
			continue
		}
		rawTitle := readCaseInsensitiveScalarHydrate(item, recordTitleKeysHydrate)
		if title := SanitizeSchemaPlainField(rawTitle, 240); isRecordTitle(title) {
			titles++
			titleChars += len(title)
		}
		link := readCaseInsensitiveScalarHydrate(item, recordURLKeysHydrate)
		if link != "" && (strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "/") || reSlugLikeURLHydrate.MatchString(link)) {
			links++
		}
		if meta := readCaseInsensitiveScalarHydrate(item, recordMetaKeysHydrate); meta != "" && meta != rawTitle {
			withMeta++
		}
		if hasSubstantiveRecordContent(item, rawTitle) {
			withSubstantive++
		}
	}
	size := float64(len(sample))
	if float64(titles)/size < 0.8 || float64(max(links, withMeta))/size < 0.6 {
		return 0, false
	}
	// Linkless arrays (for example Jira field definitions or Confluence editor macros with {id, name, type})
	// only count as records when most items carry real content fields (date, price, location, or prose summary).
	if links == 0 && float64(withSubstantive)/size < 0.6 {
		return 0, false
	}

	// Short labels with links and no metadata are a menu.
	averageTitle := 0.0
	if titles > 0 {
		averageTitle = float64(titleChars) / float64(titles)
	}
	if withMeta == 0 && (averageTitle < 14 || len(items) <= 10 && (maxKeys <= 3 || averageTitle < 22)) {
		return 0, false
	}

	score = min(len(items), 100)*2 + withMeta*4 + links*2
	if reRecordBonusKeyHydrate.MatchString(key) {
		score += 25
	}
	return score, true
}

func isRecordTitle(title string) bool {
	lower := strings.ToLower(title)
	return len(title) >= 2 && len(title) <= 220 &&
		!strings.HasPrefix(lower, "http://") &&
		!strings.HasPrefix(lower, "https://") &&
		!reUUIDPrefixHydrate.MatchString(title)
}

// recordRow holds the fields of one item that the result shows.
type recordRow struct {
	title, url, meta, location, price, date, summary, id string
}

func readRecordRow(item map[string]any, baseURL string) (recordRow, bool) {
	read := func(maxLen int, keys ...string) string {
		return SanitizeSchemaPlainField(readCaseInsensitiveScalarHydrate(item, keys), maxLen)
	}
	row := recordRow{title: read(240, recordTitleKeysHydrate...)}
	if row.title == "" {
		return row, false
	}
	link := readCaseInsensitiveScalarHydrate(item, recordURLKeysHydrate)
	row.url = resolveCandidateRecordURLHydrate(link, baseURL)
	if row.url == "" && link != "" && baseURL != "" && strings.Contains(link, "/") && reRelPathSlugHydrate.MatchString(link) {
		row.url = resolveCandidateRecordURLHydrate("/"+link, baseURL)
	}
	row.location = read(140, "location", "locationName", "city", "workplaceType")
	row.price = read(80, "price", "salary", "compensation")
	row.date = read(64, "publishedAt", "published_at", "date", "postedAt", "createdAt", "created_at", "updatedAt")
	row.meta = read(120, "company", "organization", "author", "department", "category")
	row.summary = read(320, "summary", "description", "excerpt", "snippet", "answer")
	if row.summary == row.title {
		row.summary = ""
	}
	row.id = readRecordIdentifier(item, 160, "id", "jobId", "reqId", "sku", "version")
	return row, true
}

func hasSubstantiveRecordContent(item map[string]any, rawTitle string) bool {
	if readCaseInsensitiveScalarHydrate(item, []string{"price", "salary", "compensation", "location", "locationName", "city", "workplaceType", "publishedAt", "published_at", "date", "postedAt", "createdAt", "created_at", "updatedAt"}) != "" {
		return true
	}
	summary := strings.TrimSpace(readCaseInsensitiveScalarHydrate(item, []string{"summary", "description", "excerpt", "snippet", "answer"}))
	return len(summary) >= 24 && summary != strings.TrimSpace(rawTitle)
}

// sanitizeExactToken extracts an exact identifier or opaque cursor without entity decoding, HTML escaping, or ellipsis
// truncation. Set maxSpaces < 0 to allow arbitrary spaces.
func sanitizeExactToken(raw string, maxLen, maxSpaces int) string {
	raw = strings.TrimSpace(StripInvisibleSmugglingChars(raw))
	if raw == "" || len(raw) > maxLen || strings.ContainsAny(raw, "\r\n\t<>") {
		return ""
	}
	if maxSpaces >= 0 && strings.Count(raw, " ") > maxSpaces {
		return ""
	}
	return raw
}

// readRecordIdentifier extracts an exact identifier without ever truncating it with an ellipsis. Overlong or
// multi-word prose values are omitted rather than emitted mangled.
func readRecordIdentifier(item map[string]any, maxLen int, keys ...string) string {
	return sanitizeExactToken(readCaseInsensitiveScalarHydrate(item, keys), maxLen, 1)
}

func (r recordRow) record() map[string]any {
	record := map[string]any{"title": r.title}
	for _, field := range [...]struct{ name, value string }{
		{"url", r.url}, {"meta", r.meta}, {"location", r.location}, {"price", r.price},
		{"date", r.date}, {"summary", r.summary}, {"id", r.id},
	} {
		if field.value != "" {
			record[field.name] = field.value
		}
	}
	return record
}

// recordTable shows the records with only the columns that some record fills.
type recordTable struct {
	rows                             [][4]string
	hasLocation, hasInfo, hasSummary bool
}

func (t *recordTable) add(r recordRow) {
	var info []string
	for _, part := range []string{r.meta, r.price, r.date} {
		if part != "" {
			info = append(info, part)
		}
	}
	t.rows = append(t.rows, [4]string{formatSafeMarkdownLinkSchema(r.title, r.url), r.location, strings.Join(info, " · "), r.summary})
	t.hasLocation = t.hasLocation || r.location != ""
	t.hasInfo = t.hasInfo || len(info) > 0
	t.hasSummary = t.hasSummary || r.summary != ""
}

func (t *recordTable) markdown() string {
	headers, columns := []string{"Item"}, []int{0}
	show := func(wanted bool, header string, column int) {
		if wanted {
			headers = append(headers, header)
			columns = append(columns, column)
		}
	}
	show(t.hasLocation, "Location", 1)
	show(t.hasInfo, "Info", 2)
	show(t.hasSummary, "Summary", 3)
	if len(columns) == 1 {
		lines := make([]string, 0, len(t.rows))
		for _, row := range t.rows {
			if row[0] != "" {
				lines = append(lines, "- "+row[0])
			}
		}
		return strings.Join(lines, "\n")
	}
	rows := make([][]string, len(t.rows))
	for i, row := range t.rows {
		cells := make([]string, len(columns))
		for j, column := range columns {
			cells[j] = row[column]
			if cells[j] == "" {
				cells[j] = "-"
			}
		}
		rows[i] = cells
	}
	return formatGFMTableSchema(headers, rows)
}

// readPaging reads the total and the next cursor beside the array or in the usual paging objects there.
func (found *distilledRecordsResultHydrate) readPaging(parent map[string]any) {
	if parent == nil {
		return
	}
	var paging map[string]any
	for _, key := range []string{"pagination", "pageInfo", "meta"} {
		if m, ok := parent[key].(map[string]any); ok {
			paging = m
			break
		}
	}
	for _, source := range []map[string]any{parent, paging} {
		for _, key := range []string{"total", "totalCount", "total_count", "totalHits", "nbHits", "totalResults", "count", "found"} {
			if number, ok := finiteNumberSchema(source[key]); ok {
				if total, okT := safeFloatToInt(math.Floor(number)); okT && total >= found.returned && total <= 10_000_000 {
					found.total, found.hasTotal = total, true
					break
				}
			}
		}
		for _, key := range []string{"nextCursor", "next_cursor", "endCursor", "nextPageToken"} {
			if cursor, ok := source[key].(string); ok {
				if tok := sanitizeExactToken(cursor, 256, -1); tok != "" && !strings.ContainsRune(tok, '`') {
					found.nextCursor = tok
					break
				}
			}
		}
		for _, key := range []string{"hasNextPage", "hasMore"} {
			if more, _ := source[key].(bool); more {
				found.truncated = true
			}
		}
	}
	if found.hasTotal && found.total > found.returned {
		found.truncated = true
	}
}

func (found *distilledRecordsResultHydrate) pagingNote() string {
	if !found.truncated {
		return ""
	}
	count := strconv.Itoa(found.returned)
	if found.hasTotal {
		count = fmt.Sprintf("%d of %d", found.returned, found.total)
	}
	if found.nextCursor != "" {
		return fmt.Sprintf("\n\n*Showing %s records (nextCursor: `%s`).*", count, found.nextCursor)
	}
	return fmt.Sprintf("\n\n*Showing %s records (list truncated).*", count)
}
