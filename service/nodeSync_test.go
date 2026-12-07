package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/util"

	"github.com/op/go-logging"
	"gorm.io/gorm"
)

// expectedClients is the single place that decides what a node receives, and
// nothing else asserts on its output: a field dropped from that map would ship
// silently, leaving the node to enforce a limit it was never told about. That
// makes it worth pinning the payload here rather than only in a live cluster.
func TestExpectedClientsCarriesClientSettings(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "test.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	db := database.GetDB()
	clients := &ClientService{}
	for _, read := range []func() (*[]model.Client, error){clients.GetAll, clients.GetAllWithConfig} {
		rows, err := read()
		if err != nil || rows == nil || *rows == nil || len(*rows) != 0 {
			t.Fatalf("empty client inventory must be an array: %v, %v", rows, err)
		}
	}

	const nodeId = uint(7)
	node := nodeId
	remote := uint(42)
	replica := model.Inbound{
		Type: "vless", Tag: "vless-replica", NodeId: &node, RemoteId: &remote,
		Addrs: json.RawMessage(`[]`), OutJson: json.RawMessage(`{}`), Options: json.RawMessage(`{}`),
	}
	if err := db.Create(&replica).Error; err != nil {
		t.Fatalf("seed replica inbound: %v", err)
	}
	inbounds, err := json.Marshal([]uint{replica.Id})
	if err != nil {
		t.Fatalf("marshal inbounds: %v", err)
	}
	seed := model.Client{
		Name: "capped", Enable: true, LimitIp: 3, Volume: 100 << 30, Expiry: 1786000000,
		AutoReset: true, ResetDays: 30, NextReset: 1986000000, TrafficResetAt: 1786000000000,
		Desc: "description", Remark: "remark", Up: 123, Down: 456,
		Inbounds: inbounds, Links: json.RawMessage(`[]`), Config: json.RawMessage(`{}`),
	}
	if err := db.Create(&seed).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}

	var svc NodeSyncService
	expected, _, err := svc.expectedClients(nodeId, vlessInventory(map[string]uint{"vless-replica": 42}))
	if err != nil {
		t.Fatalf("expectedClients: %v", err)
	}
	got, ok := expected[seed.Id]
	if !ok {
		t.Fatalf("client missing from the push payload: %v", expected)
	}

	// The quota stays here: it is judged on the cluster-wide total, and a node
	// holding it too would switch the client off against its own counters.
	for key, value := range map[string]int64{"limitIp": 3, "volume": 0, "expiry": seed.Expiry} {
		if v, _ := util.AsInt64(got[key]); v != value {
			t.Errorf("%s = %v, want %d", key, got[key], value)
		}
	}
	for key, value := range map[string]interface{}{
		"autoReset": true, "delayStart": false, "resetDays": 30, "resetDayOfMonth": 0,
		"nextReset": int64(1986000000), "trafficResetAt": int64(1786000000000),
		"desc": seed.Desc, "remark": seed.Remark, "masterId": seed.Id,
	} {
		if got[key] != value {
			t.Errorf("%s = %v, want %v", key, got[key], value)
		}
	}
	for _, key := range []string{"up", "down", "totalUp", "totalDown", "links"} {
		if _, ok := got[key]; ok {
			t.Errorf("server-local field %s leaked into settings sync", key)
		}
	}
	rows, err := (&ClientService{}).GetAllWithConfig()
	if err != nil || len(*rows) != 1 {
		t.Fatalf("full client projection: %v", err)
	}
	projected := (*rows)[0]
	projected.MasterId = seed.Id
	projected.Inbounds = json.RawMessage(`[42]`)
	projected.Volume = 0
	raw, err := json.Marshal(projected)
	if err != nil {
		t.Fatal(err)
	}
	var cur nodeClientState
	if err := json.Unmarshal(raw, &cur); err != nil {
		t.Fatal(err)
	}
	if clientDiffers(got, cur) {
		t.Fatalf("identical client settings differ: %s", raw)
	}
	got["volume"] = int64(1)
	if !clientDiffers(got, cur) {
		t.Fatal("changed client settings not detected")
	}

	// A completed node reset must not rewind the schedule.
	{
		raw := []byte(`{"autoReset":true,"delayStart":false,"resetDays":30,"resetDayOfMonth":0,"nextReset":2592001,"trafficResetAt":1000}`)
		var cur nodeClientState
		if err := json.Unmarshal(raw, &cur); err != nil {
			t.Fatal(err)
		}
		want := map[string]interface{}{"autoReset": true, "delayStart": false, "resetDays": 30, "resetDayOfMonth": 0, "nextReset": int64(1)}
		keepCompletedReset(want, cur)
		if want["nextReset"] != int64(2592001) {
			t.Fatalf("completed boundary rewound: %v", want)
		}
		want["nextReset"] = int64(1)
		want["resetDays"] = 31
		keepCompletedReset(want, cur)
		if want["nextReset"] != int64(1) {
			t.Fatalf("master's policy change was ignored: %v", want)
		}
	}
}

// The node answers with a marshalled model.Client and the master reads it back
// as a nodeClientState. The two json tags have to agree: a mismatch leaves
// LimitIp nil forever, which clientDiffers reads as "cannot compare" — so the
// limit would silently never sync, with nothing failing anywhere.
func TestNodeClientStateReadsLimitIpBackFromAClient(t *testing.T) {
	raw, err := json.Marshal(model.Client{Name: "x", LimitIp: 4})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var state nodeClientState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if state.LimitIp == nil {
		t.Fatalf("LimitIp came back nil from %s — the json tags disagree", raw)
	}
	if *state.LimitIp != 4 {
		t.Errorf("LimitIp = %d, want 4", *state.LimitIp)
	}

	// A node too old to have the column omits the key entirely, which must stay
	// distinguishable from a real zero.
	var old nodeClientState
	if err := json.Unmarshal([]byte(`{"name":"x"}`), &old); err != nil {
		t.Fatalf("unmarshal legacy: %v", err)
	}
	if old.LimitIp != nil {
		t.Errorf("LimitIp = %v for a payload without the key, want nil", *old.LimitIp)
	}
}

