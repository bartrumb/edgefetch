package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// TwinFetch performs one robots-checked fetch of a twin URL and returns the reply plus a `via` label. The hub passes
// its node dispatcher; the standalone CLI and stdio MCP pass their local crawler.
type TwinFetch func(ctx context.Context, call crawl.FetchCall) (crawl.FetchReply, string, error)

// PreFetchTwinDoc is a page served from its site adapter's twin (an official API, feed or companion document)
// instead of its HTML.
type PreFetchTwinDoc struct {
	AdapterID     string
	FetchURL      string
	FinalURL      string
	Via           string
	Title         string
	Description   string
	Author        string
	PublishedTime string
	Markdown      string
	Links         []string
	// Doc has every field of the formatted document, with Markdown and text as the adapter wrote them.
	Doc extract.DeclarativeFormattedDoc
	// Kind is the kind of document the twin is.
	Kind classify.Kind
	// Body is the twin's text that Doc was made from. It is empty when the node formatted the twin.
	Body string
	// Result is the raw twin fetch result (timing, ETag, headers).
	Result crawl.Result
	// SourceFailed: the twin could not be fetched, so the page itself has to answer. Only Result says why.
	SourceFailed bool
	// Untrusted: the twin answered from an address its adapter does not vouch for, so nothing of it may be used.
	Untrusted bool
}

type twinCandidate struct {
	id, fetchURL, fallbackURL, accept string
	kind                              classify.Kind
	// request carries the manifest's twin request fields (method, POST body, content type, headers such as Range,
	// UA profile, minimum interval) that the Worker hub also sends to the node.
	request crawl.Request
	// companion* describe the optional text document spliced into a twin body that lacks companionField
	// (see extract.TwinNeedsCompanion and extract.MergeTwinCompanion).
	companionURL, companionField, companionAccept string
	companionMaxBytes                             int
	companionParamsFromJSON                       map[string][]string
	pageKeyTwins                                  *bool
	// allowPrefix: the adapter can format the prefix of a body over the size cap (DeclarativeTwinMatch.AllowTruncatedStream).
	allowPrefix bool
	// notFoundText marks a 404 that says the entry does not exist (DeclarativeTwinMatch.NotFoundText).
	notFoundText string
	// needsKey: the API refuses a request without a key.
	needsKey bool
	// trustsFinalURL checks the address a redirect led to.
	trustsFinalURL func(finalURL string) bool
	// format formats a twin body; headers are the response's (a storefront's priced currency, see
	// extract.DeclarativeTwinMatch.WithResponseHeaders).
	format func(rawBody, finalURL string, headers map[string]string) (*extract.DeclarativeFormattedDoc, bool)
}

func twinCandidateFromMatch(twin *extract.DeclarativeTwinMatch, pageKeyTwins *bool) twinCandidate {
	return twinCandidate{
		pageKeyTwins:   pageKeyTwins,
		allowPrefix:    twin.AllowTruncatedStream(),
		notFoundText:   twin.NotFoundText(),
		needsKey:       twin.AuthMode == "key",
		trustsFinalURL: twin.ValidateRedirectTarget,
		id:             firstNonEmpty(twin.ID, twin.AdapterID),
		fetchURL:       twin.FetchURL,
		fallbackURL:    twin.FallbackFetchURL,
		accept:         twin.Accept,
		request: crawl.Request{
			Method:           twin.Method,
			RequestBody:      twin.RequestBody,
			ContentType:      twin.ContentType,
			Headers:          cloneStringMap(twin.Headers),
			UserAgentProfile: twin.UserAgentProfile,
			MinIntervalMs:    twin.MinIntervalMs,
		},

		companionURL:            twin.CompanionURL,
		companionField:          twin.CompanionField,
		companionAccept:         twin.CompanionAccept,
		companionMaxBytes:       twin.CompanionMaxBytes,
		companionParamsFromJSON: twin.CompanionParamsFromJSON,
		kind:                    twin.Kind,
		format: func(rawBody, finalURL string, headers map[string]string) (*extract.DeclarativeFormattedDoc, bool) {
			if !twin.ValidateRedirectTarget(finalURL) {
				return nil, false
			}
			doc, ok := twin.WithResponseHeaders(headers).Format(rawBody)
			return doc, ok && doc != nil && strings.TrimSpace(doc.Markdown) != ""
		},
	}
}

