package hub

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/pagechange"
)

const (
	maxMultiScrapeURLs       = 15
	multiScrapeConcurrency   = 4
	defaultMultiScrapeBudget = 100_000
)

// executeMultiScrapeAnswer scrapes 1..15 URLs in a single call with bounded concurrency and a fair
// water-filling shared inline Markdown character budget, spilling oversized items to stored artifacts.
func (h *RouteHandler) executeMultiScrapeAnswer(ctx context.Context, req ScrapeRequest, hdr http.Header, ownerID string) *scrapeAnswer {
	if callerinput.HasCookies(map[string]any{"cookies": req.Cookies, "headers": req.Headers}) {
		return &scrapeAnswer{
			body:    callerinput.CookiesRefused(true),
			via:     "hub",
			status:  http.StatusBadRequest,
			problem: "session_cookies_not_supported",
		}
	}
	var urls []string
	if req.URLs != nil {
		urls = *req.URLs
	}
	if len(urls) == 0 || len(urls) > maxMultiScrapeURLs {
		return &scrapeAnswer{
			body:    map[string]any{"ok": false, "error": "invalid_urls", "message": "urls must contain 1 to 15 public https:// URLs"},
			via:     "hub",
			status:  http.StatusBadRequest,
			problem: "invalid_urls",
		}
	}
	for _, u := range urls {
		if strings.TrimSpace(u) == "" {
			return &scrapeAnswer{
				body:    map[string]any{"ok": false, "error": "invalid_urls", "message": "urls must contain 1 to 15 public https:// URLs"},
				via:     "hub",
				status:  http.StatusBadRequest,
				problem: "invalid_urls",
			}
		}
	}
	if len(req.Actions) > 0 || req.interactSpec != nil {
		return &scrapeAnswer{
			body:    map[string]any{"ok": false, "error": "actions_not_supported_for_multi_url", "message": "use single-URL scrape or interact when running browser actions"},
			via:     "hub",
			status:  http.StatusBadRequest,
			problem: "actions_not_supported_for_multi_url",
		}
	}
	if req.options().wantScreenshot {
		return &scrapeAnswer{
			body:    map[string]any{"ok": false, "error": "screenshot_not_supported_for_multi_url", "message": "use single-URL scrape or interact when capturing screenshots"},
			via:     "hub",
			status:  http.StatusBadRequest,
			problem: "screenshot_not_supported_for_multi_url",
		}
	}

	private := callerinput.IsPrivate(map[string]any{"visibility": req.Visibility, "headers": req.Headers}, ownerID)
	if private {
		req.Visibility = "private"
	}
	subHdr := http.Header{}
	if hdr != nil {
		subHdr = hdr.Clone()
		subHdr.Del("If-None-Match")
		subHdr.Del("If-Modified-Since")
	}

	totalBudget := req.MaxChars
	if totalBudget <= 0 {
		totalBudget = req.DefaultMaxChars
	}
	if totalBudget <= 0 {
		totalBudget = defaultMultiScrapeBudget
	}

	results := make([]map[string]any, len(urls))
	sem := make(chan struct{}, multiScrapeConcurrency)
	var wg sync.WaitGroup
	for i, rawURL := range urls {
		wg.Add(1)
		go func(idx int, target string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			sub := req
			sub.URL = strings.TrimSpace(target)
			sub.URLs = nil
			sub.MaxChars = 0
			sub.DefaultMaxChars = 0
			sub.skipRouteSpan = true
			sub.skipFormatProjection = true

			ans := h.executeScrapeAnswer(ctx, sub, subHdr, ownerID)
			body := ans.body
			if body == nil {
				body = map[string]any{"ok": false, "url": sub.URL, "status": ans.status, "error": "scrape_failed"}
			}
			delete(body, "_etag")
			results[idx] = body
		}(i, rawURL)
	}
	wg.Wait()

	// Allocate shared inline Markdown budget via pure water-filling so short pages keep 100% of their text
	// and oversized pages divide the remaining budget equally without starving trailing URLs.
	tracking, cleanFormats := pagechange.Asked(req.Formats)
	cleanReq := req
	cleanReq.Formats = cleanFormats
	opts := cleanReq.options()
	wantsText := (tracking == nil || tracking.KeepsText) && opts.wants("text")
	wantsInlineText := opts.wants("markdown") || wantsText

	type sizedItem struct {
		idx int
		len int
	}
	var okItems []sizedItem
	succeeded, failed := 0, 0
	for i, item := range results {
		if item["visibility"] == "private" {
			private = true
		}
		if okVal, _ := item["ok"].(bool); okVal {
			succeeded++
			n := 0
			if opts.wants("markdown") {
				n = utf16Len(strField(item["markdown"]))
			}
			if wantsText {
				n = max(n, max(utf16Len(strField(item["markdown"])), utf16Len(strField(item["text"]))))
			}
			okItems = append(okItems, sizedItem{idx: i, len: n})
		} else {
			failed++
		}
	}

	if len(okItems) > 0 {
		sort.Slice(okItems, func(i, j int) bool {
			if okItems[i].len != okItems[j].len {
				return okItems[i].len < okItems[j].len
			}
			return okItems[i].idx < okItems[j].idx
		})
		remaining := totalBudget
		for pos, it := range okItems {
			left := len(okItems) - pos
			share := remaining / left
			item := results[it.idx]
			cutReq := cleanReq
			cutReq.URL = strField(item["url"])
			cutReq.URLs = nil
			cutReq.DefaultMaxChars = 0
			itemCap := max(1, share)
			cutReq.MaxChars = itemCap
			mdCap := itemCap
			if opts.wants("markdown") {
				mdCap = markdownShare(item, itemCap, opts)
			}
			hasListsOrJSON := item["records"] != nil || item["jobs"] != nil || item["chunks"] != nil || item["jsonText"] != nil
			if wantsInlineText && it.len > mdCap {
				h.cutToMaxChars(ctx, item, cutReq, ownerID)
				if wantsText {
					h.cutMultiScrapeText(ctx, item, cutReq, mdCap, ownerID)
				}
			} else if hasListsOrJSON {
				room := itemCap
				if opts.wants("markdown") {
					room -= utf16Len(strField(item["markdown"]))
				}
				h.cutListsAndJSON(ctx, item, cutReq, room, ownerID)
			}
			projectScrapeFormats(item, opts.formats)
			if tracking != nil && !tracking.KeepsText {
				delete(item, "text")
			}
			if wantsText {
				if finalText := strField(item["text"]); utf16Len(finalText) > mdCap {
					page, _ := extract.SliceMarkdown(finalText, 0, byteOffsetAtMostUTF16(finalText, mdCap))
					item["text"] = page
					item["truncated"] = true
				}
			}
			used := 0
			if opts.wants("markdown") {
				used = utf16Len(strField(item["markdown"]))
			} else if wantsText {
				used = utf16Len(strField(item["text"]))
			}
			remaining -= min(remaining, used)
		}
	}

	inlineUsed := 0
	for _, item := range results {
		if okVal, _ := item["ok"].(bool); okVal {
			if opts.wants("markdown") {
				inlineUsed += utf16Len(strField(item["markdown"]))
			} else if wantsText {
				inlineUsed += utf16Len(strField(item["text"]))
			}
		}
	}
	outBody := map[string]any{
		"ok":                true,
		"total":             len(results),
		"succeeded":         succeeded,
		"failed":            failed,
		"inlineCharsUsed":   inlineUsed,
		"inlineCharsBudget": totalBudget,
		"results":           results,
	}
	if private {
		outBody["visibility"] = "private"
	}
	return &scrapeAnswer{
		body:    outBody,
		via:     "hub",
		status:  http.StatusOK,
		outcome: "ok",
	}
}

