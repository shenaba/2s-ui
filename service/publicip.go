package service

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/util"
)

// The home page shows the address the host is reached on from the internet
// (#345). The interfaces cannot say what that is behind a NAT -- a cloud VM's
// only IPv4 on them is usually a 10.x -- so it is asked of outside services
// (util.LookupPublicIP), and remembered here.
//
// It is its own status resource ("pubip"), not part of "sys", on purpose: a
// master asks each of its nodes for "sys" every five seconds (NodeService
// probe), and that must neither wait on the internet nor make every node look
// itself up when nobody is looking at its home page.
const (
	// publicIPTTL is how long a found address is believed. An address that
	// changes shows the new one within this.
	publicIPTTL = time.Hour
	// publicIPRetry is how long a failed lookup waits before the next one. A
	// host without IPv6 fails that half every time, so this is how often it
	// asks for nothing.
	publicIPRetry = 10 * time.Minute
	// publicIPLookupTimeout bounds one lookup of both families.
	publicIPLookupTimeout = 5 * time.Second
	// publicIPFirstWait outlasts the lookup it waits for: a wait that gave up
	// first would answer "" for an address found a moment later, and the home
	// page asks once.
	publicIPFirstWait = publicIPLookupTimeout + time.Second
)

type publicIPEntry struct {
	addr  string    // the last address found; kept through failed refreshes
	next  time.Time // when to look again
	tried bool      // a lookup has finished at least once
}

type publicIPCache struct {
	mu       sync.Mutex
	v4, v6   publicIPEntry
	inflight chan struct{} // closed when the running lookup finishes
	// firstWait is how long a caller waits for a family nobody has looked up
	// yet. Afterwards an expired entry is answered stale and refreshed behind.
	firstWait time.Duration
	lookup    func(ctx context.Context, family int) (netip.Addr, error)
	now       func() time.Time
}

var publicIPs = &publicIPCache{
	firstWait: publicIPFirstWait,
	lookup: func(ctx context.Context, family int) (netip.Addr, error) {
		return util.LookupPublicIP(ctx, family, util.PublicIPServices)
	},
	now: time.Now,
}

// get returns the public IPv4 and IPv6, "" for a family not found, starting a
// lookup when one is due. With wait, a call made before the first lookup of a
// family has finished waits for it (up to firstWait); otherwise, and always
// after that, it answers from the cache. One lookup runs at a time, and every
// call made meanwhile shares it.
func (c *publicIPCache) get(wait bool) (ipv4, ipv6 string) {
	c.mu.Lock()
	now := c.now()
	due4, due6 := !now.Before(c.v4.next), !now.Before(c.v6.next)
	done := c.inflight
	if done == nil && (due4 || due6) {
		done = make(chan struct{})
		c.inflight = done
		go c.refresh(done, due4, due6)
	}
	first := !c.v4.tried || !c.v6.tried
	c.mu.Unlock()

	if wait && first && done != nil {
		timer := time.NewTimer(c.firstWait)
		select {
		case <-done:
		case <-timer.C:
		}
		timer.Stop()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.v4.addr, c.v6.addr
}

func (c *publicIPCache) refresh(done chan struct{}, due4, due6 bool) {
	ctx, cancel := context.WithTimeout(context.Background(), publicIPLookupTimeout)
	defer cancel()
	var wg sync.WaitGroup
	var a4, a6 netip.Addr
	var e4, e6 error
	if due4 {
		wg.Add(1)
		go func() { defer wg.Done(); a4, e4 = c.lookup(ctx, 4) }()
	}
	if due6 {
		wg.Add(1)
		go func() { defer wg.Done(); a6, e6 = c.lookup(ctx, 6) }()
	}
	wg.Wait()

	c.mu.Lock()
	now := c.now()
	if due4 {
		c.v4.settle(a4, e4, now)
	}
	if due6 {
		c.v6.settle(a6, e6, now)
	}
	c.inflight = nil
	c.mu.Unlock()
	close(done)
	// IPv6 failing is the normal case on most hosts and says nothing.
	if e4 != nil {
		logger.Debug("public IPv4 lookup: ", e4)
	}
}

func (e *publicIPEntry) settle(addr netip.Addr, err error, now time.Time) {
	e.tried = true
	if err != nil {
		e.next = now.Add(publicIPRetry)
		return
	}
	e.addr = addr.String()
	e.next = now.Add(publicIPTTL)
}

// GetPublicIP is the "pubip" status resource. It never waits: GetStatus also
// serves the websocket hub, whose one sampling loop feeds every subscriber, so
// a wait there would stall all of their pushes. A caller that can afford to
// wait for the first lookup calls WaitPublicIP first.
func (s *ServerService) GetPublicIP() map[string]string {
	v4, v6 := publicIPs.get(false)
	return map[string]string{"ipv4": v4, "ipv6": v6}
}

// WaitPublicIP waits, up to publicIPFirstWait and only while no lookup has
// finished yet, for the public addresses to be known. The HTTP status handler
// calls it so the home page's one request gets an answer, not a blank.
func (s *ServerService) WaitPublicIP() {
	publicIPs.get(true)
}
