package hub

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/passages"
)

const (
	maxExtractHosts = 8 // read at the same time
	// extractFinishTime is kept back from a request's deadline, so that a slow page does not cost the others.
	extractFinishTime = 5 * time.Second
)

// HandleExtract serves `POST /v1/extract`.
func (h *RouteHandler) HandleExtract(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	out, via, status := h.ExecuteExtract(r.Context(), payload, r.Header, p.EffectiveOwnerID())
	if via != "" {
		w.Header().Set("X-Crawler-Via", via)
	}
	writeJSON(w, status, out)
}

// ExecuteExtract returns the passages of 1..20 URLs that best match a query (BM25, internal/passages), as the
// Cloudflare hub's `POST /v1/extract` does. Without a query it returns each page's first passages. Structured JSON
// extraction with a schema is `POST /v1/agent`.
//
// `budgetMs` ends the reading early and `maxPerHost` limits the pages of one host, for a caller that would rather have
// some pages soon. The pages left out are in `failedResults`.
func (h *RouteHandler) ExecuteExtract(ctx context.Context, payload map[string]any, hdr http.Header, ownerID string) (outBody map[string]any, outVia string, outStatus int) {
	started := time.Now()
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.extract", 1, nil)
	statusOut := http.StatusOK
	defer func() {
		if outBody != nil {
			if callerinput.IsPrivate(payload, ownerID) {
				outBody["visibility"] = "private"
			}
		}
		span.End(statusOut < 400, "")
	}()

	if callerinput.HasCookies(payload) {
		statusOut = http.StatusBadRequest
		return callerinput.CookiesRefused(true), "hub", statusOut
	}
	urls := stringSliceField(payload["urls"])
	if len(urls) == 0 {
		if single, ok := payload["url"].(string); ok && strings.TrimSpace(single) != "" {
			urls = []string{strings.TrimSpace(single)}
		}
	}
	if len(urls) == 0 || len(urls) > 20 {
		statusOut = http.StatusBadRequest
		return map[string]any{"ok": false, "error": "invalid_urls", "message": "urls must be an array of 1..20 public https:// URLs"}, "hub", statusOut
	}
	for _, rawU := range urls {
		if reason, msg := validateTargetURL(rawU, h.allowURL); reason != "" {
			statusOut = http.StatusBadRequest
			return targetURLRefusalBody(rawU, reason, "invalid_urls", msg), "hub", statusOut
		}
	}
	colID := strings.TrimSpace(strField(payload["collectionId"]))
	if colID != "" {
		if refusal := checkCollectionName(colID, ownerID); refusal != nil {
			statusOut = refusal.Status
			return refusal.Body(), "hub", statusOut
		}
	}
	pageReq := extractPageRequest(payload)
	if pageReq.Ephemeral {
		ctx = withSuppressHistory(ctx)
	}
	respectRobots := !(payload["respectRobots"] == false || payload["robots"] == false)
	if !respectRobots {
		effBypass := h.effectiveRobotsBypassHosts(ctx)
		for i, rawU := range urls {
			if !IsRobotBypassedHost(rawU, effBypass) {
				statusOut = http.StatusBadRequest
				host := hostOfURL(rawU)
				msg := "request " + strconv.Itoa(i) + ": disabling robots.txt is not permitted for host \"" + host + "\""
				if host != "" && extract.ResolveAdapterPolicyForURL("https://"+host+"/").StrictRobots {
					msg = "request " + strconv.Itoa(i) + ": disabling robots.txt is not permitted for strict-robots host \"" + host + "\""
				}
				return map[string]any{"ok": false, "error": "robots_required", "message": msg, "via": "hub"}, "hub", statusOut
			}
		}
	}
	query := strings.TrimSpace(strField(payload["query"]))
	chunksPerSource := intField(payload["chunksPerSource"], 3, 1, 10)
	wantRaw, _ := payload["includeRawContent"].(bool)
	if raw, ok := payload["include_raw_content"].(bool); ok && raw {
		wantRaw = true
	}
	pageReq.RespectRobots = crawl.Bool(respectRobots)

	results := []map[string]any{}
	failed := []map[string]any{}
	var allTrace []crawl.TraceStep
	via := ""
	var adapters []string
	for i, page := range h.readPages(ctx, urls, pageReq, hdr, ownerID, payload) {
		rawU := urls[i]
		if id := strField(page.out["extractorId"]); id != "" && !slices.Contains(adapters, id) {
			adapters = append(adapters, id)
		}
		if trace, ok := page.out["trace"].([]crawl.TraceStep); ok {
			allTrace = append(allTrace, trace...)
		}
		if okVal, _ := page.out["ok"].(bool); !okVal || page.status != http.StatusOK {
			failed = append(failed, failedExtract(rawU, page))
			continue
		}
		via = firstNonEmpty(via, page.via)
		md := strings.TrimSpace(strField(page.out["markdown"]))
		if colID != "" && !pageReq.Ephemeral && md != "" {
			scMeta, _ := page.out["metadata"].(map[string]any)
			h.ingestCollectionDoc(ctx, CollectionDocInput{
				CollectionID: colID, OwnerID: ownerID, Visibility: firstNonEmpty(strField(payload["visibility"]), "public"),
				DocumentID: "extract:" + sha256HexStr(ownerID + ":" + rawU)[:24], PageID: sha256HexStr(ownerID + ":" + rawU)[:24],
				URL: rawU, Title: firstNonEmpty(scrapeTitle(page.out), rawU), Description: strField(scMeta["description"]), Markdown: md, ContentState: strField(page.out["contentState"]), FetchedAtMs: time.Now().UnixMilli(),
			})
		}
		item := extractedPage(rawU, page)
		addPassages(item, md, query, chunksPerSource, wantRaw)
		results = append(results, item)
	}
	if len(adapters) > 0 {
		describeAnswer(ctx, span, map[string]any{"edgefetch.adapter_id": strings.Join(adapters, ",")})
	}
	out := map[string]any{"ok": true, "durationMs": time.Since(started).Milliseconds(), "results": results, "failedResults": failed}
	if len(allTrace) > 0 {
		out["trace"] = allTrace
		if bypassHost := crawl.RobotsBypassHostFromTrace(allTrace); bypassHost != "" {
			span.SetAttribute("edgefetch.robots.bypassed", true)
			span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
		}
	}
	if query != "" {
		out["query"] = query
	}
	if colID != "" {
		out["collectionId"] = colID
	}
	return out, firstNonEmpty(via, "hub"), http.StatusOK
}

