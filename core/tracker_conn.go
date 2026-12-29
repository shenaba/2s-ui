package core

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shenaba/2s-ui/core/proxyheader"

	"github.com/gofrs/uuid/v5"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/common/network"
)

// ConnGate reports whether a freshly routed connection may proceed. The panel
// installs one to enforce per-client IP limits; the deny state behind it is
// policy that has to outlive a core restart, so it lives in the service layer
// and is reached through the package-level gate below rather than being copied
// into each tracker.
type ConnGate func(user string, source netip.Addr) bool

var connGate atomic.Pointer[ConnGate]

// SetConnGate installs (or with a nil gate, removes) the connection gate. It is
// read per connection instead of captured in NewConnTracker so that installing
// it never has to be ordered against core startup: Box, and with it every
// tracker, is rebuilt from scratch on each Start.
func SetConnGate(gate ConnGate) {
	if gate == nil {
		connGate.Store(nil)
		return
	}
	connGate.Store(&gate)
}

func gateAllows(user string, source netip.Addr) bool {
	gate := connGate.Load()
	if gate == nil {
		return true
	}
	return (*gate)(user, source)
}

var ipLimitActive atomic.Bool

// SetIPLimitActive tells the trackers whether any client currently has an IP
// limit. When none does, lastActive has no reader -- planIPLimit only looks at
// clients with limit_ip > 0 -- so stamping it on every read and write would be
// a clock call per packet that nothing consumes.
//
// Switching this on leaves already-established connections reporting their
// creation time until their next read, so the first scan afterwards may see
// them as idle. That errs towards not counting a connection rather than
// evicting a live one, and corrects itself on the following scan.
func SetIPLimitActive(active bool) {
	ipLimitActive.Store(active)
}

// IPLimitActive reports whether lastActive is being stamped at all. Readers of
// IPWindow.LastSeen need it: with no limit anywhere the field never moves off
// the connection's creation time, so an idle test against it measures age, not
// inactivity.
func IPLimitActive() bool {
	return ipLimitActive.Load()
}

// IPv6IdentityPrefixBits is how much of an IPv6 address identifies one
// subscriber. This is policy rather than mechanism -- /128 lets a single SLAAC
// host exhaust any limit through address rotation, /48 would hold an entire
// site to one slot -- but unlike the ban list it cannot live in the service
// layer: the normalized address is the map key every later stage groups on, so
// it has to be decided at track time. Change the trade-off here.
//
// Exported because anything displaying a normalized v6 address has to say which
// prefix it stands for: the bare masked address is one no client ever used.
const IPv6IdentityPrefixBits = 64

// normalizeSrc reduces a source address to the identity an IP limit counts.
//
// Unmap first: the same v4 client can surface as 1.2.3.4 on one path and
// ::ffff:1.2.3.4 on another, and counting those separately would let a single
// phone exhaust a limit of two on its own.
//
// Then mask v6 to /64. SLAAC privacy extensions hand one host a rotating set of
// addresses inside its prefix, so an unmasked count is effectively unbounded
// per device. The cost is that distinct devices behind one /64 count as one --
// which is already what happens to every device behind one IPv4 NAT, so this
// keeps the two families consistent instead of introducing a new asymmetry.
func normalizeSrc(addr netip.Addr) netip.Addr {
	addr = addr.Unmap()
	if !addr.Is6() {
		return addr
	}
	prefix, err := addr.Prefix(IPv6IdentityPrefixBits)
	if err != nil {
		return addr
	}
	return prefix.Addr()
}

// IPWindow is one source IP's liveness window for a user, expressed in the
// owning tracker's monotonic basis (see ConnTracker.epoch).
type IPWindow struct {
	FirstSeen int64
	LastSeen  int64
}

