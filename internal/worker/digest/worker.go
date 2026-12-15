// Package digest runs public content parsing independently of conversation workers.
package digest

import (
	"context"
	"errors"
	"sync"
)

const DefaultConcurrency = 5
const MaxConcurrency = 32
const QueueCapacity = 64

var ErrClosed = errors.New("digest worker closed")

// Concurrency accepts zero for the default, including older deployment configs.
func Concurrency(n int) (int, error) {
	if n == 0 {
		n = DefaultConcurrency
	}
	if n < 1 || n > MaxConcurrency {
		return 0, errors.New("role concurrency must be between 1 and 32 (0 uses 5)")
	}
	return n, nil
}

type result struct {
	text string
	err  error
}
type job struct {
	ctx    context.Context
	run    func(context.Context) (string, error)
	result chan result
}

// Worker has a bounded FIFO queue. Full queues apply backpressure to submitters.
// Consumers start on demand and exit when the queue is empty, so unused gateways
// do not own background goroutines. Shutdown drains accepted jobs.
type Worker struct {
	mu                   sync.Mutex
	closed               bool
	jobs                 chan job
	space                chan struct{}
	stop                 chan struct{}
	done                 chan struct{}
	ctx                  context.Context
	cancel               context.CancelFunc
	concurrency, running int
}

func New(concurrency, capacity int) (*Worker, error) {
	n, err := Concurrency(concurrency)
	if err != nil {
		return nil, err
	}
	if capacity <= 0 {
		capacity = QueueCapacity
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Worker{jobs: make(chan job, capacity), space: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{}), ctx: ctx, cancel: cancel, concurrency: n}, nil
}

// Submit is also the entry point for future public video/article parsing tasks.
// The callback receives only the submitted task context, never chat memory.
func (w *Worker) Submit(ctx context.Context, run func(context.Context) (string, error)) (string, error) {
	j := job{ctx: ctx, run: run, result: make(chan result, 1)}
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return "", ErrClosed
		}
		select {
		case w.jobs <- j:
			if w.running < w.concurrency {
				w.running++
				go w.consume()
			}
			w.mu.Unlock()
			select {
			case r := <-j.result:
				return r.text, r.err
			case <-ctx.Done():
				return "", ctx.Err()
			}
		default:
			space := w.space
			w.mu.Unlock()
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-w.stop:
				return "", ErrClosed
			case <-space:
			}
		}

	}
}

func (w *Worker) consume() {
	for {
		w.mu.Lock()
		var j job
		select {
		case j = <-w.jobs:
			close(w.space)
			w.space = make(chan struct{})
		default:
			w.running--
			if w.closed && w.running == 0 {
				close(w.done)
			}
			w.mu.Unlock()
			return
		}
		w.mu.Unlock()
		ctx, cancel := context.WithCancel(j.ctx)
		stop := context.AfterFunc(w.ctx, cancel)
		var r result
		if w.ctx.Err() != nil {
			cancel()
		}
		if err := ctx.Err(); err != nil {
			r.err = err
		} else {
			r.text, r.err = j.run(ctx)
		}
		stop()
		cancel()
		j.result <- r
	}
}

// Shutdown stops admissions and waits for accepted jobs. Its deadline cancels
// active and queued work; task callbacks must honor their context.
func (w *Worker) Shutdown(ctx context.Context) error {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.stop)
		if w.running == 0 {
			close(w.done)
		}
	}
	w.mu.Unlock()
	select {
	case <-w.done:
		w.cancel()
		return nil
	case <-ctx.Done():
		w.cancel()
		return ctx.Err()
	}
}
