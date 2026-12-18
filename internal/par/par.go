// Package par runs reads that don't wait on each other at the same time:
// a value read in the background (Later) and a bounded loop (Each). It
// never decides anything: each caller still takes the answers in its own
// order, so a read that fails fails the caller as it did one at a time.
package par

import (
	"context"
	"sync"
)

// Later is a value being read in the background (Go).
type Later[T any] struct {
	done chan struct{}
	v    T
	err  error
}

// Go starts read under ctx in the background. The caller cancels ctx when
// it stops waiting, so a read it no longer needs ends.
func Go[T any](ctx context.Context, read func(context.Context) (T, error)) *Later[T] {
	l := &Later[T]{done: make(chan struct{})}
	go func() {
		defer close(l.done)
		l.v, l.err = read(ctx)
	}()
	return l
}

// Done is a Later already read: v and err.
func Done[T any](v T, err error) *Later[T] {
	l := &Later[T]{done: make(chan struct{}), v: v, err: err}
	close(l.done)
	return l
}

// Wait waits for the read and gives its answer.
func (l *Later[T]) Wait() (T, error) {
	<-l.done
	return l.v, l.err
}

// Each runs do(ctx, i) for each i in [0, n), at most limit at once (1 when
// limit is under 1), and gives each one's error by i. Once ctx is done no
// more start: those not started get ctx's error.
func Each(ctx context.Context, n, limit int, do func(ctx context.Context, i int) error) []error {
	errs := make([]error, n)
	limit = max(limit, 1)
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for i := range n {
		if err := ctx.Err(); err != nil {
			errs[i] = err
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			errs[i] = ctx.Err()
			continue
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			errs[i] = do(ctx, i)
		}()
	}
	wg.Wait()
	return errs
}