type ConnectionInfo struct {
	ID         string
	Conn       net.Conn
	PacketConn network.PacketConn
	Inbound    string
	User       string
	Type       string // "tcp" or "udp"

	// Source is the normalized client address, invalid when the inbound routed
	// by domain rather than IP. CreatedAt and lastActive are nanoseconds since
	// the owning tracker's epoch: a monotonic basis, so an NTP step cannot
	// reorder who connected first.
	Source     netip.Addr
	CreatedAt  int64
	lastActive atomic.Int64

	// What the sessions list shows, captured once at routing time and never
	// written again, so a snapshot can read them without the tracker lock.
	// RawSource is the address as it arrived, port included: Source above is
	// the masked identity, and a masked v6 address is one no client ever used.
	RawSource   M.Socksaddr
	Destination M.Socksaddr
	Domain      string
	Outbound    string
	Rule        string

	// Bytes moved on this connection, from the client's point of view: up is
	// what was read from it, down what was written to it -- the same split the
	// stats tracker counts in.
	up   atomic.Int64
	down atomic.Int64
}

// SessionInfo is one live routed connection as the API hands it out.
type SessionInfo struct {
	ID          string `json:"id"`
	Inbound     string `json:"inbound,omitempty"`
	User        string `json:"user,omitempty"`
	Outbound    string `json:"outbound,omitempty"`
	Network     string `json:"network"`
	Source      string `json:"source,omitempty"`
	Destination string `json:"destination,omitempty"`
	Domain      string `json:"domain,omitempty"`
	Rule        string `json:"rule,omitempty"`
	// CreatedAt is wall-clock unix seconds, for display only.
	CreatedAt int64 `json:"createdAt"`
	Upload    int64 `json:"up"`
	Download  int64 `json:"down"`
	// Node is set by a master merging the list a node returned; this package
	// never fills it.
	Node string `json:"node,omitempty"`
}

// Every tracker gets a distinct generation so readers can tell that the one
// they are looking at is not the one they saw last time. Comparing timestamps
// instead would miss the common case: a core that ran briefly before crashing
// leaves a small reading behind, and the replacement passes it within seconds.
var trackerGeneration atomic.Uint64

type ConnTracker struct {
	access      sync.Mutex
	connections map[string]*ConnectionInfo
	epoch       time.Time
	generation  uint64
	// route tells proxyheader.GuardDial how the outbound a connection is
	// dialed through reaches its destination. Set by the box that owns the
	// tracker, before it routes anything; nil in a bare tracker, which
	// GuardDial then treats as dialing through some unknown server.
	route func(adapter.Outbound) proxyheader.Route
	// fallback reports whether a destination is one of an inbound's
	// configured fallback addresses: a connection routed there without a
	// user is the operator's dial, not a client's (proxyheader.Route).
	fallback func(inbound string, destination M.Socksaddr) bool
}

func NewConnTracker() *ConnTracker {
	return &ConnTracker{
		connections: make(map[string]*ConnectionInfo),
		epoch:       time.Now(),
		generation:  trackerGeneration.Add(1),
	}
}

// Generation identifies this tracker instance. Box is rebuilt on every core
// Start, so a caller holding state derived from the previous tracker's clock
// can use this to notice that the basis changed and discard it.
func (c *ConnTracker) Generation() uint64 {
	return c.generation
}

func (c *ConnTracker) monoNow() int64 {
	return int64(time.Since(c.epoch))
}

// touch records data-plane activity, skipping the clock call entirely when no
// client has an IP limit -- see SetIPLimitActive.
func (c *ConnTracker) touch(info *ConnectionInfo) {
	if !ipLimitActive.Load() {
		return
	}
	info.lastActive.Store(c.monoNow())
}

// admit applies the gate to a new connection. Unauthenticated inbounds (dns,
// direct) carry no user, and a gate keyed on "" would deny all of them at once,
// so those always pass.
func (c *ConnTracker) admit(user string, source netip.Addr) bool {
	if user == "" || !source.IsValid() {
		return true
	}
	return gateAllows(user, source)
}

func (c *ConnTracker) Reset() {
	for _, info := range c.takeConnections(nil) {
		closeTrackedConnection(info)
	}
}

func (c *ConnTracker) generateConnectionID() string {
	return uuid.Must(uuid.NewV4()).String()
}

