package letterboxd

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// loadTimeout bounds a shared load, which runs on no caller's context. It
// matches the longest deadline of an API request.
const loadTimeout = 90 * time.Second

// Cache is a small in-memory TTL cache with in-flight deduplication: when
// several goroutines ask for the same missing key, the loader runs once and
// everybody gets its result.
//
// The shared load does not belong to any of the callers: each one stops
// waiting when its own context ends, without affecting the others. The load is
// cancelled only once nobody is waiting for it anymore.
type Cache[T any] struct {
	ttl     time.Duration
	timeout time.Duration // upper bound of one shared load

	mu       sync.Mutex
	items    map[string]cacheItem[T]
	inflight map[string]*call[T]
	sets     int
}

type cacheItem[T any] struct {
	val     T
	expires time.Time
}

type call[T any] struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int // guarded by Cache.mu
	val     T
	err     error
}

func NewCache[T any](ttl time.Duration) *Cache[T] {
	return &Cache[T]{
		ttl:      ttl,
		timeout:  loadTimeout,
		items:    make(map[string]cacheItem[T]),
		inflight: make(map[string]*call[T]),
	}
}

// GetOrLoad returns the cached value for key, or calls load to produce it.
// Only successful results are cached. It returns ctx.Err() as soon as ctx is
// done; the context given to load keeps ctx's values but not its cancellation.
func (c *Cache[T]) GetOrLoad(ctx context.Context, key string, load func(context.Context) (T, error)) (T, error) {
	c.mu.Lock()
	if it, ok := c.items[key]; ok && time.Now().Before(it.expires) {
		c.mu.Unlock()
		return it.val, nil
	}
	cl, ok := c.inflight[key]
	if !ok {
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.timeout)
		cl = &call[T]{done: make(chan struct{}), cancel: cancel}
		c.inflight[key] = cl
		go c.run(loadCtx, key, cl, load)
	}
	cl.waiters++
	c.mu.Unlock()

	select {
	case <-cl.done:
		return cl.val, cl.err
	case <-ctx.Done():
		c.leave(key, cl)
		var zero T
		return zero, ctx.Err()
	}
}

// run performs a shared load and publishes its result.
func (c *Cache[T]) run(ctx context.Context, key string, cl *call[T], load func(context.Context) (T, error)) {
	defer func() {
		// This goroutine is outside net/http's recover: a panic in a parser
		// must fail the request, not stop the server.
		if r := recover(); r != nil {
			cl.err = fmt.Errorf("letterboxd: loading %s panicked: %v", key, r)
		}
		cl.cancel()

		c.mu.Lock()
		if c.inflight[key] == cl {
			delete(c.inflight, key)
		}
		if cl.err == nil {
			c.items[key] = cacheItem[T]{val: cl.val, expires: time.Now().Add(c.ttl)}
			c.sets++
			if c.sets%64 == 0 {
				c.sweepLocked()
			}
		}
		c.mu.Unlock()
		close(cl.done)
	}()
	cl.val, cl.err = load(ctx)
}

// leave removes one waiter from a shared load, and cancels the load when it
// was the last one.
func (c *Cache[T]) leave(key string, cl *call[T]) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cl.waiters--
	if cl.waiters > 0 {
		return
	}
	cl.cancel()
	// A later caller must start a new load, not join the cancelled one.
	if c.inflight[key] == cl {
		delete(c.inflight, key)
	}
}

func (c *Cache[T]) sweepLocked() {
	now := time.Now()
	for k, it := range c.items {
		if now.After(it.expires) {
			delete(c.items, k)
		}
	}
}