func TestClientDiffers(t *testing.T) {
	cfg := json.RawMessage(`{"vless":{"uuid":"a"}}`)
	inbounds := json.RawMessage(`[1,2]`)
	base := nodeClientState{Enable: true, Expiry: 100, Config: cfg, Inbounds: inbounds}
	reordered, changed, fewer, limited, missing, null, disabled := base, base, base, base, base, base, base
	reordered.Config = json.RawMessage(`{"vless":{"uuid":"a"} }`)
	changed.Config = json.RawMessage(`{"vless":{"uuid":"b"}}`)
	fewer.Inbounds = json.RawMessage(`[1]`)
	two := 2
	limited.LimitIp = &two
	missing.Config = nil
	null.Config = json.RawMessage("null")
	disabled = null
	disabled.Enable = false
	for _, tc := range []struct {
		name    string
		cur     nodeClientState
		mods    map[string]interface{}
		differs bool
	}{
		{"identical", base, nil, false},
		{"formatting", reordered, nil, false},
		{"config", changed, nil, true},
		{"enable", base, map[string]interface{}{"enable": false}, true},
		{"expiry", base, map[string]interface{}{"expiry": int64(200)}, true},
		{"inbounds", fewer, nil, true},
		{"missing config", missing, nil, true},
		{"null config", null, nil, true},
		{"clear master config", base, map[string]interface{}{"config": json.RawMessage(nil)}, true},
		{"both clear", null, map[string]interface{}{"config": json.RawMessage(nil)}, false},
		{"disabled with clear config", disabled, map[string]interface{}{"config": json.RawMessage(nil)}, true},
		{"changed IP limit", limited, map[string]interface{}{"limitIp": 3}, true},
		{"matching IP limit", limited, map[string]interface{}{"limitIp": 2}, false},
		{"legacy IP limit", base, map[string]interface{}{"limitIp": 2}, false},
	} {
		want := map[string]interface{}{"enable": true, "expiry": int64(100), "config": cfg, "inbounds": inbounds}
		for k, v := range tc.mods {
			want[k] = v
		}
		if got := clientDiffers(want, tc.cur); got != tc.differs {
			t.Errorf("%s: differs=%v, want %v", tc.name, got, tc.differs)
		}
	}
}