func resolveTwinCandidate(u string, pageKeyTwins *bool) (twinCandidate, bool) {
	if twin, ok := extract.ResolveDeclarativeTwinWithOptions(u, extract.DeclarativeResolveOptions{AllowPageKeyTwins: pageKeyTwins}); ok {
		return twinCandidateFromMatch(twin, pageKeyTwins), true
	}
	if wiki := extract.ParseWikipediaArticleURL(u); wiki != nil {
		return twinCandidate{
			id:       "wikipedia",
			fetchURL: "https://" + wiki.Host + "/api/rest_v1/page/summary/" + wiki.EncodedTitle,
			accept:   "application/json",
			kind:     classify.KindJSON,
			format: func(rawBody, finalURL string, _ map[string]string) (*extract.DeclarativeFormattedDoc, bool) {
				fu, fErr := url.Parse(finalURL)
				if fErr != nil || fu.Scheme != "https" || !strings.EqualFold(fu.Hostname(), wiki.Host) {
					return nil, false
				}
				var sum struct {
					Title       string `json:"title"`
					Description string `json:"description"`
					Extract     string `json:"extract"`
				}
				if json.Unmarshal([]byte(rawBody), &sum) != nil || strings.TrimSpace(sum.Extract) == "" {
					return nil, false
				}
				return &extract.DeclarativeFormattedDoc{
					Title: sum.Title, Description: sum.Description, Links: []string{wiki.CanonicalURL},
					Markdown: "# " + sum.Title + "\n\n" + extract.CleanMediaWikiMarkdown(sum.Extract),
				}, true
			},
		}, true
	}
	return twinCandidate{}, false
}

// ResolvePreFetchTwin serves u from its site adapter's twin when one matches: it fetches the twin URL through fetch
// (robots-checked like any fetch), retries the adapter's fallbackFetchUrl when the primary yields nothing (for
// example a response over the adapter's size cap), and formats the result as sanitized Markdown. It returns false
// when no adapter matches or neither URL produces content, so callers fall back to fetching the page itself. A document
// returned with false is a final answer, unless it has SourceFailed: a bot challenge on the page's own host, or an
// entry that does not exist.
func ResolvePreFetchTwin(ctx context.Context, u string, allow func(*url.URL) error, fetch TwinFetch, exp *otel.Exporter) (*PreFetchTwinDoc, bool) {
	return resolvePreFetchTwin(ctx, u, nil, allow, fetch, exp)
}

func resolveTwinCandidateLoop(ctx context.Context, u string, cand twinCandidate, allow func(*url.URL) error, fetch TwinFetch, exp *otel.Exporter) (*PreFetchTwinDoc, bool) {
	if fetch == nil || cand.id == "" || cand.fetchURL == "" {
		return nil, false
	}
	if allow == nil {
		allow = crawl.PublicHTTPS
	}
	var failed *PreFetchTwinDoc // an attempt that says why the adapter has no answer
	for _, fetchURL := range []string{cand.fetchURL, cand.fallbackURL} {
		if fetchURL == "" {
			continue
		}
		doc, ok := fetchTwinURL(ctx, cand, u, fetchURL, allow, fetch, exp)
		if ok {
			addCompanionSection(ctx, doc, u, allow, fetch)
			return doc, true
		}
		if doc != nil && !doc.SourceFailed && (doc.Result.Outcome == classify.OutcomeNotFound || doc.Result.BlockedPhase == "robots_page" || sameSiteHost(fetchURL, u)) {
			return doc, false
		}
		if doc != nil {
			doc.SourceFailed = true // a challenge on another host says nothing about the page
			failed = doc
		}
	}
	return failed, false
}

// resolvePreFetchTwin is ResolvePreFetchTwin with pageKeyTwins false to leave out adapters that use the key a site puts
// in its public pages.
func resolvePreFetchTwin(ctx context.Context, u string, pageKeyTwins *bool, allow func(*url.URL) error, fetch TwinFetch, exp *otel.Exporter) (*PreFetchTwinDoc, bool) {
	if fetch == nil {
		return nil, false
	}
	if allow == nil {
		allow = crawl.PublicHTTPS
	}
	cand, ok := resolveTwinCandidate(u, pageKeyTwins)
	if !ok || cand.id == "" || cand.fetchURL == "" {
		return nil, false
	}
	doc, ok := resolveTwinCandidateLoop(ctx, u, cand, allow, fetch, exp)
	if ok || (doc != nil && !doc.SourceFailed) {
		return doc, ok
	}
	if summary := govInfoSummaryURL(u); cand.id == govInfoAdapterID && summary != "" {
		if short, ok := resolveTwinCandidate(summary, pageKeyTwins); ok {
			if sdoc, sok := fetchTwinURL(ctx, short, summary, short.fetchURL, allow, fetch, exp); sok {
				return sdoc, true
			}
		}
	}
	return doc, false
}

