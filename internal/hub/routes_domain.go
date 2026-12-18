package hub

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

func firstNonEmptyAny(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

// HandleCatalog serves `POST /v1/catalog`.
func (h *RouteHandler) HandleCatalog(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	out, status := h.ExecuteCatalog(r.Context(), payload, r.Header, p)
	writeJSON(w, status, out)
}

// ExecuteCatalog runs Shopify / WooCommerce storefront catalog extraction, snapshot hashing, and diffing.
func (h *RouteHandler) ExecuteCatalog(ctx context.Context, payload map[string]any, hdr http.Header, p AuthPrincipal) (map[string]any, int) {
	rawURL := strings.TrimSpace(strField(payload["url"]))
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.catalog", 1, map[string]any{"url.full": otel.SanitizeURL(rawURL)})
	statusOut := http.StatusOK
	defer func() { span.End(statusOut < 400, "") }()

	if existID := strings.TrimSpace(strField(payload["catalogId"])); existID != "" {
		return h.getCatalogStatusMap(existID, p)
	}
	if pu, err := url.Parse(rawURL); err != nil || pu.Host == "" || h.allowURL(pu) != nil {
		statusOut = http.StatusBadRequest
		return map[string]any{"ok": false, "error": "invalid_url"}, statusOut
	}
	var maxPagesPtr, pauseMsPtr *int
	if mp := intField(payload["maxPages"], 0, 0, 250); mp > 0 {
		maxPagesPtr = &mp
	}
	if pm := intField(payload["pauseMs"], 0, 0, 30000); pm > 0 {
		pauseMsPtr = &pm
	}
	plan, valErr := catalog.InitCatalogPullPlan(catalog.CatalogInitRequest{
		URL: rawURL, Platform: strField(payload["platform"]), Collection: strField(payload["collection"]),
		Country: strField(payload["country"]), Fields: strField(payload["fields"]), MaxPages: maxPagesPtr, PauseMs: pauseMsPtr,
	})
	if valErr != nil {
		statusOut = http.StatusBadRequest
		return map[string]any{"ok": false, "error": valErr.ErrorCode, "message": valErr.Message}, statusOut
	}
	tenant := catalog.ResolveCatalogTenantBucket(p.EffectiveOwnerID(), p.Kind, p.UserID, p.Role)
	release, okSlot := h.catSt.AcquireConcurrencySlot(tenant)
	if !okSlot {
		statusOut = http.StatusTooManyRequests
		return map[string]any{"ok": false, "error": "catalog_concurrency_exceeded"}, statusOut
	}
	defer release()
	if h.deps.DispatchFetch == nil {
		statusOut = http.StatusServiceUnavailable
		return map[string]any{"ok": false, "error": "hub_unavailable"}, statusOut
	}

	started := time.Now()
	catID := catalog.GenerateCatalogID()
	platform := plan.InitialPlatform
	curURL := plan.FirstPageURL
	pagesRead := 0
	triedWC := platform == "woocommerce" || (plan.RawPlatform != "" && plan.RawPlatform != "auto")
	autoFromShop := false
	var records []catalog.CatalogRecord
	seenKeys := map[string]bool{}
	runStatus := catalog.StatusComplete
	stopReason := ""
	runCurrency := ""
	shopCfg := catalog.DeclarativeCatalogConfig{Platform: "shopify", PauseMs: 2000, PageCap: plan.MaxPages}
	wooCfg := catalog.DeclarativeCatalogConfig{Platform: "woocommerce", PauseMs: 1000, PageCap: plan.MaxPages}

	for curURL != "" && pagesRead < plan.MaxPages {
		if cu, cErr := url.Parse(curURL); cErr != nil || h.allowURL(cu) != nil {
			runStatus, stopReason = catalog.StatusPartial, "bad_page_url"
			break
		}
		rep, _, _, dErr := h.deps.DispatchFetch(ctx, crawl.FetchCall{
			MaxSeconds: 30, Options: crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(true)},
			Requests: []crawl.Request{{ID: fmt.Sprintf("cat-%d", pagesRead+1), URL: curURL, Kind: classify.KindJSON, Accept: "application/json"}},
		}, strField(payload["target"]), strField(payload["site"]), hdr)
		if dErr != nil || len(rep.Results) == 0 {
			runStatus, stopReason = catalog.StatusPartial, "fetch_failed"
			break
		}
		r0 := rep.Results[0]
		activeCfg := shopCfg
		if platform == "woocommerce" {
			activeCfg = wooCfg
		}
		ev := catalog.EvaluateCatalogPageResponse(catalog.CatalogPageEvalInput{
			CurrentURL: curURL, OriginWithCollection: plan.OriginWithCollection, Collection: plan.Collection,
			Platform: platform, Fields: plan.Fields, PagesRead: pagesRead,
			TriedAutoFallbackToWC: triedWC, AutoFallbackFromShopify: autoFromShop,
			CatalogCfg: activeCfg, WooCatalogCfg: wooCfg,
			Status: r0.Status, Outcome: string(r0.Outcome), Problem: r0.Problem,
			Headers: lowerHeadersMap(r0.ResponseHeaders), FinalURL: r0.FinalURL, NowMs: time.Now().UnixMilli(),
			ExpectedCurrency: runCurrency,
		}, decodeReplyBodyString(r0))
		if runCurrency == "" && ev.Action == "parsed" {
			runCurrency = ev.Currency
		}
		if ev.Action == "fallback_wc" {
			platform, triedWC, autoFromShop, curURL = "woocommerce", true, true, ev.NextURL
			continue
		}
		if ev.Action != "parsed" {
			stopReason = ev.StopReason
			if ev.Challenged {
				runStatus = catalog.StatusChallenged
			} else {
				runStatus = catalog.StatusPartial
			}
			break
		}
		pagesRead++
		for _, item := range ev.Items {
			if !seenKeys[item.Key] {
				seenKeys[item.Key] = true
				records = append(records, item.Record)
			}
		}
		if ev.Done || ev.NextURL == "" {
			break
		}
		curURL = ev.NextURL
	}

	variantsTotal := 0
	for _, r := range records {
		variantsTotal += len(r.Variants)
	}
	hashes := catalog.BuildSnapshotHashBundle(records)
	var diffPtr *catalog.CatalogSnapshotDiff
	var prevProdsPtr *int
	var warnStr string
	if prevCount, prevHashes, hasPrev := h.catSt.FindPreviousCompleteBaseline(tenant.OwnerKey, plan.Origin, plan.Collection, catID); hasPrev && prevHashes != nil {
		d := catalog.ComputeCatalogSnapshotDiff(*prevHashes, hashes)
		diffPtr, prevProdsPtr = &d, &prevCount
		warnStr, _, _ = catalog.EvaluateShrinkGuard(prevCount, len(records))
	}
	nowISO := time.Now().UTC().Format(time.RFC3339)
	summary := catalog.CatalogStatusSummary{
		OK: runStatus == catalog.StatusComplete || len(records) > 0, CatalogID: catID, Status: runStatus, Platform: platform,
		Origin: plan.Origin, Collection: plan.Collection, Country: plan.Country, Currency: runCurrency,
		Fields: plan.Fields, Products: len(records), Variants: variantsTotal,
		Pages: pagesRead, PagesRead: pagesRead, PauseMs: plan.EffectivePauseMs, DurationMs: time.Since(started).Milliseconds(),
		Reason: stopReason, Warning: warnStr, PreviousProducts: prevProdsPtr, Diff: diffPtr, CreatedAt: nowISO, UpdatedAt: nowISO,
	}
	h.catSt.RememberRun(catalog.StoredCatalogRun{UserID: tenant.OwnerKey, Summary: summary, Hashes: &hashes, Records: records, HasRecords: true})
	span.SetAttribute("edgefetch.adapter_id", platform)

	filt := catalog.FilterCatalogRecords(records, catalog.CatalogRecordFilter{
		Platform: platform, Fields: plan.Fields, Limit: intField(payload["limit"], 50, 1, 250),
	})
	out := structToMap(summary)
	if plan.Fields == "lean" {
		out["records"] = filt.LeanRecords
	} else {
		out["records"] = filt.FullRecords
	}
	return out, http.StatusOK
}

