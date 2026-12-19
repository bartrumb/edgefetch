package hub

import (
	"context"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/pagechange"
)

type pageKeeperKey struct{}

// withComparison answers the formats "changes" and "changeTracking": it catches the whole page while it is read, and
// returns the function that puts the comparison in the answer. A page read with the caller's own headers may differ for
// each caller, so it is neither compared nor kept.
func (h *RouteHandler) withComparison(ctx context.Context, r scrapeRun, tracking pagechange.Tracking, private bool) (context.Context, func(*scrapeAnswer)) {
	var page *ReadPage
	compare := func(ans *scrapeAnswer) {
		if page == nil || ans.body == nil || ans.body["ok"] != true {
			return
		}
		var previous *string
		if h.deps.SwapLastVersion != nil && !r.req.Ephemeral && len(callerinput.Headers(r.req.Headers)) == 0 {
			previous = h.deps.SwapLastVersion(r.ownerID, private, page.URL, page.Markdown)
		}
		tracking.AddTo(ans.body, pagechange.Compare(previous, page.Markdown))
	}
	return context.WithValue(ctx, pageKeeperKey{}, func(p ReadPage) { page = &p }), compare
}

func pageKeeperOf(ctx context.Context) func(ReadPage) {
	keep, _ := ctx.Value(pageKeeperKey{}).(func(ReadPage))
	return keep
}
