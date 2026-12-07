package service

import (
	"slices"
	"testing"
)

// The home page shows the first entry of each list, so the order is the
// feature (#345): a Docker bridge or ULA listed first by the kernel must not
// hide the address the host is reached on.
func TestRankHostAddrs(t *testing.T) {
	v4, v6 := rankHostAddrs([]string{
		"198.18.0.1/30",           // fake-IP TUN: with the private ones
		"172.17.0.1/16",           // docker bridge: private
		"169.254.3.4/16",          // v4 link-local: kept, last
		"100.72.1.2/10",           // CGNAT: with the private ones
		"203.0.113.7/24",          // public
		"fd00::1/64",              // ULA: private
		"fe80::1/64",              // v6 link-local: dropped
		"2001:db8::7/64",          // global unicast
		"::ffff:198.51.100.9/120", // v4-mapped: IPv4, in IPv4 spelling
		"10.0.0.5/8",              // private
		"2001:db8::8/64",          // second global: keeps its place
		"garbage",                 // unparseable: dropped
		"::1/128",                 // loopback: dropped
		"ff02::1/128",             // multicast: dropped
		"0.0.0.0/0",               // unspecified: dropped
		"192.0.2.44",              // bare address, no prefix length
	})
	wantV4 := []string{
		"203.0.113.7/24", "198.51.100.9/24", "192.0.2.44",
		"198.18.0.1/30", "172.17.0.1/16", "100.72.1.2/10", "10.0.0.5/8",
		"169.254.3.4/16",
	}
	wantV6 := []string{"2001:db8::7/64", "2001:db8::8/64", "fd00::1/64"}
	if !slices.Equal(v4, wantV4) {
		t.Errorf("ipv4 = %v, want %v", v4, wantV4)
	}
	if !slices.Equal(v6, wantV6) {
		t.Errorf("ipv6 = %v, want %v", v6, wantV6)
	}
}

// Both lists marshal as [] rather than null on a host with no address of that
// family, so the panel's `sys.ipv6?.[0]` sees an empty list, not a missing one.
func TestRankHostAddrsEmpty(t *testing.T) {
	v4, v6 := rankHostAddrs(nil)
	if v4 == nil || v6 == nil {
		t.Fatalf("got nil slice: ipv4=%#v ipv6=%#v", v4, v6)
	}
}
