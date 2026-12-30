package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shenaba/2s-ui/core"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/internal/accesshistory"
)

func resetAccessHistory(t *testing.T) {
	t.Helper()
	localHistory.SetEnabled(false)
	localHistory.SetEnabled(true)
	t.Cleanup(func() {
		core.SetAccessHistory(nil)
		localHistory.SetEnabled(false)
	})
}

func TestAccessRecordsCluster(t *testing.T) {
	installSessionsDB(t)
	resetAccessHistory(t)
	if err := (&SettingService{}).saveSetting(accessHistoryKey, "true"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix() - 10
	add := func(h *accesshistory.History, seconds int64, target string) {
		h.Add(accesshistory.Record{
			User: "alice", Time: now + seconds, Node: "local", Domain: target,
			Network: "tcp", Outbound: "direct", Source: "routed",
		})
	}
	add(localHistory, 3, "local.example")
	seed := func(name string, history *accesshistory.History) *atomic.Int32 {
		t.Helper()
		var called atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called.Add(1)
			if r.Method != http.MethodGet || r.URL.Path != "/panel/apiv2/accessRecords" || r.Header.Get("Token") != "test-token" {
				t.Errorf("%s: unexpected request %s %s", name, r.Method, r.URL.Path)
			}
			if history == nil {
				http.Error(w, "offline", http.StatusBadGateway)
				return
			}
			f, err := accesshistory.Parse(r.URL.Query())
			if err != nil || f.Node != "" || f.User != "alice" || f.Domain != "EXAMPLE" || f.Outbound != "direct" ||
				f.From != now || f.To != now+4 || f.Limit > accesshistory.MaxLimit {
				t.Errorf("%s: filters %+v, %v", name, f, err)
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": history.Query(f)}); err != nil {
				t.Error(err)
			}
		}))
		t.Cleanup(srv.Close)
		node := model.Node{Name: name, Token: "test-token", BaseUrl: srv.URL, WebPath: "/panel/", Enable: true}
		if err := database.GetDB().Create(&node).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { invalidateNodeClient(node.Id) })
		if name == "disabled" {
			if err := database.GetDB().Model(&node).Update("enable", false).Error; err != nil {
				t.Fatal(err)
			}
		}
		return &called
	}
	alpha, beta := accesshistory.New(3000), accesshistory.New(10)
	add(alpha, 4, "first.example")
	add(alpha, 1, "fourth.example")
	add(beta, 2, "third.example")
	add(beta, 1, "fifth.example")
	aCalls, bCalls := seed("alpha", alpha), seed("beta", beta)
	offline, disabled := seed("offline", nil), seed("disabled", nil)

	f := accesshistory.Filter{User: "alice", Domain: "EXAMPLE", Outbound: "direct", From: now, To: now + 4, Page: 2, Limit: 2}
	list := func() accesshistory.Result {
		t.Helper()
		got, err := (&NodeService{}).AccessRecords(f, true)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := list()
	if got.Total != 5 || got.Oldest != now+1 || !got.Truncated || !slices.Equal(got.Unavailable, []string{"offline"}) ||
		!slices.Equal(got.Nodes, []string{"alpha", "beta", "local", "offline"}) || !slices.Equal(got.Users, []string{"alice"}) ||
		len(got.Items) != 2 || got.Items[0].Node != "beta" || got.Items[1].Domain != "fourth.example" || got.Items[1].Node != "alpha" {
		t.Fatalf("second merged page: %+v", got)
	}
	body, err := json.Marshal(got)
	if err != nil || strings.Contains(string(body), "http://") || strings.Contains(string(body), "test-token") {
		t.Fatalf("private node data in results: %s, %v", body, err)
	}

	f.Node, f.Limit = "alpha", 1
	if got := list(); got.Total != 2 || got.Truncated || len(got.Items) != 1 || got.Items[0].Domain != "fourth.example" {
		t.Fatalf("alpha: %+v", got)
	}
	f.Node, f.Page = "local", 1
	if got := list(); got.Total != 1 || got.Items[0].Domain != "local.example" {
		t.Fatalf("local: %+v", got)
	}
	if aCalls.Load() != 2 || bCalls.Load() != 1 || offline.Load() != 1 || disabled.Load() != 0 {
		t.Error("node filter contacted unrelated or disabled nodes")
	}

	for range accesshistory.MaxLimit {
		add(alpha, 0, "tail.example")
	}
	f.Node, f.Page, f.Limit = "", 41, 50
	if got := list(); got.MaxPage != 40 || !got.Truncated || len(got.Items) != 0 {
		t.Errorf("merged prefix cap: %+v", got)
	}
	f.Node = "alpha"
	if got := list(); got.MaxPage != 0 || got.Truncated || len(got.Items) != 2 {
		t.Errorf("direct node paging: %+v", got)
	}
}