// Closing the connection is the only way a tracker can refuse one: sing-box
// hands our return value straight to the outbound handler and has no reject
// path, so the outbound still dials once before the copy fails. Refusing at the
// inbound instead would mean editing the protocol copies in core/protocol/,
// which have to stay verbatim against upstream.
func (c *ConnTracker) RoutedConnection(ctx context.Context, conn net.Conn, metadata adapter.InboundContext, matchedRule adapter.Rule, matchOutbound adapter.Outbound) net.Conn {
	source := normalizeSrc(metadata.Source.Addr)
	if !c.admit(metadata.User, source) {
		_ = conn.Close()
		return conn
	}

	connInfo := c.newConnectionInfo(metadata, source, network.NetworkTCP)
	connInfo.Conn = conn
	fillDisplay(connInfo, metadata, matchedRule, matchOutbound)
	c.trackRoutedConnection(ctx, connInfo)

	wrapped := c.createWrappedConn(conn, connInfo)
	// The outbound the router will dial: the last of the chain it has already
	// resolved, groups included. Looked at only when the dial is reported, so
	// that a guard switched on in between still gets it right, and a panel
	// without PROXY protocol pays nothing for it.
	wrapped.outbound = matchOutbound
	if chain := metadata.OutboundChain; len(chain) > 0 {
		wrapped.outbound = chain[len(chain)-1]
	}
	return wrapped
}

func (c *ConnTracker) RoutedPacketConnection(ctx context.Context, conn network.PacketConn, metadata adapter.InboundContext, matchedRule adapter.Rule, matchOutbound adapter.Outbound) network.PacketConn {
	source := normalizeSrc(metadata.Source.Addr)
	if !c.admit(metadata.User, source) {
		_ = conn.Close()
		return conn
	}

	connInfo := c.newConnectionInfo(metadata, source, network.NetworkUDP)
	connInfo.PacketConn = conn
	fillDisplay(connInfo, metadata, matchedRule, matchOutbound)
	c.trackRoutedConnection(ctx, connInfo)

	return c.createWrappedPacketConn(conn, connInfo)
}

func (c *ConnTracker) newConnectionInfo(metadata adapter.InboundContext, source netip.Addr, kind string) *ConnectionInfo {
	now := c.monoNow()
	info := &ConnectionInfo{
		ID: c.generateConnectionID(), Inbound: metadata.Inbound, User: metadata.User,
		Type: kind, Source: source, CreatedAt: now,
	}
	info.lastActive.Store(now)
	return info
}

// Replace the pre-routing entry atomically when the same authenticated
// inbound goes through the usual routed path. Detour entries with a different
// inbound or user stay closable by the owner of that layer.
func (c *ConnTracker) trackRoutedConnection(ctx context.Context, info *ConnectionInfo) {
	early := accountingEntryFrom(ctx).forConnection(info.User, info.Inbound)
	if early == nil {
		c.trackConnection(info.ID, info)
	} else {
		c.access.Lock()
		if _, stillOpen := c.connections[early.ID]; !stillOpen {
			c.access.Unlock()
			return // closed while route matching
		}
		delete(c.connections, early.ID)
		info.CreatedAt = early.CreatedAt
		info.lastActive.Store(early.lastActive.Load())
		c.connections[info.ID] = info
		c.access.Unlock()
	}
	// Once per admitted TCP stream or UDP association, before the first
	// byte is relayed. Never record the pre-routing accounting entry.
	recordRoute(info)
}

// fillDisplay records what the sessions list shows about a connection. The
// router fills RouteRule and RouteOutbound just before it calls the trackers,
// so those are reused rather than formatted again: a rule's String() is not
// free, and this runs per connection.
func fillDisplay(info *ConnectionInfo, metadata adapter.InboundContext, matchedRule adapter.Rule, matchOutbound adapter.Outbound) {
	info.RawSource = metadata.Source
	info.Destination = metadata.Destination
	// What sniffing found wins, the same precedence as the clash API: the
	// destination is only a name when the client happened to send one.
	info.Domain = metadata.Domain
	if info.Domain == "" {
		info.Domain = metadata.Destination.Fqdn
	}
	info.Outbound = metadata.RouteOutbound
	if info.Outbound == "" && matchOutbound != nil {
		info.Outbound = matchOutbound.Tag()
	}
	info.Rule = metadata.RouteRule
	if info.Rule == "" && matchedRule != nil {
		info.Rule = matchedRule.String()
	}
}

