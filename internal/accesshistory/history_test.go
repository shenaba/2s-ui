package accesshistory

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAccessRecordFilter(t *testing.T) {
	f, err := Parse(nil)
	if err != nil || f.Page != 1 || f.Limit != 50 {
		t.Fatalf("defaults = %+v, %v", f, err)
	}
	for _, input := range []string{
		"from=x", "from=-1", "to=-1", "from=4&to=3", "page=0", "page=999999999999",
		"limit=-1", "limit=2001", "domain=" + strings.Repeat("x", 513),
	} {
		q, _ := url.ParseQuery(input)
		if _, err := Parse(q); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

func TestAccessRecordPages(t *testing.T) {
	h := New(8)
	now := time.Now().Unix() - 10
	for _, r := range []Record{
		{Time: now, User: "alice", Node: "A", Domain: "first.Example", Outbound: "direct"},
		{Time: now - 1, User: "alice", Node: "A", Domain: "second.example", Outbound: "direct"},
		{Time: now, User: "alice", Node: "A", Domain: "third.example", Outbound: "direct"},
		{Time: now - 2, User: "alice", Node: "A", Domain: "old.example", Outbound: "direct"},
		{Time: now + 1, User: "alice", Node: "A", Domain: "new.example", Outbound: "direct"},
		{Time: now, User: "ALICE", Node: "A", Domain: "case.example", Outbound: "direct"},
		{Time: now, User: "alice", Node: "B", Domain: "other.example", Outbound: "Direct"},
		{Time: now, User: "alice", Node: "A", Domain: "unknown.example"},
	} {
		h.Add(r)
	}

	f := Filter{User: "alice", Node: "A", Domain: ".EXaM", Outbound: "direct", From: now - 1, To: now, Limit: 1}
	for page, want := range []string{"third.example", "first.Example", "second.example"} {
		f.Page = page + 1
		got := h.Query(f)
		if got.Total != 3 || got.Oldest != now-2 || got.Truncated || len(got.Items) != 1 || got.Items[0].Domain != want {
			t.Errorf("page %d = %+v", f.Page, got)
		}
	}
	f.Outbound, f.Page = "@unknown", 1
	got := h.Query(f)
	if got.Total != 1 || got.Items[0].Domain != "unknown.example" ||
		!slices.Equal(got.Users, []string{"ALICE", "alice"}) || !slices.Equal(got.Nodes, []string{"A", "B"}) ||
		!slices.Equal(got.Outbounds, []string{"Direct", "direct"}) {
		t.Errorf("unknown outbound and unfiltered choices: %+v", got)
	}
}

func TestAccessHistoryRetention(t *testing.T) {
	h := New(2)
	now := time.Now().Unix()
	h.Add(Record{Time: now - day, User: "expired"})
	h.Add(Record{Time: now - 60, User: "first"})
	h.Add(Record{Time: now - 10, User: "second"})
	if got := h.Query(Filter{}); got.Total != 2 || got.Truncated {
		t.Fatalf("expired event displaced a retained event: %+v", got)
	}
	h.Add(Record{Time: now + 60, User: "third"})
	got := h.Query(Filter{})
	if got.Total != 2 || !got.Truncated || got.Oldest != now-10 ||
		got.Items[0].Time > time.Now().Unix() || !slices.Equal(got.Users, []string{"second", "third"}) {
		t.Fatalf("overflow: %+v", got)
	}
	h.SetEnabled(false)
	h.Add(Record{User: "disabled"})
	h.SetEnabled(true)
	got = h.Query(Filter{})
	body, err := json.Marshal(got)
	if err != nil || got.Total != 0 || got.Truncated || got.Oldest != 0 || strings.Contains(string(body), "null") {
		t.Fatalf("disabled history = %s, %v", body, err)
	}
	h.Add(Record{User: "new"})
	if got := h.Query(Filter{}); got.Total != 1 || got.Items[0].User != "new" {
		t.Fatalf("after re-enable: %+v", got)
	}
}

func TestAccessHistoryConcurrent(t *testing.T) {
	h := New(50)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 500 {
				h.Add(Record{User: "alice", Domain: "example.com"})
			}
		}()
	}
	for i := range 100 {
		h.SetEnabled(i%5 != 0)
		if got := h.Query(Filter{Limit: 10}); got.Total > 50 || len(got.Items) > 10 {
			t.Errorf("capacity exceeded: %+v", got)
		}
	}
	wg.Wait()
}