// HandleCatalogStatus serves `GET /v1/catalog/:id`.
func (h *RouteHandler) HandleCatalogStatus(w http.ResponseWriter, r *http.Request, catalogID string) {
	p, ok := h.requireScope(w, r, "crawl:read")
	if !ok {
		return
	}
	_, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, "edgefetch.catalog", 1, map[string]any{"edgefetch.op": "status"})
	defer span.End(true, "")
	out, status := h.getCatalogStatusMap(catalogID, p)
	writeJSON(w, status, out)
}

func (h *RouteHandler) getCatalogStatusMap(catalogID string, p AuthPrincipal) (map[string]any, int) {
	if !catalog.IsValidCatalogID(catalogID) {
		return map[string]any{"ok": false, "error": "invalid_catalog_id"}, http.StatusBadRequest
	}
	tenant := catalog.ResolveCatalogTenantBucket(p.EffectiveOwnerID(), p.Kind, p.UserID, p.Role)
	run, ok := h.catSt.GetRun(catalogID, tenant.OwnerKey)
	if !ok {
		return map[string]any{"ok": false, "error": "catalog_not_found"}, http.StatusNotFound
	}
	return structToMap(run.Summary), http.StatusOK
}

// HandleCatalogRecords serves `GET /v1/catalog/:id/records`.
func (h *RouteHandler) HandleCatalogRecords(w http.ResponseWriter, r *http.Request, catalogID string) {
	p, ok := h.requireScope(w, r, "crawl:read")
	if !ok {
		return
	}
	_, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, "edgefetch.catalog", 1, map[string]any{"edgefetch.op": "records"})
	defer span.End(true, "")
	if !catalog.IsValidCatalogID(catalogID) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_catalog_id"})
		return
	}
	tenant := catalog.ResolveCatalogTenantBucket(p.EffectiveOwnerID(), p.Kind, p.UserID, p.Role)
	run, found := h.catSt.GetRun(catalogID, tenant.OwnerKey)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "catalog_not_found"})
		return
	}
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	fields := firstNonEmpty(q.Get("fields"), run.Summary.Fields, "full")
	filt := catalog.FilterCatalogRecords(run.Records, catalog.CatalogRecordFilter{
		Platform: run.Summary.Platform, Offset: offset, Limit: limit, Vendors: q["vendor"], ProductTypes: q["productType"],
		AvailableOnly: q.Get("availableOnly") == "true" || q.Get("availableOnly") == "1", Query: firstNonEmpty(q.Get("query"), q.Get("q")), Fields: fields,
	})
	var recs any = filt.FullRecords
	if fields == "lean" {
		recs = filt.LeanRecords
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "catalogId": catalogID, "platform": run.Summary.Platform, "totalProducts": filt.TotalProducts,
		"matchedProducts": filt.MatchedProducts, "offset": filt.Offset, "limit": filt.Limit, "returned": filt.Returned, "hasMore": filt.HasMore, "records": recs,
	})
}

