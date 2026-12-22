package core

import (
	"context"
	"net"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing/common/bufio"
	N "github.com/sagernet/sing/common/network"
)

// sing-box's post-routing tracker only runs when a flow is handed to an
// outbound. Enter authenticated connections here so DNS handled by the
// router itself and the originating layer of an inbound detour are counted
// and can be closed before they have ever reached an outbound.
type accountingRouter struct {
	adapter.Router
	stats *StatsTracker
	conns *ConnTracker
}

type accountingKey struct{}

type accountingEntry struct {
	info *ConnectionInfo
	prev *accountingEntry
}

func accountingEntryFrom(ctx context.Context) *accountingEntry {
	entry, _ := ctx.Value(accountingKey{}).(*accountingEntry)
	return entry
}

func (e *accountingEntry) countsUser(user string) bool {
	for ; e != nil; e = e.prev {
		if e.info.User == user {
			return true
		}
	}
	return false
}

func (e *accountingEntry) countsInbound(inbound string) bool {
	for ; e != nil; e = e.prev {
		if e.info.Inbound == inbound {
			return true
		}
	}
	return false
}

func (e *accountingEntry) forConnection(user, inbound string) *ConnectionInfo {
	for ; e != nil; e = e.prev {
		if e.info.User == user && e.info.Inbound == inbound {
			return e.info
		}
	}
	return nil
}

func (r *accountingRouter) enter(ctx context.Context, metadata adapter.InboundContext, network string) (context.Context, *ConnectionInfo) {
	if metadata.User == "" {
		return ctx, nil
	}
	prev := accountingEntryFrom(ctx)
	if prev.forConnection(metadata.User, metadata.Inbound) != nil {
		return ctx, nil
	}
	info := r.conns.newConnectionInfo(metadata, normalizeSrc(metadata.Source.Addr), network)
	fillDisplay(info, metadata, nil, nil)
	return context.WithValue(ctx, accountingKey{}, &accountingEntry{info: info, prev: prev}), info
}

func (r *accountingRouter) enterStream(ctx context.Context, conn net.Conn, metadata adapter.InboundContext) (context.Context, net.Conn, bool) {
	prev := accountingEntryFrom(ctx)
	next, info := r.enter(ctx, metadata, N.NetworkTCP)
	if info == nil {
		return ctx, conn, true
	}
	if !r.conns.admit(info.User, info.Source) {
		return ctx, conn, false
	}
	inbound := info.Inbound
	if prev.countsInbound(inbound) {
		inbound = ""
	}
	read, write, _ := r.stats.getReadCounters(inbound, "", info.User, "", prev.countsUser(info.User))
	info.Conn = conn
	wrapped := r.conns.createWrappedConn(bufio.NewInt64CounterConn(conn, read, write), info)
	wrapped.beforeRouting = true
	r.conns.trackConnection(info.ID, info)
	return next, wrapped, true
}

func (r *accountingRouter) enterPacket(ctx context.Context, conn N.PacketConn, metadata adapter.InboundContext) (context.Context, N.PacketConn, bool) {
	prev := accountingEntryFrom(ctx)
	next, info := r.enter(ctx, metadata, N.NetworkUDP)
	if info == nil {
		return ctx, conn, true
	}
	if !r.conns.admit(info.User, info.Source) {
		return ctx, conn, false
	}
	inbound := info.Inbound
	if prev.countsInbound(inbound) {
		inbound = ""
	}
	read, write, _ := r.stats.getReadCounters(inbound, "", info.User, "", prev.countsUser(info.User))
	info.PacketConn = conn
	wrapped := r.conns.createWrappedPacketConn(bufio.NewInt64CounterPacketConn(conn, read, nil, write, nil), info)
	r.conns.trackConnection(info.ID, info)
	return next, wrapped, true
}

func (r *accountingRouter) RouteConnection(ctx context.Context, conn net.Conn, metadata adapter.InboundContext) error {
	ctx, conn, ok := r.enterStream(ctx, conn, metadata)
	if !ok {
		_ = conn.Close()
		return net.ErrClosed
	}
	return r.Router.RouteConnection(ctx, conn, metadata)
}

func (r *accountingRouter) RoutePacketConnection(ctx context.Context, conn N.PacketConn, metadata adapter.InboundContext) error {
	ctx, conn, ok := r.enterPacket(ctx, conn, metadata)
	if !ok {
		_ = conn.Close()
		return net.ErrClosed
	}
	return r.Router.RoutePacketConnection(ctx, conn, metadata)
}

func (r *accountingRouter) RouteConnectionEx(ctx context.Context, conn net.Conn, metadata adapter.InboundContext, onClose N.CloseHandlerFunc) {
	ctx, conn, ok := r.enterStream(ctx, conn, metadata)
	if !ok {
		N.CloseOnHandshakeFailure(conn, onClose, net.ErrClosed)
		return
	}
	r.Router.RouteConnectionEx(ctx, conn, metadata, onClose)
}

func (r *accountingRouter) RoutePacketConnectionEx(ctx context.Context, conn N.PacketConn, metadata adapter.InboundContext, onClose N.CloseHandlerFunc) {
	ctx, conn, ok := r.enterPacket(ctx, conn, metadata)
	if !ok {
		N.CloseOnHandshakeFailure(conn, onClose, net.ErrClosed)
		return
	}
	r.Router.RoutePacketConnectionEx(ctx, conn, metadata, onClose)
}