// Refresh updates an imported inbound by its stored ID and regenerates the
// master's ordinary local links. Missing IDs and unchanged rows are untouched.
func TestRefreshReplicasPullsNodeSideEdits(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)

	// Same global-handle dance as TestExpectedClientsCarriesLimitIp above, and
	// for the same reason: refreshReplicas reaches for database.GetDB() itself.
	dir := t.TempDir()
	if err := database.InitDB(filepath.Join(dir, "replicas.db")); err != nil {
		t.Fatalf("init db: %v", err)
	}
	db := database.GetDB()
	t.Cleanup(func() {
		if err := database.CloseDBForTest(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})

	const nodeId = uint(3)
	nid := nodeId
	// The snapshot as adoption left it. Both halves carry the old port: Options
	// is what the inbounds list reads, OutJson is what link generation reads.
	remote := uint(9)
	adopted := model.Inbound{
		Type: "vless", Tag: "old-vless-node", NodeId: &nid, RemoteId: &remote,
		Options: json.RawMessage(`{"listen_port":443}`),
		OutJson: json.RawMessage(`{"server":"node.example","server_port":443}`),
		Addrs:   json.RawMessage(`[]`),
	}
	if err := db.Create(&adopted).Error; err != nil {
		t.Fatalf("seed replica: %v", err)
	}
	// A legacy replica (no remote id) the node no longer lists -- renamed there,
	// or deleted. Clients point at this row, so it is left exactly as it is.
	orphan := model.Inbound{
		Type: "trojan", Tag: "gone-from-node", NodeId: &nid,
		Options: json.RawMessage(`{"listen_port":8080}`),
	}
	if err := db.Create(&orphan).Error; err != nil {
		t.Fatalf("seed orphan replica: %v", err)
	}

	local := model.Inbound{Type: "vless", Tag: "local"}
	if err := db.Create(&local).Error; err != nil {
		t.Fatal(err)
	}
	ids, _ := json.Marshal([]uint{adopted.Id, local.Id})
	c := model.Client{Name: "alice", Enable: true, Config: json.RawMessage(`{"vless":{"uuid":"11111111-2222-3333-4444-555555555555"}}`), Inbounds: ids, Links: json.RawMessage(`[{"remark":"manual","type":"external","uri":"vless://external"}]`)}
	if err := db.Create(&c).Error; err != nil {
		t.Fatal(err)
	}
	var queried []string
	node := &model.Node{Id: nodeId, Name: "tokyo", Enable: true}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app/apiv2/inbounds" {
			t.Errorf("unexpected node request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		queried = append(queried, r.URL.Query().Get("id"))
		// The node's panel shape (MarshalFull), with the port now moved and a
		// tls_id of its own that adoption drops on this side.
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[
			{"id":9,"type":"vless","tag":"vless-node","tls_id":4,"addrs":[],
			 "out_json":{"server":"node.example","server_port":8443},
			 "listen":"::","listen_port":8443}]}}`))
	}))
	defer srv.Close()
	node.BaseUrl = srv.URL

	var svc NodeSyncService
	// "gone-from-node" is absent from the inventory on purpose -- that is what a
	// rename or delete on the node side looks like from here.
	tagToId := vlessInventory(map[string]uint{"vless-node": 9, "old-vless-node": 99})
	// The same transaction refreshes the snapshot and its generated links.
	if changed, err := svc.refreshReplicas(node, srv.Client(), tagToId); !changed || err != nil {
		t.Fatalf("expected port update: %v, %v", changed, err)
	}

	if len(queried) != 1 || queried[0] != "9" {
		t.Fatalf("node was asked for id=%v, want exactly the one adopted tag", queried)
	}

	var got model.Inbound
	if err := db.Model(model.Inbound{}).Where("id = ?", adopted.Id).Find(&got).Error; err != nil {
		t.Fatalf("reload replica: %v", err)
	}
	var opts map[string]interface{}
	if err := json.Unmarshal(got.Options, &opts); err != nil {
		t.Fatalf("unmarshal refreshed options: %v", err)
	}
	if port, _ := util.AsInt64(opts["listen_port"]); port != 8443 {
		t.Errorf("options listen_port = %v, want the node's 8443", opts["listen_port"])
	}
	// Panel-only keys must stay out of Options — the same contract adoption has.
	for _, k := range []string{"id", "tls_id", "out_json", "addrs", "type", "tag"} {
		if _, leaked := opts[k]; leaked {
			t.Errorf("refreshed options leaked the panel-only key %q", k)
		}
	}
	var out map[string]interface{}
	if err := json.Unmarshal(got.OutJson, &out); err != nil {
		t.Fatalf("unmarshal refreshed out_json: %v", err)
	}
	if port, _ := util.AsInt64(out["server_port"]); port != 8443 {
		t.Errorf("out_json server_port = %v, want the node's 8443", out["server_port"])
	}
	// The columns this panel owns, not the node: TLS terminates on the node so
	// adoption drops its tls_id, and node_id is what marks the row a replica.
	if got.TlsId != 0 {
		t.Errorf("tls_id = %d, want the node's own left behind", got.TlsId)
	}
	if got.NodeId == nil || *got.NodeId != nodeId {
		t.Errorf("node_id = %v, want it preserved as %d", got.NodeId, nodeId)
	}

	// The half users actually feel: the subscription link now names the new port.
	links := util.LinkGenerator(json.RawMessage(`{"vless":{"uuid":"uuid-1"}}`), &got, "master.invalid", "")
	if len(links) != 1 || !strings.Contains(links[0], ":8443") {
		t.Errorf("regenerated links = %v, want one naming port 8443", links)
	}

	var kept model.Inbound
	if err := db.Where("id = ?", orphan.Id).First(&kept).Error; err != nil {
		t.Fatalf("legacy replica missing from the node was deleted: %v", err)
	}
	if !kept.Enable || kept.RemoteId != nil || kept.Tag != "gone-from-node" {
		t.Errorf("legacy replica missing from the node was changed: %+v", kept)
	}
	// One audit row, for the update.
	var changes int64
	if err := db.Model(model.Changes{}).Count(&changes).Error; err != nil || changes != 1 {
		t.Fatalf("changes rows = %d, want 1: %v", changes, err)
	}

	// Idempotence is load-bearing, not tidiness: this runs on the 5s heartbeat
	// and the hourly sweep, and every write costs an unpruned changes row plus a
	// LastUpdate bump that repaints every open panel.
	if changed, err := svc.refreshReplicas(node, srv.Client(), tagToId); changed || err != nil {
		t.Errorf("expected unchanged successful refresh: %v, %v", changed, err)
	}
	if err := db.Model(model.Changes{}).Count(&changes).Error; err != nil {
		t.Fatalf("count changes: %v", err)
	}
	if changes != 1 {
		t.Errorf("changes rows = %d after an unchanged refresh, want the first 1", changes)
	}
	if got.Tag != "vless-node" || got.RemoteId == nil || *got.RemoteId != remote {
		t.Fatalf("wrong replica identity: %+v", got)
	}
	want, retained, err := svc.expectedClients(nodeId, tagToId)
	if err != nil || retained[c.Id] || !jsonEqual(want[c.Id]["inbounds"], json.RawMessage(`[9]`)) {
		t.Fatalf("client binding lost: %v, %v", want, err)
	}
	var stored model.Client
	if err := db.First(&stored, c.Id).Error; err != nil {
		t.Fatal(err)
	}
	var generated []map[string]string
	if err := json.Unmarshal(stored.Links, &generated); err != nil {
		t.Fatal(err)
	}
	if !jsonEqual(stored.Inbounds, ids) || len(generated) != 2 || generated[0]["remark"] != "vless-node" || generated[0]["type"] != "local" || !strings.Contains(generated[0]["uri"], "node.example:8443") || generated[1]["uri"] != "vless://external" {
		t.Fatalf("rename changed bindings or links: %s %s", stored.Inbounds, stored.Links)
	}
	before, beforeLinks := got, append(json.RawMessage(nil), stored.Links...)
	missing := vlessInventory(map[string]uint{"vless-node": 99})
	if changed, err := svc.refreshReplicas(node, srv.Client(), missing); changed || err != nil {
		t.Fatalf("missing ID changed replica: %v, %v", changed, err)
	}
	if err := db.First(&got, adopted.Id).Error; err != nil {
		t.Fatal(err)
	}
	if !got.Enable || got.Tag != before.Tag || got.RemoteId == nil || *got.RemoteId != remote || !jsonEqual(got.Options, before.Options) || !jsonEqual(got.OutJson, before.OutJson) || !jsonEqual(got.Addrs, before.Addrs) {
		t.Fatalf("missing ID changed snapshot: %+v", got)
	}
	if err := db.First(&stored, c.Id).Error; err != nil {
		t.Fatal(err)
	}
	if !jsonEqual(stored.Inbounds, ids) || !jsonEqual(stored.Links, beforeLinks) {
		t.Fatal("missing ID changed assignments or links")
	}
	want, retained, err = svc.expectedClients(nodeId, missing)
	if err != nil || len(want) != 0 || !retained[c.Id] {
		t.Fatalf("missing ID must not push or delete client: %v, %v, %v", want, retained, err)
	}
	if err := db.Model(&stored).Update("inbounds", json.RawMessage(`[]`)).Error; err != nil {
		t.Fatal(err)
	}
	want, retained, err = svc.expectedClients(nodeId, missing)
	if err != nil || len(want) != 0 || retained[c.Id] {
		t.Fatalf("explicit unassignment not recognized: %v, %v, %v", want, retained, err)
	}
}

// An explicit enable change on an existing remote ID updates the replica and
// its ordinary generated links. This is not the missing-ID case.
func TestRefreshReplicasFollowsTheNodeSwitch(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "replicas.db")); err != nil {
		t.Fatalf("init db: %v", err)
	}
	db := database.GetDB()
	t.Cleanup(func() {
		if err := database.CloseDBForTest(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})

	nid, remote := uint(3), uint(9)
	replica := model.Inbound{
		Type: "vless", Tag: "vless-node", NodeId: &nid, RemoteId: &remote,
		Options: json.RawMessage(`{"listen_port":443}`),
		OutJson: json.RawMessage(`{"server":"node.example","server_port":443}`),
		Addrs:   json.RawMessage(`[]`),
	}
	if err := db.Create(&replica).Error; err != nil {
		t.Fatalf("seed replica: %v", err)
	}

	enableField := `,"enable":false`
	node := &model.Node{Id: nid, Name: "tokyo", Enable: true}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[
			{"id":9,"type":"vless","tag":"vless-node","addrs":[]` + enableField + `,
			 "out_json":{"server":"node.example","server_port":443},"listen_port":443}]}}`))
	}))
	defer srv.Close()
	node.BaseUrl = srv.URL
	var svc NodeSyncService
	tagToId := vlessInventory(map[string]uint{"vless-node": 9})
	client := &model.Client{Name: "u1", Config: json.RawMessage(`{"vless":{"uuid":"uuid-1"}}`)}

	reload := func() model.Inbound {
		t.Helper()
		var got model.Inbound
		if err := db.Where("id = ?", replica.Id).First(&got).Error; err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(got.Options), "enable") {
			t.Errorf("enable landed in the replica's options: %s", got.Options)
		}
		return got
	}

	if err := db.Create(&model.Client{Enable: true, Name: "u1", Config: client.Config,
		Inbounds: json.RawMessage(`[` + strconv.FormatUint(uint64(replica.Id), 10) + `]`),
		Links:    json.RawMessage(`[{"remark":"vless-node","type":"local","uri":"vless://old"}]`)}).Error; err != nil {
		t.Fatal(err)
	}
	if changed, err := svc.refreshReplicas(node, srv.Client(), tagToId); !changed || err != nil {
		t.Fatal("switching the node's inbound off was not picked up")
	}
	got := reload()
	if got.Enable {
		t.Error("replica still on after the node switched it off")
	}
	// The links themselves, through the reconcile's own refresh.
	nodeLinkCount := func() int {
		t.Helper()
		var c model.Client
		if err := db.Where("name = ?", "u1").First(&c).Error; err != nil {
			t.Fatal(err)
		}
		var links []map[string]string
		_ = json.Unmarshal(c.Links, &links)
		return len(links)
	}
	if n := nodeLinkCount(); n != 0 {
		t.Errorf("a switched-off replica still serves %d links", n)
	}

	enableField = `,"enable":true`
	if changed, err := svc.refreshReplicas(node, srv.Client(), tagToId); !changed || err != nil {
		t.Fatal("switching it back on was not picked up")
	}
	got = reload()
	if !got.Enable {
		t.Error("replica still off after the node switched it back on")
	}
	if n := nodeLinkCount(); n != 1 {
		t.Errorf("replica back on serves %d links, want 1", n)
	}

	// An older node says nothing: its inbounds run, so nothing moves.
	enableField = ``
	if changed, err := svc.refreshReplicas(node, srv.Client(), tagToId); changed || err != nil {
		t.Error("a node without the field changed the replica or returned an error")
	}
	if !reload().Enable {
		t.Error("a node without the field switched the replica off")
	}
}

