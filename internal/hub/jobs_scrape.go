package hub

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

// scrapeJobsPage reads one page for a jobs call, like /v1/scrape. A job board is never cut: the search needs all of it.
func (h *RouteHandler) scrapeJobsPage(ctx context.Context, page jobs.PageRequest, visibility string, hdr http.Header, ownerID string) (int, map[string]any, error) {
	raw, err := json.Marshal(page)
	if err != nil {
		return 0, nil, err
	}
	req := ScrapeRequest{Visibility: visibility, forJobs: true, skipRouteSpan: true}
	if err := json.Unmarshal(raw, &req); err != nil {
		return 0, nil, err
	}
	if jobs.ResolveATSPreFetchSpec(page.URL) != nil {
		req.MaxChars = 0
	}
	body, _, status := h.ExecuteScrape(ctx, req, hdr, ownerID)
	return status, body, nil
}
