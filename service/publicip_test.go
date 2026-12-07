package service

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakePublicIP drives publicIPCache with a hand-moved clock and answers that
// the test sets, counting the lookups per family.
type fakePublicIP struct {
	mu     sync.Mutex
	clock  time.Time
	v4, v6 string // "" fails the lookup
	gate   chan struct{}
	calls4 atomic.Int32
	calls6 atomic.Int32
}

func (f *fakePublicIP) cache(firstWait time.Duration) *publicIPCache {
	f.clock = time.Unix(1_700_000_000, 0)
	return &publicIPCache{
		firstWait: firstWait,
		now:       func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.clock },
		lookup: func(ctx context.Context, family int) (netip.Addr, error) {
			if f.gate != nil {
				select {
				case <-f.gate:
				case <-ctx.Done():
					return netip.Addr{}, ctx.Err()
				}
			}
			f.mu.Lock()
			ans := f.v4
			if family == 6 {
				f.calls6.Add(1)
				ans = f.v6
			} else {
				f.calls4.Add(1)
			}
			f.mu.Unlock()
			if ans == "" {
				return netip.Addr{}, errors.New("no answer")
			}
			return netip.MustParseAddr(ans), nil
		},
	}
}

func (f *fakePublicIP) advance(d time.Duration) { f.mu.Lock(); f.clock = f.clock.Add(d); f.mu.Unlock() }
func (f *fakePublicIP) set(v4, v6 string)       { f.mu.Lock(); f.v4, f.v6 = v4, v6; f.mu.Unlock() }

// waitIdle waits for a background refresh to finish.
func waitIdle(t *testing.T, c *publicIPCache) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		idle := c.inflight == nil
		c.mu.Unlock()
		if idle {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("refresh never finished")
}

func TestPublicIPFirstCallWaitsThenIsCached(t *testing.T) {
	f := &fakePublicIP{}
	f.set("203.0.113.7", "2001:db8::7")
	c := f.cache(2 * time.Second)

	if v4, v6 := c.get(true); v4 != "203.0.113.7" || v6 != "2001:db8::7" {
		t.Fatalf("first get = %q %q", v4, v6)
	}
	f.advance(publicIPTTL - time.Second)
	f.set("198.51.100.1", "2001:db8::8")
	if v4, v6 := c.get(true); v4 != "203.0.113.7" || v6 != "2001:db8::7" {
		t.Fatalf("within the TTL = %q %q", v4, v6)
	}
	if f.calls4.Load() != 1 || f.calls6.Load() != 1 {
		t.Fatalf("lookups = %d/%d, want 1/1", f.calls4.Load(), f.calls6.Load())
	}
}

// Past the TTL the old address is answered at once and the new one arrives
// with a later call: nothing but the very first call waits on the internet.
func TestPublicIPExpiredIsAnsweredStaleAndRefreshedBehind(t *testing.T) {
	f := &fakePublicIP{}
	f.set("203.0.113.7", "")
	c := f.cache(2 * time.Second)
	c.get(true)

	f.advance(publicIPTTL)
	f.set("198.51.100.1", "")
	f.gate = make(chan struct{})
	start := time.Now()
	if v4, _ := c.get(true); v4 != "203.0.113.7" {
		t.Fatalf("stale get = %q", v4)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatal("an expired entry waited for its refresh")
	}
	// Calls made while the refresh runs share it.
	for i := 0; i < 5; i++ {
		c.get(true)
	}
	close(f.gate)
	waitIdle(t, c)
	if v4, _ := c.get(true); v4 != "198.51.100.1" {
		t.Fatalf("refreshed get = %q", v4)
	}
	if n := f.calls4.Load(); n != 2 {
		t.Fatalf("IPv4 lookups = %d, want 2", n)
	}
}

