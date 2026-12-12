package extract

import (
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// Adapter diagnostics report the cases where an adapter claimed a URL but did not deliver: they are the signals needed
// to judge a route after its extraction changed. They are off unless an observer is set, and the observer is set by a
// startup switch (`--adapter-diagnostics`, `EDGEFETCH_ADAPTER_DIAGNOSTICS`), never by a rebuild.

// Outcomes of an AdapterDiagnostic.
const (
	// AdapterOutcomeTwinRejected: the API twin was fetched, but the adapter refused or could not read its body.
	AdapterOutcomeTwinRejected = "twin_rejected"
	// AdapterOutcomeGuardRejected: an HTML route matched the URL and refused the page; another adapter then took it.
	AdapterOutcomeGuardRejected = "guard_rejected"
	// AdapterOutcomeGenericFallback: HTML routes matched the URL, all refused the page, so it gets generic extraction.
	AdapterOutcomeGenericFallback = "generic_fallback"
	// AdapterOutcomeEmptyRecords: the adapter accepted the document but returned none of the records it declares.
	AdapterOutcomeEmptyRecords = "empty_records"
)

// AdapterDiagnostic is one adapter outcome worth looking at. It carries the host only, never a path, query or body.
type AdapterDiagnostic struct {
	AdapterID string `json:"adapterId"`
	RouteID   string `json:"routeId,omitempty"`
	Stage     string `json:"stage"` // "twin" or "html"
	Outcome   string `json:"outcome"`
	Host      string `json:"host,omitempty"`
}

var adapterDiagnosticsObserver atomic.Pointer[func(AdapterDiagnostic)]

// SetAdapterDiagnosticsObserver turns adapter diagnostics on, or off with nil. The observer can be called from several
// goroutines at once.
func SetAdapterDiagnosticsObserver(fn func(AdapterDiagnostic)) {
	if fn == nil {
		adapterDiagnosticsObserver.Store(nil)
		return
	}
	adapterDiagnosticsObserver.Store(&fn)
}

// specDeclaresRecords reports whether every branch of s declares record fields. A spec that returns records for a list
// page but none for a single article does not count, since an article without records is normal there.
func specDeclaresRecords(s *dsl.Spec) bool {
	if s == nil {
		return false
	}
	for i := range s.Variants {
		if !specDeclaresRecords(&s.Variants[i].Spec) {
			return false
		}
	}
	if len(s.Variants) > 0 || len(s.Emit.RecordFields) > 0 {
		return true
	}
	for i := range s.Emit.Sections {
		if len(s.Emit.Sections[i].RecordFields) > 0 {
			return true
		}
	}
	return false
}

func observeTwinOutcome(m *DeclarativeTwinMatch, doc *DeclarativeFormattedDoc, ok bool) {
	fn := adapterDiagnosticsObserver.Load()
	if fn == nil || m == nil {
		return
	}
	d := AdapterDiagnostic{AdapterID: firstNonEmptyDiag(m.AdapterID, m.ID), RouteID: m.ID, Stage: "twin", Host: diagnosticHost(firstNonEmptyDiag(m.origURL, m.FetchURL))}
	switch {
	case !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "":
		d.Outcome = AdapterOutcomeTwinRejected
	case len(doc.Records) == 0 && (isZeroCount(doc.Returned) || m.route.DSLV2 != nil && specDeclaresRecords(m.route.DSLV2.Spec())):
		d.Outcome = AdapterOutcomeEmptyRecords
	default:
		return
	}
	(*fn)(d)
}

// htmlOutcomeRecorder collects the HTML routes that matched a URL and refused its page. Its methods do nothing on a nil
// receiver, which is what newHTMLOutcomeRecorder returns while diagnostics are off.
type htmlOutcomeRecorder struct {
	fn       func(AdapterDiagnostic)
	ctx      *htmlExtractContextDeclHTML
	rawParts []string
	refused  []AdapterDiagnostic
}

func newHTMLOutcomeRecorder(ctx *htmlExtractContextDeclHTML, rawParts []string) *htmlOutcomeRecorder {
	fn := adapterDiagnosticsObserver.Load()
	if fn == nil {
		return nil
	}
	return &htmlOutcomeRecorder{fn: *fn, ctx: ctx, rawParts: rawParts}
}

func (r *htmlOutcomeRecorder) diagnostic(m *DeclarativeAdapterManifest, hr DeclarativeHTMLRouteSpec) AdapterDiagnostic {
	return AdapterDiagnostic{AdapterID: m.ID, RouteID: hr.ID, Stage: "html", Host: r.ctx.host}
}

// refuse notes a route that returned nothing. A route whose URL pattern does not match never claimed the page. One entry
// per adapter is enough: its routes are alternatives for the same page.
func (r *htmlOutcomeRecorder) refuse(m *DeclarativeAdapterManifest, hr DeclarativeHTMLRouteSpec) {
	if r == nil || len(r.refused) > 0 && r.refused[len(r.refused)-1].AdapterID == m.ID {
		return
	}
	if _, matched := matchDeclarativeRoute(hr.Match, r.ctx.u, r.ctx.host, r.rawParts); matched {
		r.refused = append(r.refused, r.diagnostic(m, hr))
	}
}

// accept reports the adapters that refused the page before this one took it.
func (r *htmlOutcomeRecorder) accept(m *DeclarativeAdapterManifest, hr DeclarativeHTMLRouteSpec, out *DeclarativePostFetchResult) {
	if r == nil {
		return
	}
	for _, d := range r.refused {
		if d.AdapterID != m.ID {
			d.Outcome = AdapterOutcomeGuardRejected
			r.fn(d)
		}
	}
	if len(out.Records) == 0 && (isZeroCount(out.Returned) || hr.DSLV2 != nil && specDeclaresRecords(hr.DSLV2.Spec())) {
		d := r.diagnostic(m, hr)
		d.Outcome = AdapterOutcomeEmptyRecords
		r.fn(d)
	}
}

// fallback reports that no adapter took the page.
func (r *htmlOutcomeRecorder) fallback() {
	if r == nil {
		return
	}
	for _, d := range r.refused {
		d.Outcome = AdapterOutcomeGenericFallback
		r.fn(d)
	}
}

func isZeroCount(n *int) bool { return n != nil && *n == 0 }

func firstNonEmptyDiag(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func diagnosticHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}
