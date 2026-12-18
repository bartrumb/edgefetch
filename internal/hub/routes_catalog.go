package hub

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/fetchtool"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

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
	if status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "2")
	}
	writeJSON(w, status, out)
}

// ExecuteCatalog reads the whole catalog of a Shopify or WooCommerce shop and compares it with the caller's last run.
// With `sync: false` it answers at once and the run goes on. With a `catalogId` and no `url` it answers from a run that
// was made before: its products when the call filters or pages, else its summary.
func (h *RouteHandler) ExecuteCatalog(ctx context.Context, payload map[string]any, hdr http.Header, p AuthPrincipal) (out map[string]any, status int) {
	rawURL := strings.TrimSpace(strField(payload["url"]))
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.catalog", 1, map[string]any{"url.full": otel.SanitizeURL(rawURL)})
	defer func() { span.End(status < 400, "") }()

	private := isPrivateResult(p.EffectiveOwnerID(), strField(payload["visibility"]), payload["headers"])
	if fetchtool.HasCookies(payload) {
		out = fetchtool.CookiesRefused(true)
		if !private {
			delete(out, "visibility")
		}
		return out, http.StatusBadRequest
	}
	if id := strings.TrimSpace(firstNonEmpty(strField(payload["catalogId"]), strField(payload["catalogJobId"]))); id != "" && rawURL == "" {
		if filter, asked := catalogFilterOf(payload); asked {
			return h.catalogRecords(id, filter, p)
		}
		return h.catalogStatus(id, p)
	}

	req := catalog.CatalogInitRequest{
		URL: rawURL, Platform: strField(payload["platform"]), Collection: strField(payload["collection"]),
		Country: strField(payload["country"]), Fields: strField(payload["fields"]),
	}
	if scope, ok := payload["scope"].(map[string]any); ok {
		req.ScopeCollection = strField(scope["collection"])
	}
	if n, ok := floatField(payload["maxPages"]); ok {
		req.MaxPages = ptr(int(n))
	}
	if n, ok := floatField(payload["pauseMs"]); ok {
		req.PauseMs = ptr(int(n))
	}
	plan, invalid := catalog.InitCatalogPullPlan(req)
	if invalid != nil {
		return map[string]any{"ok": false, "error": invalid.ErrorCode, "message": invalid.Message}, http.StatusBadRequest
	}
	if u, err := url.Parse(plan.Origin); err != nil || h.allowURL(u) != nil {
		return map[string]any{"ok": false, "error": "invalid_url"}, http.StatusBadRequest
	}
	if h.deps.DispatchFetch == nil {
		return map[string]any{"ok": false, "error": "hub_unavailable"}, http.StatusServiceUnavailable
	}
	tenant := catalogTenant(p)
	release, free := h.catSt.AcquireConcurrencySlot(tenant)
	if !free {
		return map[string]any{
			"ok": false, "error": "catalog_busy",
			"message": "Too many concurrent catalog pulls are active. Wait for an active run to finish or poll its catalogId.",
		}, http.StatusTooManyRequests
	}

	run := newCatalogRun(h, plan, req.PauseMs, tenant.OwnerKey, private)
	run.target, run.site, run.hdr = strField(payload["target"]), strField(payload["site"]), hdr
	if c, _ := relayCallerOf(ctx); c.KeepCatalog != nil {
		run.handOver, run.maxBytes = c.KeepCatalog, maxRelayedCatalogBytes
	}
	if run.handOver == nil && payload["sync"] == false {
		run.remember()
		started := structToMap(run.sum)
		go func() {
			defer release()
			run.pull(context.WithoutCancel(ctx))
		}()
		return started, http.StatusAccepted
	}
	defer release()
	run.pull(ctx)
	span.SetAttribute("edgefetch.adapter_id", run.sum.Platform)
	span.SetAttribute("edgefetch.catalog.status", string(run.sum.Status))
	span.SetAttribute("edgefetch.catalog.pages_read", run.sum.PagesRead)
	span.SetAttribute("edgefetch.catalog.products", run.sum.Products)
	return structToMap(run.sum), http.StatusOK
}

func ptr[T any](v T) *T { return &v }

func catalogTenant(p AuthPrincipal) catalog.CatalogTenantInfo {
	return catalog.ResolveCatalogTenantBucket(p.EffectiveOwnerID(), p.Kind, p.UserID, p.Role)
}

// HandleCatalogStatus serves `GET /v1/catalog/:id`.
func (h *RouteHandler) HandleCatalogStatus(w http.ResponseWriter, r *http.Request, catalogID string) {
	p, ok := h.requireScope(w, r, "crawl:read")
	if !ok {
		return
	}
	_, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, "edgefetch.catalog", 1, map[string]any{"edgefetch.op": "status"})
	defer span.End(true, "")
	out, status := h.catalogStatus(catalogID, p)
	writeJSON(w, status, out)
}

