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
	out["llms"] = found
	if asked {
		out["llmsTxt"] = found
	}
	capLlmsLinksForMaxChars(out, r.req.MaxChars)
}

// capLlmsLinksForMaxChars trims llms/llmsTxt relatedLinks to 5 entries when maxChars is tight (<= 2000).
func capLlmsLinksForMaxChars(out map[string]any, maxChars int) {
	if out == nil || maxChars <= 0 || maxChars > 2000 {
		return
	}
	const tightLinksCap = 5
	capOne := func(found any) any {
		switch v := found.(type) {
		case *extract.LlmsDiscovery:
			if v != nil && len(v.RelatedLinks) > tightLinksCap {
				cp := *v
				cp.RelatedLinks = append([]extract.LlmsLink(nil), v.RelatedLinks[:tightLinksCap]...)
				return &cp
			}
		case map[string]any:
			switch links := v["relatedLinks"].(type) {
			case []extract.LlmsLink:
				if len(links) > tightLinksCap {
					cp := cloneMap(v)
					cp["relatedLinks"] = append([]extract.LlmsLink(nil), links[:tightLinksCap]...)
					return cp
				}
			case []any:
				if len(links) > tightLinksCap {
					cp := cloneMap(v)
					cp["relatedLinks"] = append([]any(nil), links[:tightLinksCap]...)
					return cp
				}
			}
		}
		return found
	}
	for _, k := range []string{"llms", "llmsTxt"} {
		if v, ok := out[k]; ok && v != nil {
			out[k] = capOne(v)
		}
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
