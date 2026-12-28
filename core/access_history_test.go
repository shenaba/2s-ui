package core

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"strings"
	"testing"

	"github.com/sagernet/sing-box/adapter"
	M "github.com/sagernet/sing/common/metadata"

	"github.com/shenaba/2s-ui/internal/accesshistory"
)

func TestAccessHistoryRecordsRoutedConnectionsOnce(t *testing.T) {
	h := accesshistory.New(10)
	SetAccessHistory(h)
	t.Cleanup(func() { SetAccessHistory(nil) })

	tr := NewConnTracker()
	router := &accountingRouter{stats: NewStatsTracker(), conns: tr}
	meta := adapter.InboundContext{
		User: "alice", Inbound: "in",
		Source:      M.Socksaddr{Addr: mustAddr(t, "192.0.2.7"), Port: 12345},
		Destination: M.Socksaddr{Addr: mustAddr(t, "203.0.113.47"), Port: 443},
	}
	near, far := net.Pipe()
	defer near.Close()
	defer far.Close()
	ctx, stream, ok := router.enterStream(context.Background(), near, meta)
	if !ok || h.Query(accesshistory.Filter{}).Total != 0 {
		t.Fatal("expected a live pre-routing entry without a history record")
	}
	meta.Domain, meta.RouteOutbound = "WWW.Example.org:443", "direct"
	meta.RouteRule = "private-rule"
	stream = tr.RoutedConnection(ctx, stream, meta, nil, nil)
	if got := h.Query(accesshistory.Filter{}).Total; got != 1 {
		t.Fatalf("expected one record before the first byte, got %d", got)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	meta.Domain, meta.RouteOutbound = "", "relay"
	packet := tr.RoutedPacketConnection(context.Background(), &accountingPacketTestConn{}, meta, nil, nil)
	if err := packet.Close(); err != nil {
		t.Fatal(err)
	}
	if len(tr.Sessions(nil)) != 0 {
		t.Fatal("closed connections still live")
	}
	got := h.Query(accesshistory.Filter{})
	if got.Total != 2 || len(got.Items) != 2 {
		t.Fatalf("history after close: %+v", got)
	}
	for _, row := range got.Items {
		if row.Time <= 0 || row.User != "alice" || row.Inbound != "in" || row.Node != "local" || row.Source != "routed" {
			t.Errorf("wrong attribution: %+v", row)
		}
	}
	udp, tcp := got.Items[0], got.Items[1]
	if udp.Network != "udp" || udp.Outbound != "relay" || udp.Domain != "203.0.113.0/24" ||
		tcp.Network != "tcp" || tcp.Outbound != "direct" || tcp.Domain != "www.example.org" {
		t.Errorf("wrong routed destinations: %+v", got.Items)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{"192.0.2.7", "203.0.113.47", "private-rule"} {
		if strings.Contains(string(raw), sensitive) {
			t.Errorf("history included %q", sensitive)
		}
	}
}

func TestAccessHistoryExcludesRefusalsAndURLs(t *testing.T) {
	h := accesshistory.New(10)
	SetAccessHistory(h)
	t.Cleanup(func() { SetAccessHistory(nil) })
	SetConnGate(func(user string, _ netip.Addr) bool { return user != "denied" })
	t.Cleanup(func() { SetConnGate(nil) })

	tr := NewConnTracker()
	meta := adapter.InboundContext{
		User: "denied", Source: M.Socksaddr{Addr: mustAddr(t, "192.0.2.1")},
		Domain:        "https://name:pass@example.org/private?token=value",
		RouteOutbound: "socks://name:pass@example.org",
	}
	routeSession(t, tr, meta)
	meta.User = "alice"
	allowed, _ := routeSession(t, tr, meta)
	defer allowed.Close()
	got := h.Query(accesshistory.Filter{})
	if got.Total != 1 || got.Items[0].User != "alice" || got.Items[0].Domain != "" ||
		got.Items[0].Outbound != "" || len(got.Outbounds) != 0 {
		t.Fatalf("refused connection or URL recorded: %+v", got)
	}
}

func TestAccessTarget(t *testing.T) {
	for input, want := range map[string]string{
		"www.Example.org.:443":         "www.example.org",
		"203.0.113.7:80":               "203.0.113.0/24",
		"[2001:db8:5::a]:443":          "2001:db8:5::/48",
		"::ffff:192.0.2.30":            "192.0.2.0/24",
		"example.org/private?key=test": "",
		"user@host.example":            "",
		"invalid\nheader":              "",
	} {
		for _, info := range []*ConnectionInfo{
			{Domain: input},
			{Destination: M.Socksaddr{Fqdn: input}},
		} {
			if got := accessTarget(info); got != want {
				t.Errorf("accessTarget(%q) = %q, want %q", input, got, want)
			}
		}
	}
}
