package hub

import (
	"context"
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const maxLlmsLinks = 25

// addLlmsTxt adds what the site's /llms.txt says. The node that fetched the page has usually read it already. When it
// did not and the caller asked for the file, the hub fetches it, with robots.txt respected.
func (h *RouteHandler) addLlmsTxt(ctx context.Context, out map[string]any, res crawl.Result, r scrapeRun) {
	asked := r.opts.wants("llmsTxt")
	if r.req.DiscoverLlmsTxt != nil && !*r.req.DiscoverLlmsTxt && !asked {
		return
	}
	var found any
	switch {
	case res.Llms != nil && (res.Llms.Found || asked):
		found = res.Llms
	case res.Llms == nil && asked:
		if doc := h.fetchLlmsTxt(ctx, r); doc != nil {
			found = doc
		}
	}
	if found == nil {
		return
	}
	if r.req.MaxChars > 0 && r.req.MaxChars <= 2000 {
		const tightLinksCap = 5
		switch v := found.(type) {
		case *extract.LlmsDiscovery:
			if len(v.RelatedLinks) > tightLinksCap {
				cp := *v
				cp.RelatedLinks = append([]extract.LlmsLink(nil), v.RelatedLinks[:tightLinksCap]...)
				found = &cp
			}
		case map[string]any:
			if links, ok := v["relatedLinks"].([]extract.LlmsLink); ok && len(links) > tightLinksCap {
				cp := cloneMap(v)
				cp["relatedLinks"] = links[:tightLinksCap]
				found = cp
			}
		}
	}
	out["llms"] = found
	if asked {
		out["llmsTxt"] = found
	}
}

func (h *RouteHandler) fetchLlmsTxt(ctx context.Context, r scrapeRun) map[string]any {
	page, err := url.Parse(r.u)
	if err != nil || page.Scheme != "https" {
		return nil
	}
	file := page.Scheme + "://" + page.Host + "/llms.txt"
	res, _, ok := h.fetchForScrape(ctx, r, crawl.FetchCall{
		MaxSeconds: 20, Options: crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(true)},
		Requests: []crawl.Request{{ID: "llms-1", URL: file, Kind: classify.KindText, Accept: "text/plain"}},
	})
	if !ok {
		return nil
	}
	if final, err := url.Parse(firstNonEmpty(res.FinalURL, file)); err != nil || final.Scheme != page.Scheme || !strings.EqualFold(final.Host, page.Host) {
		return nil
	}
	doc, ok := extract.ParseLlmsTxt(decodeReplyBodyString(res), file)
	if !ok {
		return nil
	}
	out := map[string]any{"found": true, "llmsTxtUrl": file, "relatedLinks": doc.Links[:min(len(doc.Links), maxLlmsLinks)]}
	for name, text := range map[string]string{"siteTitle": doc.Title, "summary": doc.Summary, "fullTxtUrl": doc.FullTxtURL} {
		if text != "" {
			out[name] = text
		}
	}
	return out
}