// HandleCatalogRecords serves `GET /v1/catalog/:id/records`.
func (h *RouteHandler) HandleCatalogRecords(w http.ResponseWriter, r *http.Request, catalogID string) {
	p, ok := h.requireScope(w, r, "crawl:read")
	if !ok {
		return
	}
	_, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, "edgefetch.catalog", 1, map[string]any{"edgefetch.op": "records"})
	defer span.End(true, "")
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	out, status := h.catalogRecords(catalogID, catalog.CatalogRecordFilter{
		Offset: offset, Limit: limit, Vendors: q["vendor"], ProductTypes: q["productType"], Fields: q.Get("fields"),
		AvailableOnly: q.Get("availableOnly") == "true" || q.Get("availableOnly") == "1", Query: firstNonEmpty(q.Get("query"), q.Get("q")),
	}, p)
	writeJSON(w, status, out)
}

// storedCatalog finds one of the caller's runs. Without a run it returns the error to answer with.
func (h *RouteHandler) storedCatalog(catalogID string, p AuthPrincipal) (*catalog.StoredCatalogRun, map[string]any, int) {
	if !catalog.IsValidCatalogID(catalogID) {
		return nil, map[string]any{"ok": false, "error": "invalid_catalog_id", "message": "Malformed `catalogId`."}, http.StatusBadRequest
	}
	run, ok := h.catSt.GetRun(catalogID, catalogTenant(p).OwnerKey)
	if !ok {
		return nil, map[string]any{
			"ok": false, "error": "catalog_not_found", "message": fmt.Sprintf("No catalog run found with id %q.", catalogID),
		}, http.StatusNotFound
	}
	return run, nil, http.StatusOK
}

func (h *RouteHandler) catalogStatus(catalogID string, p AuthPrincipal) (map[string]any, int) {
	run, out, status := h.storedCatalog(catalogID, p)
	if run != nil {
		out = structToMap(run.Summary)
	}
	return out, status
}

func (h *RouteHandler) catalogRecords(catalogID string, filter catalog.CatalogRecordFilter, p AuthPrincipal) (map[string]any, int) {
	run, out, status := h.storedCatalog(catalogID, p)
	if run == nil {
		return out, status
	}
	filter.Platform = run.Summary.Platform
	filter.Fields = firstNonEmpty(filter.Fields, run.Summary.Fields, "full")
	found := catalog.FilterCatalogRecords(run.Records, filter)
	var records any = found.FullRecords
	if filter.Fields == "lean" {
		lean := found.LeanRecords
		if lean == nil { // the filter leaves products without a currency as they are
			lean = make([]catalog.LeanCatalogRecord, 0, len(found.FullRecords))
			for _, rec := range found.FullRecords {
				lean = append(lean, catalog.ProjectLeanCatalogRecord(rec))
			}
		}
		records = lean
	}
	out = map[string]any{
		"ok": true, "catalogId": catalogID, "status": run.Summary.Status, "platform": run.Summary.Platform, "origin": run.Summary.Origin,
		"totalProducts": found.TotalProducts, "matchedProducts": found.MatchedProducts,
		"offset": found.Offset, "limit": found.Limit, "returned": found.Returned, "hasMore": found.HasMore, "records": records,
	}
	if run.Summary.Visibility != "" {
		out["visibility"] = run.Summary.Visibility
	}
	return out, status
}

// catalogFilterOf reads the product filter of a call, and reports whether the call names any.
func catalogFilterOf(payload map[string]any) (catalog.CatalogRecordFilter, bool) {
	asked := false
	for _, name := range []string{
		"offset", "cursor", "limit", "vendor", "productType", "tag", "availableOnly", "inStockOnly", "minPrice", "maxPrice", "query",
	} {
		asked = asked || payload[name] != nil
	}
	list := func(v any) []string {
		if s := strField(v); s != "" {
			return []string{s}
		}
		return stringSliceField(v)
	}
	price := func(v any) *float64 {
		if f, ok := floatField(v); ok {
			return &f
		}
		return nil
	}
	f := catalog.CatalogRecordFilter{
		Offset: intField(payload["offset"], 0, 0, 1<<30), Cursor: strField(payload["cursor"]), Limit: intField(payload["limit"], 50, 1, 250),
		Vendors: list(payload["vendor"]), ProductTypes: list(payload["productType"]), Tags: list(payload["tag"]),
		AvailableOnly: boolField(payload["availableOnly"]), InStockOnly: boolField(payload["inStockOnly"]),
		MinPrice: price(payload["minPrice"]), MaxPrice: price(payload["maxPrice"]), Query: strField(payload["query"]),
	}
	if fields := strField(payload["fields"]); fields == "lean" || fields == "full" {
		f.Fields, asked = fields, true
	}
	return f, asked
}
