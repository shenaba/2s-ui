package core

import (
	"context"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

func TestPreRoutingAccountingStream(t *testing.T) {
	for _, routed := range []bool{false, true} {
		name := "local handler"
		if routed {
			name = "regular outbound"
		}
		t.Run(name, func(t *testing.T) {
			stats, conns := NewStatsTracker(), NewConnTracker()
			r := &accountingRouter{stats: stats, conns: conns}
			near, far := net.Pipe()
			t.Cleanup(func() {
				_ = near.Close()
				_ = far.Close()
			})
			meta := adapter.InboundContext{User: "alice", Inbound: "test-inbound", Source: M.Socksaddr{Addr: netip.MustParseAddr("192.0.2.10")}}
			ctx, conn, ok := r.enterStream(context.Background(), near, meta)
			if !ok {
				t.Fatal("authenticated stream refused")
			}
			if routed {
				meta.RouteOutbound = "test-outbound"
				conn = stats.RoutedConnection(ctx, conn, meta, nil, nil)
				conn = conns.RoutedConnection(ctx, conn, meta, nil, nil)
			}
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			_ = far.SetDeadline(time.Now().Add(time.Second))
			done := make(chan error, 1)
			go func() {
				_, err := far.Write([]byte("req"))
				if err == nil {
					_, err = io.ReadFull(far, make([]byte, 2))
				}
				done <- err
			}()
			if _, err := io.ReadFull(conn, make([]byte, 3)); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Write([]byte("ok")); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			assertAccountingTotals(t, stats)
			sessions := conns.Sessions(nil)
			if len(sessions) != 1 || sessions[0].User != meta.User || sessions[0].Inbound != meta.Inbound ||
				sessions[0].Upload != 3 || sessions[0].Download != 2 || sessions[0].Outbound != meta.RouteOutbound {
				t.Fatalf("unexpected session state: %+v", sessions)
			}
			if closed, _ := conns.CloseConnByUser(meta.User); closed != 1 {
				t.Fatalf("closed %d connections, want 1", closed)
			}
			if _, err := far.Read(make([]byte, 1)); err != io.EOF {
				t.Fatalf("peer still open: %v", err)
			}
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			if got := conns.Sessions(nil); len(got) != 0 {
				t.Fatalf("session leaked: %+v", got)
			}
		})
	}
}

type accountingPacketTestConn struct {
	N.PacketConn
	closed bool
}

func (c *accountingPacketTestConn) ReadPacket(b *buf.Buffer) (M.Socksaddr, error) {
	_, err := b.WriteString("req")
	return M.Socksaddr{}, err
}

func (c *accountingPacketTestConn) WritePacket(b *buf.Buffer, _ M.Socksaddr) error {
	b.Release()
	return nil
}

func (c *accountingPacketTestConn) Close() error {
	c.closed = true
	return nil
}

func TestPreRoutingAccountingPacket(t *testing.T) {
	for _, routed := range []bool{false, true} {
		name := "local handler"
		if routed {
			name = "regular outbound"
		}
		t.Run(name, func(t *testing.T) {
			stats, conns := NewStatsTracker(), NewConnTracker()
			r := &accountingRouter{stats: stats, conns: conns}
			peer := &accountingPacketTestConn{}
			meta := adapter.InboundContext{User: "alice", Inbound: "test-inbound"}
			ctx, conn, ok := r.enterPacket(context.Background(), peer, meta)
			if !ok {
				t.Fatal("authenticated packets refused")
			}
			if routed {
				conn = stats.RoutedPacketConnection(ctx, conn, meta, nil, nil)
				conn = conns.RoutedPacketConnection(ctx, conn, meta, nil, nil)
			}
			p := buf.NewSize(16)
			if _, err := conn.ReadPacket(p); err != nil {
				t.Fatal(err)
			}
			p.Release()
			reply := buf.NewSize(16)
			_, _ = reply.WriteString("ok")
			if err := conn.WritePacket(reply, M.Socksaddr{}); err != nil {
				t.Fatal(err)
			}
			assertAccountingTotals(t, stats)
			sessions := conns.Sessions(nil)
			if len(sessions) != 1 || sessions[0].Upload != 3 || sessions[0].Download != 2 || sessions[0].Network != "udp" {
				t.Fatalf("unexpected packet session: %+v", sessions)
			}
			if closed := conns.CloseConnByInbound("test-inbound"); closed != 1 || !peer.closed {
				t.Fatalf("closed %d sessions, peer closed: %v", closed, peer.closed)
			}
			_ = conn.Close()
		})
	}
}

func assertAccountingTotals(t *testing.T, stats *StatsTracker) {
	t.Helper()
	totals := map[string]UserBytes{"user": {}, "inbound": {}}
	for _, row := range *stats.GetStats() {
		val, ok := totals[row.Resource]
		if !ok {
			continue
		}
		if row.Direction {
			val.Up += row.Traffic
		} else {
			val.Down += row.Traffic
		}
		totals[row.Resource] = val
	}
	for key, got := range totals {
		if want := (UserBytes{Up: 3, Down: 2}); got != want {
			t.Fatalf("%s total %+v, want %+v", key, got, want)
		}
	}
}
