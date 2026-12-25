package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const (
	minListBudget = 500
	maxListBudget = 500_000
)

// cutToMaxChars cuts the answer to the size the caller asked for: the Markdown to one page of it, and each list to the
// items that fit. The whole text is stored for read_artifact, except for an ephemeral scrape.
func (h *RouteHandler) cutToMaxChars(ctx context.Context, out map[string]any, req ScrapeRequest, ownerID string) {
	opts := req.options()
	if opts.wants("markdown", "text") {
		h.cutMarkdown(ctx, out, req, markdownShare(out, req.MaxChars, opts), ownerID)
		if opts.wants("text") && (fromAdapterAPI(out) || strField(out["sourceUsed"]) == "companion_markdown" || strings.HasSuffix(strField(out["via"]), ocrViaSuffix)) {
			out["text"] = out["markdown"]
		}
	}
	if req.MaxChars <= 0 {
		return
	}
	room := req.MaxChars
	if opts.wants("markdown") {
		room -= utf16Len(strField(out["markdown"]))
	}
	h.cutListsAndJSON(ctx, out, req, room, ownerID)
	if req.DefaultMaxChars == 0 {
		h.cutHTMLFields(ctx, out, req, opts, ownerID)
	}
}

func (h *RouteHandler) cutHTMLFields(ctx context.Context, out map[string]any, req ScrapeRequest, opts scrapeOptions, ownerID string) {
	if req.MaxChars <= 0 {
		return
	}
	_, relayed := relayCallerOf(ctx)
	sameHTML := opts.wants("html") && opts.wants("rawHtml") &&
		strField(out["html"]) != "" && strField(out["html"]) == strField(out["rawHtml"])
	for _, field := range []string{"html", "rawHtml"} {
		if !opts.wants(field) {
			continue
		}
		if field == "rawHtml" && sameHTML {
			// Keep rawHtml aligned with the truncated html prefix so projectScrapeFormats deduplicates via rawHtmlSameAsHtml:true
			// without persisting a duplicate rawHtmlArtifactId/rawHtmlTotalChars.
			if hStr, ok := out["html"].(string); ok {
				out["rawHtml"] = hStr
			}
			continue
		}
		raw, ok := out[field].(string)
		if !ok {
			continue
		}
		if utf16Len(raw) <= req.MaxChars {
			continue
		}
		cutAt := byteOffsetAtMostUTF16(raw, req.MaxChars)
		out[field] = raw[:cutAt]
		out["htmlTruncated"] = true
		totalKey, artifactKey := "htmlTotalChars", "htmlArtifactId"
		if field == "rawHtml" {
			totalKey, artifactKey = "rawHtmlTotalChars", "rawHtmlArtifactId"
		}
		total, nextOff := len(raw), cutAt
		if relayed {
			total, nextOff = utf16Len(raw), utf16Len(raw[:cutAt])
		}
		out[totalKey] = total
		if !req.Ephemeral && strField(out[artifactKey]) == "" {
			if id := h.persistRawArtifact(ctx, raw, ownerID, firstNonEmpty(req.Visibility, "public")); id != "" {
				out[artifactKey] = id
			}
		}
		if id := strField(out[artifactKey]); id != "" && out["nextCall"] == nil {
			out["nextCall"] = map[string]any{
				"tool":      "read_artifact",
				"arguments": map[string]any{"artifactId": id, "offset": nextOff, "format": "raw"},
			}
		}
	}
}

func (h *RouteHandler) cutListsAndJSON(ctx context.Context, out map[string]any, req ScrapeRequest, room int, ownerID string) {
	cutRecords(out, "records", room, req.options().wants("records"))
	cutRecords(out, "jobs", room, true)
	budget := min(maxListBudget, max(minListBudget, req.MaxChars))
	cutChunks(out, budget)
	h.cutJSONText(ctx, out, budget, req, ownerID)
}

// cutMarkdown cuts the Markdown to the page that starts at the caller's offset.
func (h *RouteHandler) cutMarkdown(ctx context.Context, out map[string]any, req ScrapeRequest, maxChars int, ownerID string) {
	md := strField(out["markdown"])
	if req.offset <= 0 && (maxChars <= 0 || len(md) <= maxChars) {
		return
	}
	// The hub that forwarded a relayed request serves the stored text, and counts in UTF-16 units.
	_, relayed := relayCallerOf(ctx)
	count, offset := func(i int) int { return i }, min(req.offset, len(md))
	if relayed {
		count, offset = func(i int) int { return utf16Len(md[:i]) }, byteOffsetOfUTF16(md, req.offset)
	}
	slice := extract.SliceMarkdown
	if out["pdfEngine"] != nil {
		slice = extract.SliceMarkedPDF
	}
	page, next := slice(md, offset, maxChars)
	out["markdown"], out["truncated"], out["totalChars"] = page, next != nil, count(len(md))
	rawStart := offset
	for rawStart > 0 && rawStart < len(md) && !utf8.RuneStart(md[rawStart]) {
		rawStart--
	}
	rawEnd := len(md)
	if next != nil {
		rawEnd = *next
	}
	if rawStart <= rawEnd && rawEnd <= len(md) && extract.HasSyntheticFences(md[rawStart:rawEnd], page) {
		out["syntheticFences"] = true
	}
	if req.offset > 0 {
		out["offset"] = count(offset)
	}
	if next == nil {
		return
	}
	out["nextOffset"], out["remainingChars"] = count(*next), count(len(md))-count(*next)
	if !req.Ephemeral {
		if id := h.persistArtifact(ctx, md, ownerID, firstNonEmpty(req.Visibility, "public")); id != "" {
			out["markdownArtifactId"] = id
			out["nextCall"] = map[string]any{
				"tool":      "read_artifact",
				"arguments": map[string]any{"artifactId": id, "offset": count(*next)},
			}
		}
	}
}

