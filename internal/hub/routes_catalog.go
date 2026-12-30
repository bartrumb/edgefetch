package hub

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/catalog"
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
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.catalog", 1, map[string]any{"url.full": rawURL})
	defer func() { span.End(status < 400, "") }()

	private := callerinput.IsPrivate(payload, p.EffectiveOwnerID())
	if callerinput.HasCookies(payload) {
		out = callerinput.CookiesRefused(true)
		if !private {
			delete(out, "visibility")
		}
		return out, http.StatusBadRequest
	}
	call := catalog.ReadCall(payload)
	if call.CatalogID != "" {
		if call.WantsRecords {
			return h.catalogRecords(call.CatalogID, call.Filter, p)
		}
		return h.catalogStatus(call.CatalogID, p)
	}
	plan, invalid := catalog.InitCatalogPullPlan(call.Start)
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
	release, free := h.catSt.acquire(tenant)
	if !free {
		return map[string]any{
			"ok": false, "error": "catalog_busy",
			"message": "Too many concurrent catalog pulls are active. Wait for an active run to finish or poll its catalogId.",
		}, http.StatusTooManyRequests
	}

	run := newCatalogRun(h, plan, call.Start.PauseMs, tenant.OwnerKey, private)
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
	status = http.StatusOK
	if run.handOver == nil {
		status = catalog.SyncHTTPStatus(run.sum.OK, run.sum.PagesRead, run.sum.Reason)
	}
	body := structToMap(run.sum)
	if run.handOver == nil && run.sum.OK && len(run.records) > 0 {
		const inlineLimit = 25
		page := (catalog.CatalogRecordFilter{Limit: inlineLimit, Fields: run.sum.Fields}).PageOf(run.records, run.sum, nil)
		body["records"] = page.Records
		body["returned"] = page.Returned
		body["hasMore"] = page.HasMore
		if page.HasMore {
			nextArgs := map[string]any{"catalogId": run.sum.CatalogID, "offset": page.Returned, "limit": inlineLimit}
			if run.sum.Fields != "" {
				nextArgs["fields"] = run.sum.Fields
			}
			body["nextCall"] = map[string]any{"tool": "catalog", "arguments": nextArgs}
		}
	}
	return body, status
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
	parseOptFloat := func(raw string) *float64 {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil
		}
		if f, err := strconv.ParseFloat(raw, 64); err == nil {
			return &f
		}
		return nil
	}
	splitCSVQuery := func(vals []string) []string {
		var out []string
		for _, v := range vals {
			for _, part := range strings.Split(v, ",") {
				if s := strings.TrimSpace(part); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	}
	availOnly := q.Get("availableOnly") == "true" || q.Get("availableOnly") == "1" ||
		q.Get("inStockOnly") == "true" || q.Get("inStockOnly") == "1"
	out, status := h.catalogRecords(catalogID, catalog.CatalogRecordFilter{
		Offset: offset, Cursor: q.Get("cursor"), Limit: limit,
		Vendors: q["vendor"], ProductTypes: q["productType"], Tags: q["tag"],
		AvailableOnly: availOnly, MinPrice: parseOptFloat(q.Get("minPrice")), MaxPrice: parseOptFloat(q.Get("maxPrice")),
		Fields: q.Get("fields"), Query: firstNonEmpty(q.Get("query"), q.Get("q")), QueryFields: splitCSVQuery(q["queryFields"]),
	}, p)
	writeJSON(w, status, out)
}

// storedCatalog finds one of the caller's runs. Without a run it returns the error to answer with.
func (h *RouteHandler) storedCatalog(catalogID string, p AuthPrincipal) (*storedCatalogRun, map[string]any, int) {
	if !catalog.IsValidCatalogID(catalogID) {
		return nil, map[string]any{"ok": false, "error": "invalid_catalog_id", "message": "Malformed `catalogId`."}, http.StatusBadRequest
	}
	run, ok := h.catSt.find(catalogID, catalogTenant(p).OwnerKey)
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
	out = structToMap(filter.PageOf(run.Records, run.Summary, nil))
	out["ok"], out["catalogId"], out["status"], out["platform"], out["origin"] = true, catalogID, run.Summary.Status, run.Summary.Platform, run.Summary.Origin
	if run.Summary.Visibility != "" {
		out["visibility"] = run.Summary.Visibility
	}
	return out, status
}
