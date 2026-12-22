package letterboxd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A big account must not make the other visitors wait for all of its pages.
func TestFilms_BigAccountDoesNotStarveOthers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last := 1
		if strings.HasPrefix(r.URL.Path, "/big/") {
			last = 60 // about 13 s of paced requests
		}
		fmt.Fprint(w, gridHTML([]string{"a"}, last))
	}))
	defer srv.Close()
	c := newClient(srv.URL, time.Minute)

	bigCtx, stopBig := context.WithCancel(context.Background())
	bigDone := make(chan struct{})
	go func() {
		defer close(bigDone)
		c.Films(bigCtx, "big", SourceFilms)
	}()
	defer func() { stopBig(); <-bigDone }()
	time.Sleep(time.Second) // let the big account fill the queue

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if _, err := c.Films(ctx, "small", SourceFilms); err != nil {
		t.Errorf("one-page request of another visitor: %v", err)
	}
}

func TestForEachPage_BoundedConcurrency(t *testing.T) {
	var running, peak, calls atomic.Int32
	err := forEachPage(context.Background(), 20, func(context.Context, int) error {
		calls.Add(1)
		n := running.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(2 * time.Millisecond)
		running.Add(-1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 19 {
		t.Errorf("%d pages handled, want 19 (2..20)", calls.Load())
	}
	if peak.Load() > pageWorkers {
		t.Errorf("%d pages at once, want at most %d", peak.Load(), pageWorkers)
	}
}

// Pages skipped because the context ended must not pass for a success.
func TestForEachPage_CancelledIsAnError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	err := forEachPage(ctx, 50, func(context.Context, int) error {
		calls.Add(1)
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if calls.Load() > pageWorkers {
		t.Errorf("%d pages requested after cancellation", calls.Load())
	}
}

func TestForEachPage_FirstErrorStops(t *testing.T) {
	boom := errors.New("boom")
	var calls atomic.Int32
	err := forEachPage(context.Background(), 50, func(context.Context, int) error {
		calls.Add(1)
		return boom
	})
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
	if calls.Load() > pageWorkers {
		t.Errorf("%d pages requested after the first error", calls.Load())
	}
}
