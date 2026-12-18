package jobs

import (
	"context"
	"slices"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

const (
	// MaxPagesAtOnce and MaxPagesPerCall bound the page fetches of one jobs call.
	MaxPagesAtOnce  = 4
	MaxPagesPerCall = 40
	// DefaultCallBudget is how long a jobs call starts new fetches. Clients give up after 60 seconds, so a call returns
	// what it has before that.
	DefaultCallBudget = 40 * time.Second

	pageTimeout    = 18 * time.Second
	minPageTimeout = 500 * time.Millisecond
)

// pageFetcher fetches the pages of one call: one request at a time for each host, MaxPagesAtOnce in total, and no new
// fetch after MaxPagesPerCall pages or the call's time budget.
type pageFetcher struct {
	active      int
	used        int
	deadline    time.Time
	noBudget    bool
	noTime      bool
	slotWaiters []chan struct{}
	busyHosts   map[string]bool
	hostWaiters []hostQueue
	// misses are final failures of this call, by cache key and exact URL. They are never shared with other calls.
	misses map[string]*PageReply
}

// hostQueue holds the fetches that wait for one host. Queues are kept in the order they were started.
type hostQueue struct {
	host    string
	waiters []chan struct{}
}

func (p *pageFetcher) waitForHost(host string, ch chan struct{}) {
	i := slices.IndexFunc(p.hostWaiters, func(q hostQueue) bool { return q.host == host })
	if i < 0 {
		p.hostWaiters = append(p.hostWaiters, hostQueue{host: host, waiters: []chan struct{}{ch}})
		return
	}
	p.hostWaiters[i].waiters = append(p.hostWaiters[i].waiters, ch)
}

func (c *call) overTime() bool {
	if time.Now().Before(c.pages.deadline) && c.ctx.Err() == nil {
		return false
	}
	c.pages.noTime, c.pages.noBudget = true, true
	return true
}

func (c *call) outOfBudget() bool { return c.pages.used >= MaxPagesPerCall || c.overTime() }

func (c *call) refuseOverBudget() *PageReply {
	c.pages.noBudget = true
	c.wakeAllFetches()
	return &PageReply{Status: 429, Error: pageErrorBudget}
}

func (c *call) wakeAllFetches() {
	p := &c.pages
	for _, ch := range p.slotWaiters {
		c.turn.wake(ch)
	}
	p.slotWaiters = nil
	for _, q := range p.hostWaiters {
		for _, ch := range q.waiters {
			c.turn.wake(ch)
		}
	}
	p.hostWaiters = nil
}

func (c *call) wakeNextSlot() {
	if p := &c.pages; len(p.slotWaiters) > 0 {
		c.turn.wake(p.slotWaiters[0])
		p.slotWaiters = p.slotWaiters[1:]
	}
}

func (c *call) wakeNextForHost(host string) {
	p := &c.pages
	i := slices.IndexFunc(p.hostWaiters, func(q hostQueue) bool { return q.host == host })
	if i < 0 {
		return
	}
	q := &p.hostWaiters[i]
	c.turn.wake(q.waiters[0])
	if q.waiters = q.waiters[1:]; len(q.waiters) == 0 {
		p.hostWaiters = slices.Delete(p.hostWaiters, i, i+1)
	}
}

// finalMiss reports a failure that asking again cannot change.
func finalMiss(r *PageReply) bool {
	if r.good() || r.overBudget() {
		return false
	}
	status := r.Status
	if r.UpstreamStatus != nil {
		status = *r.UpstreamStatus
	} else if r.PageStatus != nil {
		status = *r.PageStatus
	}
	return !classify.RetryOnAnotherExecutor(status, r.Outcome)
}

// shared waits for a page that is already being fetched.
func (c *call) shared(f *pageFlight) *PageReply {
	reply := &PageReply{Status: 504, Error: pageErrorTimeout}
	c.turn.outside(func() {
		timer := time.NewTimer(pageTimeout)
		defer timer.Stop()
		select {
		case <-f.done:
			reply = f.reply
		case <-timer.C:
		}
	})
	return reply
}

// page fetches one page within the limits of the call. It always returns a reply.
func (c *call) page(req PageRequest) *PageReply {
	reply := c.limitedPage(req)
	c.turn.yield()
	return reply
}

func (c *call) limitedPage(req PageRequest) *PageReply {
	p := &c.pages
	key := pageCacheKey(req, c.caller)
	missKey := key + "|" + trimSpaceJS(req.URL)
	if key != "" {
		if req.ATSLiteBoard {
			full := req
			full.ATSLiteBoard = false
			if hit := c.cache.get(pageCacheKey(full, c.caller)); hit != nil {
				return hit
			}
		}
		if hit := c.cache.get(key); hit != nil {
			return hit
		}
		if miss := p.misses[missKey]; miss != nil {
			return miss
		}
		if f := c.cache.flight(key); f != nil {
			return c.shared(f)
		}
	}

	host := fetchHost(req.URL)
	if host != "" {
		for p.busyHosts[host] {
			if c.outOfBudget() {
				return c.refuseOverBudget()
			}
			ch := make(chan struct{})
			p.waitForHost(host, ch)
			c.turn.wait(ch)
			if key == "" {
				continue
			}
			known := c.cache.get(key)
			if known == nil {
				known = p.misses[missKey]
			}
			flight := c.cache.flight(key)
			if known == nil && flight == nil {
				continue
			}
			if !p.busyHosts[host] {
				c.wakeNextForHost(host)
			}
			if known != nil {
				return known
			}
			return c.shared(flight)
		}
		p.busyHosts[host] = true
		defer func() {
			delete(p.busyHosts, host)
			if p.used >= MaxPagesPerCall || p.noTime {
				c.wakeAllFetches()
			} else {
				c.wakeNextForHost(host)
			}
		}()
	}

	for p.active >= MaxPagesAtOnce {
		if c.outOfBudget() {
			return c.refuseOverBudget()
		}
		ch := make(chan struct{})
		p.slotWaiters = append(p.slotWaiters, ch)
		c.turn.wait(ch)
		if key == "" {
			continue
		}
		known, flight := c.cache.get(key), c.cache.flight(key)
		if known == nil && flight == nil {
			continue
		}
		if p.active < MaxPagesAtOnce {
			c.wakeNextSlot()
		}
		if known != nil {
			return known
		}
		return c.shared(flight)
	}
	if c.outOfBudget() {
		return c.refuseOverBudget()
	}
	return c.fetchPage(req, key, missKey)
}

// fetchPage runs the fetch itself, in a slot that limitedPage found free.
func (c *call) fetchPage(req PageRequest, key, missKey string) *PageReply {
	p := &c.pages
	p.active++
	p.used++
	timeout := max(minPageTimeout, min(pageTimeout, time.Until(p.deadline)))
	boardKey := c.boardStoreKey(req)
	flight := &pageFlight{done: make(chan struct{})}
	if key != "" {
		c.cache.startFlight(key, flight)
	}
	if c.opts.asking != nil {
		c.opts.asking(req.URL)
	}
	c.turn.outside(func() {
		if stored := c.storedBoard(boardKey); stored != nil {
			flight.reply = stored
		} else {
			flight.reply = c.scrapeWithin(req, timeout)
		}
		if key != "" {
			c.cache.put(key, flight.reply)
			c.cache.endFlight(key, flight)
		}
		close(flight.done)
		c.storeBoard(boardKey, flight.reply)
	})
	if key != "" && finalMiss(flight.reply) {
		p.misses[missKey] = flight.reply
	}
	p.active--
	if p.used >= MaxPagesPerCall || p.noTime {
		c.wakeAllFetches()
	} else {
		c.wakeNextSlot()
	}
	return flight.reply
}

// scrapeWithin calls the scraper and stops waiting after timeout. Another call may be waiting for the same page, so the
// fetch does not end when this caller hangs up.
func (c *call) scrapeWithin(req PageRequest, timeout time.Duration) *PageReply {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), timeout)
	defer cancel()
	out := make(chan *PageReply, 1)
	go func() {
		reply := &PageReply{Status: 502, Error: pageErrorFailed}
		defer func() {
			_ = recover() // a scraper that panics is one failed page
			out <- reply
		}()
		if status, body, err := c.opts.Scrape(ctx, req); err == nil {
			reply = PageReplyFromBody(status, body)
		}
	}()
	select {
	case reply := <-out:
		return reply
	case <-ctx.Done():
		return &PageReply{Status: 504, Error: pageErrorTimeout}
	}
}

// boardStoreKey is the shared key of a public job board read with the call's default route, or "".
func (c *call) boardStoreKey(req PageRequest) string {
	if c.opts.Boards == nil || req.Target != "" || ResolveATSPreFetchSpec(req.URL) == nil {
		return ""
	}
	info := ClassifyFullBoardKey(req.URL)
	if _, _, isSmartRecruiters := IsSmartRecruitersBoardURL(req.URL); !isSmartRecruiters && (info == nil || !info.IsBoard) {
		return ""
	}
	return pageCacheKey(req, "public")
}

// fetchHost is the host a page is really read from: an ATS page is read from the ATS's API.
func fetchHost(raw string) string {
	raw = trimSpaceJS(raw)
	if spec := ResolveATSPreFetchSpec(raw); spec != nil {
		raw = spec.FetchURL
	}
	return urlHost(raw)
}
