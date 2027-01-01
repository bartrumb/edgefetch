package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

var reWaybackPath = regexp.MustCompile(`^/web/(\d{14})[a-z_]*/`)

// waybackSnapshot is the copy of a page that the Internet Archive kept.
type waybackSnapshot struct {
	url, timestamp, via, body, contentType string
}

// mayUseWayback reports whether an archived copy may stand in for a page that failed: only when its server is broken
// (5xx) or gone (no DNS, no connection). A refusal is never worked around: not robots.txt, 401, 403, 429, a paywall or
// a bot challenge.
func mayUseWayback(r scrapeRun, res crawl.Result, rawBody string) bool {
	if !r.opts.waybackFallback || res.WAF != nil || res.BlockedReason != "" {
		return false
	}
	if classify.ClassifyWAFAndChallengeFull(classify.WAFChallengeInput{
		Status: res.Status, Headers: res.ResponseHeaders, RawHTML: truncateUTF8(rawBody, maxWAFScanBytes),
	}) != nil {
		return false
	}
	signedIn := false
	for name := range r.opts.headers {
		signedIn = signedIn || strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "Cookie")
	}
	eligible := func(outcome string) bool {
		return classify.IsEligibleForWaybackFallback(res.Status, outcome, "", r.u, http.MethodGet, signedIn)
	}
	return eligible(string(res.Outcome)) && eligible(strings.TrimSpace(string(res.Outcome)+" "+res.Problem))
}

// findWaybackSnapshot asks the archive for its latest copy of a page and fetches the page as it was saved.
func (h *RouteHandler) findWaybackSnapshot(ctx context.Context, r scrapeRun) *waybackSnapshot {
	found, _, ok := h.fetchForScrape(ctx, r, crawl.FetchCall{
		MaxSeconds: 20, Options: crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(true)},
		Requests: []crawl.Request{{
			ID: "wb-avail-1", URL: "https://archive.org/wayback/available?url=" + strings.ReplaceAll(url.QueryEscape(r.u), "+", "%20"),
			Kind: classify.KindJSON, Accept: "application/json",
		}},
	})
	if !ok || !isArchiveURL(found.FinalURL) {
		return nil
	}
	var reply struct {
		Snapshots struct {
			Closest struct {
				Available bool   `json:"available"`
				URL       string `json:"url"`
				Timestamp string `json:"timestamp"`
				Status    string `json:"status"`
			} `json:"closest"`
		} `json:"archived_snapshots"`
	}
	if json.Unmarshal([]byte(decodeReplyBodyString(found)), &reply) != nil {
		return nil
	}
	closest := reply.Snapshots.Closest
	if !closest.Available || closest.Timestamp == "" || (closest.Status != "" && closest.Status != "200") {
		return nil
	}
	saved := closest.URL
	if len(saved) > 7 && strings.EqualFold(saved[:7], "http://") {
		saved = "https://" + saved[7:]
	}
	su, err := url.Parse(saved)
	if err != nil || su.Scheme != "https" || !strings.EqualFold(su.Hostname(), "web.archive.org") || h.allowURL(su) != nil {
		return nil
	}
	// With `id_` after the time the archive sends the page as it was saved, without its own toolbar.
	pageURL := su.Scheme + "://" + su.Host + reWaybackPath.ReplaceAllString(su.RequestURI(), "/web/${1}id_/")
	page, via, ok := h.fetchForScrape(ctx, r, crawl.FetchCall{
		MaxSeconds: 30, Options: crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(true)},
		Requests: []crawl.Request{{ID: "wb-snap-1", URL: pageURL, Kind: classify.KindScrape, Formats: []string{"markdown"}}},
	})
	if !ok || !isArchiveURL(page.FinalURL) {
		return nil
	}
	body := decodeReplyBodyString(page)
	if strings.TrimSpace(body) == "" || !utf8.ValidString(body) {
		return nil
	}
	return &waybackSnapshot{url: saved, timestamp: closest.Timestamp, via: via, body: body, contentType: firstNonEmpty(page.ContentType, "text/html")}
}

// isArchiveURL accepts an address of the archive, or none when a node does not report one.
func isArchiveURL(raw string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	host := ""
	if err == nil {
		host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	}
	return err == nil && u.Scheme == "https" && (host == "archive.org" || host == "web.archive.org")
}

// waybackAnswer answers with the archived copy of a page, or nil when there is none. It is not cached: the page may
// come back.
func (h *RouteHandler) waybackAnswer(ctx context.Context, r scrapeRun) *scrapeAnswer {
	snap := h.findWaybackSnapshot(ctx, r)
	if snap == nil {
		return nil
	}
	var md, text, docTitle, docDesc string
	var docLinks []string
	if extract.IsRawMarkdownTextReply(r.u, snap.contentType) {
		t, d, body := extract.OriginMarkdown(snap.body)
		md = strings.TrimSpace(extract.SanitizeMarkdown(body, r.u))
		text, docTitle, docDesc = md, firstNonEmpty(t, extract.FirstMarkdownH1Title(body)), d
	} else {
		doc := extract.ExtractHTMLDocumentFull(snap.body, extract.FullExtractOptions{
			BaseURL: r.u, OnlyMainContent: r.opts.onlyMain, IncludeImages: r.opts.includeImages,
			IncludeTags: r.opts.includeTags, ExcludeTags: r.opts.excludeTags,
		})
		md = strings.TrimSpace(extract.SanitizeScrapedMarkdown(doc.Markdown))
		text = firstNonEmpty(strings.TrimSpace(extract.SanitizeScrapedMarkdown(doc.Text)), md)
		docTitle, docDesc, docLinks = doc.Title, doc.Description, doc.Links
	}
	if md == "" {
		return nil
	}
	meta := map[string]any{"wordCount": countWords(md), "contentType": snap.contentType}
	if title := extract.SanitizeScrapedMeta(docTitle); title != "" {
		meta["title"] = title
	}
	if desc := extract.SanitizeScrapedMeta(docDesc); desc != "" {
		meta["description"] = desc
	}
	out := map[string]any{
		"ok": true, "cached": false, "pipelineVersion": scrapePipelineVersion, "url": r.u, "finalUrl": r.u, "status": http.StatusOK,
		"via": snap.via, "contentSource": "wayback", "waybackSnapshotUrl": snap.url, "waybackTimestamp": snap.timestamp,
		"markdown": md, "text": text, "links": nonNilStrings(docLinks), "metadata": meta,
	}
	return finishedAnswer(h.finishScrape(ctx, out, answerSource{rawBody: snap.body, noCache: true}, r.req, r.opts, r.u, r.ownerID, ""), snap.via, "")
}
