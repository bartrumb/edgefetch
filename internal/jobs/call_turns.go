package jobs

import "sync"

// turns lets the goroutines of one jobs call run one at a time, in the order they became ready. Only page fetches and
// searches run side by side, so the state of a call needs no other lock, and equal inputs give equal answers.
type turns struct {
	mu    sync.Mutex
	busy  bool
	ready []chan struct{}
}

func (t *turns) enter() {
	t.mu.Lock()
	if !t.busy {
		t.busy = true
		t.mu.Unlock()
		return
	}
	ch := make(chan struct{})
	t.ready = append(t.ready, ch)
	t.mu.Unlock()
	<-ch
}

func (t *turns) leave() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.ready) == 0 {
		t.busy = false
		return
	}
	next := t.ready[0]
	t.ready = t.ready[1:]
	close(next)
}

// wake queues the goroutine that waits on ch. Only the goroutine whose turn it is may call it.
func (t *turns) wake(ch chan struct{}) {
	t.mu.Lock()
	t.ready = append(t.ready, ch)
	t.mu.Unlock()
}

// wait gives up the turn until another goroutine wakes ch.
func (t *turns) wait(ch chan struct{}) {
	t.leave()
	<-ch
}

// yield lets every goroutine that is already waiting for a turn go first.
func (t *turns) yield() {
	ch := make(chan struct{})
	t.wake(ch)
	t.wait(ch)
}

// outside runs slow work without holding the turn.
func (t *turns) outside(work func()) {
	t.leave()
	defer t.enter()
	work()
}

// all runs n steps side by side and returns when every one is done. A panic in a step is raised here.
func (t *turns) all(n int, step func(i int)) {
	if n == 0 {
		return
	}
	left, done := n, make(chan struct{})
	var failure any
	for i := range n {
		ch := make(chan struct{})
		t.wake(ch)
		go func() {
			<-ch
			defer t.leave()
			defer func() {
				if p := recover(); p != nil && failure == nil {
					failure = p
				}
				if left--; left == 0 {
					t.wake(done)
				}
			}()
			step(i)
		}()
	}
	t.wait(done)
	if failure != nil {
		panic(failure)
	}
}