func resolveLearnedShopifyPreFetchTwin(ctx context.Context, u, preferredHost string, allow func(*url.URL) error, fetch TwinFetch, exp *otel.Exporter) (*PreFetchTwinDoc, bool) {
	twin, ok := extract.ResolveLearnedShopifyTwin(u, preferredHost)
	if !ok || twin == nil {
		return nil, false
	}
	return resolveTwinCandidateLoop(ctx, u, twinCandidateFromMatch(twin, nil), allow, fetch, exp)
}

func fetchTwinURL(ctx context.Context, cand twinCandidate, pageURL, fetchURL string, allow func(*url.URL) error, fetch TwinFetch, exp *otel.Exporter) (*PreFetchTwinDoc, bool) {
	if tu, err := url.Parse(fetchURL); err != nil || allow(tu) != nil {
		return nil, false
	}
	keyedRes, hasKeyed := keyedTwinResultOf(ctx, fetchURL)
	if !hasKeyed && cand.needsKey && fetchURL == cand.fetchURL {
		if caller, _ := relayCallerOf(ctx); caller.OfficialAPIs[fetchURL].Status == 0 {
			if !extract.HasPageBesidesAPI(cand.id, fetchURL, pageURL) {
				return &PreFetchTwinDoc{
					AdapterID: cand.id,
					FetchURL:  fetchURL,
					FinalURL:  fetchURL,
					Result: crawl.Result{
						URL:         pageURL,
						FinalURL:    fetchURL,
						Status:      http.StatusUnauthorized,
						Outcome:     classify.OutcomeStop,
						ExtractorID: cand.id,
						Problem:     fmt.Sprintf("api_key_required: official API %q requires a configured API key", cand.id),
					},
				}, false
			}
			return nil, false // no one with a key has asked it; fall back to scraping the public HTML page
		}
	}
	twinCtx, twinSpan, _ := otel.StartChildSpan(ctx, exp, "edgefetch.hub.twin", 1, map[string]any{
		"edgefetch.twin.candidate": cand.id,
		"url.full":                 fetchURL,
	})
	req := cand.request
	req.ID, req.URL, req.Kind, req.Accept = "twin-1", fetchURL, cand.kind, cand.accept
	if fetchURL != cand.fetchURL { // the fallback URL is a plain GET of another document
		req = crawl.Request{ID: "twin-1", URL: fetchURL, Kind: cand.kind, Accept: cand.accept, UserAgentProfile: cand.request.UserAgentProfile, MinIntervalMs: cand.request.MinIntervalMs}
	}
	req.RedirectsTo = cand.id
	req.RobotsPageURL = pageURL
	if cand.companionURL == "" { // a companion fills a gap in the raw feed, so the node must not finish without it
		req.SiteDoc = &crawl.SiteDocSpec{PageURL: pageURL, AllowPageKeyTwins: cand.pageKeyTwins}
		req.StoreLarge = true
	}
	var (
		rep crawl.FetchReply
		via string
		err error
	)
	if hasKeyed {
		rep, via = crawl.FetchReply{Results: []crawl.Result{keyedRes}}, "hub:official-api"
	} else {
		retries := 0
		if req.Method == "" || req.Method == http.MethodGet {
			retries = 1
		}
		rep, via, err = fetch(twinCtx, crawl.FetchCall{
			MaxSeconds: 45, Options: crawl.Options{Concurrency: 1, IncludeBody: true, MaxBytes: 8 << 20, Retries: retries, RespectRobots: crawl.Bool(true)},
			Requests: []crawl.Request{req},
		})
	}
	if err != nil || len(rep.Results) == 0 {
		twinSpan.SetAttribute("edgefetch.twin.hit", false)
		twinSpan.End(false, "twin_fetch_failed")
		return &PreFetchTwinDoc{AdapterID: cand.id, FetchURL: fetchURL, Via: via, Result: crawl.Result{Outcome: classify.OutcomeError}, SourceFailed: true}, false
	}
	markChallengeResults(&rep)
	tRes := rep.Results[0]
	finalURL := firstNonEmpty(tRes.FinalURL, fetchURL)
	untrusted := cand.trustsFinalURL != nil && !cand.trustsFinalURL(finalURL)
	if tRes.Outcome == classify.OutcomeChallenge || tRes.Outcome == classify.OutcomeRateLimited {
		twinSpan.SetAttribute("edgefetch.twin.hit", false)
		twinSpan.End(false, "twin_"+string(tRes.Outcome))
		return &PreFetchTwinDoc{AdapterID: cand.id, FetchURL: fetchURL, FinalURL: finalURL, Via: via, Result: tRes}, false
	}
	if tRes.BlockedPhase == "robots_page" {
		twinSpan.SetAttribute("edgefetch.twin.hit", false)
		twinSpan.End(false, "twin_robots_page")
		return &PreFetchTwinDoc{AdapterID: cand.id, FetchURL: fetchURL, FinalURL: finalURL, Via: via, Result: tRes}, false
	}
	if extract.IsTwinNotFoundAnswer(tRes.Status, decodeReplyBodyString(tRes), cand.notFoundText) {
		twinSpan.SetAttribute("edgefetch.twin.hit", false)
		twinSpan.End(true, "")
		tRes.Outcome = classify.OutcomeNotFound
		tRes.Status = http.StatusNotFound // a 200 error document stands for a 404
		return &PreFetchTwinDoc{AdapterID: cand.id, FetchURL: fetchURL, FinalURL: finalURL, Via: via, Result: tRes}, false
	}
	refusedRedirect := untrusted && tRes.Status >= 300 && tRes.Status < 400
	usablePrefix := cand.allowPrefix && tRes.Truncated && tRes.Outcome == classify.OutcomeTooLarge
	if fu, fErr := url.Parse(finalURL); fErr != nil || allow(fu) != nil || (!refusedRedirect && (!twinStatusOK(tRes.Status, req.Headers) || (tRes.Outcome != classify.OutcomeOK && !usablePrefix))) {
		twinSpan.SetAttribute("edgefetch.twin.hit", false)
		twinSpan.End(false, "twin_non_200")
		return &PreFetchTwinDoc{AdapterID: cand.id, FetchURL: fetchURL, FinalURL: finalURL, Via: via, Result: tRes, SourceFailed: true}, false
	}
	if untrusted {
		twinSpan.SetAttribute("edgefetch.twin.hit", false)
		twinSpan.End(false, "twin_untrusted_redirect")
		return &PreFetchTwinDoc{AdapterID: cand.id, FetchURL: fetchURL, FinalURL: finalURL, Via: via, Result: tRes, SourceFailed: true, Untrusted: true}, false
	}
	body := decodeReplyBodyString(tRes)
	if text, ok := extract.DecodeBoundedGzipText([]byte(body), extract.MaxGzipTwinTextBytes); ok {
		body = text // a gzip twin (IMDb datasets): its Range prefix decodes to whole rows
		twinSpan.SetAttribute("edgefetch.twin.gunzip", true)
	}
	if usablePrefix {
		body = strings.ToValidUTF8(body, "") // the cut can split a rune
		twinSpan.SetAttribute("edgefetch.twin.truncated", true)
	}
	if cand.companionURL != "" && extract.TwinNeedsCompanion(body, cand.companionField) {
		if resolvedCompURL, okComp := extract.ResolveTwinCompanionURL(cand.companionURL, cand.companionParamsFromJSON, body); okComp {
			compCand := cand
			compCand.companionURL = resolvedCompURL
			if text, ok := fetchTwinCompanion(twinCtx, compCand, allow, fetch); ok {
				if merged, mOK := extract.MergeTwinCompanionTyped(body, cand.companionField, text, cand.companionAccept); mOK {
					body = merged
					twinSpan.SetAttribute("edgefetch.twin.companion", true)
				}
			}
		}
	}
	doc, fmtOK := formatTwinReply(cand, tRes, body, finalURL)
	cleanMD := ""
	if fmtOK {
		cleanMD = strings.TrimSpace(extract.SanitizeScrapedMarkdown(doc.Markdown))
	}
	if cleanMD == "" {
		twinSpan.SetAttribute("edgefetch.twin.hit", false)
		twinSpan.End(false, "twin_format_failed")
		return nil, false
	}
	twinSpan.SetAttribute("edgefetch.adapter_id", cand.id)
	twinSpan.SetAttribute("edgefetch.twin.hit", true)
	twinSpan.SetAttribute("crawler.via", via)
	twinSpan.End(true, "")
	return &PreFetchTwinDoc{
		AdapterID:     cand.id,
		FetchURL:      fetchURL,
		FinalURL:      finalURL,
		Via:           via,
		Title:         extract.SanitizeScrapedMeta(doc.Title),
		Description:   extract.SanitizeScrapedMeta(doc.Description),
		Author:        extract.SanitizeScrapedMeta(doc.Author),
		PublishedTime: extract.SanitizeScrapedMeta(doc.PublishedTime),
		Markdown:      cleanMD,
		Links:         nonNilStrings(doc.Links),
		Doc:           *doc,
		Kind:          cand.kind,
		Body:          body,
		Result:        tRes,
	}, true
}

