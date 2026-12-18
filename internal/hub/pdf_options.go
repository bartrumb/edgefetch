package hub

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const (
	ocrAuto   = "auto"
	ocrAlways = "always"
	ocrOff    = "off"

	// A node's answer has a size limit of its own (agent.MaxRelayResponseBytes), which also has to hold the other fields.
	maxRelayedRawBase64 = 15 << 20

	rawBase64TooLarge     = "rawBase64 was requested but the body was too large to return inline (batch body budget); "
	skippedPDFNotReturned = rawBase64TooLarge + "no stored artifact is available for this request."
	rawBase64NotReturned  = rawBase64TooLarge + "fetch the stored artifact instead."
)

var reArxivPDFPath = regexp.MustCompile(`^/pdf/[A-Za-z0-9._/-]+$`)

// pdfOptions say how a PDF is read.
type pdfOptions struct {
	skip           bool // return the bytes and no text
	pages, markers bool
	maxPages       int
	ocr            string
}

// readPDFOptions reads `parsers` and `ocr`. A list of parsers without one for PDFs turns PDF reading off. The options of
// the PDF parser win over `ocr`.
func readPDFOptions(parsers, ocr any) pdfOptions {
	o := pdfOptions{ocr: ocrAuto}
	if ocr == ocrAlways || ocr == ocrOff {
		o.ocr = strField(ocr)
	}
	list, ok := parsers.([]any)
	if !ok {
		return o
	}
	o.skip = true
	for _, p := range list {
		spec, _ := p.(map[string]any)
		switch {
		case p == "pdf", p == "image":
			o.skip = false
		case spec["type"] == "pdf":
			o.skip = false
			switch spec["mode"] {
			case "fast":
				o.ocr = ocrOff
			case "ocr":
				o.ocr = ocrAlways
			case "auto":
				o.ocr = ocrAuto
			}
			if n := jsonNumber(spec["maxPages"], 1, 500); n > 0 {
				o.maxPages = n
			}
			o.pages = o.pages || spec["pages"] == true
			o.markers = o.markers || spec["pageMarkers"] == true
		}
	}
	return o
}

// isPDFReply reports whether a reply is a PDF, or was made from one.
func isPDFReply(res crawl.Result, finalURL string) bool {
	return res.PDFEngine != "" || strings.Contains(strings.ToLower(res.ContentType), "application/pdf") || looksLikePDFURL(finalURL)
}

func looksLikePDFURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(strings.ToLower(u.Path), ".pdf") ||
		((host == "arxiv.org" || host == "export.arxiv.org") && reArxivPDFPath.MatchString(u.Path))
}

// replyRawBase64 returns the body of a reply in base64, or "" when it was too large to send.
func replyRawBase64(res crawl.Result, relayed bool) string {
	raw := res.BodyBase64
	if raw == "" && res.Body != "" {
		if raw = res.Body; res.BodyEncoding != "base64" {
			raw = base64.StdEncoding.EncodeToString([]byte(res.Body))
		}
	}
	if relayed && len(raw) > maxRelayedRawBase64 {
		return ""
	}
	return raw
}

// skippedPDFAnswer is the answer for a PDF that the caller asked not to read.
func skippedPDFAnswer(u, finalURL, via string, res crawl.Result, relayed bool) map[string]any {
	out := map[string]any{
		"ok": true, "cached": false, "pipelineVersion": scrapePipelineVersion, "url": u, "finalUrl": finalURL,
		"status": firstPositiveStatus(res.Status, http.StatusOK), "via": via, "metadata": map[string]any{"contentType": "application/pdf"},
	}
	if raw := replyRawBase64(res, relayed); raw != "" {
		out["rawBase64"] = raw
	} else {
		addScrapeWarnings(out, skippedPDFNotReturned)
	}
	return out
}

// addPDFPages adds the text of each page of a PDF, and the page markers in the Markdown.
func addPDFPages(out map[string]any, text, finalURL string, opts scrapeOptions) {
	if !opts.pdf.pages && !opts.pdf.markers {
		return
	}
	pages, marked := extract.SplitPDFPagesAndMarkers(firstNonEmpty(text, strField(out["markdown"])), 0)
	if opts.pdf.pages {
		out["pages"] = pages
	}
	if opts.pdf.markers && marked != "" {
		out["markdown"], _, _, _, _ = extract.FinalizeScrapedMarkdown(marked, finalURL, extract.FullExtractOptions{
			IsPDF: true, IncludeImages: opts.includeImages, AllowPdfPageMarkers: true,
		})
	}
}