var reHeadingStart = regexp.MustCompile(`^#{1,6}\s`)

// readPage is what a scrape of one URL returned.
type readPage struct {
	out        map[string]any
	via        string
	status     int
	durationMs int64
}

// readPages scrapes the URLs, several hosts at a time and the pages of one host in order. A page there was no time for
// comes back as `not_fetched`.
func (h *RouteHandler) readPages(ctx context.Context, urls []string, req ScrapeRequest, hdr http.Header, ownerID string, payload map[string]any) []readPage {
	if d, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, d.Add(-extractFinishTime))
		defer cancel()
	}
	if ms := intField(payload["budgetMs"], 0, 0, 600_000); ms > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
		defer cancel()
	}
	perHost := intField(payload["maxPerHost"], len(urls), 1, len(urls))

	byHost := map[string][]int{}
	for i, u := range urls {
		host := hostOfURL(u)
		byHost[host] = append(byHost[host], i)
	}
	pages := make([]readPage, len(urls))
	slots := make(chan struct{}, maxExtractHosts)
	var wg sync.WaitGroup
	for host, indexes := range byHost {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			for n, i := range indexes {
				if n >= perHost {
					pages[i] = pageNotRead("host_fetch_cap", "Skipped: this call reads at most "+strconv.Itoa(perHost)+" page(s) of "+host+".")
					continue
				}
				if ctx.Err() == nil {
					pStart := time.Now()
					pages[i].out, pages[i].via, pages[i].status = h.ExecuteScrape(ctx, req.forURL(urls[i]), hdr, ownerID)
					pages[i].durationMs = time.Since(pStart).Milliseconds()
				}
				if okVal, _ := pages[i].out["ok"].(bool); !okVal && ctx.Err() != nil {
					pages[i] = pageNotRead("not_fetched", "The time for this call ran out before the page was read.")
				}
			}
		})
	}
	wg.Wait()
	return pages
}

func pageNotRead(code, message string) readPage {
	return readPage{out: map[string]any{"ok": false, "error": code, "message": message, "retryable": true}}
}

