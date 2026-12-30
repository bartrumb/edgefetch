package hub

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
)

// CrawlStep asks for one part of a crawl that another hub runs and stores. A step ends after Seconds, so that a long
// crawl survives the loss of a node. State is what the step before returned, and empty for the first one.
type CrawlStep struct {
	State   json.RawMessage
	Seconds int
}

const (
	defaultCrawlStep = 45 * time.Second
	// A step also ends when its pages fill this much of the reply.
	maxCrawlStepBytes = 6 << 20
)

type queuedPage struct {
	URL   string `json:"url"`
	Depth int    `json:"depth"`
}

type crawlState struct {
	Queue []queuedPage `json:"queue"`
	Seen  []string     `json:"seen"`
	Read  int          `json:"read"`
}

// crawlRun walks a site breadth first.
type crawlRun struct {
	h     *RouteHandler
	job   *liveJob
	opts  crawlOptions
	hdr   http.Header
	seen  map[string]bool // by crawlKey
	queue []queuedPage
	done  int
}

func (h *RouteHandler) newCrawlRun(ctx context.Context, job *liveJob, o crawlOptions, hdr http.Header) *crawlRun {
	r := &crawlRun{h: h, job: job, opts: o, hdr: hdr, seen: map[string]bool{}}
	if o.Sitemap != "only" {
		r.add(o.root.String(), 0)
	}
	if o.Sitemap != "skip" && o.Limit > 1 {
		for _, u := range h.crawlSeeds(ctx, job, o, hdr) {
			r.add(u, 0)
		}
	}
	return r
}

func (r *crawlRun) add(u string, depth int) {
	if key := crawlKey(r.opts, u); !r.seen[key] {
		r.seen[key] = true
		r.queue = append(r.queue, queuedPage{u, depth})
	}
}

func (r *crawlRun) finished() bool { return len(r.queue) == 0 || r.done >= r.opts.Limit }

// read reads the queued pages while goOn allows it, and hands each readable one to keep. It returns false when the job
// was cancelled.
func (r *crawlRun) read(ctx context.Context, goOn func() bool, keep func(pageURL string, page map[string]any, code int), ownerID string) bool {
	h, o := r.h, r.opts
	bypassHosts := h.effectiveRobotsBypassHosts(ctx)
	for !r.finished() && ctx.Err() == nil && goOn() {
		if r.done > 0 && o.DelayMs != nil {
			select {
			case <-ctx.Done():
				continue
			case <-time.After(time.Duration(*o.DelayMs) * time.Millisecond):
			}
		}
		step := r.queue[0]
		r.queue = r.queue[1:]
		r.done++
		// The exemption covers the hosts the owner listed, not every site this crawl links to.
		respectRobots := !o.IgnoresRobots() || !IsRobotBypassedHost(step.URL, bypassHosts)
		page, _, code := h.ExecuteScrape(ctx, ScrapeRequest{
			URL: step.URL, Formats: []any{"markdown", "links"}, RenderMode: o.RenderMode, Target: o.Target, Site: o.Site,
			Visibility: o.Visibility, RespectRobots: crawl.Bool(respectRobots), skipRouteSpan: true,
		}, r.hdr, ownerID)
		if ctx.Err() != nil {
			break
		}
		stripInternalFields(page)
		problem := crawljob.Problem(code, page)
		readable := problem == ""
		if readable && step.Depth < o.MaxDepth && o.Sitemap != "only" {
			r.follow(step, page)
		}
		running := r.job.update(func(rec *AsyncJobRecord) {
			rec.Total = len(r.seen)
			appendTrace(rec, page)
			if readable {
				rec.Completed++
				rec.Data = append(rec.Data, page)
			} else {
				rec.Failed++
				errEntry := map[string]any{"url": step.URL, "status": code, "error": problem, "outcome": problem}
				if blocked, ok := page["blocked"]; ok && blocked != nil {
					errEntry["blocked"] = blocked
				}
				rec.Errors = append(rec.Errors, errEntry)
			}
		})
		if !running {
			return false
		}
		if readable && keep != nil {
			keep(step.URL, page, code)
		}
	}
	return true
}

func (r *crawlRun) follow(from queuedPage, page map[string]any) {
	var links []string
	for _, raw := range stringSliceField(page["links"]) {
		if u := r.h.crawlLink(r.opts, from.URL, raw); u != "" {
			links = append(links, u)
		}
	}
	sortUnderRoot(links, r.opts)
	for _, u := range links {
		if len(r.seen) < r.opts.Limit*3 {
			r.add(u, from.Depth+1)
		}
	}
}

// runCrawlStep reads the next pages of a crawl and returns them with the state for the step after it.
func (h *RouteHandler) runCrawlStep(ctx context.Context, step CrawlStep, payload map[string]any, hdr http.Header, ownerID string) (map[string]any, int) {
	opts, problem, st := h.readCrawlOptions(ctx, payload, ownerID, "")
	if problem != nil {
		return problem, st
	}
	length := defaultCrawlStep
	if step.Seconds > 0 {
		length = min(length, time.Duration(step.Seconds)*time.Second)
	}
	until := time.Now().Add(length)

	job := &liveJob{rec: AsyncJobRecord{Kind: "crawl"}}
	var run *crawlRun
	if len(step.State) > 0 {
		var st crawlState
		if err := json.Unmarshal(step.State, &st); err != nil {
			return map[string]any{"ok": false, "error": "invalid_crawl_state"}, http.StatusBadRequest
		}
		run = &crawlRun{h: h, job: job, opts: opts, hdr: hdr, seen: make(map[string]bool, len(st.Seen)), queue: st.Queue, done: st.Read}
		for _, u := range st.Seen {
			run.seen[u] = true
		}
	} else {
		run = h.newCrawlRun(ctx, job, opts, hdr)
	}

	size, first := 0, true
	run.read(ctx, func() bool {
		goOn := first || (time.Now().Before(until) && size < maxCrawlStepBytes)
		first = false
		return goOn
	}, func(_ string, page map[string]any, _ int) {
		delete(page, "links")
		size += len(strField(page["markdown"]))
	}, ownerID)

	rec := job.snapshot()
	out := map[string]any{
		"ok": true, "done": run.finished(), "total": len(run.seen), "data": nonNilMaps(rec.Data), "errors": nonNilMaps(rec.Errors),
		"state": crawlState{Queue: append([]queuedPage{}, run.queue...), Seen: slices.Sorted(maps.Keys(run.seen)), Read: run.done},
	}
	if len(rec.Trace) > 0 {
		out["trace"] = rec.Trace
	}
	return out, http.StatusOK
}
