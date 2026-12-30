package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/hub"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/passages"
)

// standaloneTwinResult gives the standalone `edgefetch scrape` and stdio `edgefetch mcp` the same site-adapter
// routing as a hub: when targetURL has an adapter twin (an official API or feed), it is fetched through the local
// crawler (robots.txt, pacing and SSRF checks unchanged) and returned as the scrape result. Browser renders keep
// fetching the page itself. ok=false means no adapter matched or the twin produced nothing.
// standaloneScrapeURL applies the pre-fetch URL rewrites a hub applies (Wayback replay -> raw `id_` snapshot).
func standaloneScrapeURL(targetURL string) string {
	if raw, ok := extract.WaybackRawSnapshotURL(targetURL); ok {
		return raw
	}
	return targetURL
}

// tryStandaloneTwinScrape resolves a pre-fetch site adapter twin and returns the crawl.Result when handled, or a
// non-nil failedTwin when a matching adapter's source failed so callers can surface adapter_unavailable if the
// fallback page fetch also produces no content.
func tryStandaloneTwinScrape(ctx context.Context, id, targetURL, query string, crawler *crawl.Crawler, allow func(*url.URL) error, exp *otel.Exporter) (crawl.Result, bool, *hub.PreFetchTwinDoc) {
	doc, ok := hub.ResolvePreFetchTwin(ctx, targetURL, allow, hub.LocalTwinFetch(crawler, "local"), exp)
	if !ok && doc != nil && !doc.SourceFailed { // the adapter's endpoint on this host answered with a bot challenge, which is final
		res := doc.Result
		res.ID, res.URL, res.Kind, res.ExtractorID = id, targetURL, classify.KindScrape, doc.AdapterID
		return res, true, nil
	}
	if !ok && doc != nil && doc.SourceFailed && doc.Untrusted && doc.FetchURL == targetURL {
		res := doc.Result
		res.ID, res.URL, res.Kind, res.ExtractorID = id, targetURL, classify.KindScrape, doc.AdapterID
		res.Outcome = classify.OutcomeError
		if res.Problem == "" {
			res.Problem = "untrusted_redirect"
		}
		return res, true, nil
	}
	if !ok && doc != nil && doc.SourceFailed {
		return crawl.Result{}, false, doc
	}
	if !ok {
		return crawl.Result{}, false, nil
	}
	md := doc.Markdown
	if query != "" {
		md = passages.RerankDocument(md, query, 24_000)
	}
	return crawl.Result{
		ID:            id,
		URL:           targetURL,
		FinalURL:      doc.FinalURL,
		Kind:          classify.KindScrape,
		Outcome:       classify.OutcomeOK,
		Status:        doc.Result.Status,
		ContentSource: "twin:" + doc.AdapterID,
		ExtractorID:   doc.AdapterID,
		Title:         doc.Title,
		Description:   doc.Description,
		Markdown:      md,
		Links:         doc.Links,
		Records:       doc.Doc.Records,
		Timing:        doc.Result.Timing,
		Attempts:      doc.Result.Attempts,
		DurationMs:    doc.Result.DurationMs,
	}, true, nil
}

// applyStandaloneAdapterUnavailable mirrors hub explainFailedSource for standalone CLI and stdio MCP: when a
// matching site adapter's twin source failed and the fallback page itself yielded no content, report
// adapter_unavailable rather than treating an empty page as success or generic empty_content.
func applyStandaloneAdapterUnavailable(res *crawl.Result, failedTwin *hub.PreFetchTwinDoc) {
	if res == nil || failedTwin == nil || failedTwin.AdapterID == "" {
		return
	}
	isNon2xx := res.Status != 0 && (res.Status < 200 || res.Status >= 300)
	if res.Outcome != classify.OutcomeOK || isNon2xx {
		return
	}
	if strings.TrimSpace(res.Markdown) != "" || len(res.Records) > 0 {
		return
	}
	reason := "twin_" + string(failedTwin.Result.Outcome)
	if failedTwin.Result.Outcome == "" {
		reason = "twin_error"
	}
	res.Outcome = classify.Outcome("adapter_unavailable")
	res.ExtractorID = failedTwin.AdapterID
	res.Problem = fmt.Sprintf(
		"adapter_unavailable: The %s adapter could not read its source (%s) and the page itself had no content (HTTP %d); retry shortly.",
		failedTwin.AdapterID, reason, res.Status,
	)
}
