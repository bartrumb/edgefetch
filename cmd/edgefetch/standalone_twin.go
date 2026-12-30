package main

import (
	"context"
	"net/url"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/hub"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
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

func standaloneTwinResult(ctx context.Context, id, targetURL, query string, crawler *crawl.Crawler, allow func(*url.URL) error, exp *otel.Exporter) (crawl.Result, bool) {
	doc, ok := hub.ResolvePreFetchTwin(ctx, targetURL, allow, hub.LocalTwinFetch(crawler, "local"), exp)
	if !ok && doc != nil && !doc.SourceFailed { // the adapter's endpoint on this host answered with a bot challenge, which is final
		res := doc.Result
		res.ID, res.URL, res.Kind, res.ExtractorID = id, targetURL, classify.KindScrape, doc.AdapterID
		return res, true
	}
	if !ok && doc != nil && doc.SourceFailed && doc.Untrusted && doc.FetchURL == targetURL {
		res := doc.Result
		res.ID, res.URL, res.Kind, res.ExtractorID = id, targetURL, classify.KindScrape, doc.AdapterID
		res.Outcome = classify.OutcomeError
		if res.Problem == "" {
			res.Problem = "untrusted_redirect"
		}
		return res, true
	}
	if !ok {
		return crawl.Result{}, false
	}
	md := doc.Markdown
	if query != "" {
		md = extract.RerankPassages(md, query, 24_000)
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
		Timing:        doc.Result.Timing,
		Attempts:      doc.Result.Attempts,
		DurationMs:    doc.Result.DurationMs,
	}, true
}
