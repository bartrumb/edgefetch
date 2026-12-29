package hub

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const (
	// catalogFinishTime is kept back from a request's deadline, so that a long run still answers with what it has.
	catalogFinishTime  = 10 * time.Second
	maxCatalogStrikes  = 3 // rate-limit replies in a row for one page
	maxCatalogPageTime = 30 * time.Second
	// maxRelayedCatalogBytes leaves room in a relay reply (agent.maxRelayReplyBytes) for JSON escaping and the hashes.
	maxRelayedCatalogBytes = 12 << 20
)

// catalogRun reads one shop's catalog, page by page, with a pause between pages. It is used by one goroutine.
type catalogRun struct {
	h            *RouteHandler
	plan         *catalog.CatalogPullPlan
	reqPauseMs   *int
	target, site string
	hdr          http.Header
	ownerKey     string
	// handOver takes the products when another hub relayed the request. That hub keeps them, so this one does not.
	handOver func(products string, hashes catalog.SnapshotHashBundle)
	maxBytes int

	started  time.Time
	deadline time.Time
	slept    time.Duration
	sum      catalog.CatalogStatusSummary
	currency string // of the first priced page; every later page must match it

	records  []catalog.CatalogRecord
	position map[string]int // of a product in records
	size     map[string]int // its footprint
	bytes    int
}

func newCatalogRun(h *RouteHandler, plan *catalog.CatalogPullPlan, reqPauseMs *int, ownerKey string, private bool) *catalogRun {
	now := time.Now()
	r := &catalogRun{
		h: h, plan: plan, reqPauseMs: reqPauseMs, ownerKey: ownerKey, started: now,
		maxBytes: catalog.MaxCatalogInMemoryBytes, position: map[string]int{}, size: map[string]int{},
		sum: catalog.NewRun(plan, "cat_"+randomHex(8), private, isoTime(now)),
	}
	return r
}

func isoTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// pull reads the catalog and leaves the result in r.sum. It keeps the run for later calls, or hands the products to the
// hub that relayed the request.
func (r *catalogRun) pull(ctx context.Context) {
	r.deadline = r.started.Add(catalog.MaxCatalogWallMs * time.Millisecond)
	if d, ok := ctx.Deadline(); ok && d.Add(-catalogFinishTime).Before(r.deadline) {
		r.deadline = d.Add(-catalogFinishTime)
	}
	ctx, cancel := context.WithDeadline(ctx, r.deadline)
	defer cancel()

	complete := r.readPages(ctx)
	switch {
	case complete:
		r.sum.Status = catalog.StatusComplete
	case r.sum.Status != catalog.StatusChallenged:
		r.sum.Status = catalog.StatusPartial
	}
	if r.sum.PagesRead > 0 {
		r.probeShop(ctx)
	}
	r.finish()
}

// readPages reads page after page and reports whether it reached the end. If not, r.sum.Reason says why.
func (r *catalogRun) readPages(ctx context.Context) bool {
	mayBeWoo := r.plan.RawPlatform == "auto" && r.sum.Platform != "woocommerce"
	fellBack := false
	next := r.plan.FirstPageURL
	for next != "" {
		if r.sum.PagesRead >= r.plan.MaxPages {
			r.sum.Truncated = true
			return r.stop("max_pages_reached")
		}
		if r.sum.PagesRead > 0 && !r.wait(ctx, r.sum.PauseMs) {
			return false
		}
		page, ok := r.readPage(ctx, next, !mayBeWoo, fellBack)
		if !ok {
			return false
		}
		if page.Action == "fallback_wc" {
			mayBeWoo, fellBack = false, true
			r.sum.Platform, r.sum.PauseMs, next = "woocommerce", page.NewPauseMs, page.NextURL
			continue
		}
		r.sum.PagesRead++
		r.sum.Pages = r.sum.PagesRead
		if r.currency == "" {
			r.currency = page.Currency
		}
		if !r.add(page.Items) {
			r.sum.Truncated = true
			return r.stop("byte_budget")
		}
		r.remember()
		if page.Done || page.NextURL == "" {
			return true
		}
		next = page.NextURL
	}
	return r.stop("incomplete_pagination")
}

