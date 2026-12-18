package par

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestLaterAndDone(t *testing.T) {
	t.Parallel()
	l := Go(context.Background(), func(context.Context) (int, error) { return 7, nil })
	if v, err := l.Wait(); v != 7 || err != nil {
		t.Fatalf("%v %v", v, err)
	}
	bad := errors.New("bad")
	if _, err := Done(0, bad).Wait(); err != bad {
		t.Fatalf("%v", err)
	}
}

func TestEachBoundedAndInOrder(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	now, most := 0, 0
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	go func() {
		for range 2 {
			<-started
		}
		close(release)
	}()
	errs := Each(context.Background(), 6, 2, func(_ context.Context, i int) error {
		mu.Lock()
		now++
		most = max(most, now)
		mu.Unlock()
		started <- struct{}{}
		<-release
		mu.Lock()
		now--
		mu.Unlock()
		if i == 3 {
			return errors.New("three")
		}
		return nil
	})
	if most != 2 {
		t.Errorf("at most %d at once, want 2", most)
	}
	for i, err := range errs {
		if (err != nil) != (i == 3) {
			t.Errorf("%d: %v", i, err)
		}
	}
}

func TestEachStopsWhenDone(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	errs := Each(ctx, 3, 1, func(context.Context, int) error { ran = true; return nil })
	if ran {
		t.Error("ran after ctx was done")
	}
	for _, err := range errs {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%v", err)
		}
	}
}
