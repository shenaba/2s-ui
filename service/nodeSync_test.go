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
)

func TestEmptyNodeClientListsAreArrays(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "empty-clients.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	svc := &ClientService{}
	for _, read := range []func() (*[]model.Client, error){svc.GetAll, svc.GetAllWithConfig} {
		rows, err := read()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(rows)
		if err != nil || string(raw) != "[]" {
			t.Fatalf("empty client inventory = %s, %v; want []", raw, err)
		}
	}
}

// expectedClients is the single place that decides what a node receives, and
// nothing else asserts on its output: a field dropped from that map would ship
// silently, leaving the node to enforce a limit it was never told about. That
// makes it worth pinning the payload here rather than only in a live cluster.
func TestExpectedClientsCarriesClientSettings(t *testing.T) {
	// expectedClients reads the package-level handle rather than taking one, so
	// the DB has to be installed globally. CloseDBForTest puts it back on the way
	// out: leaving a closed pool behind the global would fail whatever ran next
	// with "sql: database is closed", from a handle it never set up, and today
	// nothing catches that but the alphabetical order of the test files.
	dir := t.TempDir()
	if err := database.InitDB(filepath.Join(dir, "test.db")); err != nil {
		t.Fatalf("init db: %v", err)
	}
	db := database.GetDB()
	// Registered after TempDir's own cleanup, so LIFO runs it first: Windows
	// refuses to delete the file while the pool still holds it open.
	t.Cleanup(func() {
		if err := database.CloseDBForTest(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})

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

	if limitIp, _ := util.AsInt64(got["limitIp"]); limitIp != 3 {
		t.Errorf("limitIp = %v, want the master's 3 copied verbatim", got["limitIp"])
	}
	if volume, _ := util.AsInt64(got["volume"]); volume != seed.Volume {
		t.Errorf("volume = %v, want %d", got["volume"], seed.Volume)
	}
	if expiry, _ := util.AsInt64(got["expiry"]); expiry != 1786000000 {
		t.Errorf("expiry = %v, want it copied", got["expiry"])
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
	for _, key := range []string{"up", "down", "totalUp", "totalDown"} {
		if _, ok := got[key]; ok {
			t.Errorf("server-local counter %s leaked into settings sync", key)
		}
	}
	rows, err := (&ClientService{}).GetAllWithConfig()
	if err != nil || len(*rows) != 1 {
		t.Fatalf("full client projection: %v", err)
	}
	projected := (*rows)[0]
	projected.MasterId = seed.Id
	projected.Inbounds = json.RawMessage(`[42]`)
	raw, err := json.Marshal(projected)
	if err != nil { t.Fatal(err) }
	var cur nodeClientState
	if err := json.Unmarshal(raw, &cur); err != nil { t.Fatal(err) }
	if clientDiffers(got, cur) {
		t.Fatalf("identical client settings differ: %s", raw)
	}
	for key, value := range map[string]interface{}{
		"volume": int64(1), "autoReset": false, "delayStart": true,
		"resetDays": 31, "resetDayOfMonth": 1, "nextReset": int64(1986000001),
		"trafficResetAt": int64(1786000000001), "desc": "new", "remark": "new",
	} {
		old := got[key]
		got[key] = value
		if !clientDiffers(got, cur) { t.Errorf("changed %s not detected", key) }
		got[key] = old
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
	cfgReordered := json.RawMessage(`{"vless":{"uuid":"a"} }`)
	cfgOther := json.RawMessage(`{"vless":{"uuid":"b"}}`)
	inbounds := json.RawMessage(`[1,2]`)

	want := func(mods map[string]interface{}) map[string]interface{} {
		m := map[string]interface{}{
			"enable":   true,
			"expiry":   int64(100),
			"config":   cfg,
			"inbounds": inbounds,
		}
		for k, v := range mods {
			m[k] = v
		}
		return m
	}
	cur := nodeClientState{Enable: true, Expiry: 100, Config: cfg, Inbounds: inbounds}

	t.Run("identical", func(t *testing.T) {
		if clientDiffers(want(nil), cur) {
			t.Error("identical state reported as differing")
		}
	})
	t.Run("config compared structurally, not byte-wise", func(t *testing.T) {
		c := cur
		c.Config = cfgReordered
		if clientDiffers(want(nil), c) {
			t.Error("whitespace-only config difference reported as differing")
		}
	})
	t.Run("real config change", func(t *testing.T) {
		c := cur
		c.Config = cfgOther
		if !clientDiffers(want(nil), c) {
			t.Error("changed config not detected")
		}
	})
	t.Run("enable and expiry", func(t *testing.T) {
		if !clientDiffers(want(map[string]interface{}{"enable": false}), cur) {
			t.Error("changed enable not detected")
		}
		if !clientDiffers(want(map[string]interface{}{"expiry": int64(200)}), cur) {
			t.Error("changed expiry not detected")
		}
	})
	t.Run("inbounds", func(t *testing.T) {
		c := cur
		c.Inbounds = json.RawMessage(`[1]`)
		if !clientDiffers(want(nil), c) {
			t.Error("changed inbounds not detected")
		}
	})

	t.Run("cleared node config is restored", func(t *testing.T) {
		for _, empty := range []json.RawMessage{nil, json.RawMessage(""), json.RawMessage("null")} {
			c := cur
			c.Config = empty
			if !clientDiffers(want(nil), c) {
				t.Error("missing node config was not detected")
			}
		}
	})
	t.Run("cleared master config is authoritative", func(t *testing.T) {
		w := want(map[string]interface{}{"config": json.RawMessage(nil)})
		if !clientDiffers(w, cur) {
			t.Fatal("master clearing config was not detected")
		}
		c := cur
		c.Config = json.RawMessage("null")
		if clientDiffers(w, c) {
			t.Error("null and absent config should not cause repeated writes")
		}
		c.Enable = false
		if !clientDiffers(w, c) {
			t.Error("enable change missed when config was absent")
		}
	})

	t.Run("limitIp change is detected", func(t *testing.T) {
		two := 2
		c := cur
		c.LimitIp = &two
		if !clientDiffers(want(map[string]interface{}{"limitIp": 3}), c) {
			t.Error("changed IP limit not detected")
		}
		if clientDiffers(want(map[string]interface{}{"limitIp": 2}), c) {
			t.Error("matching IP limit reported as differing")
		}
	})

	// Same guard as config: a node predating the column omits it, and reading
	// that as 0 would re-push every limited client on every round forever.
	t.Run("absent node limitIp is not a difference", func(t *testing.T) {
		if clientDiffers(want(map[string]interface{}{"limitIp": 2}), cur) {
			t.Error("node without a limit_ip column reported as differing")
		}
	})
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
		Type: "vless", Tag: "vless-node", NodeId: &nid, RemoteId: &remote,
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
	tagToId := vlessInventory(map[string]uint{"vless-node": 9})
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

// A legacy replica is matched once, then follows its owner ID, not its name.
func TestReplicaIdentitySurvivesRename(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "identity.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	db := database.GetDB()
	nodeID, remote := uint(7), uint(12)
	replica := model.Inbound{Type: "vless", Tag: "old", NodeId: &nodeID, RemoteId: &remote, Options: json.RawMessage(`{"listen_port":443}`), OutJson: json.RawMessage(`{"server":"node.example","server_port":443}`), Addrs: json.RawMessage(`[]`)}
	if err := db.Create(&replica).Error; err != nil {
		t.Fatal(err)
	}
	local := model.Inbound{Type: "vless", Tag: "local"}
	if err := db.Create(&local).Error; err != nil {
		t.Fatal(err)
	}
	ids, _ := json.Marshal([]uint{replica.Id, local.Id})
	c := model.Client{Name: "alice", Enable: true, Config: json.RawMessage(`{"vless":{"uuid":"11111111-2222-3333-4444-555555555555"}}`), Inbounds: ids, Links: json.RawMessage(`[{"remark":"manual","type":"external","uri":"vless://external"}]`)}
	if err := db.Create(&c).Error; err != nil {
		t.Fatal(err)
	}
	tag := "old"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("id") != "12" {
			t.Errorf("wrong remote ID: %q", r.URL.Query().Get("id"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[{"id":12,"type":"vless","tag":"` + tag + `","listen_port":8443,"out_json":{"server":"node.example","server_port":8443},"addrs":[]}]}}`))
	}))
	defer srv.Close()
	node := &model.Node{Id: nodeID, Name: "node", BaseUrl: srv.URL}
	svc := &NodeSyncService{}
	refresh := func(inventory map[string]uint) {
		t.Helper()
		changed, err := svc.refreshReplicas(node, srv.Client(), vlessInventory(inventory))
		if err != nil || !changed {
			t.Fatalf("refresh = %v, %v", changed, err)
		}
	}
	refresh(map[string]uint{"old": 12})
	tag = "new"
	refresh(map[string]uint{"new": 12, "old": 99})
	var got model.Inbound
	if err := db.First(&got, replica.Id).Error; err != nil {
		t.Fatal(err)
	}
	if got.Tag != "new" || got.RemoteId == nil || *got.RemoteId != 12 {
		t.Fatalf("wrong replica identity: %+v", got)
	}
	want, retained, err := svc.expectedClients(nodeID, vlessInventory(map[string]uint{"new": 12, "old": 99}))
	if err != nil || retained[c.Id] || !jsonEqual(want[c.Id]["inbounds"], json.RawMessage(`[12]`)) {
		t.Fatalf("client binding lost: %v, %v", want, err)
	}
	var stored model.Client
	if err := db.First(&stored, c.Id).Error; err != nil {
		t.Fatal(err)
	}
	if !jsonEqual(stored.Inbounds, ids) {
		t.Fatal("rename changed the master client assignment")
	}
	var links []map[string]string
	if err := json.Unmarshal(stored.Links, &links); err != nil {
		t.Fatal(err)
	}
	if len(links) != 2 || links[0]["remark"] != "new" || links[0]["type"] != "local" || !strings.Contains(links[0]["uri"], "node.example:8443") {
		t.Fatalf("renamed replica link not refreshed: %s", stored.Links)
	}
	// The old ID is absent, even though its tag has been reused by ID 99.
	// The master snapshot, enable flag, links and assignments must not change.
	before := got
	beforeLinks := append(json.RawMessage(nil), stored.Links...)
	missing := vlessInventory(map[string]uint{"new": 99})
	if changed, err := svc.refreshReplicas(node, srv.Client(), missing); changed || err != nil {
		t.Fatalf("missing ID must not change replica: %v, %v", changed, err)
	}
	if err := db.First(&got, replica.Id).Error; err != nil {
		t.Fatal(err)
	}
	if !got.Enable || got.Tag != before.Tag || got.RemoteId == nil || *got.RemoteId != 12 ||
		!jsonEqual(got.Options, before.Options) || !jsonEqual(got.OutJson, before.OutJson) || !jsonEqual(got.Addrs, before.Addrs) {
		t.Fatalf("missing ID changed replica: %+v", got)
	}
	if err := db.First(&stored, c.Id).Error; err != nil {
		t.Fatal(err)
	}
	if !jsonEqual(stored.Inbounds, ids) || !jsonEqual(stored.Links, beforeLinks) {
		t.Fatalf("missing ID changed assignments or links: %s %s", stored.Inbounds, stored.Links)
	}
	want, retained, err = svc.expectedClients(nodeID, missing)
	if err != nil || len(want) != 0 || !retained[c.Id] {
		t.Fatalf("missing ID must not push or delete client: %v, %v, %v", want, retained, err)
	}
	if changed, err := svc.refreshReplicas(node, srv.Client(), missing); changed || err != nil {
		t.Fatalf("second missing round changed replica: %v, %v", changed, err)
	}
	// An explicit unassignment is different from a missing remote inbound.
	if err := db.Model(&stored).Update("inbounds", json.RawMessage(`[]`)).Error; err != nil {
		t.Fatal(err)
	}
	want, retained, err = svc.expectedClients(nodeID, missing)
	if err != nil || len(want) != 0 || retained[c.Id] {
		t.Fatalf("explicit unassignment was not recognized: %v, %v, %v", want, retained, err)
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
		{Id: 10, Tag: "a", Type: "vless"},                        // legacy: no automatic match
		{Id: 11, Tag: "c", Type: "vless", RemoteId: id(2)},       // same stored ID, mutable tag and type
		{Id: 12, Tag: "d", Type: "vless", RemoteId: id(4)},       // new ID, same tag: no match
		{Id: 13, Tag: "old", Type: "vless", RemoteId: id(7)},     // renamed on the node
		{Id: 14, Tag: "retyped", Type: "vless", RemoteId: id(8)}, // its type edited on the node
		{Id: 15, Tag: "gone", Type: "vless", RemoteId: id(9)},    // deleted there
		{Id: 16, Tag: "gone-legacy", Type: "vless"},              // legacy, deleted or renamed there
	}
	got := matchReplicas(replicas, inv)
	want := map[uint]uint{11: 2, 13: 7, 14: 8}
	if len(got) != len(want) {
		t.Errorf("matched %d replicas, want %d: %v", len(got), len(want), got)
	}
	for rid, remote := range want {
		if got[rid].Id != remote {
			t.Errorf("replica %d matched %d, want %d", rid, got[rid].Id, remote)
		}
	}
	// A legacy row never claims a remote inbound by tag.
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
	if err := db.Where("name = ?", "bob").First(&bobRow).Error; err != nil { t.Fatal(err) }
	if err := db.Where("name = ?", "broken").First(&brokenRow).Error; err != nil { t.Fatal(err) }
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

func TestNodeTrafficUsesLeanClientsAndReplacesSnapshots(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "traffic.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	db := database.GetDB()
	master := model.Client{Name: "alice", Enable: true}
	if err := db.Create(&master).Error; err != nil {
		t.Fatal(err)
	}
	var payload atomic.Value
	payload.Store(`{"clients":[{"name":"alice","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster","up":100,"down":200}]}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("full") != "" {
			t.Error("traffic collection requested full client configurations")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"obj":` + payload.Load().(string) + `}`))
	}))
	defer srv.Close()
	node := model.Node{Name: "traffic-node", BaseUrl: srv.URL, Enable: true}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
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
	collect(100, 200)
	collect(100, 200)
	payload.Store(`{"clients":[{"name":"alice","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster","up":150,"down":250}]}`)
	collect(150, 250)
	payload.Store(`{"clients":[{"name":"alice","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster","up":10,"down":20}]}`)
	collect(10, 20)
	payload.Store(`{}`)
	if err := db.First(&node, node.Id).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.collectNodeTraffic(&node); err == nil {
		t.Fatal("accepted missing clients inventory")
	}
	payload.Store(`{"clients":[{"name":"alice","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster","up":10,"down":20}]}`)
	collect(10, 20)
	payload.Store(`{"clients":[]}`)
	collect(10, 20)
	payload.Store(`{"clients":[{"name":"alice","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster","up":0}]}`)
	collect(10, 20)
	other := model.Node{Name: "second", BaseUrl: srv.URL, Enable: true, Token: "test"}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	payload.Store(`{"clients":[{"name":"alice","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster","up":30,"down":40}]}`)
	if err := svc.collectNodeTraffic(&other); err != nil {
		t.Fatal(err)
	}
	// Local counters keep using the ordinary stats update path.
	if err := db.Model(&master).UpdateColumns(map[string]interface{}{"up": 45, "down": 67}).Error; err != nil {
		t.Fatal(err)
	}
	payload.Store(`{"clients":[{"name":"alice","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster","up":20,"down":30}]}`)
	collect(55, 77)
	// A failed poll cannot remove the second node's contribution.
	payload.Store(`{}`)
	if err := svc.collectNodeTraffic(&other); err == nil {
		t.Fatal("accepted missing clients inventory")
	}
	payload.Store(`{"clients":[{"name":"alice","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster","up":20,"down":30}]}`)
	collect(55, 77)
	// Connection edits keep the existing snapshot; only explicit deletion
	// removes the node's contribution from the sum.
	edit, err := json.Marshal(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := (&NodeService{}).Save(db, "edit", edit); err != nil {
		t.Fatal(err)
	}
	id, _ := json.Marshal(other.Id)
	if err := (&NodeService{}).Save(db, "del", id); err != nil {
		t.Fatal(err)
	}
	collect(25, 37)
	if _, err := (&ClientService{}).ResetAllClientsTraffic(nil); err != nil {
		t.Fatal(err)
	}
	collect(0, 0) // node has not yet acknowledged the reset
	if master.TrafficResetAt == 0 {
		t.Fatal("reset stamp missing")
	}
	payload.Store(`{"clients":[{"name":"alice","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster","up":1,"down":2,"trafficResetAt":` + strconv.FormatInt(master.TrafficResetAt, 10) + `}]}`)
	collect(1, 2)
	if err := db.Model(&master).UpdateColumn("name", "renamed").Error; err != nil { t.Fatal(err) }
	// The node has not yet received the new name, but its master ID is unchanged.
	collect(1, 2)
	payload.Store(`{"clients":[{"id":91,"name":"renamed","masterId":` + strconv.FormatUint(uint64(master.Id), 10) + `,"group":"@cluster","up":3,"down":4,"trafficResetAt":` + strconv.FormatInt(master.TrafficResetAt, 10) + `}]}`)
	collect(3, 4)
	// A second, identical sample must not increase the total.
	collect(3, 4)
}


func TestTrafficCacheMigrationKeepsNumericNamesDistinctFromIDs(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	path := filepath.Join(t.TempDir(), "traffic-id.db")
	if err := database.InitDB(path); err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	db := database.GetDB()
	master := model.Client{Id: 7, Name: "123", Enable: true, Up: 15, Down: 25}
	if err := db.Create(&master).Error; err != nil { t.Fatal(err) }
	node := model.Node{Name: "legacy", Enable: true, Baselines: json.RawMessage(`{"123":{"up":10,"down":20}}`)}
	if err := db.Create(&node).Error; err != nil { t.Fatal(err) }
	if err := database.CloseDBForTest(); err != nil { t.Fatal(err) }
	if err := database.InitDB(path); err != nil { t.Fatal(err) }
	db = database.GetDB()
	if err := db.First(&node, node.Id).Error; err != nil { t.Fatal(err) }
	snapshot, err := readTrafficSnapshot(node.Baselines)
	if err != nil || len(snapshot) != 1 || snapshot[master.Id].Up != 10 || snapshot[master.Id].Down != 20 {
		t.Fatalf("legacy traffic cache not converted by client ID: %v, %v", snapshot, err)
	}
	up, down := int64(11), int64(21)
	if err := replaceNodeTraffic(db, node.Id, map[uint]nodeClientState{master.Id: {Up: &up, Down: &down}}, false); err != nil { t.Fatal(err) }
	if err := db.First(&master, master.Id).Error; err != nil { t.Fatal(err) }
	if master.Up != 16 || master.Down != 26 { t.Fatalf("migration double-counted traffic: %+v", master) }
}

func TestMasterIDIdentityAndLegacyBinding(t *testing.T) {
	id, zero := uint(5), uint(0)
	want := map[uint]map[string]interface{}{5: {"masterId": id, "name": "renamed"}}
	bound := nodeClientState{Id: 91, MasterId: &id, Name: "old"}
	if !clientDiffers(want[5], bound) { t.Fatal("rename not detected") }
	actual := map[uint]nodeClientState{5: bound}
	matches, unresolved := matchLegacyClients(want, actual, nil)
	if unresolved || len(matches) != 0 || actual[5].Id != 91 { t.Fatal("bound client must keep its local ID") }
	legacy := map[string][]nodeClientState{"renamed": {{Id: 92, MasterId: &zero, Name: "renamed"}}}
	matches, unresolved = matchLegacyClients(want, nil, legacy)
	if unresolved || matches[5].Id != 92 || !clientDiffers(want[5], matches[5]) { t.Fatal("legacy client not bound in place") }
	legacy = map[string][]nodeClientState{"other": {{Id: 93, MasterId: &zero, Name: "other"}}}
	matches, unresolved = matchLegacyClients(want, nil, legacy)
	if !unresolved || len(matches) != 0 { t.Fatal("ambiguous old client must not be guessed") }
}

func TestCompletedNodeResetDoesNotRewindSchedule(t *testing.T) {
	raw := []byte(`{"autoReset":true,"delayStart":false,"resetDays":30,"resetDayOfMonth":0,"nextReset":2592001,"trafficResetAt":1000}`)
	var cur nodeClientState
	if err := json.Unmarshal(raw, &cur); err != nil { t.Fatal(err) }
	want := map[string]interface{}{"autoReset": true, "delayStart": false, "resetDays": 30, "resetDayOfMonth": 0, "nextReset": int64(1)}
	keepCompletedReset(want, cur)
	if want["nextReset"] != int64(2592001) { t.Fatalf("completed boundary rewound: %v", want) }
	want["nextReset"] = int64(1)
	want["resetDays"] = 31
	keepCompletedReset(want, cur)
	if want["nextReset"] != int64(1) { t.Fatalf("master's policy change was ignored: %v", want) }
}

func TestReconcileDeletesThenEditsThenCreatesByMasterID(t *testing.T) {
    logger.InitLogger(logging.CRITICAL)
    if err := database.InitDB(filepath.Join(t.TempDir(), "reconcile-order.db")); err != nil { t.Fatal(err) }
    t.Cleanup(func() { _ = database.CloseDBForTest() })
    db := database.GetDB()
    fullInbound := `{"id":42,"type":"vless","tag":"remote","listen_port":443,"out_json":{"server":"node.example","server_port":443},"addrs":[]}`
    calls := make(chan string, 8)
    srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        w.Header().Set("Content-Type", "application/json")
        switch {
        case strings.HasSuffix(r.URL.Path, "/inbounds"):
            if r.URL.Query().Get("id") == "" {
                _, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[{"id":42,"type":"vless","tag":"remote","users":[]}]}}`))
            } else {
                _, _ = w.Write([]byte(`{"success":true,"obj":{"inbounds":[`+fullInbound+`]}}`))
            }
        case strings.HasSuffix(r.URL.Path, "/clients"):
            _, _ = w.Write([]byte(`{"success":true,"obj":{"clients":[{"id":70,"masterId":7,"name":"Alex","group":"@cluster"},{"id":90,"masterId":9,"name":"Before","group":"@cluster"}]}}`))
        case strings.HasSuffix(r.URL.Path, "/save"):
            action, raw := r.FormValue("action"), r.FormValue("data")
            switch action {
            case "del":
                var id uint
                if err := json.Unmarshal([]byte(raw), &id); err != nil || id != 70 { t.Errorf("delete %s, err=%v", raw, err) }
            case "edit", "new":
                var c struct { Id uint `json:"id"`; MasterId uint `json:"masterId"`; Name string `json:"name"` }
                if err := json.Unmarshal([]byte(raw), &c); err != nil { t.Error(err) }
                if action == "edit" && (c.Id != 90 || c.MasterId != 9 || c.Name != "After") { t.Errorf("incorrect edit: %+v", c) }
                if action == "new" && (c.Id != 0 || c.MasterId != 8 || c.Name != "Alex") { t.Errorf("incorrect create: %+v", c) }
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
    if err := db.Create(&node).Error; err != nil { t.Fatal(err) }
    replica, err := buildReplicaInbound(json.RawMessage(fullInbound), node.Id)
    if err != nil { t.Fatal(err) }
    if err := db.Create(replica).Error; err != nil { t.Fatal(err) }
    assigned, _ := json.Marshal([]uint{replica.Id})
    for _, c := range []model.Client{
        {Id: 8, Name: "Alex", Enable: true, Config: json.RawMessage(`{}`), Inbounds: assigned, Links: json.RawMessage(`[]`)},
        {Id: 9, Name: "After", Enable: true, Config: json.RawMessage(`{}`), Inbounds: assigned, Links: json.RawMessage(`[]`)},
    } {
        if err := db.Create(&c).Error; err != nil { t.Fatal(err) }
    }
    if err := (&NodeSyncService{}).runReconcile(node.Id, 0); err != nil { t.Fatal(err) }
    if len(calls) != 3 { t.Fatalf("got %d writes, want 3", len(calls)) }
    for _, want := range []string{"del", "edit", "new"} {
        if got := <-calls; got != want { t.Fatalf("action=%s, want %s", got, want) }
    }
}