func TestAccessRecordsTrafficAge(t *testing.T) {
	s := runningPanel(t)
	resetAccessHistory(t)
	t.Cleanup(func() {
		// A settings save schedules a refresh that reads the test database.
		deadline := time.Now().Add(5 * time.Second)
		for excludePkgRefreshing() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	})
	if _, err := s.SettingService.GetAllSetting(); err != nil {
		t.Fatal(err)
	}
	age, enabled, err := refreshAccessHistory()
	if err != nil || enabled || age <= 0 {
		t.Fatalf("traffic retention must not opt users into access history: %d %t %v", age, enabled, err)
	}
	localHistory.Add(accesshistory.Record{User: "disabled"})
	if got, err := (&NodeService{}).AccessRecords(accesshistory.Filter{Page: 1, Limit: 50}, true); err != nil || !got.Disabled || got.Total != 0 {
		t.Fatalf("expected disabled history: %+v %v", got, err)
	}
	if err := save(t, s, "settings", "edit", `{"accessHistory":"true"}`); err != nil {
		t.Fatal(err)
	}
	localHistory.Add(accesshistory.Record{User: "alice"})
	if got := localHistory.Query(accesshistory.Filter{}); got.Total != 1 {
		t.Fatalf("opt-in did not enable collection: %+v", got)
	}
	if err := save(t, s, "settings", "edit", `{"trafficAge":"0"}`); err != nil {
		t.Fatal(err)
	}
	localHistory.Add(accesshistory.Record{User: "disabled"})
	if got := localHistory.Query(accesshistory.Filter{}); got.Total != 0 {
		t.Fatalf("settings save kept history: %+v", got)
	}
	if err := save(t, s, "settings", "edit", `{"trafficAge":"1"}`); err != nil {
		t.Fatal(err)
	}
	localHistory.Add(accesshistory.Record{User: "enabled"})
	if got := localHistory.Query(accesshistory.Filter{}); got.Total != 1 || got.Items[0].User != "enabled" {
		t.Fatalf("history did not resume after settings save: %+v", got)
	}
	if err := save(t, s, "settings", "edit", `{"accessHistory":"false"}`); err != nil {
		t.Fatal(err)
	}
	localHistory.Add(accesshistory.Record{User: "disabled"})
	if got := localHistory.Query(accesshistory.Filter{}); got.Total != 0 {
		t.Fatalf("opt-out did not clear and disable history: %+v", got)
	}
	if age, err := s.SettingService.GetTrafficAge(); err != nil || age != 1 {
		t.Fatalf("opt-out changed traffic retention: %d, %v", age, err)
	}
}

func TestAccessRecordsRefusesRedirects(t *testing.T) {
	var followed atomic.Bool
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed.Store(true)
	}))
	defer next.Close()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, next.URL, http.StatusFound)
	}))
	defer peer.Close()
	n := &model.Node{Id: 12345, BaseUrl: peer.URL, Token: "test-token"}
	defer invalidateNodeClient(n.Id)
	_, err := (&NodeService{}).nodeAccessRecords(n, accesshistory.Filter{Page: 1, Limit: 50})
	if err == nil || followed.Load() || nodeHTTPClient(n).CheckRedirect != nil {
		t.Fatal("expected a redirect failure with the shared client unchanged")
	}
}

func TestAccessRecordsClusterHealthChecks(t *testing.T) {
	installSessionsDB(t)
	resetAccessHistory(t)
	if err := (&SettingService{}).saveSetting(accessHistoryKey, "true"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix() - 20
	const host = "probe.example"
	remote := accesshistory.New(accesshistory.MaxLimit + 10)
	add := func(h *accesshistory.History, dt int64, tag string) {
		h.Add(accesshistory.Record{Time: now + dt, User: "alice", Node: "local", Domain: host, Inbound: tag, Network: "tcp"})
	}
	add(localHistory, 10, "one")
	add(remote, 9, "two")
	add(remote, 7, "one")
	add(remote, 7, "two")
	add(remote, 4, "one")
	add(localHistory, 2, "one")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, err := accesshistory.Parse(r.URL.Query())
		if err != nil || r.Header.Get("Token") != "test-token" || r.URL.Path != "/apiv2/accessRecords" || q.Node != "" {
			t.Errorf("unexpected node request: %+v, %v", q, err)
		}
		if q.ProbeHost == "" && (q.Page != 1 || q.Limit != accesshistory.MaxLimit) {
			t.Errorf("expected unfiltered merge prefix: %+v", q)
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": remote.Query(q)}); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	node := model.Node{Name: "peer", Token: "test-token", BaseUrl: srv.URL, WebPath: "/", Enable: true}
	if err := database.GetDB().Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	defer invalidateNodeClient(node.Id)
	f := accesshistory.Filter{ProbeHost: host, Page: 1, Limit: 1}
	list := func() accesshistory.Result {
		t.Helper()
		got, err := (&NodeService{}).AccessRecords(f, true)
		if err != nil || len(got.Unavailable) != 0 {
			t.Fatalf("cluster query: %+v, %v", got, err)
		}
		return got
	}
	for i, name := range []string{"peer", "local"} {
		f.Page = i + 1
		if got := list(); got.Total != 2 || got.HiddenHealthChecks != 4 || got.Truncated || len(got.Items) != 1 || got.Items[0].Node != name {
			t.Fatalf("merged page %d: %+v", f.Page, got)
		}
	}
	f.Node = "peer"
	if got := list(); got.Total != 2 || got.HiddenHealthChecks != 2 || len(got.Items) != 1 || got.Items[0].Time != now+4 {
		t.Fatalf("single-node page: %+v", got)
	}
	for range accesshistory.MaxLimit {
		add(remote, 0, "one")
	}
	f.Node, f.Page = "", 1
	if got := list(); !got.Truncated || got.HiddenHealthChecks != 4 || got.Total != accesshistory.MaxLimit-4 || len(got.Items) != 1 {
		t.Fatalf("limited cluster window: %+v", got)
	}
}

func TestAccessRecordsLegacyPeer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := w.Write([]byte(`{"success":true,"obj":{"page":1,"limit":50,"items":[],"total":0}}`)); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	n := &model.Node{Id: 12346, BaseUrl: srv.URL, Token: "test-token"}
	defer invalidateNodeClient(n.Id)
	s := &NodeService{}
	f := accesshistory.Filter{Page: 1, Limit: 50}
	if _, err := s.nodeAccessRecords(n, f); err != nil {
		t.Fatalf("legacy listing: %v", err)
	}
	f.ProbeHost = "probe.example"
	if _, err := s.nodeAccessRecords(n, f); err == nil {
		t.Fatal("accepted an unfiltered response to a filtered single-node query")
	}
}