func failedExtract(rawURL string, page readPage) map[string]any {
	item := map[string]any{
		"url": rawURL, "status": firstPositive(intAny(page.out["status"]), page.status),
		"error": firstNonEmpty(strField(page.out["error"]), strField(page.out["outcome"]), "not_fetched"),
	}
	if msg := firstNonEmpty(strField(page.out["message"]), strField(page.out["problem"])); msg != "" {
		item["message"] = msg
	}
	for _, k := range []string{"retryable", "waf", "blocked", "trace"} {
		if v, ok := page.out[k]; ok {
			item[k] = v
		}
	}
	return item
}

func extractedPage(rawURL string, page readPage) map[string]any {
	item := map[string]any{
		"url":        rawURL,
		"status":     firstPositive(intAny(page.out["status"]), page.status),
		"cached":     page.out["cached"] == true,
		"durationMs": page.durationMs,
	}
	if page.out["revalidated"] == true {
		item["revalidated"] = true
	}
	if origSt := intAny(page.out["originStatus"]); origSt > 0 {
		item["originStatus"] = origSt
	}
	if trace, ok := page.out["trace"].([]crawl.TraceStep); ok && len(trace) > 0 {
		item["trace"] = trace
	}
	if u := strField(page.out["finalUrl"]); u != "" && u != rawURL {
		item["finalUrl"] = u
	}
	if title := scrapeTitle(page.out); title != "" {
		item["title"] = title
	}
	for _, k := range []string{"sourceTruncated", "warnings"} {
		if v, ok := page.out[k]; ok {
			item[k] = v
		}
	}
	for _, k := range []string{"extractorId", "contentState", "contentSource", "renderedVia", "sourceUsed", "sourceUrl", "etag"} {
		if v := strField(page.out[k]); v != "" {
			item[k] = v
		}
	}
	if strField(item["etag"]) == "" {
		if meta, ok := page.out["metadata"].(map[string]any); ok {
			if etag := strField(meta["etag"]); etag != "" {
				item["etag"] = etag
			}
		}
	}
	return item
}

// addPassages puts the passages of a page that best match the query into its result, or its first ones without a query.
func addPassages(item map[string]any, md, query string, chunksPerSource int, wantRaw bool) {
	all := passages.Split(md, passages.DefaultChunkChars, passages.DefaultChunkOverlap)
	queryTerms := passages.QueryTerms(query)
	matched := 0
	if query != "" && len(queryTerms) > 0 {
		present := map[string]bool{}
		for _, c := range all {
			for _, t := range passages.Tokens(c) {
				present[t] = true
			}
		}
		for _, q := range queryTerms {
			if present[q] {
				matched++
			}
		}
	}
	if query != "" && matched == 0 {
		item["matchedQueryTerms"] = 0
		item["noRelevantMatch"] = true
		item["score"] = 0
		item["note"] = "Zero query terms matched any extracted passage on this page."
		if wantRaw {
			item["rawContent"] = md
		}
		item["chunks"] = []passages.Chunk{}
		return
	}
	var selected []passages.Chunk
	if query != "" {
		for _, c := range passages.Rank(all, query, chunksPerSource) {
			if c.Score > 0 {
				selected = append(selected, c)
			}
		}
		item["matchedQueryTerms"] = matched
		item["score"] = 0.0
		if len(selected) > 0 {
			item["score"] = selected[0].Score
		}
	} else {
		for _, c := range all[:min(chunksPerSource, len(all))] {
			c.Score = 1
			selected = append(selected, c)
		}
	}
	if selected == nil {
		selected = []passages.Chunk{}
	}
	if wantRaw {
		if query == "" {
			item["rawContent"] = md
		} else {
			ordered := append([]passages.Chunk(nil), selected...)
			sort.Slice(ordered, func(i, j int) bool { return ordered[i].Ordinal < ordered[j].Ordinal })
			parts := make([]string, 0, len(ordered))
			for _, c := range ordered {
				if c.Heading != "" && !reHeadingStart.MatchString(strings.TrimLeft(c.Text, " \t\r\n")) {
					parts = append(parts, "## "+c.Heading+"\n"+c.Text)
				} else {
					parts = append(parts, c.Text)
				}
			}
			item["rawContent"] = strings.Join(parts, "\n\n...\n\n")
		}
	}
	item["chunks"] = selected
}
