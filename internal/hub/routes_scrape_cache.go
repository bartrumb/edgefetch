package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

func (h *RouteHandler) checkScrapeCache(ctx context.Context, u, ownerID string, maxAgeMs int64, ifNoneMatch string) (map[string]any, int, string) {
	emitHit := func(payload map[string]any, etag string) (map[string]any, int, string) {
		_, cSpan, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "cache:r2-d1", 1, map[string]any{"url.full": u})
		cSpan.End(true, "")
		cp := cloneMap(payload)
		delete(cp, "_originEtag")
		delete(cp, "_backendSessionId")
		delete(cp, "actionScreenshots")
		delete(cp, "actionResults")
		cp["cached"] = true
		cp["via"] = "cache:r2-d1"
		if etag != "" {
			cp["_etag"] = etag
		}
		return cp, http.StatusOK, "cache:r2-d1"
	}
	if h.deps.LookupScrapeCache != nil {
		lu, err := h.deps.LookupScrapeCache(ctx, u, ownerID, maxAgeMs, ifNoneMatch)
		if err == nil {
			if lu.NotModified {
				return map[string]any{"_etag": lu.ETag}, http.StatusNotModified, "cache:r2-d1"
			}
			if lu.Hit && lu.Payload != nil {
				return emitHit(lu.Payload, lu.ETag)
			}
		}
		return nil, 0, ""
	}
	h.mem.mu.RLock()
	ent, ok := h.mem.scrapeCache[ownerID+"|"+u]
	h.mem.mu.RUnlock()
	if !ok || time.Now().UnixMilli()-ent.StoredAtMs > maxAgeMs {
		return nil, 0, ""
	}
	if ifNoneMatch != "" && ent.ETag != "" && ifNoneMatch == ent.ETag {
		return map[string]any{"_etag": ent.ETag}, http.StatusNotModified, "cache:r2-d1"
	}
	return emitHit(ent.Payload, ent.ETag)
}

func (h *RouteHandler) peekScrapeCacheForRevalidation(ctx context.Context, u, ownerID string) (map[string]any, string) {
	const sevenDaysMs = int64(7 * 24 * 3600 * 1000)
	if h.deps.LookupScrapeCache != nil {
		lu, err := h.deps.LookupScrapeCache(ctx, u, ownerID, sevenDaysMs, "")
		if err == nil && lu.Hit && lu.Payload != nil {
			originETag := firstNonEmpty(strField(lu.Payload["_originEtag"]), lu.ETag)
			return lu.Payload, originETag
		}
		return nil, ""
	}
	h.mem.mu.RLock()
	ent, ok := h.mem.scrapeCache[ownerID+"|"+u]
	h.mem.mu.RUnlock()
	if !ok || ent.Payload == nil {
		return nil, ""
	}
	return ent.Payload, firstNonEmpty(strField(ent.Payload["_originEtag"]), ent.ETag)
}

func parseSpaFallbackPref(raw any) (mode string, explicit bool) {
	switch v := raw.(type) {
	case nil:
		return "", false
	case bool:
		if v {
			return "auto", true
		}
		return "off", true
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		switch s {
		case "", "auto", "true", "1":
			return "auto", s != ""
		case "off", "false", "0", "none":
			return "off", true
		case "crawl4ai", "firecrawl":
			return s, true
		default:
			return "auto", true
		}
	default:
		return "auto", false
	}
}

func (h *RouteHandler) shouldUseSpaFallback(req ScrapeRequest, res crawl.Result, rawHTML, md string) (string, bool) {
	c4 := strings.TrimSpace(h.getenv("CRAWL4AI_API_URL"))
	fc := strings.TrimSpace(h.getenv("FIRECRAWL_API_URL"))
	if c4 == "" && fc == "" {
		return "", false
	}
	if res.BlockedReason != "" || res.Outcome == classify.OutcomeChallenge || res.Outcome == classify.OutcomeStop || res.Outcome == classify.OutcomeRateLimited ||
		strings.Contains(string(res.Outcome), "robots") || res.Status >= 400 {
		return "", false
	}
	pref, explicit := parseSpaFallbackPref(req.SpaFallback)
	if pref == "off" {
		return "", false
	}
	if !explicit && strings.TrimSpace(md) != "" && !extract.NeedsBrowserRender(rawHTML) {
		return "", false
	}
	return pref, true
}