// Adopting an inbound the node has switched off stores it off.
func TestBuildReplicaInboundCarriesTheSwitch(t *testing.T) {
	off, err := buildReplicaInbound(json.RawMessage(`{"type":"vless","tag":"a","enable":false,"listen_port":1}`), 1)
	if err != nil {
		t.Fatal(err)
	}
	if off.Enable || !off.EnableSet {
		t.Errorf("enable=false from the node: Enable=%v EnableSet=%v", off.Enable, off.EnableSet)
	}
	if strings.Contains(string(off.Options), "enable") {
		t.Errorf("enable left in options: %s", off.Options)
	}
	old, err := buildReplicaInbound(json.RawMessage(`{"type":"vless","tag":"a","listen_port":1}`), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !old.Enable {
		t.Error("a node without the field gave a disabled replica")
	}
}

// The identity rule refreshReplicas and expectedClients share.
func TestMatchReplicas(t *testing.T) {
	id := func(v uint) *uint { return &v }
	inv := newNodeInventory([]remoteInbound{
		{Id: 1, Tag: "a", Type: "vless"},
		{Id: 2, Tag: "trojan-new", Type: "trojan"},
		{Id: 5, Tag: "d", Type: "vless"},
		{Id: 7, Tag: "renamed", Type: "vless"},
		{Id: 8, Tag: "retyped", Type: "trojan"},
	})
	replicas := []model.Inbound{
		{Id: 10, Tag: "a", Type: "vless"},                        // legacy: bound once by its exact tag
		{Id: 11, Tag: "c", Type: "vless", RemoteId: id(2)},       // ID reused by an unrelated inbound
		{Id: 12, Tag: "d", Type: "vless", RemoteId: id(4)},       // new ID, same tag: not guessed
		{Id: 13, Tag: "old", Type: "vless", RemoteId: id(7)},     // renamed on the node
		{Id: 14, Tag: "retyped", Type: "vless", RemoteId: id(8)}, // its type edited on the node
		{Id: 15, Tag: "gone", Type: "vless", RemoteId: id(9)},    // deleted there
		{Id: 16, Tag: "gone-legacy", Type: "vless"},              // legacy, deleted or renamed there
	}
	got := matchReplicas(replicas, inv)
	want := map[uint]uint{10: 1, 13: 7, 14: 8}
	if len(got) != len(want) {
		t.Errorf("matched %d replicas, want %d: %v", len(got), len(want), got)
	}
	for rid, remote := range want {
		if got[rid].Id != remote {
			t.Errorf("replica %d matched %d, want %d", rid, got[rid].Id, remote)
		}
	}
	// A legacy row never takes a node inbound a bound replica already claims.
	clash := matchReplicas([]model.Inbound{
		{Id: 20, Tag: "a", Type: "vless"},
		{Id: 21, Tag: "renamed-away", Type: "vless", RemoteId: id(1)},
	}, inv)
	if len(clash) != 1 || clash[21].Id != 1 {
		t.Errorf("one node inbound claimed twice or by the wrong replica: %v", clash)
	}
}

// A rename on the node onto a tag this panel already uses cannot be applied,
// and used to abort the whole reconcile. It must leave the row alone, and the
// replica must still be pushed by its id -- which is how a client switched
// off here gets switched off on the node.
func TestReplicaRenameCollisionDoesNotStopThePush(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "collision.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	db := database.GetDB()
	nodeID, remote := uint(7), uint(4)
	replica := model.Inbound{Type: "vless", Tag: "vless-e", NodeId: &nodeID, RemoteId: &remote, Enable: true,
		Options: json.RawMessage(`{"listen_port":443}`), OutJson: json.RawMessage(`{"server":"node.example","server_port":443}`), Addrs: json.RawMessage(`[]`)}
	if err := db.Create(&replica).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Inbound{Type: "vless", Tag: "taken", Enable: true}).Error; err != nil {
		t.Fatal(err)
	}
	ids, _ := json.Marshal([]uint{replica.Id})
	for _, c := range []model.Client{
		{Name: "bob", Enable: false, Config: json.RawMessage(`{"vless":{"uuid":"11111111-2222-3333-4444-555555555555"}}`), Inbounds: ids, Links: json.RawMessage(`[]`)},
		{Name: "broken", Enable: true, Config: json.RawMessage(`{}`), Inbounds: json.RawMessage(`not json`), Links: json.RawMessage(`[]`)},
	} {
		if err := db.Create(&c).Error; err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[{"id":4,"type":"vless","tag":"taken","listen_port":443,"out_json":{"server":"node.example","server_port":443},"addrs":[]}]}}`))
	}))
	defer srv.Close()
	node := &model.Node{Id: nodeID, Name: "node", BaseUrl: srv.URL}
	svc := &NodeSyncService{}
	inv := vlessInventory(map[string]uint{"taken": 4})
	if changed, err := svc.refreshReplicas(node, srv.Client(), inv); changed || err != nil {
		t.Fatalf("refresh with a colliding rename = %v, %v; want no write and no error", changed, err)
	}
	var got model.Inbound
	if err := db.First(&got, replica.Id).Error; err != nil || got.Tag != "vless-e" {
		t.Fatalf("replica after a refused rename: %+v, %v", got, err)
	}
	want, retained, err := svc.expectedClients(nodeID, inv)
	if err != nil {
		t.Fatalf("expectedClients: %v", err)
	}
	var bobRow, brokenRow model.Client
	if err := db.Where("name = ?", "bob").First(&bobRow).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("name = ?", "broken").First(&brokenRow).Error; err != nil {
		t.Fatal(err)
	}
	bob, ok := want[bobRow.Id]
	if !ok || !jsonEqual(bob["inbounds"], json.RawMessage(`[4]`)) || bob["enable"] != false {
		t.Fatalf("bob not pushed switched off onto inbound 4: %v", want)
	}
	if _, ok := want[brokenRow.Id]; ok || !retained[brokenRow.Id] {
		t.Error("a client with unreadable assignments must be neither pushed nor deleted")
	}
}

// vlessInventory builds a node inventory of vless inbounds from tag -> id.
func vlessInventory(tagToId map[string]uint) nodeInventory {
	rows := make([]remoteInbound, 0, len(tagToId))
	for tag, id := range tagToId {
		rows = append(rows, remoteInbound{Id: id, Tag: tag, Type: "vless"})
	}
	return newNodeInventory(rows)
}

func TestNodeTrafficFoldsCounterMovementByMasterID(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	path := filepath.Join(t.TempDir(), "traffic.db")
	if err := database.InitDB(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	db := database.GetDB()
	master := model.Client{Name: "123", Enable: true, Up: 10, Down: 20}
	if err := db.Create(&master).Error; err != nil {
		t.Fatal(err)
	}
	var payload atomic.Value
	sample := func(fields string) string {
		return `{"clients":[{"name":"alice","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster",` + fields + `}]}`
	}
	payload.Store(sample(`"up":100,"down":200`))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("full") != "" {
			t.Error("traffic collection requested full client configurations")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"obj":` + payload.Load().(string) + `}`))
	}))
	defer srv.Close()
	node := model.Node{Name: "traffic-node", BaseUrl: srv.URL, Enable: true, Baselines: json.RawMessage(`{"123":{"up":10,"down":20}}`)}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.CloseDBForTest(); err != nil {
		t.Fatal(err)
	}
	if err := database.InitDB(path); err != nil {
		t.Fatal(err)
	}
	db = database.GetDB()
	if err := db.First(&node, node.Id).Error; err != nil {
		t.Fatal(err)
	}
	snapshot, err := readTrafficSnapshot(node.Baselines)
	if err != nil || len(snapshot) != 1 || snapshot[master.Id].Up != 10 || snapshot[master.Id].Down != 20 {
		t.Fatalf("legacy traffic cache not converted: %v, %v", snapshot, err)
	}
	var svc NodeSyncService
	collect := func(up, down int64) {
		t.Helper()
		if err := db.First(&node, node.Id).Error; err != nil {
			t.Fatal(err)
		}
		if err := svc.collectNodeTraffic(&node); err != nil {
			t.Fatal(err)
		}
		if err := db.First(&master, master.Id).Error; err != nil {
			t.Fatal(err)
		}
		if master.Up != up || master.Down != down {
			t.Fatalf("traffic = %d/%d, want %d/%d", master.Up, master.Down, up, down)
		}
	}
	counters := func(up, down int64) {
		payload.Store(sample(`"up":` + strconv.FormatInt(up, 10) + `,"down":` + strconv.FormatInt(down, 10)))
	}
	// Movement since the migrated baseline (10/20) is added; an unchanged
	// counter adds nothing.
	counters(100, 200)
	collect(100, 200)
	collect(100, 200)
	counters(150, 250)
	collect(150, 250)
	// A counter that went down -- reset on the node, the client deleted there
	// and restored at zero, the node rebuilt -- is a node-side reset: its new
	// value is the movement since. The total never goes back.
	counters(10, 20)
	collect(160, 270)
	// Nothing to read adds nothing, and keeps the baseline.
	for _, response := range []string{`{"clients":[]}`, sample(`"up":0`)} {
		payload.Store(response)
		collect(160, 270)
	}
	// A second node seen for the first time counts its counters in full.
	other := model.Node{Name: "second", BaseUrl: srv.URL, Enable: true, Token: "test"}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	counters(30, 40)
	if err := svc.collectNodeTraffic(&other); err != nil {
		t.Fatal(err)
	}
	// Local traffic keeps arriving through the ordinary stats path.
	if err := db.Model(&master).UpdateColumns(map[string]interface{}{"up": gorm.Expr("up + 5"), "down": gorm.Expr("down + 7")}).Error; err != nil {
		t.Fatal(err)
	}
	counters(20, 30)
	collect(205, 327)
	// A failed poll changes nothing.
	payload.Store(`{}`)
	if err := svc.collectNodeTraffic(&other); err == nil {
		t.Fatal("accepted missing clients inventory")
	}
	collectOther := func() {
		t.Helper()
		if err := svc.collectNodeTraffic(&other); err != nil {
			t.Fatal(err)
		}
	}
	counters(30, 40)
	collectOther()
	// Deleting a node keeps what it already carried; editing it keeps its baseline.
	edit, err := json.Marshal(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := (&NodeService{}).Save(db, "edit", edit); err != nil {
		t.Fatal(err)
	}
	collectOther()
	id, _ := json.Marshal(other.Id)
	if err := (&NodeService{}).Save(db, "del", id); err != nil {
		t.Fatal(err)
	}
	counters(20, 30)
	collect(205, 327)
	// A master reset zeroes the totals and keeps the baseline: the node's
	// counter, not yet reset there, is not counted a second time.
	if _, err := (&ClientService{}).ResetAllClientsTraffic(nil); err != nil {
		t.Fatal(err)
	}
	collect(0, 0)
	if master.TrafficResetAt == 0 {
		t.Fatal("reset stamp missing")
	}
	counters(25, 33)
	collect(5, 3)
	// The node applies the pushed reset: its counter drops and counts from zero.
	counters(1, 2)
	collect(6, 5)
	// The master ID, not the name, carries the identity.
	if err := db.Model(&master).UpdateColumn("name", "renamed").Error; err != nil {
		t.Fatal(err)
	}
	payload.Store(`{"clients":[{"id":91,"name":"renamed","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster","up":3,"down":4}]}`)
	collect(8, 7)
	// An unreadable baseline restarts from the current counters and adds
	// nothing for that round, instead of counting them in full.
	if err := db.Model(&model.Node{}).Where("id = ?", node.Id).UpdateColumn("baselines", json.RawMessage(`{"byId":`)).Error; err != nil {
		t.Fatal(err)
	}
	counters(500, 600)
	collect(8, 7)
	counters(510, 605)
	collect(18, 12)
}

