package hub

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

const (
	jobRunning    = "running"
	jobScraping   = "scraping"
	jobQueued     = "queued"
	jobProcessing = "processing" // an agent run
	jobCompleted  = "completed"
	jobCancelled  = "cancelled"
	jobFailed     = "failed"

	maxJobRuntime           = 30 * time.Minute
	interruptedJobErrorText = "The hub restarted before this job finished. Start it again."
)

func jobIsActive(status string) bool {
	return status == jobQueued || status == jobRunning || status == jobScraping || status == jobProcessing
}

// liveJob is a job this process is working on. The stored record is written when it starts and when it ends, so
// progress is read from here.
type liveJob struct {
	mu          sync.Mutex
	rec         AsyncJobRecord
	cancel      context.CancelFunc
	done        chan struct{}
	keepNothing bool
}

// update changes the record unless the job was cancelled, and reports whether it may go on.
func (j *liveJob) update(change func(*AsyncJobRecord)) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.rec.Status == jobCancelled {
		return false
	}
	if change != nil {
		change(&j.rec)
		j.rec.UpdatedAtMs = time.Now().UnixMilli()
	}
	return true
}

func (j *liveJob) snapshot() AsyncJobRecord {
	j.mu.Lock()
	defer j.mu.Unlock()
	rec := j.rec
	rec.Data, rec.Errors, rec.Trace = slices.Clone(rec.Data), slices.Clone(rec.Errors), slices.Clone(rec.Trace)
	return rec
}

type backgroundJobs struct {
	mu     sync.Mutex
	live   map[string]*liveJob
	starts map[string][]time.Time
	ctx    context.Context
	stop   context.CancelFunc
	wg     sync.WaitGroup
}

func newBackgroundJobs() *backgroundJobs {
	ctx, stop := context.WithCancel(context.Background())
	return &backgroundJobs{live: map[string]*liveJob{}, starts: map[string][]time.Time{}, ctx: ctx, stop: stop}
}

// admit applies the per-member limits; the owner has none. It returns the refusal when the job may not start.
func (b *backgroundJobs) admit(kind, ownerID string, now time.Time) *callerinput.Refusal {
	if ownerID == "" || ownerID == "owner" {
		return nil
	}
	for key, at := range b.starts {
		at = slices.DeleteFunc(at, func(t time.Time) bool { return now.Sub(t) >= time.Minute })
		if len(at) == 0 {
			delete(b.starts, key)
		} else {
			b.starts[key] = at
		}
	}
	key := kind + ":" + ownerID
	active := 0
	for _, j := range b.live {
		if rec := j.snapshot(); rec.Kind == kind && rec.OwnerID == ownerID && jobIsActive(rec.Status) {
			active++
		}
	}
	name := kind
	if kind == "batch" {
		name = "batch scrape"
	}
	if refusal := crawljob.RefuseJob(name, len(b.starts[key]) >= crawljob.MemberJobsPerMinute, active); refusal != nil {
		return refusal
	}
	b.starts[key] = append(b.starts[key], now)
	return nil
}

// runJob runs work as a job and returns it at once, or when it is done if wait is set. A background job outlives the
// request that started it, and ends when it is cancelled, when it runs out of time or when the hub shuts down.
func (h *RouteHandler) runJob(ctx context.Context, rec AsyncJobRecord, wait bool, work func(context.Context, *liveJob)) (*liveJob, map[string]any, int) {
	now := time.Now()
	rec.CreatedAtMs, rec.UpdatedAtMs = now.UnixMilli(), now.UnixMilli()
	b := h.jobs
	b.mu.Lock()
	if b.ctx.Err() != nil {
		b.mu.Unlock()
		return nil, map[string]any{"ok": false, "error": "hub_unavailable"}, http.StatusServiceUnavailable
	}
	if refusal := b.admit(rec.Kind, rec.OwnerID, now); refusal != nil {
		b.mu.Unlock()
		return nil, refusal.Body(), refusal.Status
	}
	base := ctx
	if !wait {
		base = context.WithoutCancel(ctx)
	}
	jobCtx, cancel := context.WithTimeout(base, maxJobRuntime)
	stopWatch := context.AfterFunc(b.ctx, cancel)
	job := &liveJob{rec: rec, cancel: cancel, done: make(chan struct{})}
	key := rec.Kind + ":" + rec.ID
	b.live[key] = job
	b.wg.Add(1)
	b.mu.Unlock()
	if !job.keepNothing {
		h.putJob(ctx, rec)
	}

	run := func() {
		defer b.wg.Done()
		defer close(job.done)
		defer func() {
			timedOut := jobCtx.Err() != nil
			job.update(func(r *AsyncJobRecord) {
				if jobIsActive(r.Status) {
					r.Status = jobCompleted
					if (r.Kind == "crawl" || r.Kind == "batch") && (timedOut || r.Failed > 0) {
						r.Status = crawljob.EndStatus(r.Completed)
					} else if timedOut {
						r.Status = jobFailed
					}
				}
			})
			if !job.keepNothing {
				h.putJob(context.WithoutCancel(ctx), job.snapshot())
			}
			b.mu.Lock()
			delete(b.live, key)
			b.mu.Unlock()
			stopWatch()
			cancel()
		}()
		work(jobCtx, job)
	}
	if wait {
		run()
	} else {
		go run()
	}
	return job, nil, http.StatusOK
}