func (h *RouteHandler) HandleCrawlParamsPreview(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireScope(w, r, "crawl:read"); !ok {
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	out, status := h.previewCrawlParams(payload)
	writeJSON(w, status, out)
}

func (h *RouteHandler) previewCrawlParams(payload map[string]any) (map[string]any, int) {
	pu, err := url.Parse(strings.TrimSpace(strField(payload["url"])))
	if err != nil || pu.Host == "" || h.allowURL(pu) != nil {
		return map[string]any{"ok": false, "error": "invalid_url"}, http.StatusBadRequest
	}
	return map[string]any{"ok": true, "url": pu.String(), "limit": intField(payload["limit"], 10, 1, 100), "maxDepth": intField(payload["maxDepth"], 2, 0, 6), "sameHost": payload["allowExternalLinks"] != true, "prompt": strField(payload["prompt"])}, http.StatusOK
}

func (h *RouteHandler) handleAsyncJobByID(w http.ResponseWriter, r *http.Request, kind, spanName, id string) {
	_, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, spanName, 1, nil)
	activePackSeq := extract.ActiveAdapterPackSeq()
	span.SetAttribute("edgefetch.pack_seq", int64(activePackSeq))
	defer span.End(true, "")
	if r.Method == http.MethodGet {
		p, ok := h.requireScope(w, r, "crawl:read")
		if !ok {
			return
		}
		rec, found := h.getJob(r.Context(), kind, id, p.EffectiveOwnerID())
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": kind + "_not_found"})
			return
		}
		q := r.URL.Query()
		offset, _ := strconv.Atoi(q.Get("offset"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		resp := asyncJobReply(*rec, offset, limit)
		resp["packSeq"] = activePackSeq
		if activePackSeq > 0 {
			steps, _ := resp["trace"].([]crawl.TraceStep)
			resp["trace"] = deduplicateAdapterPackTraceSteps(crawl.AppendAdapterPackTraceStep(steps, activePackSeq))
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	if r.Method == http.MethodDelete {
		p, ok := h.requireScope(w, r, "crawl:fetch")
		if !ok {
			return
		}
		okCancel := h.cancelJob(r.Context(), kind, id, p.EffectiveOwnerID())
		st := http.StatusOK
		if !okCancel {
			st = http.StatusNotFound
		}
		writeJSON(w, st, map[string]any{"ok": okCancel, "id": id, "status": "cancelled"})
		return
	}
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
}