func TestReconcileDeletesThenEditsThenCreatesByMasterID(t *testing.T) {
	id, zero := uint(5), uint(0)
	want := map[uint]map[string]interface{}{5: {"masterId": id, "name": "renamed"}}
	legacy := map[string][]nodeClientState{"renamed": {{Id: 92, MasterId: &zero, Name: "renamed"}}}
	matches, unresolved := matchLegacyClients(want, nil, legacy)
	if unresolved || matches[5].Id != 92 || !clientDiffers(want[5], matches[5]) {
		t.Fatal("legacy client not bound in place")
	}
	legacy = map[string][]nodeClientState{"other": {{Id: 93, MasterId: &zero, Name: "other"}}}
	matches, unresolved = matchLegacyClients(want, nil, legacy)
	if !unresolved || len(matches) != 0 {
		t.Fatal("ambiguous old client must not be guessed")
	}
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "reconcile-order.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	db := database.GetDB()
	fullInbound := `{"id":42,"panel_uid":"uid-42","type":"vless","tag":"remote","listen_port":443,"out_json":{"server":"node.example","server_port":443},"addrs":[]}`
	calls := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/inbounds"):
			if r.URL.Query().Get("id") == "" {
				_, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[{"id":42,"panel_uid":"uid-42","type":"vless","tag":"remote","users":[]}]}}`))
			} else {
				_, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[` + fullInbound + `]}}`))
			}
		case strings.HasSuffix(r.URL.Path, "/clients"):
			_, _ = w.Write([]byte(`{"success":true,"obj":{"clients":[{"id":70,"masterId":7,"name":"Alex","group":"@cluster"},{"id":90,"masterId":9,"name":"Before","group":"@cluster"}]}}`))
		case strings.HasSuffix(r.URL.Path, "/save"):
			action, raw := r.FormValue("action"), r.FormValue("data")
			switch action {
			case "del":
				var id uint
				if err := json.Unmarshal([]byte(raw), &id); err != nil || id != 70 {
					t.Errorf("delete %s, err=%v", raw, err)
				}
			case "edit", "new":
				var c struct {
					Id       uint   `json:"id"`
					MasterId uint   `json:"masterId"`
					Name     string `json:"name"`
				}
				if err := json.Unmarshal([]byte(raw), &c); err != nil {
					t.Error(err)
				}
				if action == "edit" && (c.Id != 90 || c.MasterId != 9 || c.Name != "After") {
					t.Errorf("incorrect edit: %+v", c)
				}
				if action == "new" && (c.Id != 0 || c.MasterId != 8 || c.Name != "Alex") {
					t.Errorf("incorrect create: %+v", c)
				}
			default:
				t.Errorf("unexpected action: %s", action)
			}
			calls <- action
			_, _ = w.Write([]byte(`{"success":true,"obj":null}`))
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	node := model.Node{Name: "test-order", BaseUrl: srv.URL, Enable: true}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	replica, err := buildReplicaInbound(json.RawMessage(fullInbound), node.Id)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(replica).Error; err != nil {
		t.Fatal(err)
	}
	assigned, _ := json.Marshal([]uint{replica.Id})
	for _, c := range []model.Client{
		{Id: 8, Name: "Alex", Enable: true, Config: json.RawMessage(`{}`), Inbounds: assigned, Links: json.RawMessage(`[]`)},
		{Id: 9, Name: "After", Enable: true, Config: json.RawMessage(`{}`), Inbounds: assigned, Links: json.RawMessage(`[]`)},
	} {
		if err := db.Create(&c).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := (&NodeSyncService{}).runReconcile(node.Id, 0); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 {
		t.Fatalf("got %d writes, want 3", len(calls))
	}
	for _, want := range []string{"del", "edit", "new"} {
		if got := <-calls; got != want {
			t.Fatalf("action=%s, want %s", got, want)
		}
	}
}