// stop notes why the run ends early.
func (r *catalogRun) stop(reason string) bool {
	r.sum.Reason = reason
	return false
}

// readPage fetches and reads one page. When the shop says it gets too many requests, it waits as long as asked and tries
// again.
func (r *catalogRun) readPage(ctx context.Context, pageURL string, triedWoo, fellBack bool) (catalog.CatalogPageEvalOutput, bool) {
	none := catalog.CatalogPageEvalOutput{}
	for strikes := 1; ; strikes++ {
		res, ok := r.fetch(ctx, pageURL, classify.KindJSON, "application/json", crawl.MaxMaxBytes, maxCatalogPageTime)
		if ctx.Err() != nil {
			r.sum.Truncated = true
			return none, r.stop("time_budget_exceeded")
		}
		if !ok {
			return none, r.stop("empty_response")
		}
		if res.BodyOmitted || res.Truncated || res.Outcome == classify.OutcomeTooLarge {
			r.sum.Truncated = true // a cut page is not the end of the catalog
			return none, r.stop("page_too_large")
		}
		headers := lowerHeadersMap(res.ResponseHeaders)
		if res.RetryAfter != "" && headers["retry-after"] == "" {
			headers["retry-after"] = res.RetryAfter
		}
		in := catalog.CatalogPageEvalInput{
			CurrentURL: pageURL, OriginWithCollection: r.plan.OriginWithCollection, Collection: r.plan.Collection,
			Platform: r.sum.Platform, Fields: r.plan.Fields, PagesRead: r.sum.PagesRead,
			TriedAutoFallbackToWC: triedWoo, AutoFallbackFromShopify: fellBack, ReqPauseMs: r.reqPauseMs,
			CatalogCfg: catalog.StoreConfig(r.sum.Platform), WooCatalogCfg: catalog.StoreConfig("woocommerce"),
			Status: res.Status, Outcome: string(res.Outcome), Problem: res.Problem, Headers: headers, FinalURL: res.FinalURL,
			NowMs: time.Now().UnixMilli(), ExpectedCurrency: r.currency,
		}
		if res.RetryAfterMs > 0 {
			in.RetryAfterMs = ptr(float64(res.RetryAfterMs))
		}
		page := catalog.EvaluateCatalogPageResponse(in, decodeReplyBodyString(res))
		switch page.Action {
		case "parsed", "fallback_wc":
			return page, true
		case "cooldown":
			waitDur := time.Duration(page.WaitMs) * time.Millisecond
			if r.slept+waitDur > catalog.MaxCatalogTotalSleepMs*time.Millisecond {
				return none, r.stop("sleep_budget_exceeded")
			}
			if strikes > maxCatalogStrikes || page.WaitMs > 30_000 || !time.Now().Add(waitDur+5*time.Second).Before(r.deadline) {
				if b := jobs.BuildBlockedInfo(pageURL, "rate_limited", fmt.Sprintf("HTTP %d", res.Status), res.Status, nil, ""); b != nil {
					r.sum.Blocked = b
				}
				return none, r.stop("rate_limited")
			}
			if !r.coolDown(ctx, page.WaitMs) {
				return none, false
			}
		default:
			r.refused(pageURL, page, res)
			return none, r.stop(page.StopReason)
		}
	}
}

// refused notes who or what ended the run. Such an answer is final: nothing here tries to get around it.
func (r *catalogRun) refused(pageURL string, page catalog.CatalogPageEvalOutput, res crawl.Result) {
	outcome, problem := string(res.Outcome), res.Problem
	if page.Challenged {
		r.sum.Status = catalog.StatusChallenged
	}
	if page.UnsupportedStore {
		r.sum.Platform = "unknown"
	}
	switch {
	case page.BlockKind != "":
		outcome = firstNonEmpty(outcome, page.BlockKind)
	case page.StopReason == "challenge":
		outcome, problem = "challenge", firstNonEmpty(problem, "anti-bot challenge")
	default:
		return
	}
	if b := jobs.BuildBlockedInfo(pageURL, outcome, problem, res.Status, nil, ""); b != nil {
		r.sum.Blocked = b
	}
}

