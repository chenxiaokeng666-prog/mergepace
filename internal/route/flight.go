package route

import (
	"context"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
)

// flightTimeout bounds one shared read, whoever started it.
const flightTimeout = time.Minute

// counter counts goroutines and lets a caller wait until none runs. Unlike
// sync.WaitGroup it allows an Add while a Wait is under way (a card's read
// that a finished read's callback starts adds router reads then): that Add
// may or may not be waited for. The zero value is ready.
type counter struct {
	mu   sync.Mutex
	n    int
	idle *sync.Cond
}

func (c *counter) Add() {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
}

func (c *counter) Done() {
	c.mu.Lock()
	c.n--
	if c.n == 0 && c.idle != nil {
		c.idle.Broadcast()
	}
	c.mu.Unlock()
}

func (c *counter) Wait() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.idle == nil {
		c.idle = sync.NewCond(&c.mu)
	}
	for c.n > 0 {
		c.idle.Wait()
	}
}

// flights shares one read among everyone asking for the same key at the
// same time (#573: many tabs and agents cost one git host read). The zero
// value is ready.
type flights struct {
	mu sync.Mutex
	m  map[string]*flight
	// running counts the reads' goroutines, so wait can wait for them.
	running counter
}

type flight struct {
	done chan struct{}
	val  any
	err  error
}

// start returns key's read in flight, starting fn when none is. The read
// runs with ctx's values (who asks, its priority) but not its deadline or
// cancel, so one caller giving up doesn't fail the others.
func (f *flights) start(ctx context.Context, key string, fn func(context.Context) (any, error)) (*flight, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.m[key]; ok {
		return c, false
	}
	if f.m == nil {
		f.m = map[string]*flight{}
	}
	c := &flight{done: make(chan struct{})}
	f.m[key] = c
	f.running.Add()
	go func() {
		defer f.running.Done()
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flightTimeout)
		defer cancel()
		c.val, c.err = fn(rctx)
		f.mu.Lock()
		delete(f.m, key)
		f.mu.Unlock()
		close(c.done)
	}()
	return c, true
}

// do runs fn for key, or waits for the same read already in flight.
func (f *flights) do(ctx context.Context, key string, fn func(context.Context) (any, error)) (any, error) {
	c, _ := f.start(ctx, key, fn)
	select {
	case <-c.done:
		return c.val, c.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// background starts fn for key unless the same read is in flight, and
// doesn't wait for it. Its calls count as the "refresher"'s.
func (f *flights) background(ctx context.Context, key string, fn func(context.Context) (any, error)) {
	f.start(integration.WithCaller(ctx, "refresher"), key, fn)
}

// wait returns once no read is in flight, background ones included. Only
// for callers that start no reads meanwhile (the simulator between its
// steps): a read started during wait may or may not be waited for.
func (f *flights) wait() {
	f.running.Wait()
}