// A replica adopted before remote IDs existed is bound by its exact tag the
// first time it is refreshed, and its clients are pushed again from then on.
// Before, nothing ever bound one: adopting it again is refused on its tag, so
// every replica from before the upgrade stopped receiving client changes.
func TestLegacyReplicaIsBoundOnceByTag(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "legacy.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	db := database.GetDB()
	nodeID := uint(7)
	replica := model.Inbound{Type: "vless", Tag: "legacy", NodeId: &nodeID, Enable: true,
		Options: json.RawMessage(`{"listen_port":443}`), OutJson: json.RawMessage(`{"server":"node.example","server_port":443}`), Addrs: json.RawMessage(`[]`)}
	if err := db.Create(&replica).Error; err != nil {
		t.Fatal(err)
	}
	ids, _ := json.Marshal([]uint{replica.Id})
	bob := model.Client{Name: "bob", Enable: false, Config: json.RawMessage(`{"vless":{"uuid":"11111111-2222-3333-4444-555555555555"}}`), Inbounds: ids, Links: json.RawMessage(`[]`)}
	if err := db.Create(&bob).Error; err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[{"id":12,"type":"vless","tag":"legacy","listen_port":443,"out_json":{"server":"node.example","server_port":443},"addrs":[]}]}}`))
	}))
	defer srv.Close()
	node := &model.Node{Id: nodeID, Name: "node", BaseUrl: srv.URL}
	svc := &NodeSyncService{}
	inv := vlessInventory(map[string]uint{"legacy": 12})

	// Matched before the refresh writes anything: the same round pushes it.
	want, retained, err := svc.expectedClients(nodeID, inv)
	if err != nil || retained[bob.Id] || !jsonEqual(want[bob.Id]["inbounds"], json.RawMessage(`[12]`)) || want[bob.Id]["enable"] != false {
		t.Fatalf("legacy replica's client not pushed: %v %v %v", want, retained, err)
	}
	if changed, err := svc.refreshReplicas(node, srv.Client(), inv); !changed || err != nil {
		t.Fatalf("legacy replica not bound: %v, %v", changed, err)
	}
	var got model.Inbound
	if err := db.First(&got, replica.Id).Error; err != nil || got.RemoteId == nil || *got.RemoteId != 12 {
		t.Fatalf("remote id not stored: %+v, %v", got, err)
	}
	// Bound now: a later rename on the node follows the ID, not the tag.
	if m := matchReplicas([]model.Inbound{got}, vlessInventory(map[string]uint{"renamed": 12, "legacy": 99})); m[got.Id].Id != 12 {
		t.Fatalf("bound replica did not follow its ID: %v", m)
	}
}

// A bound replica whose remote ID now holds an inbound of another type and tag
// is not followed. Its inbound is still on the node, and so is its clients'
// access to it: they are pushed without it (or, with nothing else left, not
// expected at all, which removes them), never retained -- a retained client
// keeps that access past a quota, an expiry or a switch-off here. A replica
// whose inbound is gone keeps the retained treatment: there is nothing left
// there to reach.
func TestRejectedRemoteIDTakesClientsOffTheInbound(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "rejected.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	db := database.GetDB()
	nodeID := uint(7)
	replica := func(tag string, remote uint) model.Inbound {
		r := remote
		row := model.Inbound{Type: "vless", Tag: tag, NodeId: &nodeID, RemoteId: &r, Enable: true,
			Options: json.RawMessage(`{"listen_port":443}`), OutJson: json.RawMessage(`{"server":"node.example","server_port":443}`), Addrs: json.RawMessage(`[]`)}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}
	retyped := replica("vless-a", 5) // inbound 5 is now trojan "tro" on the node
	kept := replica("vless-b", 6)    // unchanged
	gone := replica("vless-g", 9)    // deleted on the node
	client := func(name string, enable bool, rows ...model.Inbound) model.Client {
		ids := make([]uint, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.Id)
		}
		raw, _ := json.Marshal(ids)
		c := model.Client{Name: name, Enable: enable, Config: json.RawMessage(`{"vless":{"uuid":"11111111-2222-3333-4444-555555555555"}}`), Inbounds: raw, Links: json.RawMessage(`[]`)}
		if err := db.Create(&c).Error; err != nil {
			t.Fatal(err)
		}
		return c
	}
	bob := client("bob", false, retyped)
	carol := client("carol", true, retyped, kept)
	dave := client("dave", true, gone)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query().Get("id"); q != "6" {
			t.Errorf("refresh asked for %q; only the matched inbound 6 should be read", q)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[{"id":6,"type":"vless","tag":"vless-b","listen_port":443,"out_json":{"server":"node.example","server_port":443},"addrs":[]}]}}`))
	}))
	defer srv.Close()
	node := &model.Node{Id: nodeID, Name: "node", BaseUrl: srv.URL}
	svc := &NodeSyncService{}
	inv := newNodeInventory([]remoteInbound{{Id: 5, Tag: "tro", Type: "trojan"}, {Id: 6, Tag: "vless-b", Type: "vless"}})

	if _, err := svc.refreshReplicas(node, srv.Client(), inv); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	var got model.Inbound
	if err := db.First(&got, retyped.Id).Error; err != nil || got.Tag != "vless-a" || got.Type != "vless" || got.RemoteId == nil || *got.RemoteId != 5 {
		t.Fatalf("rejected replica was rewritten: %+v, %v", got, err)
	}

	want, retained, err := svc.expectedClients(nodeID, inv)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := want[bob.Id]; ok || retained[bob.Id] {
		t.Errorf("bob (only on the rejected replica): expected=%v retained=%v; want neither, so the node drops him", ok, retained[bob.Id])
	}
	if c, ok := want[carol.Id]; !ok || retained[carol.Id] || !jsonEqual(c["inbounds"], json.RawMessage(`[6]`)) {
		t.Errorf("carol should be pushed onto inbound 6 alone: %v, retained=%v", want[carol.Id], retained[carol.Id])
	}
	if _, ok := want[dave.Id]; ok || !retained[dave.Id] {
		t.Errorf("dave (only on a replica whose inbound is gone) should be retained: expected=%v retained=%v", ok, retained[dave.Id])
	}
}