// Sessions snapshots the live connections want accepts (nil means all).
//
// Only the pointer list is taken under the lock: formatting every address on
// a busy server takes milliseconds, and this mutex is the one every connection
// setup and teardown takes. The fields read afterwards are written once before
// the connection is tracked, and the counters are atomic.
func (c *ConnTracker) Sessions(want func(info *ConnectionInfo) bool) []SessionInfo {
	c.access.Lock()
	live := make([]*ConnectionInfo, 0, len(c.connections))
	for _, connInfo := range c.connections {
		if want == nil || want(connInfo) {
			live = append(live, connInfo)
		}
	}
	c.access.Unlock()

	sessions := make([]SessionInfo, 0, len(live))
	for _, info := range live {
		session := SessionInfo{
			ID:        info.ID,
			Inbound:   info.Inbound,
			User:      info.User,
			Outbound:  info.Outbound,
			Network:   info.Type,
			Domain:    info.Domain,
			Rule:      info.Rule,
			CreatedAt: c.epoch.Add(time.Duration(info.CreatedAt)).Unix(),
			Upload:    info.up.Load(),
			Download:  info.down.Load(),
		}
		if info.RawSource.IsValid() {
			session.Source = info.RawSource.String()
		}
		if info.Destination.IsValid() {
			session.Destination = info.Destination.String()
		}
		sessions = append(sessions, session)
	}
	return sessions
}

// CloseConnByUser closes every routed connection of one user, and reports the
// inbounds they were on. That is all it can do: a multiplex or QUIC session
// keeps serving new streams after its routed connections are gone, which is
// what Core.DisconnectUser is for.
//
// The inbounds come out of the same pass on purpose. They are the only sign of
// where the user is connected, and collecting them separately would walk every
// connection a second time under the lock each connection setup takes.
func (c *ConnTracker) CloseConnByUser(user string) (closed int, inbounds map[string]struct{}) {
	inbounds = make(map[string]struct{})
	if user == "" {
		return 0, inbounds
	}
	connections := c.takeConnections(func(info *ConnectionInfo) bool { return info.User == user })
	for _, info := range connections {
		if info.Inbound != "" {
			inbounds[info.Inbound] = struct{}{}
		}
		closeTrackedConnection(info)
	}
	return len(connections), inbounds
}

// UserIPs snapshots the live source IPs of every user want accepts, returning
// now in the same monotonic basis as the windows so a caller never mixes
// clocks. The maps are freshly built because the caller reads them on a cron
// goroutine, well after the tracker lock is gone.
//
// want filters (nil means every user) because this runs under the mutex that
// every connection setup and teardown takes: the walk over c.connections is
// unavoidable, but building a nested map for each of hundreds of users when the
// caller wants one of them is allocation held against the data plane. Both
// callers know exactly which names they need.
func (c *ConnTracker) UserIPs(want func(user string) bool) (map[string]map[netip.Addr]IPWindow, int64) {
	c.access.Lock()
	defer c.access.Unlock()

	users := make(map[string]map[netip.Addr]IPWindow)
	for _, connInfo := range c.connections {
		if connInfo.User == "" || !connInfo.Source.IsValid() {
			continue
		}
		if want != nil && !want(connInfo.User) {
			continue
		}
		ips, ok := users[connInfo.User]
		if !ok {
			ips = make(map[netip.Addr]IPWindow)
			users[connInfo.User] = ips
		}
		lastActive := connInfo.lastActive.Load()
		window, seen := ips[connInfo.Source]
		if !seen {
			ips[connInfo.Source] = IPWindow{FirstSeen: connInfo.CreatedAt, LastSeen: lastActive}
			continue
		}
		if connInfo.CreatedAt < window.FirstSeen {
			window.FirstSeen = connInfo.CreatedAt
		}
		if lastActive > window.LastSeen {
			window.LastSeen = lastActive
		}
		ips[connInfo.Source] = window
	}
	return users, c.monoNow()
}

