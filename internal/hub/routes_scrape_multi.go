package hub

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
)

const (
	maxMultiScrapeURLs       = 15
	multiScrapeConcurrency   = 4
	defaultMultiScrapeBudget = 100_000
	minMultiScrapeItemFloor  = 1_000
)

// executeMultiScrapeAnswer scrapes 1..15 URLs in a single call with bounded concurrency and a fair
// water-filling shared inline Markdown character budget, spilling oversized items to stored artifacts.
func (h *RouteHandler) executeMultiScrapeAnswer(ctx context.Context, req ScrapeRequest, hdr http.Header, ownerID string) *scrapeAnswer {
	if len(req.URLs) == 0 || len(req.URLs) > maxMultiScrapeURLs {
		return &scrapeAnswer{
			body:    map[string]any{"ok": false, "error": "invalid_urls", "message": "urls must contain 1 to 15 public https:// URLs"},
			via:     "hub",
			status:  http.StatusBadRequest,
			problem: "invalid_urls",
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

	totalBudget := req.MaxChars
	if totalBudget <= 0 {
		totalBudget = req.DefaultMaxChars
	}
	if totalBudget <= 0 {
		totalBudget = defaultMultiScrapeBudget
	}

	results := make([]map[string]any, len(req.URLs))
	sem := make(chan struct{}, multiScrapeConcurrency)
	var wg sync.WaitGroup
	for i, rawURL := range req.URLs {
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

			ans := h.executeScrapeAnswer(ctx, sub, hdr, ownerID)
			body := ans.body
			if body == nil {
				body = map[string]any{"ok": false, "url": sub.URL, "status": ans.status, "error": "scrape_failed"}
			}
			delete(body, "_etag")
			results[idx] = body
		}(i, rawURL)
	}
	wg.Wait()

	// Allocate shared inline Markdown budget via water-filling so short pages keep 100% of their text
	// and only oversized pages spill over to artifactId + nextOffset.
	type sizedItem struct {
		idx int
		len int
	}
	var okItems []sizedItem
	totalChars := 0
	succeeded, failed := 0, 0
	for i, item := range results {
		if okVal, _ := item["ok"].(bool); okVal {
			succeeded++
			n := utf16Len(strField(item["markdown"]))
			okItems = append(okItems, sizedItem{idx: i, len: n})
			totalChars += n
		} else {
			failed++
		}
	}

	if totalChars > totalBudget && len(okItems) > 0 {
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
			if share < minMultiScrapeItemFloor && remaining >= minMultiScrapeItemFloor {
				share = minMultiScrapeItemFloor
			}
			if it.len <= share {
				remaining -= it.len
				continue
			}
			alloc := max(1, share)
			cutReq := req
			cutReq.URL = strField(results[it.idx]["url"])
			cutReq.URLs = nil
			cutReq.MaxChars = alloc
			cutReq.DefaultMaxChars = 0
			h.cutToMaxChars(ctx, results[it.idx], cutReq, ownerID)
			used := utf16Len(strField(results[it.idx]["markdown"]))
			remaining -= min(remaining, used)
		}
	}

	inlineUsed := 0
	for _, item := range results {
		if okVal, _ := item["ok"].(bool); okVal {
			inlineUsed += utf16Len(strField(item["markdown"]))
		}
	}
	return &scrapeAnswer{
		body: map[string]any{
			"ok":                true,
			"total":             len(results),
			"succeeded":         succeeded,
			"failed":            failed,
			"inlineCharsUsed":   inlineUsed,
			"inlineCharsBudget": totalBudget,
			"results":           results,
		},
		via:     "hub",
		status:  http.StatusOK,
		outcome: "ok",
	}
}