// Once a replica has the node's identity, only the identity decides: an ID
// that now holds a different inbound of the same type -- a rebuilt node, or
// one restored from a backup -- is not followed, which type-or-tag alone
// could not tell from a rename; the same inbound is followed through any edit.
func TestMatchReplicasByIdentity(t *testing.T) {
	id := func(v uint) *uint { return &v }
	inv := newNodeInventory([]remoteInbound{
		{Id: 1, Tag: "vless-z", Type: "vless", uid: "new-1"},
		{Id: 2, Tag: "tro", Type: "trojan", uid: "u-2"},
		{Id: 3, Tag: "renamed", Type: "vless", uid: "u-3"},
	})
	replicas := []model.Inbound{
		{Id: 10, Tag: "vless-a", Type: "vless", RemoteId: id(1), RemoteUid: "u-1"}, // same type, other inbound
		{Id: 11, Tag: "vless-b", Type: "vless", RemoteId: id(2), RemoteUid: "u-2"}, // same inbound, retyped and renamed
		{Id: 12, Tag: "old", Type: "vless", RemoteId: id(3)},                       // bound before identities: checked once
	}
	got := matchReplicas(replicas, inv)
	if _, ok := got[10]; ok {
		t.Error("followed an ID that now holds another inbound of the same type")
	}
	if got[11].Id != 2 {
		t.Errorf("did not follow its own inbound through a retype and rename: %v", got[11])
	}
	if got[12].Id != 3 {
		t.Errorf("a replica bound before identities was not matched by type: %v", got[12])
	}
	if _, rejected := replicaRejected(replicas[0], got, inv); !rejected {
		t.Error("a same-type reuse is not reported as rejected, so its clients would be retained")
	}
}