func (h *RouteHandler) callExternalSpaFallback(ctx context.Context, targetURL, pref string) (string, string, string, bool) {
	c4 := strings.TrimRight(strings.TrimSpace(h.getenv("CRAWL4AI_API_URL")), "/")
	fc := strings.TrimRight(strings.TrimSpace(h.getenv("FIRECRAWL_API_URL")), "/")
	provider, endpoint, token := "crawl4ai", c4+"/crawl", strings.TrimSpace(h.getenv("CRAWL4AI_API_TOKEN"))
	reqBody := map[string]any{"urls": []string{targetURL}, "priority": 5}
	if (pref == "firecrawl" && fc != "") || c4 == "" {
		if fc == "" {
			return "", "", "", false
		}
		provider, endpoint, token = "firecrawl", fc+"/v1/scrape", strings.TrimSpace(h.getenv("FIRECRAWL_API_KEY"))
		reqBody = map[string]any{"url": targetURL, "formats": []string{"markdown"}}
	}
	sCtx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.spa_fallback", 3, map[string]any{
		"edgefetch.spa_fallback.provider": provider, "url.full": endpoint,
	})
	rawJSON, _ := json.Marshal(reqBody)
	httpReq, err := http.NewRequestWithContext(sCtx, http.MethodPost, endpoint, bytes.NewReader(rawJSON))
	if err != nil {
		span.End(false, err.Error())
		return "", "", "", false
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := h.opCli.Do(httpReq)
	if err != nil {
		span.End(false, err.Error())
		return "", "", "", false
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		span.End(false, fmt.Sprintf("status_%d", resp.StatusCode))
		return "", "", "", false
	}
	var parsed map[string]any
	_ = json.Unmarshal(b, &parsed)
	md, title := extractSpaFallbackMarkdown(parsed)
	md = strings.TrimSpace(extract.SanitizeScrapedMarkdown(extract.NormalizeMarkdownFencesAndHTML(md)))
	if md == "" {
		span.End(false, "empty_markdown")
		return "", "", "", false
	}
	span.End(true, "")
	return md, extract.SanitizeScrapedMeta(title), provider, true
}

// answerSource is what finishScrape needs to know of where an answer came from.
type answerSource struct {
	rawBody      string
	recordChunks []jobs.JSONRecordChunk // one per record of a JSON array
	hiddenText   []string               // page data the answer shows cleaned, as it was written
	noCache      bool
}

// finishScrape applies the options that work on the whole answer: the query, the prompt injection check, redaction,
// the cache and maxChars, in that order. The cache gets the whole page. It returns the refusal of a page that fails the
// check.
func (h *RouteHandler) finishScrape(ctx context.Context, out map[string]any, src answerSource, req ScrapeRequest, opts scrapeOptions, u, ownerID, originETag string) map[string]any {
	if found := detectScrapePromptInjection(out, src); found.Detected {
		if req.CheckPromptInjection {
			return promptInjectionRefusalFrom(out, found)
		}
		out["promptInjectionSuspected"] = true
		out["promptInjectionTriggers"] = found.Triggers
	}
	keepPage(ctx, out, req.RedactPII)
	focusOnQuery(out, req.Query, src.recordChunks)
	if req.RedactPII {
		redactScrape(out)
		recountWords(out)
	}
	if okVal, _ := out["ok"].(bool); okVal {
		etag := `"` + sha256HexStr(strField(out["markdown"]))[:24] + `"`
		if !src.noCache && req.respectsRobots() && req.mayCache(opts) && strings.TrimSpace(u) != "" {
			noLlms := req.DiscoverLlmsTxt != nil && !*req.DiscoverLlmsTxt && !opts.wants("llmsTxt")
			cacheKey := req.cacheURL(u, opts)
			if noLlms {
				cacheKey = req.noLlmsCacheURL(u, opts)
			}
			h.storeScrape(ctx, out, req, cacheKey, ownerID, etag, originETag, !noLlms)
		}
		out["_etag"] = etag
	}
	h.indexScrapeCollection(ctx, out, req, u, ownerID)
	h.cutToMaxChars(ctx, out, req, ownerID)
	return out
}

