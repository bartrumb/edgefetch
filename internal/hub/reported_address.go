package hub

import (
	"context"
	"net/http"
	"net/url"
	"slices"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// dropUnsafeAddresses removes the addresses in a node's reply that a caller could not have asked for, such as one inside
// the node's network. A browser reports where a page went, and a page decides that for itself.
func dropUnsafeAddresses(rep *crawl.FetchReply, allow func(*url.URL) error) {
	unsafe := func(raw string) bool {
		if raw == "" {
			return false
		}
		u, err := url.Parse(raw)
		return err != nil || allow(u) != nil
	}
	for i := range rep.Results {
		res := &rep.Results[i]
		if res.Outcome == classify.OutcomeOK && unsafe(res.FinalURL) {
			res.FinalURL = res.URL
		}
		if slices.ContainsFunc(res.ActionResults, func(a browser.ActionResult) bool { return unsafe(a.FinalURL) }) {
			res.ActionResults = slices.Clone(res.ActionResults)
			for j := range res.ActionResults {
				if unsafe(res.ActionResults[j].FinalURL) {
					res.ActionResults[j].FinalURL = ""
				}
			}
		}
	}
}

// withSafeAddresses applies dropUnsafeAddresses to every reply that a route gets.
func (h *RouteHandler) withSafeAddresses(next func(context.Context, crawl.FetchCall, string, string, http.Header) (crawl.FetchReply, string, int, error)) func(context.Context, crawl.FetchCall, string, string, http.Header) (crawl.FetchReply, string, int, error) {
	if next == nil {
		return nil
	}
	return func(ctx context.Context, call crawl.FetchCall, target, site string, hdr http.Header) (crawl.FetchReply, string, int, error) {
		reply, via, status, err := next(ctx, call, target, site, hdr)
		dropUnsafeAddresses(&reply, h.allowURL)
		return reply, via, status, err
	}
}
