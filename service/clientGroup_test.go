package service

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"gorm.io/gorm"
)

func TestGroupInbounds(t *testing.T) {
	db := newTestDB(t)
	node := model.Node{Name: "n1"}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	for _, in := range []model.Inbound{
		{Id: 1, Type: "trojan", Tag: "personal"},
		{Id: 2, Type: "vless", Tag: "old", NodeId: &node.Id},
		{Id: 3, Type: "vless", Tag: "new", Options: json.RawMessage(`{"listen_port":443}`), Addrs: json.RawMessage("[]"), OutJson: json.RawMessage("{}")},
		{Id: 4, Type: "trojan", Tag: "shared", NodeId: &node.Id},
		{Id: 5, Type: "shadowsocks", Tag: "managed", Options: json.RawMessage(`{"managed":true}`)},
		{Id: 6, Type: "shadowtls", Tag: "v2", Options: json.RawMessage(`{"version":2}`)},
	} {
		if err := db.Create(&in).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i, group := range []string{"team-a", "team-a", "team-a", "team-b", clusterGroup, ""} {
		c := model.Client{Group: group, Name: string(rune('a' + i)), Enable: i != 1,
			Up: 37, Down: 9, TotalUp: 70, Volume: 900, Expiry: 1234, LimitIp: 2, TgId: 12,
			AutoReset: true, ResetDays: 20, NextReset: 9876, Remark: "custom",
			Config:   json.RawMessage(`{"vless":{"name":"c","uuid":"8b5e6d3c-3f3e-4c1a-9b1e-2b8a4f6f0a11"}}`),
			Inbounds: json.RawMessage(`[2]`),
			Links:    json.RawMessage(`[{"type":"local","remark":"old","uri":"vless://old"},{"type":"external","remark":"mine","uri":"custom://keep"}]`)}
		switch i {
		case 0:
			c.Inbounds = json.RawMessage(`[1,2,3]`)
		case 2:
			c.Inbounds, c.Links = json.RawMessage(`[3,4]`), json.RawMessage(`[]`)
		}
		if err := db.Create(&c).Error; err != nil {
			t.Fatal(err)
		}
	}
	read := func() []model.Client {
		var rows []model.Client
		if err := db.Order("id").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		return rows
	}
	before := read()
	save := func(p groupInbounds) (*ClientWrite, error) {
		var write *ClientWrite
		err := db.Transaction(func(tx *gorm.DB) error {
			var err error
			write, err = (&ClientService{}).Save(tx, "groupinbounds", mustJSONRaw(t, p), "example.com")
			return err
		})
		return write, err
	}
	patch := groupInbounds{Group: "team-a", Before: map[uint][]uint{1: {1, 2, 3}, 2: {2}, 3: {3, 4}}, Add: []uint{3, 4}, Remove: []uint{2}}
	for name, mutate := range map[string]func(*groupInbounds){
		"cluster":        func(p *groupInbounds) { p.Group = clusterGroup; p.Before = map[uint][]uint{5: {2}} },
		"unnamed":        func(p *groupInbounds) { p.Group = ""; p.Before = map[uint][]uint{6: {2}} },
		"nonexistent":    func(p *groupInbounds) { p.Group = "missing" },
		"empty":          func(p *groupInbounds) { p.Add = nil; p.Remove = nil },
		"overlap":        func(p *groupInbounds) { p.Remove = []uint{3} },
		"duplicate":      func(p *groupInbounds) { p.Add = []uint{3, 3} },
		"unknown":        func(p *groupInbounds) { p.Add = []uint{99} },
		"managed":        func(p *groupInbounds) { p.Add = []uint{5} },
		"shadowtls":      func(p *groupInbounds) { p.Add = []uint{6} },
		"missing member": func(p *groupInbounds) { p.Before = map[uint][]uint{1: {1, 2, 3}, 2: {2}} },
		"swapped member": func(p *groupInbounds) { p.Before = map[uint][]uint{1: {1, 2, 3}, 4: {2}, 3: {3, 4}} },
		"stale":          func(p *groupInbounds) { p.Before = map[uint][]uint{1: {1, 2, 3}, 2: {2}, 3: {3}} },
	} {
		t.Run(name, func(t *testing.T) {
			bad := patch
			mutate(&bad)
			if _, err := save(bad); err == nil || !reflect.DeepEqual(before, read()) {
				t.Fatal("accepted invalid patch or changed data")
			}
		})
	}
	// A failed second update must also undo the first client's links and access.
	if err := db.Exec(`CREATE TRIGGER fail_group BEFORE UPDATE ON clients
		WHEN NEW.id = 2 BEGIN SELECT RAISE(ABORT, 'forced failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := save(patch); err == nil || !strings.Contains(err.Error(), "forced failure") || !reflect.DeepEqual(before, read()) {
		t.Fatalf("expected atomic rollback, got %v", err)
	}
	if err := db.Exec("DROP TRIGGER fail_group").Error; err != nil {
		t.Fatal(err)
	}
	write, err := save(patch)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(write.Ids, []uint{1, 2}) || !slices.Equal(write.InboundIds, []uint{3, 4, 2}) {
		t.Fatalf("unexpected result %+v", write)
	}
	after := read()
	for i, want := range []string{"[1,3,4]", "[3,4]"} {
		links := string(after[i].Links)
		if string(after[i].Inbounds) != want || !strings.Contains(links, "example.com") || !strings.Contains(links, "custom://keep") || strings.Contains(links, "vless://old") {
			t.Fatalf("unexpected assignment %s, links %s", after[i].Inbounds, links)
		}
		before[i].Links, before[i].Inbounds = after[i].Links, after[i].Inbounds
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("changed other fields or clients")
	}
	patch.Before = map[uint][]uint{1: {1, 3, 4}, 2: {3, 4}, 3: {3, 4}}
	if w, err := save(patch); err != nil || len(w.Ids)+len(w.InboundIds) != 0 {
		t.Fatalf("repeat: %+v, %v", w, err)
	}
	patch.Add, patch.Remove = nil, []uint{3, 4}
	if _, err := save(patch); err != nil {
		t.Fatal(err)
	}
	if rows := read(); string(rows[0].Inbounds) != "[1]" || string(rows[1].Inbounds) != "[]" || strings.Contains(string(rows[1].Links), "example.com") {
		t.Fatal("removing last inbound must store [] and revoke local links")
	}
}

func TestGroupInboundsPreservesAuthenticationAfterLastRemoval(t *testing.T) {
	s := maintenanceEnv(t)
	maintenanceMode.Store(true) // Exercise the save without starting a listener.
	db := database.GetDB()
	in := model.Inbound{Type: "mixed", Tag: "group", Enable: true, Options: json.RawMessage(`{"listen_port":1080}`),
		Addrs: json.RawMessage("[]"), OutJson: json.RawMessage("{}")}
	if err := db.Create(&in).Error; err != nil {
		t.Fatal(err)
	}
	c := seedLinkClient(t)
	if err := db.Model(&c).UpdateColumn("group", "team").Error; err != nil {
		t.Fatal(err)
	}
	for _, patch := range []groupInbounds{
		{Group: "team", Before: map[uint][]uint{c.Id: {}}, Add: []uint{in.Id}},
		{Group: "team", Before: map[uint][]uint{c.Id: {in.Id}}, Remove: []uint{in.Id}},
	} {
		if _, err := s.Save("clients", "groupinbounds", mustJSONRaw(t, patch), "", "test", "panel.example.org", ""); err != nil {
			t.Fatal(err)
		}
		var stored model.Inbound
		if err := db.First(&stored, in.Id).Error; err != nil {
			t.Fatal(err)
		}
		if !stored.RequireClients {
			t.Fatal("group assignment lost the authentication requirement")
		}
		if got, want := inCoreConfig(t, s, in.Tag), len(patch.Add) > 0; got != want {
			t.Fatalf("mixed listener present = %v, want %v", got, want)
		}
	}
}
