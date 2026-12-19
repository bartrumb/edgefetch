package agent

import (
	"context"
	"slices"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/nodeslots"
)

const maxQueuedDispatches = 8

// dispatchJob is one dispatched job, waiting or running.
type dispatchJob struct {
	msg   controlMessage
	shape JobShape
	// extraURLs is how many of the node's shared batch workers this job holds while it runs.
	extraURLs int
}

type inflightJob struct {
	nonce  string
	cancel context.CancelFunc
}

// dispatchQueue hands waiting jobs to the node's workers in arrival order. A job that may not start yet (JobShape)
// is passed over, but a later job for the same site never overtakes it.
type dispatchQueue struct {
	mu        sync.Mutex
	changed   *sync.Cond
	maxJobs   int
	canRender func() bool
	items     []*dispatchJob
	running   []*dispatchJob
	// spareURLs are the batch workers beyond each job's first. All jobs share them, so the node holds at most
	// maxJobs-1 bodies more than the one batch it ran at a time before.
	spareURLs   int
	closed      bool
	latestNonce map[string]string
	inflight    map[string]inflightJob
}

func newDispatchQueue(maxJobs int, canRender func() bool) *dispatchQueue {
	q := &dispatchQueue{
		maxJobs:     ClampMaxJobs(maxJobs),
		canRender:   canRender,
		spareURLs:   crawl.MaxConcurrency - 1,
		latestNonce: make(map[string]string),
		inflight:    make(map[string]inflightJob),
	}
	q.changed = sync.NewCond(&q.mu)
	return q
}

// enqueue adds msg, or replaces the waiting job with the same ID. A newer nonce also cancels the running job it
// supersedes; the new job then waits for that one to end. It reports false when the queue is full or closed.
func (q *dispatchQueue) enqueue(msg controlMessage) bool {
	job := &dispatchJob{msg: msg, shape: ShapeOf(msg.Call, q.canRender == nil || q.canRender())}
	job.shape.Keys = append(job.shape.Keys, "job:"+msg.JobID)

	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	if i := slices.IndexFunc(q.items, func(it *dispatchJob) bool { return it.msg.JobID == msg.JobID }); i >= 0 {
		q.items[i] = job
	} else if len(q.items) < maxQueuedDispatches {
		q.items = append(q.items, job)
	} else {
		return false
	}
	q.latestNonce[msg.JobID] = msg.JobNonce
	if cur, ok := q.inflight[msg.JobID]; ok && cur.nonce != msg.JobNonce {
		cur.cancel()
	}
	q.changed.Broadcast()
	return true
}

// next blocks until a waiting job may start and claims it. It reports false once the queue is closed and empty. The
// caller must pass the job to done.
func (q *dispatchQueue) next() (*dispatchJob, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for {
		if job := q.takeLocked(); job != nil {
			return job, true
		}
		if q.closed && len(q.items) == 0 {
			return nil, false
		}
		q.changed.Wait()
	}
}

func (q *dispatchQueue) takeLocked() *dispatchJob {
	running := make([]JobShape, 0, len(q.running))
	for _, r := range q.running {
		running = append(running, r.shape)
	}
	waiting := make([]JobShape, 0, len(q.items))
	for _, it := range q.items {
		waiting = append(waiting, it.shape)
	}
	if start := nodeslots.Startable(running, waiting, q.maxJobs); len(start) > 0 {
		i := start[0]
		job := q.items[i]
		q.items = slices.Delete(q.items, i, i+1)
		q.running = append(q.running, job)
		if n := len(job.msg.Call.Requests); n > 1 {
			opts := &job.msg.Call.Options
			if opts.Concurrency <= 0 || opts.Concurrency > crawl.MaxConcurrency {
				opts.Concurrency = crawl.MaxConcurrency
			}
			job.extraURLs = min(opts.Concurrency-1, n-1, q.spareURLs)
			q.spareURLs -= job.extraURLs
			opts.Concurrency = 1 + job.extraURLs
		}
		return job
	}
	return nil
}

// done frees the job's slot once its reply is uploaded.
func (q *dispatchQueue) done(job *dispatchJob) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.running = slices.DeleteFunc(q.running, func(r *dispatchJob) bool { return r == job })
	q.spareURLs += job.extraURLs
	q.changed.Broadcast()
}

func (q *dispatchQueue) registerInflight(jobID, jobNonce string, cancelFn context.CancelFunc) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.latestNonce[jobID] != jobNonce {
		return false
	}
	q.inflight[jobID] = inflightJob{nonce: jobNonce, cancel: cancelFn}
	return true
}

// finishInflight ends this nonce's run. It leaves a newer nonce of the same job alone.
func (q *dispatchQueue) finishInflight(jobID, jobNonce string) (superseded bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.inflight[jobID].nonce == jobNonce {
		delete(q.inflight, jobID)
	}
	cur, exists := q.latestNonce[jobID]
	if exists && cur != jobNonce {
		return true
	}
	if cur == jobNonce {
		delete(q.latestNonce, jobID)
	}
	return false
}

func (q *dispatchQueue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	q.changed.Broadcast()
}
