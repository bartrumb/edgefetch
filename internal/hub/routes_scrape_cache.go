package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

func (h *RouteHandler) checkScrapeCache(ctx context.Context, u, ownerID string, maxAgeMs int64, ifNoneMatch string) (map[string]any, int, string) {
	emitHit := func(payload map[string]any, etag string) (map[string]any, int, string) {
		_, cSpan, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "cache:r2-d1", 1, map[string]any{"url.full": otel.SanitizeURL(u)})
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
		"edgefetch.spa_fallback.provider": provider, "url.full": otel.SanitizeURL(endpoint),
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
	md = strings.TrimSpace(extract.SanitizeScrapedMarkdown(md))
	if md == "" {
		span.End(false, "empty_markdown")
		return "", "", "", false
	}
	span.End(true, "")
	return md, extract.SanitizeScrapedMeta(title), provider, true
}

// finishScrape applies the options that work on the whole answer: the query, the prompt injection check, redaction,
// the cache and maxChars, in that order. The cache gets the whole page. It returns the refusal of a page that fails the
// check.
func (h *RouteHandler) finishScrape(ctx context.Context, out map[string]any, rawBody string, req ScrapeRequest, opts scrapeOptions, u, ownerID, originETag string) map[string]any {
	if req.CheckPromptInjection {
		if refusal := promptInjectionRefusal(out, rawBody); refusal != nil {
			return refusal
		}
	}
	keepPage(ctx, out, req.RedactPII)
	if md := strField(out["markdown"]); req.Query != "" && md != "" {
		out["markdown"] = extract.RerankPassages(md, req.Query, req.MaxChars)
	}
	if req.RedactPII {
		redactScrape(out)
	}
	if okVal, _ := out["ok"].(bool); okVal {
		etag := `"` + sha256HexStr(strField(out["markdown"]))[:24] + `"`
		respectRobots := true
		if req.RespectRobots != nil {
			respectRobots = *req.RespectRobots
		} else if req.Robots != nil {
			respectRobots = *req.Robots
		}
		if respectRobots && req.mayCache(opts) && strings.TrimSpace(u) != "" {
			h.storeScrape(ctx, out, req, req.cacheURL(u, opts), ownerID, etag, originETag)
		}
		out["_etag"] = etag
	}
	h.cutToMaxChars(ctx, out, req, ownerID)
	return out
}

func (h *RouteHandler) storeScrape(ctx context.Context, out map[string]any, req ScrapeRequest, key, ownerID, etag, originETag string) {
	cachedCopy := cloneMap(out)
	for _, k := range []string{"trace", "_backendSessionId", "actionScreenshots", "actionResults"} {
		delete(cachedCopy, k)
	}
	if originETag != "" {
		cachedCopy["_originEtag"] = originETag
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

// cutToMaxChars cuts the Markdown to the page the caller asked for and stores the whole text for read_artifact, except
// for an ephemeral scrape.
func (h *RouteHandler) cutToMaxChars(ctx context.Context, out map[string]any, req ScrapeRequest, ownerID string) {
	md := strField(out["markdown"])
	if req.offset <= 0 && (req.MaxChars <= 0 || len(md) <= req.MaxChars) {
		return
	}
	// The hub that forwarded a relayed request serves the stored text, and counts in UTF-16 units.
	_, relayed := relayCallerOf(ctx)
	count, offset := func(i int) int { return i }, min(req.offset, len(md))
	if relayed {
		count, offset = func(i int) int { return utf16Len(md[:i]) }, byteOffsetOfUTF16(md, req.offset)
	}
	page, next := extract.SliceMarkdown(md, offset, req.MaxChars)
	out["markdown"], out["truncated"], out["totalChars"] = page, next != nil, count(len(md))
	if req.offset > 0 {
		out["offset"] = count(offset)
	}
	if next == nil {
		return
	}
	out["nextOffset"] = count(*next)
	if !req.Ephemeral {
		if id := h.persistArtifact(ctx, md, ownerID, firstNonEmpty(req.Visibility, "public")); id != "" {
			out["markdownArtifactId"] = id
		}
	}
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

func floatField(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func intField(v any, def, minV, maxV int) int {
	f, ok := floatField(v)
	if !ok || math.IsNaN(f) {
		return def
	}
	if f <= float64(minV) {
		return minV
	}
	if f >= float64(maxV) {
		return maxV
	}
	return int(f)
}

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