func (h *RouteHandler) indexScrapeCollection(ctx context.Context, out map[string]any, req ScrapeRequest, u, ownerID string) {
	col := strings.TrimSpace(req.CollectionID)
	if col == "" || req.Ephemeral || out == nil {
		return
	}
	if okVal, _ := out["ok"].(bool); !okVal {
		return
	}
	out["collectionId"] = col
	md := strings.TrimSpace(strField(out["markdown"]))
	if md == "" {
		return
	}
	pageURL := firstNonEmpty(strField(out["finalUrl"]), u)
	meta, _ := out["metadata"].(map[string]any)
	h.ingestCollectionDoc(ctx, CollectionDocInput{
		CollectionID: col,
		OwnerID:      ownerID,
		Visibility:   firstNonEmpty(req.Visibility, "public"),
		DocumentID:   "scrape:" + sha256HexStr(ownerID + ":" + pageURL)[:24],
		PageID:       sha256HexStr(ownerID + ":" + pageURL)[:24],
		URL:          pageURL,
		Title:        firstNonEmpty(scrapeTitle(out), pageURL),
		Description:  strField(meta["description"]),
		Markdown:     md,
		ContentState: strField(out["contentState"]),
		FetchedAtMs:  time.Now().UnixMilli(),
	})
}

func (h *RouteHandler) storeScrape(ctx context.Context, out map[string]any, req ScrapeRequest, key, ownerID, etag, originETag string, llmsProbed bool) {
	cachedCopy := cloneMap(out)
	for _, k := range []string{"trace", "_backendSessionId", "actionScreenshots", "actionResults", "_llmsProbed"} {
		delete(cachedCopy, k)
	}
	if originETag != "" {
		cachedCopy["_originEtag"] = originETag
	}
	if llmsProbed {
		cachedCopy["_llmsProbed"] = true
	}
	entry := ScrapeCacheEntry{URL: key, OwnerID: ownerID, Visibility: firstNonEmpty(req.Visibility, "public"), ETag: etag, Payload: cachedCopy, StoredAtMs: time.Now().UnixMilli()}
	if h.deps.StoreScrapeCache != nil {
		_ = h.deps.StoreScrapeCache(ctx, entry)
		return
	}
	h.mem.mu.Lock()
	h.mem.scrapeCache[ownerID+"|"+key] = entry
	h.mem.mu.Unlock()
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// byteOffsetOfUTF16 returns where in s the first units UTF-16 units end.
func byteOffsetOfUTF16(s string, units int) int {
	for i, r := range s {
		if units <= 0 {
			return i
		}
		units -= utf16.RuneLen(r)
	}
	return len(s)
}

func mergeLowerHeaders(maps ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range maps {
		for k, v := range m {
			out[strings.ToLower(strings.TrimSpace(k))] = v
		}
	}
	return out
}

func lowerHeadersMap(in map[string]string) map[string]string { return mergeLowerHeaders(in) }
func strField(v any) string                                  { s, _ := v.(string); return s }
func boolField(v any) bool                                   { b, _ := v.(bool); return b }

func floatField(v any) (float64, bool) { return callerinput.Number(v) }

func intField(v any, def, minV, maxV int) int { return callerinput.Int(v, def, minV, maxV) }

func stringSliceField(v any) []string {
	switch arr := v.(type) {
	case []string:
		return arr
	case []any:
		out := make([]string, 0, len(arr))
		for _, it := range arr {
			if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	default:
		return nil
	}
}