// byteOffsetAtMostUTF16 returns the largest rune-aligned byte prefix of s whose UTF-16 length is <= maxUnits.
func byteOffsetAtMostUTF16(s string, maxUnits int) int {
	for i, r := range s {
		rl := utf16.RuneLen(r)
		if maxUnits < rl {
			return i
		}
		maxUnits -= rl
	}
	return len(s)
}

func (h *RouteHandler) cutMultiScrapeText(ctx context.Context, item map[string]any, req ScrapeRequest, maxChars int, ownerID string) {
	rawText := strField(item["text"])
	if maxChars <= 0 || utf16Len(rawText) <= maxChars {
		return
	}
	byteCap := byteOffsetAtMostUTF16(rawText, maxChars)
	page, next := extract.SliceMarkdown(rawText, 0, byteCap)
	item["text"] = page
	if next == nil {
		return
	}
	noMarkdownCut := item["totalChars"] == nil
	item["truncated"] = true
	if noMarkdownCut {
		_, relayed := relayCallerOf(ctx)
		count := func(i int) int { return i }
		if relayed {
			count = func(i int) int { return utf16Len(rawText[:i]) }
		}
		item["totalChars"] = count(len(rawText))
		item["nextOffset"] = count(*next)
		item["remainingChars"] = count(len(rawText)) - count(*next)
		if item["markdownArtifactId"] == nil && !req.Ephemeral {
			if id := h.persistArtifact(ctx, rawText, ownerID, firstNonEmpty(req.Visibility, "public")); id != "" {
				item["markdownArtifactId"] = id
			}
		}
	}
}
