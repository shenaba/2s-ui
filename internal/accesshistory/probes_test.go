package accesshistory

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestProbeHostFilter(t *testing.T) {
	for query, host := range map[string]string{
		"": "", "hideHealthChecks=0": "", "probeHost=probe.example": "",
		"hideHealthChecks=1":                           "www.gstatic.com",
		"hideHealthChecks=1&probeHost=Probe-1.Example": "probe-1.example",
	} {
		q, _ := url.ParseQuery(query)
		if f, err := Parse(q); err != nil || f.ProbeHost != host {
			t.Errorf("%q: %+v, %v", query, f, err)
		}
	}
	if _, err := Parse(url.Values{"hideHealthChecks": {"2"}}); err == nil {
		t.Fatal("accepted invalid flag")
	}
	for _, host := range []string{
		"https://example.org/private", "*.example", "example:443", "a..example", "-a.example",
		"a-.example", "192.0.2.1", "example.123", "localhost", strings.Repeat("x", 64) + ".example",
		strings.Repeat("abc.", 63) + "example",
	} {
		_, err := Parse(url.Values{"hideHealthChecks": {"1"}, "probeHost": {host}})
		if err == nil || strings.Contains(err.Error(), host) {
			t.Errorf("expected a sanitized error for %q, got %v", host, err)
		}
	}
}

func TestProbePairs(t *testing.T) {
	base := Record{Time: time.Now().Unix() - 10, User: "alice", Inbound: "one", Domain: "probe.example", Network: "tcp"}
	for _, tc := range []struct {
		name   string
		change func(*Record)
		hidden int
	}{
		{"same second", func(*Record) {}, 2},
		{"adjacent second", func(r *Record) { r.Time++ }, 2},
		{"two seconds", func(r *Record) { r.Time += 2 }, 0},
		{"same inbound", func(r *Record) { r.Inbound = "one" }, 0},
		{"unknown inbound", func(r *Record) { r.Inbound = "" }, 0},
		{"different user", func(r *Record) { r.User = "ALICE" }, 0},
		{"UDP", func(r *Record) { r.Network = "udp" }, 0},
		{"subdomain", func(r *Record) { r.Domain = "www.probe.example" }, 0},
		{"suffix", func(r *Record) { r.Domain += ".test" }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(2)
			h.Add(base)
			peer := base
			peer.Inbound = "two"
			tc.change(&peer)
			h.Add(peer)
			got := h.Query(Filter{ProbeHost: base.Domain})
			if got.HiddenHealthChecks != tc.hidden || got.Total != 2-tc.hidden || got.Items == nil || len(got.Items) != got.Total {
				t.Fatalf("filter result: %+v", got)
			}
		})
	}
}

func TestProbePagination(t *testing.T) {
	h := New(10)
	now := time.Now().Unix() - 20
	add := func(dt int64, user, inbound, outbound string) {
		h.Add(Record{Time: now + dt, User: user, Domain: "probe.example", Inbound: inbound, Outbound: outbound, Network: "tcp"})
	}
	add(0, "alice", "one", "direct")
	add(5, "", "one", "direct")
	add(6, "", "two", "direct")
	add(8, "alice", "one", "direct")
	add(8, "alice", "two", "proxy")
	add(8, "alice", "one", "direct")
	add(9, "alice", "one", "direct")
	add(10, "alice", "one", "direct")

	f := Filter{ProbeHost: "probe.example", Limit: 1}
	for i, offset := range []int64{10, 6, 5, 0} {
		f.Page = i + 1
		got := h.Query(f)
		if got.Total != 4 || got.HiddenHealthChecks != 4 || len(got.Items) != 1 || got.Items[0].Time != now+offset ||
			len(got.Outbounds) != 2 || got.Oldest != now {
			t.Fatalf("page %d: %+v", f.Page, got)
		}
	}
	f.Outbound = "direct"
	if got := h.Query(f); got.Total != 7 || got.HiddenHealthChecks != 0 {
		t.Fatalf("excluded outbound influenced grouping: %+v", got)
	}
	if got := h.Query(Filter{}); got.Total != 8 || got.HiddenHealthChecks != 0 {
		t.Fatalf("filter changed stored records: %+v", got)
	}
}