func (r *catalogRun) coolDown(ctx context.Context, waitMs int) bool {
	running := r.sum.Status
	r.sum.Status = catalog.StatusCoolingDown
	r.sum.ResumeAt = isoTime(time.Now().Add(time.Duration(waitMs) * time.Millisecond))
	r.remember()
	ok := r.wait(ctx, waitMs)
	r.sum.Status, r.sum.ResumeAt = running, ""
	if ok {
		r.remember()
	}
	return ok
}

// wait pauses the run, unless that would take it past its time.
func (r *catalogRun) wait(ctx context.Context, ms int) bool {
	d := time.Duration(ms) * time.Millisecond
	r.sum.Truncated = true
	if r.slept+d > catalog.MaxCatalogTotalSleepMs*time.Millisecond {
		return r.stop("sleep_budget_exceeded")
	}
	if !time.Now().Add(d).Before(r.deadline) || crawl.SleepCtx(ctx, d) != nil {
		return r.stop("time_budget_exceeded")
	}
	r.sum.Truncated = false
	r.slept += d
	return true
}

// add takes a page's products, where a product seen before replaces the older one. It reports false when the run is full.
func (r *catalogRun) add(items []catalog.ClampedRecordItem) bool {
	for _, item := range items {
		at, seen := r.position[item.Key]
		variants := r.sum.Variants + len(item.Record.Variants)
		if seen {
			variants -= len(r.records[at].Variants)
		}
		bytes := r.bytes - r.size[item.Key] + item.FootprintBytes
		if bytes > r.maxBytes || variants > catalog.MaxVariantsPerCatalogRun {
			return false
		}
		r.bytes, r.sum.Variants, r.size[item.Key] = bytes, variants, item.FootprintBytes
		if seen {
			r.records[at] = item.Record
			continue
		}
		r.position[item.Key] = len(r.records)
		r.records = append(r.records, item.Record)
		r.sum.Products = len(r.records)
	}
	return true
}

// fetch reads one URL of the shop. It reports false when nothing came back.
func (r *catalogRun) fetch(ctx context.Context, u string, kind classify.Kind, accept string, maxBytes int, limit time.Duration) (crawl.Result, bool) {
	if left := time.Until(r.deadline); left < limit {
		limit = left
	}
	if limit < 250*time.Millisecond {
		return crawl.Result{}, false
	}
	rep, _, status, err := r.h.deps.DispatchFetch(ctx, crawl.FetchCall{
		MaxSeconds: max(2, int((limit+time.Second-1)/time.Second)),
		Options: crawl.Options{
			Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(true), MaxBytes: maxBytes, TimeoutMs: int(limit / time.Millisecond),
		},
		Requests: []crawl.Request{{ID: "cat-1", URL: u, Kind: kind, Accept: accept}},
	}, r.target, r.site, r.hdr)
	if err != nil {
		return crawl.Result{Status: status, Outcome: "error", Problem: err.Error()}, true
	}
	if len(rep.Results) == 0 {
		return crawl.Result{}, false
	}
	return rep.Results[0], true
}

// probeShop looks up what the product pages left out: the currency of a Shopify shop, and whether robots.txt names an
// endpoint for shopping agents.
func (r *catalogRun) probeShop(ctx context.Context) {
	if r.sum.Platform == "shopify" {
		if r.h != nil {
			r.h.rememberShopifyURL(r.plan.Origin)
		}
		if missesCurrency(r.records) {
			if cur := r.shopCurrency(ctx); cur != "" {
				catalog.ApplyShopifyCurrencyBackfill(r.records, cur)
				r.currency = firstNonEmpty(r.currency, cur)
			}
		}
	}
	if res, ok := r.fetch(ctx, r.plan.Origin+"/robots.txt", classify.KindText, "text/plain", 0, 4*time.Second); ok && res.Status == http.StatusOK {
		r.sum.UCP = catalog.DiscoverUCPEndpointFromRobots(r.plan.Origin, decodeReplyBodyString(res))
	}
}

