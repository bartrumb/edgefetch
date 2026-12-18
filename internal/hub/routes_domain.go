package hub

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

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
