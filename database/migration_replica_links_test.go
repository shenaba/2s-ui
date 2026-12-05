package database

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
)

func TestMigrateReplicaLinks(t *testing.T) {
	if err := InitDB(filepath.Join(t.TempDir(), "links.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = CloseDBForTest() })
	n := model.Node{Name: "fin"}
	if err := db.Create(&n).Error; err != nil {
		t.Fatal(err)
	}
	r := model.Inbound{Type: "vless", Tag: "remote", NodeId: &n.Id, Addrs: json.RawMessage(`[]`), Options: json.RawMessage(`{"listen_port":8443}`), OutJson: json.RawMessage(`{"server":"node.example","server_port":8443}`)}
	if err := db.Create(&r).Error; err != nil {
		t.Fatal(err)
	}
	off := r
	off.Id, off.Tag, off.Enable, off.EnableSet = 0, "off", false, true
	if err := db.Create(&off).Error; err != nil {
		t.Fatal(err)
	}
	c := model.Client{Name: "alice", Config: json.RawMessage(`{"vless":{"uuid":"11111111-2222-3333-4444-555555555555"}}`), Inbounds: json.RawMessage(fmt.Sprintf(`[%d,%d]`, r.Id, off.Id))}
	generated := util.LinkGenerator(c.Config, &r, "", "")
	if len(generated) != 1 { t.Fatalf("expected one generated URI: %v", generated) }
	c.Links, _ = json.Marshal([]map[string]string{
		{"type":"external", "remark":"[fin] remote", "uri":generated[0]},
		{"type":"external", "remark":"[fin] remote", "uri":"vless://manual-same-name"},
		{"type":"external", "remark":"[fin] off", "uri":"vless://off"},
		{"type":"external", "remark":"[fin] manual", "uri":"vless://manual"},
		{"type":"local", "remark":"other", "uri":"vless://local"},
	})
	if err := db.Create(&c).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("key = ?", "migratedReplicaLinks").Delete(&model.Setting{}).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := migrateReplicaLinks(); err != nil {
			t.Fatal(err)
		}
		var got model.Client
		if err := db.First(&got, c.Id).Error; err != nil {
			t.Fatal(err)
		}
		var links []map[string]string
		if err := json.Unmarshal(got.Links, &links); err != nil {
			t.Fatal(err)
		}
		if len(links) != 5 || links[0]["uri"] != "vless://manual-same-name" || links[1]["uri"] != "vless://off" || links[2]["uri"] != "vless://manual" || links[3]["uri"] != "vless://local" || links[4]["type"] != "local" || links[4]["remark"] != "remote" || !strings.Contains(links[4]["uri"], "node.example:8443") {
			t.Fatalf("wrong migrated links: %s", got.Links)
		}
		if string(got.Inbounds) != string(c.Inbounds) {
			t.Fatalf("assignment changed: %s", got.Inbounds)
		}
	}
}