// CloseConnByUserIPs closes every tracked connection whose (user, source IP)
// pair appears in drop. Unlike CloseConnByInboundUsers this takes a drop set
// rather than a keep set: the caller has already decided exactly which IPs lose
// their slot, and inverting that would force it to enumerate everyone staying.
func (c *ConnTracker) CloseConnByUserIPs(drop map[string]map[netip.Addr]struct{}) int {
	return c.closeConnections(func(info *ConnectionInfo) bool {
		_, ok := drop[info.User][info.Source]
		return ok
	})
}

func (c *ConnTracker) CloseConnByInbound(inbound string) int {
	return c.closeConnections(func(info *ConnectionInfo) bool { return info.Inbound == inbound })
}

func (c *ConnTracker) CloseConnByInboundUsers(inbound string, keepUsers map[string]struct{}) int {
	return c.closeConnections(func(info *ConnectionInfo) bool {
		if info.Inbound != inbound {
			return false
		}
		_, keep := keepUsers[info.User]
		return !keep
	})
}

// A routed/detoured connection can contain another tracked layer. Close
// stops I/O and can untrack those layers, so never call it with access held.
func (c *ConnTracker) closeConnections(want func(*ConnectionInfo) bool) int {
	connections := c.takeConnections(want)
	for _, info := range connections {
		closeTrackedConnection(info)
	}
	return len(connections)
}

func (c *ConnTracker) takeConnections(want func(*ConnectionInfo) bool) []*ConnectionInfo {
	c.access.Lock()
	defer c.access.Unlock()
	var connections []*ConnectionInfo
	for id, info := range c.connections {
		if want == nil || want(info) {
			connections = append(connections, info)
			delete(c.connections, id)
		}
	}
	return connections
}

func closeTrackedConnection(info *ConnectionInfo) {
	if info.Conn != nil {
		_ = info.Conn.Close()
	}
	if info.PacketConn != nil {
		_ = info.PacketConn.Close()
	}
}

func (c *ConnTracker) trackConnection(connID string, connInfo *ConnectionInfo) {
	c.access.Lock()
	defer c.access.Unlock()
	c.connections[connID] = connInfo
}

func (c *ConnTracker) untrackConnection(connID string) {
	c.access.Lock()
	defer c.access.Unlock()
	delete(c.connections, connID)
}

// shouldUntrackIOErr reports whether err indicates the connection is done (peer closed, reset, etc.).
func shouldUntrackIOErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return !ne.Temporary()
	}
	return true
}

// The wrappers hold the ConnectionInfo rather than its id: touching lastActive
// on every read would otherwise mean taking the tracker mutex to look the entry
// up, on the hottest path there is.
func (c *ConnTracker) createWrappedConn(conn net.Conn, info *ConnectionInfo) *wrappedConn {
	return &wrappedConn{
		Conn:    conn,
		tracker: c,
		info:    info,
	}
}

func (c *ConnTracker) createWrappedPacketConn(conn network.PacketConn, info *ConnectionInfo) *wrappedPacketConn {
	return &wrappedPacketConn{
		PacketConn: conn,
		tracker:    c,
		info:       info,
	}
}

type wrappedConn struct {
	net.Conn
	tracker     *ConnTracker
	info        *ConnectionInfo
	untrackOnce sync.Once
	// outbound is the one this connection is dialed through, for
	// proxyheader.GuardDial. Written before the wrapper is handed out.
	outbound      adapter.Outbound
	beforeRouting bool
}

func (w *wrappedConn) doUntrack() {
	w.untrackOnce.Do(func() {
		w.tracker.untrackConnection(w.info.ID)
	})
}