func mayAccessJob(jobOwner, callerOwnerID string) bool {
	caller := firstNonEmpty(callerOwnerID, tenant.Owner)
	return tenant.MayReadRun(jobOwner, "private", &caller)
}

func (b *backgroundJobs) find(kind, id, ownerID string) *liveJob {
	b.mu.Lock()
	j := b.live[kind+":"+id]
	b.mu.Unlock()
	if j == nil {
		return nil
	}
	if !mayAccessJob(j.snapshot().OwnerID, ownerID) {
		return nil
	}
	return j
}

// Close stops running jobs and waits for them to save their last state.
func (h *RouteHandler) Close() {
	h.jobs.mu.Lock()
	h.jobs.stop()
	h.jobs.mu.Unlock()
	done := make(chan struct{})
	go func() { h.jobs.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

func (h *RouteHandler) getJob(ctx context.Context, kind, id, ownerID string) (*AsyncJobRecord, bool) {
	if j := h.jobs.find(kind, id, ownerID); j != nil {
		rec := j.snapshot()
		return &rec, true
	}
	rec, ok := h.storedJob(ctx, kind, id, ownerID)
	if ok && (kind == "crawl" || kind == "batch") && jobIsActive(rec.Status) {
		rec.Status = jobFailed
		rec.Errors = append(rec.Errors, map[string]any{"error": interruptedJobErrorText})
	}
	return rec, ok
}

func (h *RouteHandler) cancelJob(ctx context.Context, kind, id, ownerID string) bool {
	if j := h.jobs.find(kind, id, ownerID); j != nil {
		j.update(func(r *AsyncJobRecord) {
			if jobIsActive(r.Status) {
				r.Status = jobCancelled
			}
		})
		j.cancel()
		persistCtx := context.WithoutCancel(ctx)
		if !j.keepNothing && !h.cancelStoredJob(persistCtx, kind, id, ownerID) {
			snap := j.snapshot()
			if snap.Kind != "agent" || (!boolField(snap.Payload["zeroDataRetention"]) && !boolField(snap.Payload["ephemeral"])) {
				h.putJob(persistCtx, snap)
			}
		}
		return true
	}
	return h.cancelStoredJob(ctx, kind, id, ownerID)
}

// dropOldJobs removes jobs above the limits from a hub that has no data folder.
func dropOldJobs(jobs map[string]AsyncJobRecord, now time.Time) {
	kept := make([]crawljob.KeptJob, 0, len(jobs))
	for key, rec := range jobs {
		kept = append(kept, crawljob.KeptJob{ID: key, User: rec.OwnerID, At: rec.UpdatedAtMs})
	}
	for _, key := range crawljob.JobsToDrop(kept, now.UnixMilli()) {
		delete(jobs, key)
	}
}

func appendTrace(rec *AsyncJobRecord, out map[string]any) {
	if steps, ok := out["trace"].([]crawl.TraceStep); ok {
		for _, st := range steps {
			if len(rec.Trace) < 200 {
				rec.Trace = append(rec.Trace, st)
			}
		}
	}
}