// twinStatusOK accepts 200, and 206 for a twin that asked for a byte range.
func twinStatusOK(status int, headers map[string]string) bool {
	if status == http.StatusOK {
		return true
	}
	if status != http.StatusPartialContent {
		return false
	}
	for k := range headers {
		if strings.EqualFold(k, "Range") {
			return true
		}
	}
	return false
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// formatTwinReply formats a twin reply. A feed over the byte cap arrives already formatted by the node (SiteDoc), and
// is accepted only from the adapter this hub resolved for the page.
func formatTwinReply(cand twinCandidate, res crawl.Result, body, finalURL string) (*extract.DeclarativeFormattedDoc, bool) {
	if len(res.SiteDoc) == 0 {
		return cand.format(body, finalURL, res.ResponseHeaders)
	}
	var doc extract.DeclarativeFormattedDoc
	if res.SiteDocAdapter != cand.id || cand.trustsFinalURL == nil || !cand.trustsFinalURL(finalURL) || json.Unmarshal(res.SiteDoc, &doc) != nil {
		return nil, false
	}
	return &doc, true
}

// fetchTwinCompanion fetches cand's companion document (robots-checked, size-capped) and returns its text when the
// origin answers 200 on the companion's own host or an adapter-trusted redirect host. Any failure returns false so
// the twin doc is served as is.
func fetchTwinCompanion(ctx context.Context, cand twinCandidate, allow func(*url.URL) error, fetch TwinFetch) (string, bool) {
	cu, err := url.Parse(cand.companionURL)
	if err != nil || allow(cu) != nil {
		return "", false
	}
	redirectsTo := crawl.SameHost
	if cand.id != "" {
		redirectsTo = cand.id
	}
	rep, _, err := fetch(ctx, crawl.FetchCall{
		MaxSeconds: 20, Options: crawl.Options{Concurrency: 1, IncludeBody: true, MaxBytes: cand.companionMaxBytes, Retries: 1, RespectRobots: crawl.Bool(true)},
		Requests: []crawl.Request{{ID: "twin-companion-1", URL: cand.companionURL, Kind: classify.KindText, Accept: cand.companionAccept, RedirectsTo: redirectsTo}},
	})
	if err != nil || len(rep.Results) == 0 {
		return "", false
	}
	res := rep.Results[0]
	final := firstNonEmpty(res.FinalURL, cand.companionURL)
	fu, fErr := url.Parse(final)
	sameOrTrustedHost := fErr == nil && (strings.EqualFold(fu.Hostname(), cu.Hostname()) || (cand.trustsFinalURL != nil && cand.trustsFinalURL(final)))
	if fErr != nil || allow(fu) != nil || !sameOrTrustedHost ||
		res.Status != http.StatusOK || res.Outcome != classify.OutcomeOK {
		return "", false
	}
	text := decodeReplyBodyString(res)
	if strings.TrimSpace(text) == "" {
		return "", false
	}
	return text, true
}

// LocalTwinFetch adapts a standalone crawler (CLI, stdio MCP) to TwinFetch.
func LocalTwinFetch(c *crawl.Crawler, via string) TwinFetch {
	silent := slog.New(slog.NewTextHandler(io.Discard, nil))
	return func(ctx context.Context, call crawl.FetchCall) (crawl.FetchReply, string, error) {
		return crawl.ExecuteCallWithTrace(ctx, c, call, nil, silent, nil), via, nil
	}
}