// A failed refresh keeps the last address found, and the next try comes after
// publicIPRetry, not a whole TTL.
func TestPublicIPFailureKeepsTheLastAddressAndRetriesSooner(t *testing.T) {
	f := &fakePublicIP{}
	f.set("203.0.113.7", "")
	c := f.cache(2 * time.Second)
	c.get(true)

	f.advance(publicIPTTL)
	f.set("", "")
	c.get(true)
	waitIdle(t, c)
	if v4, _ := c.get(true); v4 != "203.0.113.7" {
		t.Fatalf("after a failed refresh = %q", v4)
	}
	f.set("198.51.100.1", "")
	f.advance(publicIPRetry - time.Second)
	c.get(true)
	waitIdle(t, c)
	if n := f.calls4.Load(); n != 2 {
		t.Fatalf("retried before publicIPRetry: %d lookups", n)
	}
	f.advance(time.Second)
	c.get(true)
	waitIdle(t, c)
	if v4, _ := c.get(true); v4 != "198.51.100.1" {
		t.Fatalf("after the retry = %q", v4)
	}
}

// A host without IPv6 fails that half every time. After the first try that
// costs nothing: no call waits for it, and it is asked again only every
// publicIPRetry, independently of the IPv4 TTL.
func TestPublicIPMissingIPv6DoesNotWaitOrHammer(t *testing.T) {
	f := &fakePublicIP{}
	f.set("203.0.113.7", "")
	c := f.cache(2 * time.Second)
	if v4, v6 := c.get(true); v4 != "203.0.113.7" || v6 != "" {
		t.Fatalf("first get = %q %q", v4, v6)
	}
	f.advance(publicIPRetry)
	f.gate = make(chan struct{})
	start := time.Now()
	c.get(true)
	if time.Since(start) > 500*time.Millisecond {
		t.Fatal("waited on an IPv6 retry")
	}
	close(f.gate)
	waitIdle(t, c)
	if f.calls4.Load() != 1 || f.calls6.Load() != 2 {
		t.Fatalf("lookups = %d/%d, want 1/2", f.calls4.Load(), f.calls6.Load())
	}
}

// The first call's wait is bounded: a lookup that hangs answers "" in time.
func TestPublicIPFirstWaitIsBounded(t *testing.T) {
	f := &fakePublicIP{gate: make(chan struct{})}
	f.set("203.0.113.7", "2001:db8::7")
	c := f.cache(50 * time.Millisecond)
	start := time.Now()
	if v4, v6 := c.get(true); v4 != "" || v6 != "" {
		t.Fatalf("got %q %q from a hung lookup", v4, v6)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("first wait not bounded: %s", time.Since(start))
	}
	close(f.gate)
	waitIdle(t, c)
	if v4, _ := c.get(true); v4 != "203.0.113.7" {
		t.Fatalf("after the lookup finished = %q", v4)
	}
}

// Without wait -- the websocket hub's call, whose one sampling loop serves
// every subscriber -- not even the first call waits: it starts the lookup and
// answers from the empty cache, and a later call has the result.
func TestPublicIPWithoutWaitNeverWaits(t *testing.T) {
	f := &fakePublicIP{gate: make(chan struct{})}
	f.set("203.0.113.7", "")
	c := f.cache(5 * time.Second)
	start := time.Now()
	if v4, _ := c.get(false); v4 != "" {
		t.Fatalf("got %q before the lookup finished", v4)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("a no-wait call waited %s", time.Since(start))
	}
	// A waiting call made meanwhile still waits for the lookup the no-wait
	// call started, rather than answering blank.
	got := make(chan string)
	go func() { v4, _ := c.get(true); got <- v4 }()
	time.Sleep(20 * time.Millisecond)
	close(f.gate)
	if v4 := <-got; v4 != "203.0.113.7" {
		t.Fatalf("waiting call = %q", v4)
	}
	if n := f.calls4.Load(); n != 1 {
		t.Fatalf("IPv4 lookups = %d, want 1 (shared)", n)
	}
}

// The default wait outlasts the lookup it waits for, so a lookup that answers
// just before its own deadline is not answered blank (and the home page, which
// asks once, does not keep the interface address).
func TestPublicIPFirstWaitOutlastsTheLookup(t *testing.T) {
	if publicIPFirstWait <= publicIPLookupTimeout {
		t.Fatalf("publicIPFirstWait %s does not outlast publicIPLookupTimeout %s", publicIPFirstWait, publicIPLookupTimeout)
	}
	if publicIPs.firstWait != publicIPFirstWait {
		t.Fatalf("the cache waits %s, not publicIPFirstWait", publicIPs.firstWait)
	}
}
