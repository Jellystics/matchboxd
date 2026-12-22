package letterboxd

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type loadResult struct {
	val string
	err error
}

// startLoad calls GetOrLoad in the background.
func startLoad(c *Cache[string], ctx context.Context, load func(context.Context) (string, error)) <-chan loadResult {
	out := make(chan loadResult, 1)
	go func() {
		v, err := c.GetOrLoad(ctx, "k", load)
		out <- loadResult{v, err}
	}()
	return out
}

// waitWaiters waits until n callers share the in-flight load of "k".
func waitWaiters(t *testing.T, c *Cache[string], n int) {
	t.Helper()
	for range 2000 {
		c.mu.Lock()
		cl := c.inflight["k"]
		ok := cl != nil && cl.waiters == n
		c.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("never reached %d waiters", n)
}

func receive(t *testing.T, ch <-chan loadResult) loadResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("caller is still waiting")
		return loadResult{}
	}
}

// blockingLoader returns "value" once release is closed, or the error of its
// context if that ends first.
func blockingLoader(loads *atomic.Int32, release <-chan struct{}, cancelled chan<- error) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		loads.Add(1)
		select {
		case <-release:
			return "value", nil
		case <-ctx.Done():
			if cancelled != nil {
				cancelled <- ctx.Err()
			}
			return "", ctx.Err()
		}
	}
}

// The caller that started a load leaving must not fail the other callers.
func TestCache_OtherCallersSurviveFirstCallerCancel(t *testing.T) {
	c := NewCache[string](time.Minute)
	var loads atomic.Int32
	release := make(chan struct{})
	load := blockingLoader(&loads, release, nil)

	ctx, cancel := context.WithCancel(context.Background())
	first := startLoad(c, ctx, load)
	waitWaiters(t, c, 1)
	second := startLoad(c, context.Background(), load)
	waitWaiters(t, c, 2)

	cancel()
	if r := receive(t, first); !errors.Is(r.err, context.Canceled) {
		t.Errorf("cancelled caller: err = %v, want context.Canceled", r.err)
	}
	close(release)
	if r := receive(t, second); r.err != nil || r.val != "value" {
		t.Errorf("second caller got %q, %v; want value, nil", r.val, r.err)
	}
	if loads.Load() != 1 {
		t.Errorf("%d loads, want 1", loads.Load())
	}
}

// A caller that joined a load still honours its own deadline.
func TestCache_WaiterLeavesOnItsOwnContext(t *testing.T) {
	c := NewCache[string](time.Minute)
	var loads atomic.Int32
	release := make(chan struct{})
	load := blockingLoader(&loads, release, nil)

	first := startLoad(c, context.Background(), load)
	waitWaiters(t, c, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if r := receive(t, startLoad(c, ctx, load)); !errors.Is(r.err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", r.err)
	}
	close(release)
	if r := receive(t, first); r.err != nil || r.val != "value" {
		t.Errorf("first caller got %q, %v; want value, nil", r.val, r.err)
	}
}

func TestCache_LoadCancelledWhenNobodyWaits(t *testing.T) {
	c := NewCache[string](time.Minute)
	var loads atomic.Int32
	release := make(chan struct{})
	cancelled := make(chan error, 1)

	ctx, cancel := context.WithCancel(context.Background())
	first := startLoad(c, ctx, blockingLoader(&loads, release, cancelled))
	waitWaiters(t, c, 1)
	cancel()
	receive(t, first)
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("the abandoned load was not cancelled")
	}

	// The next caller starts afresh instead of getting the cancellation.
	close(release)
	if r := receive(t, startLoad(c, context.Background(), blockingLoader(&loads, release, nil))); r.err != nil || r.val != "value" {
		t.Errorf("next caller got %q, %v; want value, nil", r.val, r.err)
	}
}

func TestCache_LoadHasItsOwnTimeout(t *testing.T) {
	c := NewCache[string](time.Minute)
	c.timeout = 20 * time.Millisecond
	var loads atomic.Int32
	r := receive(t, startLoad(c, context.Background(), blockingLoader(&loads, nil, nil)))
	if !errors.Is(r.err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", r.err)
	}
}

func TestCache_PanicBecomesAnError(t *testing.T) {
	c := NewCache[string](time.Minute)
	r := receive(t, startLoad(c, context.Background(), func(context.Context) (string, error) { panic("boom") }))
	if r.err == nil {
		t.Fatal("no error")
	}
	v, err := c.GetOrLoad(context.Background(), "k", func(context.Context) (string, error) { return "ok", nil })
	if v != "ok" || err != nil {
		t.Errorf("after a panic: %q, %v; want ok, nil", v, err)
	}
}
