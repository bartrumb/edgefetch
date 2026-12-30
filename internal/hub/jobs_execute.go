package hub

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// HandleJobs serves `POST /v1/jobs`.
func (h *RouteHandler) HandleJobs(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	ownerID := p.EffectiveOwnerID()
	private := callerinput.IsPrivate(payload, ownerID)
	var out map[string]any
	status := http.StatusBadRequest
	if strings.TrimSpace(r.Header.Get("Cookie")) != "" {
		out = callerinput.CookiesRefused(private)
	} else {
		out, status = h.ExecuteJobs(r.Context(), payload, r.Header, ownerID)
	}
	if private {
		out["visibility"] = "private"
	}
	writeJSON(w, status, out)
}

// ExecuteJobs searches job boards for postings, or checks whether saved postings are still open (jobs.ExecuteCall). The
// pay ranges it reads are kept for the salaries tool.
func (h *RouteHandler) ExecuteJobs(ctx context.Context, payload map[string]any, hdr http.Header, ownerID string) (map[string]any, int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.jobs", 1, nil)
	status := http.StatusOK
	defer func() { span.End(status < 400, "") }()

	private := callerinput.IsPrivate(payload, ownerID)
	ephemeral := boolField(payload["ephemeral"])
	if ephemeral {
		ctx = withSuppressHistory(ctx)
	}
	if callerinput.HasCookies(payload) {
		status = http.StatusBadRequest
		return callerinput.CookiesRefused(private), status
	}
	visibility := ""
	if private {
		visibility = "private"
	}
	payload, named := jobsPayload(payload)
	pages, invalid := h.partitionJobPages(named)
	if len(invalid) > 0 && (!boolField(payload["ignoreInvalidURLs"]) || len(pages) == 0) {
		status = http.StatusBadRequest
		return map[string]any{"ok": false, "error": "bad_url", "invalidURLs": invalid}, status
	}
	if len(pages) > 0 {
		span.SetAttribute("url.full", pages[0])
	}
	var pageCache *jobs.PageCache
	var boardStore jobs.BoardStore
	if !ephemeral {
		pageCache, boardStore = h.jobPages, h.jobBoards
	}
	opts := jobs.CallOptions{
		Payload: payload, Pages: pages, UserID: ownerID, Cache: pageCache, Boards: boardStore,
		SearchConfigured: slices.ContainsFunc([]string{
			"SERPER_API_KEY", "BRAVE_API_KEY", "TAVILY_API_KEY", "SEARXNG_URL", "CERAMIC_API_KEY", "CLOUDFLARE_WEBSEARCH_API_TOKEN",
		}, func(key string) bool { return h.getenv(key) != "" }),
		Scrape: func(ctx context.Context, page jobs.PageRequest) (int, map[string]any, error) {
			if ephemeral {
				page.Ephemeral = true
			}
			return h.scrapeJobsPage(ctx, page, visibility, hdr, ownerID)
		},
		Search: func(ctx context.Context, req jobs.WebSearchRequest) (jobs.WebSearchReply, error) {
			return h.searchForJobs(ctx, req, ownerID)
		},
	}
	if h.getenv("SERPER_API_KEY") != "" {
		opts.SearchMode = "serper"
	}
	if c, _ := relayCallerOf(ctx); c.Search != nil {
		opts.Search, opts.SearchConfigured, opts.SearchMode = c.Search, true, c.SearchMode
	}
	res := jobs.ExecuteCall(ctx, opts)
	status = res.Status
	found := map[string]any{
		"edgefetch.jobs.mode":              res.Mode,
		"edgefetch.jobs.boards_discovered": res.BoardsDiscovered,
		"edgefetch.jobs.jobs_returned":     res.JobsReturned,
	}
	if len(res.AdapterIDs) > 0 {
		found["edgefetch.adapter_id"] = strings.Join(res.AdapterIDs, ",")
	}
	describeAnswer(ctx, span, found)
	if !ephemeral && !historySuppressed(ctx) {
		h.recordSalaries(ctx, res.Postings)
	}
	if len(invalid) > 0 && res.Body != nil {
		res.Body["invalidURLs"] = invalid
	}
	return res.Body, status
}

// jobsPayload translates the option names only this hub knows: `domain`, `remoteOnly`, `minSalary`, `verify: true`, and
// `url` and `urls`, which name pages to read.
func jobsPayload(payload map[string]any) (map[string]any, []string) {
	out := maps.Clone(payload)
	if out == nil {
		out = map[string]any{}
	}
	fill := func(name string, v any) {
		if v != nil && out[name] == nil {
			out[name] = v
		}
	}
	if d := strings.TrimSpace(strField(payload["domain"])); d != "" {
		fill("domains", []any{d})
	}
	fill("remote", payload["remoteOnly"])
	if f, ok := floatField(payload["minSalary"]); ok {
		fill("minBase", f)
	}
	var pages []string
	for _, u := range append([]string{strField(payload["boardUrl"]), strField(payload["url"])}, stringSliceField(payload["urls"])...) {
		if u = strings.TrimSpace(u); u == "" {
			continue
		}
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			u = "https://" + u
		}
		pages = append(pages, u)
	}
	if payload["verify"] == true || payload["mode"] == "verify" {
		out["mode"] = "verify"
		if payload["urls"] == nil && len(pages) > 0 {
			out["urls"] = pages
		}
		return out, nil
	}
	if _, isList := payload["verify"].([]any); isList {
		return out, nil
	}
	return out, pages
}

const maxJobsPages = 10

func (h *RouteHandler) partitionJobPages(pages []string) (valid, invalid []string) {
	for _, p := range pages[:min(len(pages), maxJobsPages)] {
		if u, err := url.Parse(p); err == nil && u.Host != "" && h.allowURL(u) == nil {
			valid = append(valid, p)
		} else {
			invalid = append(invalid, p)
		}
	}
	return valid, invalid
}

func (h *RouteHandler) searchForJobs(ctx context.Context, req jobs.WebSearchRequest, ownerID string) (jobs.WebSearchReply, error) {
	if h.deps.ExecuteWebSearch == nil {
		return jobs.WebSearchReply{}, errors.New("no web search on this hub")
	}
	search := WebSearchRequest{Query: req.Query, Limit: req.MaxResults, OwnerID: ownerID, Private: historySuppressed(ctx), Collections: []string{"default"}}
	if req.Mode != "" {
		search.Payload = map[string]any{"mode": req.Mode}
	}
	res, err := h.deps.ExecuteWebSearch(ctx, search)
	if err != nil {
		return jobs.WebSearchReply{}, err
	}
	if res == nil || res.Provider == "" {
		return jobs.WebSearchReply{}, errors.New("no web search provider answered")
	}
	reply := jobs.WebSearchReply{
		Status:         cmp.Or(res.Status, http.StatusOK),
		Failed:         res.Details["ok"] == false,
		ProviderErrors: res.FailedProviders,
	}
	for _, r := range res.Results {
		reply.Hits = append(reply.Hits, jobs.FallbackSearchHit{Title: r.Title, URL: r.URL, Description: r.Description, Snippet: r.Snippet})
	}
	return reply, nil
}
