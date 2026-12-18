package hub

import (
	"context"
	"fmt"
	"net/http"
)

// executeScrape preserves direct internal test compatibility (`hub_coverage_test.go`) by delegating to `RouteHandler.ExecuteScrape`.
func (s *Server) executeScrape(ctx context.Context, p ScrapeRequest, hdr http.Header) (map[string]any, string, int) {
	if _, ok := s.routes.deps.OtelExporter, true; ok && s.routes != nil {
		out, via, st := s.routes.ExecuteScrape(ctx, p, hdr, "owner")
		if errStr := fmt.Sprint(out["error"]); errStr == "empty_reply" && st != http.StatusBadGateway {
			st = http.StatusBadGateway
		}
		return out, via, st
	}
	return map[string]any{"ok": false, "error": "hub_unavailable"}, "hub", http.StatusServiceUnavailable
}

func (c *expiringCache[T]) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m = map[string]expiringEntry[T]{}
}