// ConnHandshakeSuccess is how the connection manager hands over the outbound
// it just dialed for this connection, before it relays a byte: the one place
// the core sees both ends of a client's connection. proxyheader is told about
// it, so a client cannot loop back into a PROXY-enabled inbound and speak as
// its front (#260). Then it is passed on to whatever the wrapped connection
// does with it, as it was before this wrapper took it.
func (w *wrappedConn) ConnHandshakeSuccess(remote net.Conn) error {
	// Off, nothing to guard -- and nothing it could have reached: an inbound
	// that reads headers switches the guard on before it listens.
	if w.beforeRouting || !proxyheader.InUse() {
		return network.ReportConnHandshakeSuccess(w.Conn, remote)
	}
	var route func() proxyheader.Route
	if w.tracker.route != nil && w.outbound != nil {
		route = func() proxyheader.Route {
			r := w.tracker.route(w.outbound)
			// A fallback: no user, because it failed authentication, sent
			// where the operator configured.
			r.Fallback = w.info.User == "" && w.tracker.fallback != nil && w.tracker.fallback(w.info.Inbound, w.info.Destination)
			return r
		}
	}
	if err := proxyheader.GuardDial(remote, w.info.Destination, route); err != nil {
		return err
	}
	return network.ReportConnHandshakeSuccess(w.Conn, remote)
}

func (w *wrappedConn) Read(b []byte) (int, error) {
	n, err := w.Conn.Read(b)
	if n > 0 {
		w.info.up.Add(int64(n))
		w.tracker.touch(w.info)
	}
	if shouldUntrackIOErr(err) {
		w.doUntrack()
	}
	return n, err
}

func (w *wrappedConn) Write(b []byte) (int, error) {
	n, err := w.Conn.Write(b)
	if n > 0 {
		w.info.down.Add(int64(n))
		w.tracker.touch(w.info)
	}
	if err != nil && shouldUntrackIOErr(err) {
		w.doUntrack()
	}
	return n, err
}

func (w *wrappedConn) Close() error {
	w.doUntrack()
	return w.Conn.Close()
}

func (w *wrappedConn) Upstream() any {
	return w.Conn
}

type wrappedPacketConn struct {
	network.PacketConn
	tracker     *ConnTracker
	info        *ConnectionInfo
	untrackOnce sync.Once
}

func (w *wrappedPacketConn) doUntrack() {
	w.untrackOnce.Do(func() {
		w.tracker.untrackConnection(w.info.ID)
	})
}

func (w *wrappedPacketConn) ReadPacket(buffer *buf.Buffer) (destination M.Socksaddr, err error) {
	dest, err := w.PacketConn.ReadPacket(buffer)
	if err == nil {
		w.info.up.Add(int64(buffer.Len()))
		w.tracker.touch(w.info)
	}
	if shouldUntrackIOErr(err) {
		w.doUntrack()
	}
	return dest, err
}

func (w *wrappedPacketConn) WritePacket(buffer *buf.Buffer, destination M.Socksaddr) error {
	// Measured before the write: a successful WritePacket releases the buffer.
	n := buffer.Len()
	err := w.PacketConn.WritePacket(buffer, destination)
	if err == nil {
		w.info.down.Add(int64(n))
		w.tracker.touch(w.info)
	}
	if err != nil && shouldUntrackIOErr(err) {
		w.doUntrack()
	}
	return err
}

func (w *wrappedPacketConn) Close() error {
	w.doUntrack()
	return w.PacketConn.Close()
}

func (w *wrappedPacketConn) Upstream() any {
	return w.PacketConn
}

// RoutedFlow is sing-box 1.14's hook for tracking a TUN flow. The panel tracks
// connections, not flows -- nil opts this tracker out without affecting the
// connection tracking above.
func (t *ConnTracker) RoutedFlow(ctx context.Context, metadata adapter.InboundContext, matchedRule adapter.Rule, matchOutbound adapter.Outbound) tun.FlowTracker {
	return nil
}
