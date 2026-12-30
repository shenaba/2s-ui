package sub

import (
	"encoding/json"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/service/openvpn"
)

// pritunlTestOpts builds an inbound options blob the way the panel stores it.
func pritunlTestOpts(port int, proto, desc string) json.RawMessage {
	b, _ := json.Marshal(openvpn.Options{
		ListenPort:  port,
		Proto:       proto,
		Description: desc,
	})
	return b
}

func TestBoundInboundIds(t *testing.T) {
	raw, _ := json.Marshal([]uint{3, 17})
	c := &model.Client{Name: "xiyu", Inbounds: raw}
	got := boundInboundIds(c)
	if !got[3] || !got[17] {
		t.Fatalf("expected 3 and 17 bound, got %v", got)
	}
	if got[16] {
		t.Fatalf("16 must not be bound, got %v", got)
	}

	// Empty assignment = empty set, never an error.
	empty := &model.Client{Name: "x"}
	if m := boundInboundIds(empty); len(m) != 0 {
		t.Fatalf("empty client must yield empty set, got %v", m)
	}

	// Garbage JSON degrades to empty, not panic.
	bad := &model.Client{Name: "x", Inbounds: json.RawMessage("not-json")}
	if m := boundInboundIds(bad); len(m) != 0 {
		t.Fatalf("bad json must yield empty set, got %v", m)
	}
}

func TestBoundInbounds(t *testing.T) {
	local := []model.Inbound{
		{Id: 1, Tag: "ovpn-a", Options: pritunlTestOpts(1194, "udp", "节点 A")},
		{Id: 2, Tag: "ovpn-a-tcp", Options: pritunlTestOpts(1195, "tcp", "节点 A")}, // mirror of 1
		{Id: 3, Tag: "ovpn-b", Options: pritunlTestOpts(1196, "udp", "节点 B")},
	}

	got := boundInbounds(local, map[uint]bool{1: true})
	if len(got) != 1 || got[0].Id != 1 {
		t.Fatalf("a matching label must not grant another transport: %v", got)
	}
	if extras := mirrors(got, "ovpn-a", "节点 A", "example.org"); len(extras) != 0 {
		t.Fatal("unassigned transport included in profile")
	}
	both := boundInbounds(local, map[uint]bool{1: true, 2: true})
	if extras := mirrors(both, "ovpn-a", "节点 A", "example.org"); len(extras) != 1 || extras[0].Tag != "ovpn-a-tcp" {
		t.Fatalf("expected assigned TCP backup, got %v", extras)
	}

	// Nothing assigned: nothing comes back.
	if got := boundInbounds(local, map[uint]bool{}); len(got) != 0 {
		t.Fatalf("unassigned client must get no inbounds, got %d", len(got))
	}

	// Mirror exception must not leak across different descriptions.
	got = boundInbounds(local, map[uint]bool{3: true})
	if len(got) != 1 || got[0].Tag != "ovpn-b" {
		t.Fatalf("assignment to B must not grant A pair, got %v", got)
	}
}

func TestInboundHostChoosesUsableAddress(t *testing.T) {
	inbound := &model.Inbound{Addrs: json.RawMessage(`[
		{"server":"[::ffff:127.0.0.1]:1194"},
		{"server":"2001:db8::1"},
		{"server":"vpn.example.com"}
	]`)}
	if got := inboundHost(inbound, "panel.example.com"); got != "2001:db8::1" {
		t.Errorf("inboundHost = %q, want first usable address", got)
	}

	inbound.Addrs = json.RawMessage(`[{"server":"[::1]:1194"},{"server":"localhost."}]`)
	if got := inboundHost(inbound, "panel.example.com"); got != "panel.example.com" {
		t.Errorf("inboundHost = %q, want subscription host", got)
	}
}
