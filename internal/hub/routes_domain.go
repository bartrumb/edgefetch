package hub

import (
	"net/http"
	"strconv"

	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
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
	out, refusal := crawljob.Preview(payload, h.callerAddress)
	if refusal != nil {
		return refusal.Body(), refusal.Status
	}
	return out, http.StatusOK
}

func (h *RouteHandler) handleAsyncJobByID(w http.ResponseWriter, r *http.Request, kind, spanName, id string) {
	_, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, spanName, 1, nil)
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
		writeJSON(w, http.StatusOK, asyncJobReply(*rec, offset, limit))
		return
	}
	if r.Method == http.MethodDelete {
		p, ok := h.requireScope(w, r, "crawl:fetch")
		if !ok {
			return
		}
		okCancel := h.cancelJob(r.Context(), kind, id, p.EffectiveOwnerID())
		if !okCancel {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": kind + "_not_found"})
			return
		}
		status := jobCancelled
		if rec, found := h.getJob(r.Context(), kind, id, p.EffectiveOwnerID()); found && rec.Status != "" {
			status = rec.Status
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "status": status})
		return
	}
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
}
