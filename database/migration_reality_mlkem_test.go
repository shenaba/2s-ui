package database

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
)

// The vless Reality links stored before #346 get support-x25519mlkem768=true
// once, on upgrade: only a local link carrying its own inbound's key, never a
// replica's, an external one, or one whose address names another server's key.
// Running again changes nothing, and with subRealityMLKEM off nothing is added.
func TestMigrateRealityMLKEMLinks(t *testing.T) {
	seed := func(t *testing.T) uint {
		t.Helper()
		if err := InitDB(filepath.Join(t.TempDir(), "mlkem.db")); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = CloseDBForTest() })
		tls := model.Tls{
			Name:   "reality",
			Server: json.RawMessage(`{"enabled":true,"reality":{"enabled":true,"private_key":"x","short_id":["a1"]}}`),
			Client: json.RawMessage(`{"reality":{"public_key":"own"}}`),
		}
		if err := db.Create(&tls).Error; err != nil {
			t.Fatal(err)
		}
		local := model.Inbound{Type: "vless", Tag: "vl", TlsId: tls.Id, Addrs: json.RawMessage(`[]`), Options: json.RawMessage(`{}`), OutJson: json.RawMessage(`{}`)}
		if err := db.Create(&local).Error; err != nil {
			t.Fatal(err)
		}
		n := model.Node{Name: "fin"}
		if err := db.Create(&n).Error; err != nil {
			t.Fatal(err)
		}
		replica := model.Inbound{Type: "vless", Tag: "remote", NodeId: &n.Id, TlsId: tls.Id, Addrs: json.RawMessage(`[]`), Options: json.RawMessage(`{}`), OutJson: json.RawMessage(`{}`)}
		if err := db.Create(&replica).Error; err != nil {
			t.Fatal(err)
		}
		links, _ := json.Marshal([]map[string]string{
			{"type": "local", "remark": "vl", "uri": "vless://u@panel.example.com:443?security=reality&pbk=own&sid=a1#vl"},
			{"type": "local", "remark": "vl", "uri": "vless://u@relay.example.com:443?security=reality&pbk=relay&sid=b2#vl-relay"},
			{"type": "local", "remark": "remote", "uri": "vless://u@node.example.com:443?security=reality&pbk=own&sid=a1#remote"},
			{"type": "external", "remark": "vl", "uri": "vless://u@ext.example.com:443?security=reality&pbk=own&sid=a1#ext"},
		})
		c := model.Client{Name: "alice", Config: json.RawMessage(`{}`), Inbounds: json.RawMessage(fmt.Sprintf(`[%d,%d]`, local.Id, replica.Id)), Links: links}
		if err := db.Create(&c).Error; err != nil {
			t.Fatal(err)
		}
		// InitDB already ran the migration on the empty database; start over.
		if err := db.Where("key = ?", "migratedRealityMLKEM").Delete(&model.Setting{}).Error; err != nil {
			t.Fatal(err)
		}
		return c.Id
	}
	stored := func(t *testing.T, id uint) []map[string]string {
		t.Helper()
		var c model.Client
		if err := db.First(&c, id).Error; err != nil {
			t.Fatal(err)
		}
		var links []map[string]string
		if err := json.Unmarshal(c.Links, &links); err != nil {
			t.Fatal(err)
		}
		return links
	}

	t.Run("on", func(t *testing.T) {
		id := seed(t)
		for run := 0; run < 2; run++ {
			if err := migrateRealityMLKEMLinks(); err != nil {
				t.Fatal(err)
			}
			links := stored(t, id)
			if got := links[0]["uri"]; got != "vless://u@panel.example.com:443?security=reality&pbk=own&sid=a1&support-x25519mlkem768=true#vl" {
				t.Errorf("run %d: own link = %s", run, got)
			}
			for _, l := range links[1:] {
				if strings.Contains(l["uri"], "support-x25519mlkem768") {
					t.Errorf("run %d: %s %s link was marked: %s", run, l["type"], l["remark"], l["uri"])
				}
			}
		}
		var flag model.Setting
		if err := db.Where("key = ?", "migratedRealityMLKEM").First(&flag).Error; err != nil || flag.Value != "1" {
			t.Errorf("migration not marked done: %v %q", err, flag.Value)
		}
	})

	t.Run("setting off", func(t *testing.T) {
		id := seed(t)
		if err := db.Create(&model.Setting{Key: "subRealityMLKEM", Value: "false"}).Error; err != nil {
			t.Fatal(err)
		}
		if err := migrateRealityMLKEMLinks(); err != nil {
			t.Fatal(err)
		}
		for _, l := range stored(t, id) {
			if strings.Contains(l["uri"], "support-x25519mlkem768") {
				t.Errorf("setting off, link marked: %s", l["uri"])
			}
		}
		var flag model.Setting
		if err := db.Where("key = ?", "migratedRealityMLKEM").First(&flag).Error; err != nil || flag.Value != "1" {
			t.Errorf("migration not marked done with the setting off: %v %q", err, flag.Value)
		}
	})
}