// A node that does not report identities is older than this panel: import and
// reconcile stop with that reason rather than follow IDs blindly.
func TestReadNodeInboundsRequiresIdentities(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[{"id":1,"type":"vless","tag":"a","users":[]}]}}`))
	}))
	defer srv.Close()
	_, err := (&NodeSyncService{}).readNodeInbounds(&model.Node{Name: "old", BaseUrl: srv.URL}, srv.Client())
	if err == nil || !strings.Contains(err.Error(), "upgrade") {
		t.Fatalf("an inventory without identities = %v, want an upgrade error", err)
	}
}

// End to end on the same-type reuse: the row is left alone, its client is
// taken off the node; and a replica bound before identities existed records
// the node's on its first refresh.
func TestSameTypeReuseIsNotFollowed(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "reuse.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	db := database.GetDB()
	nodeID := uint(7)
	replica := func(tag string, remote uint, uid string) model.Inbound {
		r := remote
		row := model.Inbound{Type: "vless", Tag: tag, NodeId: &nodeID, RemoteId: &r, RemoteUid: uid, Enable: true,
			Options: json.RawMessage(`{"listen_port":443}`), OutJson: json.RawMessage(`{"server":"node.example","server_port":443}`), Addrs: json.RawMessage(`[]`)}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}
	reused := replica("vless-a", 1, "u-1") // id 1 is now vless-z, another inbound
	unbound := replica("vless-b", 2, "")   // bound before identities existed
	ids, _ := json.Marshal([]uint{reused.Id})
	alice := model.Client{Name: "alice", Enable: true, Config: json.RawMessage(`{"vless":{"uuid":"11111111-2222-3333-4444-555555555555"}}`), Inbounds: ids, Links: json.RawMessage(`[]`)}
	if err := db.Create(&alice).Error; err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query().Get("id"); q != "2" {
			t.Errorf("refresh asked for %q; only inbound 2 is the same one", q)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[{"id":2,"panel_uid":"u-2","type":"vless","tag":"vless-b","listen_port":443,"out_json":{"server":"node.example","server_port":443},"addrs":[]}]}}`))
	}))
	defer srv.Close()
	node := &model.Node{Id: nodeID, Name: "node", BaseUrl: srv.URL}
	svc := &NodeSyncService{}
	inv := newNodeInventory([]remoteInbound{
		{Id: 1, Tag: "vless-z", Type: "vless", uid: "new-1"},
		{Id: 2, Tag: "vless-b", Type: "vless", uid: "u-2"},
	})
	if _, err := svc.refreshReplicas(node, srv.Client(), inv); err != nil {
		t.Fatal(err)
	}
	var got model.Inbound
	if err := db.First(&got, reused.Id).Error; err != nil || got.Tag != "vless-a" || got.RemoteUid != "u-1" {
		t.Fatalf("reused-ID replica was rewritten: %+v, %v", got, err)
	}
	var bound model.Inbound
	if err := db.First(&bound, unbound.Id).Error; err != nil || bound.RemoteUid != "u-2" {
		t.Fatalf("identity not recorded on first refresh: %+v, %v", bound, err)
	}
	want, retained, err := svc.expectedClients(nodeID, inv)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := want[alice.Id]; ok || retained[alice.Id] {
		t.Errorf("alice (only on the reused-ID replica): expected=%v retained=%v; want neither", ok, retained[alice.Id])
	}
}