func missesCurrency(records []catalog.CatalogRecord) bool {
	for _, rec := range records {
		for _, v := range rec.Variants {
			if v.Currency == nil || *v.Currency == "" {
				return true
			}
		}
	}
	return false
}

func (r *catalogRun) shopCurrency(ctx context.Context) string {
	key := r.plan.Origin
	if r.plan.Country != "" {
		key += "#" + r.plan.Country
	}
	if cur, ok := r.h.catSt.currencyOf(key, time.Now()); ok {
		return cur
	}
	for _, path := range []string{"/meta.json", "/cart.js"} {
		u := catalog.WithShopifyCountry(r.plan.Origin+path, r.plan.Country)
		res, ok := r.fetch(ctx, u, classify.KindJSON, "application/json", 64<<10, 3500*time.Millisecond)
		if !ok || res.Status != http.StatusOK {
			continue
		}
		if cur := catalog.ParseShopifyCurrencyProbe(decodeReplyBodyString(res)); cur != "" {
			r.h.catSt.setCurrency(key, cur, 30*time.Minute, time.Now())
			return cur
		}
	}
	return ""
}

// finish compares the catalog with the caller's last complete run and keeps it.
func (r *catalogRun) finish() {
	r.sum.Currency = r.currency
	askedForLess := r.plan.CallerExplicitMaxPages && r.sum.Reason == "max_pages_reached" && len(r.records) > 0
	r.sum.OK = r.sum.Status == catalog.StatusComplete || askedForLess
	r.sum.DurationMs, r.sum.UpdatedAt = time.Since(r.started).Milliseconds(), isoTime(time.Now())
	if r.sum.Status == catalog.StatusComplete && len(r.records) == 0 {
		r.sum.EmptyReason = "endpoint_returned_empty_array"
		r.sum.Note = "The storefront catalog endpoint returned HTTP 200 with an empty product array (0 products)."
	} else if r.sum.Platform == "unknown" || r.sum.Reason == "unsupported_storefront" {
		r.sum.EmptyReason = "unsupported_storefront"
		r.sum.Note = "Neither Shopify (/products.json) nor WooCommerce Store API (/wp-json/wc/store/v1/products) was detected on this origin."
	}
	hashes := catalog.BuildSnapshotHashBundle(r.records)
	ndjson := catalog.SerializeRecordsNDJSON(r.records)
	if r.handOver != nil {
		r.handOver(ndjson, hashes)
		return
	}
	if ndjson != "" {
		if id := r.h.persistArtifact(context.Background(), ndjson, r.ownerKey, firstNonEmpty(r.sum.Visibility, "public")); id != "" {
			r.sum.ArtifactID = id
		}
	}
	if products, old, ok := r.h.catSt.lastComplete(r.ownerKey, r.sum); ok {
		if warning, previous, shrunk := catalog.EvaluateShrinkGuard(products, len(r.records)); shrunk {
			r.sum.Warning, r.sum.PreviousProducts = warning, &previous
		}
		if old != nil && r.sum.Status == catalog.StatusComplete {
			r.sum.Diff = ptr(catalog.ComputeCatalogSnapshotDiff(*old, hashes))
		}
	}
	r.h.catSt.remember(storedCatalogRun{UserID: r.ownerKey, Summary: r.sum, Hashes: &hashes, Records: r.records, Bytes: r.bytes})
}

// remember keeps the progress of a run, so that its status can be asked for. The products follow at the end.
func (r *catalogRun) remember() {
	if r.handOver != nil {
		return
	}
	r.sum.DurationMs, r.sum.UpdatedAt = time.Since(r.started).Milliseconds(), isoTime(time.Now())
	r.h.catSt.remember(storedCatalogRun{UserID: r.ownerKey, Summary: r.sum})
}