// markdownShare is the part of maxChars for the Markdown. When records were asked for too and both do not fit, the
// records get up to half.
func markdownShare(out map[string]any, maxChars int, opts scrapeOptions) int {
	if maxChars <= 0 || !opts.wants("markdown") || !opts.wants("records") || out["records"] == nil {
		return maxChars
	}
	raw, err := json.Marshal(out["records"])
	records := utf16Len(string(raw))
	if err != nil || len(jsonList(out["records"])) == 0 || utf16Len(strField(out["markdown"]))+records <= maxChars {
		return maxChars
	}
	return max(1, maxChars-min(records, maxChars/2))
}

// cutRecords keeps the first items of a list that fit in room characters.
func cutRecords(out map[string]any, key string, room int, requested bool) {
	items := jsonList(out[key])
	if len(items) == 0 {
		return
	}
	cut := extract.BudgetRecordsForMaxChars(items, max(0, room), 0)
	if !cut.Truncated {
		return
	}
	delete(out, key)
	if len(cut.Records) > 0 {
		out[key] = cut.Records
	} else if !requested {
		return
	}
	if out["total"] == nil {
		out["total"] = len(items)
	}
	out["returned"], out["truncated"] = len(cut.Records), true
}

func cutChunks(out map[string]any, budget int) {
	items := jsonList(out["chunks"])
	lengths := make([]int, len(items))
	for i, raw := range items {
		var c struct{ Heading, Text string }
		_ = json.Unmarshal(raw, &c)
		lengths[i] = utf16Len(c.Heading) + utf16Len(c.Text)
	}
	keep, truncated := extract.CapInlineChunks(lengths, budget)
	if !truncated {
		return
	}
	hint := "Raise maxChars, pass allowLarge:true on MCP, or narrow the query / jsonFilter."
	if id := firstNonEmpty(strField(out["markdownArtifactId"]), strField(out["artifactId"])); id != "" {
		hint = fmt.Sprintf("Page the full content with read_artifact({ artifactId: %q }), raise maxChars, or pass allowLarge:true on MCP.", id)
	}
	out["chunks"], out["chunksTruncated"], out["chunksReturned"], out["chunksTotal"] = items[:keep], true, keep, len(items)
	out["chunksHint"] = fmt.Sprintf("chunks[] trimmed to %d of %d to fit maxChars %d. %s", keep, len(items), budget, hint)
}

// cutJSONText leaves out a JSON body that is larger than budget: a part of it would not be valid JSON. The caller can
// read it from where it is stored.
func (h *RouteHandler) cutJSONText(ctx context.Context, out map[string]any, budget int, req ScrapeRequest, ownerID string) {
	text, ok := out["jsonText"].(string)
	chars := utf16Len(text)
	if !ok || chars <= budget {
		return
	}
	delete(out, "jsonText")
	out["jsonTruncated"], out["jsonChars"] = true, chars
	if !req.Ephemeral {
		if id := h.persistRawArtifact(ctx, text, ownerID, firstNonEmpty(req.Visibility, "public")); id != "" {
			out["jsonArtifactId"] = id
			if out["nextCall"] == nil {
				out["nextCall"] = map[string]any{
					"tool":      "read_artifact",
					"arguments": map[string]any{"artifactId": id, "offset": 0, "format": "raw"},
				}
			}
			addScrapeWarnings(out, fmt.Sprintf(`JSON (%d chars) is larger than maxChars; page it with read_artifact({ artifactId: jsonArtifactId, format: "raw" }) and join the pages.`, chars))
			return
		}
	}
	addScrapeWarnings(out, fmt.Sprintf("JSON (%d chars) is larger than maxChars and could not be stored; raise maxChars or narrow jsonFilter.", chars))
}

// jsonList returns the items of a list of any type in their JSON form, or nil for anything else.
func jsonList(v any) []json.RawMessage {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var items []json.RawMessage
	_ = json.Unmarshal(raw, &items)
	return items
}

// addScrapeWarnings adds to the answer's warnings, in a new list because a cached answer shares the old one.
func addScrapeWarnings(out map[string]any, warnings ...string) {
	if len(warnings) > 0 {
		out["warnings"] = append(append([]string{}, stringSliceField(out["warnings"])...), warnings...)
	}
}
