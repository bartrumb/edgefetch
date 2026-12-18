package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

const (
	ocrViaSuffix      = "+pdf-ocr"
	ocrTimeout        = 300 * time.Second
	maxOCRPDFBytes    = 16 << 20
	maxOCRReplyBytes  = 16 << 20
	defaultOCRPages   = 60
	minPDFTextChars   = 100 // a PDF with less text than this is taken for a scan
	ocrDownloadFailed = "Origin PDF download did not return HTTP 2xx"
)

// ocrText is what the OCR service read in a PDF.
type ocrText struct {
	Markdown, SHA256, Engine string
	Report                   any
	FinalURL, Via            string
	Status                   int
}

// ocrService returns the address and token of the PDF OCR service, if the hub has one.
func (h *RouteHandler) ocrService() (base, token string, ok bool) {
	base = strings.TrimRight(strings.TrimSpace(h.getenv("PDF_OCR_URL")), "/")
	token = strings.TrimSpace(h.getenv("PDF_OCR_TOKEN"))
	return base, token, base != "" && token != ""
}

// readPDFWithOCR downloads a PDF through a node and has the OCR service read it. A non-nil failure is the final answer:
// the site did not give the PDF. Both are nil when there is no service, or it could not read the file.
func (h *RouteHandler) readPDFWithOCR(ctx context.Context, u, mode string, r scrapeRun) (*ocrText, *scrapeAnswer) {
	base, token, ok := h.ocrService()
	if !ok || h.deps.DispatchFetch == nil {
		return nil, nil
	}
	req := crawl.Request{ID: "pdf-ocr-1", URL: u, Kind: classify.KindBinary, Accept: "application/pdf,*/*;q=0.8"}
	if len(r.opts.headers) > 0 {
		req.Headers = r.opts.headers
	}
	reply, via, status, err := h.deps.DispatchFetch(ctx, crawl.FetchCall{
		MaxSeconds: 110,
		Options:    crawl.Options{Concurrency: 1, IncludeBody: true, MaxBytes: maxOCRPDFBytes, MaxTotalBytes: crawl.MaxMaxTotalBytes, TimeoutMs: 95_000, RespectRobots: crawl.Bool(true)},
		Requests:   []crawl.Request{req},
	}, r.req.Target, r.req.Site, r.hdr)
	if err != nil || len(reply.Results) == 0 {
		return nil, &scrapeAnswer{
			body: map[string]any{"ok": false, "error": "scrape_failed"}, via: via,
			status: firstPositiveStatus(status, http.StatusServiceUnavailable), problem: "scrape_failed",
		}
	}
	markChallengeResults(&reply)
	res := reply.Results[0]
	if refused := termsRefusal(u, res, decodeReplyBodyString(res), via); refused != nil {
		return nil, refused
	}
	if res.Outcome != classify.OutcomeOK {
		status := http.StatusUnprocessableEntity
		switch {
		case res.Status == http.StatusTooManyRequests:
			status = http.StatusTooManyRequests
		case res.Outcome == classify.OutcomeTooLarge:
			status = http.StatusRequestEntityTooLarge
		}
		outcome := firstNonEmpty(string(res.Outcome), string(classify.OutcomeError))
		return nil, &scrapeAnswer{
			body: map[string]any{"ok": false, "url": u, "outcome": outcome, "status": res.Status, "problem": firstNonEmpty(scrubResolverIP(res.Problem), ocrDownloadFailed)},
			via:  via, status: status, problem: outcome, outcome: outcome,
		}
	}
	pdf := []byte(decodeReplyBodyString(res))
	if len(pdf) == 0 || !extract.IsPDFBytes(pdf) {
		return nil, nil
	}
	text := h.callOCRService(ctx, base, token, mode, pdf, firstPositive(r.opts.maxPages, defaultOCRPages))
	if text == nil {
		return nil, nil
	}
	if r.req.RedactPII {
		text.Markdown = extract.RedactPIIMarkdownSafe(text.Markdown)
	}
	text.FinalURL, text.Via, text.Status = firstNonEmpty(res.FinalURL, u), via+ocrViaSuffix, firstPositiveStatus(res.Status, http.StatusOK)
	return text, nil
}

func (h *RouteHandler) callOCRService(ctx context.Context, base, token, mode string, pdf []byte, maxPages int) *ocrText {
	query := url.Values{"ocr": {mode}, "maxOcrPages": {strconv.Itoa(min(500, maxPages))}, "maxSeconds": {strconv.Itoa(int(ocrTimeout / time.Second))}}
	endpoint := base + "/ocr?" + query.Encode()
	sCtx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.pdf_ocr", 3, map[string]any{"url.full": otel.SanitizeURL(base + "/ocr")})
	sCtx, cancel := context.WithTimeout(sCtx, ocrTimeout)
	defer cancel()
	fail := func(problem string) *ocrText {
		span.End(false, problem)
		return nil
	}
	req, err := http.NewRequestWithContext(sCtx, http.MethodPost, endpoint, bytes.NewReader(pdf))
	if err != nil {
		return fail("bad_ocr_url")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/pdf")
	req.Header.Set("X-Pdf-Bytes", strconv.Itoa(len(pdf)))
	client := *h.opCli
	client.Timeout = ocrTimeout
	resp, err := client.Do(req)
	if err != nil {
		return fail("ocr_unreachable")
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxOCRReplyBytes))
	if err != nil || resp.StatusCode != http.StatusOK {
		return fail(fmt.Sprintf("status_%d", resp.StatusCode))
	}
	var reply struct {
		Markdown string          `json:"markdown"`
		SHA256   string          `json:"sha256"`
		OCR      json.RawMessage `json:"ocr"`
	}
	if json.Unmarshal(raw, &reply) != nil {
		return fail("bad_ocr_reply")
	}
	out := &ocrText{Markdown: reply.Markdown, SHA256: reply.SHA256, Engine: "pymupdf"}
	var report map[string]any
	if json.Unmarshal(reply.OCR, &report) == nil && report != nil {
		out.Report = report
		if pages, _ := floatField(report["pagesOcred"]); pages > 0 {
			out.Engine = "pymupdf-tesseract-ocr"
		}
	}
	span.End(true, "")
	return out
}

// ocrAnswer is the scrape answer for a PDF the OCR service read.
func (h *RouteHandler) ocrAnswer(ctx context.Context, text *ocrText, r scrapeRun) *scrapeAnswer {
	md, _, _, _, _ := extract.FinalizeScrapedMarkdown(text.Markdown, text.FinalURL, extract.FullExtractOptions{IsPDF: true, IncludeImages: r.opts.includeImages})
	out := map[string]any{
		"ok": true, "cached": false, "pipelineVersion": scrapePipelineVersion, "url": r.u, "finalUrl": text.FinalURL,
		"status": text.Status, "via": text.Via, "markdown": md, "text": md, "pdfEngine": text.Engine,
		"metadata": map[string]any{"contentType": "application/pdf"},
	}
	if text.SHA256 != "" {
		out["contentSha256"] = text.SHA256
	}
	if text.Report != nil {
		out["ocr"] = text.Report
	}
	req := r.req
	req.Query = ""
	return finishedAnswer(h.finishScrape(ctx, out, answerSource{noCache: true}, req, r.opts, r.u, r.ownerID, ""), text.Via, "")
}

// isScannedPDF reports whether a PDF has so little text that its pages are probably pictures.
func isScannedPDF(md string) bool { return visibleChars(md) < minPDFTextChars }

func visibleChars(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}
