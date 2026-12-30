package service

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
)

func TestSubRemarkPrefixRebuildsLinks(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "test.db")); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	// Setting rows are seeded the first time the settings page loads them;
	// Save only updates rows that exist.
	if _, err := (&SettingService{}).GetAllSetting(); err != nil {
		t.Fatal(err)
	}
	inbound := model.Inbound{Type: "vless", Tag: "vl", Options: json.RawMessage(`{"listen_port": 443}`), Addrs: json.RawMessage(`[]`), OutJson: json.RawMessage(`{}`)}
	if err := db.Create(&inbound).Error; err != nil {
		t.Fatal(err)
	}
	client := model.Client{
		Enable:   true,
		Name:     "c1",
		Remark:   "alice",
		Config:   json.RawMessage(`{"vless": {"name": "c1", "uuid": "8b5e6d3c-3f3e-4c1a-9b1e-2b8a4f6f0a11"}}`),
		Inbounds: json.RawMessage(fmt.Sprintf("[%d]", inbound.Id)),
		Links:    json.RawMessage(`[]`),
	}
	if err := db.Create(&client).Error; err != nil {
		t.Fatal(err)
	}

	links := func(prefix string) string {
		t.Helper()
		tx := db.Begin()
		defer tx.Commit()
		if err := (&SettingService{}).Save(tx, json.RawMessage(`{"subRemarkPrefix": "`+prefix+`"}`)); err != nil {
			t.Fatal(err)
		}
		inbounds := []model.Inbound{inbound}
		if err := (&ClientService{}).UpdateLinksByInboundChange(tx, &inbounds, "example.com", ""); err != nil {
			t.Fatal(err)
		}
		var stored model.Client
		if err := tx.First(&stored, client.Id).Error; err != nil {
			t.Fatal(err)
		}
		return string(stored.Links)
	}

	if got := links("false"); strings.Contains(got, "alice") || !strings.Contains(got, "vless://") {
		t.Errorf("prefix off: links still carry the remark or are missing: %s", got)
	}
	if got := links("true"); !strings.Contains(got, "alice-vl") {
		t.Errorf("prefix on: links lack the remark: %s", got)
	}
}

// Rebuilding links uses the remote snapshot, not the master hostname.
func TestRebuildLocalLinksIncludesNodeReplicas(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "test.db")); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	nodeId := uint(7)
	local := model.Inbound{Type: "vless", Tag: "local-vl", Options: json.RawMessage(`{"listen_port": 443}`), Addrs: json.RawMessage(`[]`), OutJson: json.RawMessage(`{}`)}
	replica := model.Inbound{Type: "vless", Tag: "node-vl", NodeId: &nodeId, Options: json.RawMessage(`{"listen_port": 8443}`), Addrs: json.RawMessage(`[]`), OutJson: json.RawMessage(`{"server":"node.example.com","server_port":8443}`)}
	for _, in := range []*model.Inbound{&local, &replica} {
		if err := db.Create(in).Error; err != nil {
			t.Fatal(err)
		}
	}
	client := model.Client{
		Enable:   true,
		Name:     "c1",
		Config:   json.RawMessage(`{"vless": {"name": "c1", "uuid": "8b5e6d3c-3f3e-4c1a-9b1e-2b8a4f6f0a11"}}`),
		Inbounds: json.RawMessage(fmt.Sprintf("[%d, %d]", local.Id, replica.Id)),
		Links:    json.RawMessage(`[{"remark": "node-vl", "type": "external", "uri": "vless://x@node.example.com:8443#node-vl"}]`),
	}
	if err := db.Create(&client).Error; err != nil {
		t.Fatal(err)
	}

	if err := (&ClientService{}).RebuildLocalLinks(db, "panel.example.com"); err != nil {
		t.Fatal(err)
	}
	var stored model.Client
	if err := db.First(&stored, client.Id).Error; err != nil {
		t.Fatal(err)
	}
	var links []map[string]string
	if err := json.Unmarshal(stored.Links, &links); err != nil {
		t.Fatal(err)
	}
	var sawLocal, sawExternal, sawReplica bool
	for _, l := range links {
		switch {
		case l["type"] == "local" && l["remark"] == "local-vl":
			sawLocal = true
		case l["type"] == "local" && l["remark"] == "node-vl":
			sawReplica = strings.Contains(l["uri"], "node.example.com:8443")
		case l["type"] == "external" && l["remark"] == "node-vl":
			sawExternal = true
		}
	}
	if !sawLocal || !sawExternal || !sawReplica {
		t.Errorf("want the local inbound's link and the node's external link kept, got %s", stored.Links)
	}
}

// subRealityMLKEM decides whether a local Reality inbound's stored vless links
// carry support-x25519mlkem768=true (#346), and saving the setting through the
// settings endpoint rebuilds them, the way subRemarkPrefix does.
func TestSubRealityMLKEMRebuildsLinks(t *testing.T) {
	s := runningPanel(t)
	db := database.GetDB()
	if _, err := (&SettingService{}).GetAllSetting(); err != nil {
		t.Fatal(err)
	}
	tls := model.Tls{
		Name:   "reality",
		Server: json.RawMessage(`{"enabled":true,"server_name":"www.cloudflare.com","reality":{"enabled":true,"private_key":"x","short_id":["a1"]}}`),
		Client: json.RawMessage(`{"reality":{"public_key":"own"}}`),
	}
	if err := db.Create(&tls).Error; err != nil {
		t.Fatal(err)
	}
	inbound := model.Inbound{Type: "vless", Tag: "vl-reality", TlsId: tls.Id,
		Options: json.RawMessage(`{"listen_port": 443}`), Addrs: json.RawMessage(`[]`), OutJson: json.RawMessage(`{}`)}
	if err := db.Create(&inbound).Error; err != nil {
		t.Fatal(err)
	}
	client := model.Client{
		Enable:   true,
		Name:     "c1",
		Config:   json.RawMessage(`{"vless": {"name": "c1", "uuid": "8b5e6d3c-3f3e-4c1a-9b1e-2b8a4f6f0a11"}}`),
		Inbounds: json.RawMessage(fmt.Sprintf("[%d]", inbound.Id)),
		Links:    json.RawMessage(`[]`),
	}
	if err := db.Create(&client).Error; err != nil {
		t.Fatal(err)
	}
	stored := func() string {
		t.Helper()
		var c model.Client
		if err := db.First(&c, client.Id).Error; err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(c.Links), "pbk=own") {
			t.Fatalf("no reality link stored: %s", c.Links)
		}
		return string(c.Links)
	}

	// The default is on: a link built now carries it.
	if err := (&ClientService{}).RebuildLocalLinks(db, "example.com"); err != nil {
		t.Fatal(err)
	}
	if got := stored(); !strings.Contains(got, "support-x25519mlkem768=true") {
		t.Errorf("default on: link lacks the parameter: %s", got)
	}
	if err := save(t, s, "settings", "set", `{"subRealityMLKEM": "false"}`); err != nil {
		t.Fatal(err)
	}
	if got := stored(); strings.Contains(got, "support-x25519mlkem768") {
		t.Errorf("switched off: stored link still carries the parameter: %s", got)
	}
	if err := save(t, s, "settings", "set", `{"subRealityMLKEM": "true"}`); err != nil {
		t.Fatal(err)
	}
	if got := stored(); !strings.Contains(got, "support-x25519mlkem768=true") {
		t.Errorf("switched back on: link lacks the parameter: %s", got)
	}
}

// Flipping a setting from another host (127.0.0.1, an SSH tunnel) must not move
// an address-less inbound's links there: RebuildLocalLinks keeps the server the
// stored links already name, and uses a reachable request host only
// for an inbound that has none yet.
func TestRebuildLocalLinksKeepsStoredHost(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "test.db")); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	known := model.Inbound{Type: "vless", Tag: "known", Options: json.RawMessage(`{"listen_port": 443}`), Addrs: json.RawMessage(`[]`), OutJson: json.RawMessage(`{}`)}
	fresh := model.Inbound{Type: "vless", Tag: "fresh", Options: json.RawMessage(`{"listen_port": 8443}`), Addrs: json.RawMessage(`[]`), OutJson: json.RawMessage(`{}`)}
	for _, in := range []*model.Inbound{&known, &fresh} {
		if err := db.Create(in).Error; err != nil {
			t.Fatal(err)
		}
	}
	client := model.Client{
		Enable:   true,
		Name:     "c1",
		Config:   json.RawMessage(`{"vless": {"name": "c1", "uuid": "8b5e6d3c-3f3e-4c1a-9b1e-2b8a4f6f0a11"}}`),
		Inbounds: json.RawMessage(fmt.Sprintf("[%d, %d]", known.Id, fresh.Id)),
		Links:    json.RawMessage(`[{"remark": "known", "type": "local", "uri": "vless://8b5e6d3c-3f3e-4c1a-9b1e-2b8a4f6f0a11@panel.example.com:443?type=tcp#known"}]`),
	}
	if err := db.Create(&client).Error; err != nil {
		t.Fatal(err)
	}

	check := func(request, wantFresh string) {
		t.Helper()
		if err := (&ClientService{}).RebuildLocalLinks(db, request); err != nil {
			t.Fatal(err)
		}
		var stored model.Client
		if err := db.First(&stored, client.Id).Error; err != nil {
			t.Fatal(err)
		}
		var links []map[string]string
		if err := json.Unmarshal(stored.Links, &links); err != nil {
			t.Fatal(err)
		}
		hosts := map[string]string{}
		for _, l := range links {
			if l["type"] == "local" {
				hosts[l["remark"]] = util.LinkHost(l["uri"])
			}
		}
		if hosts["known"] != "panel.example.com" {
			t.Errorf("an inbound's stored host moved to the request's: got %q, links %s", hosts["known"], stored.Links)
		}
		if hosts["fresh"] != wantFresh {
			t.Errorf("request %q: fresh host should be %q, got %q, links %s", request, wantFresh, hosts["fresh"], stored.Links)
		}
	}
	check("127.0.0.1", "")
	check("new.example.com", "new.example.com")
	check("::1", "new.example.com")
}
