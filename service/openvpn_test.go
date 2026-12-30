package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

type recordingVPN struct{ applied, removed []string }

func (v *recordingVPN) Apply(tag string, _ json.RawMessage) error {
	v.applied = append(v.applied, tag)
	return nil
}
func (v *recordingVPN) Remove(tag string) error { v.removed = append(v.removed, tag); return nil }

func TestOpenVPNInboundLifecycle(t *testing.T) {
	s := runningPanel(t)
	db := database.GetDB()
	prev := openvpnMgr
	v := new(recordingVPN)
	SetOpenVPNManager(v)
	t.Cleanup(func() { SetOpenVPNManager(prev) })
	if err := save(t, s, "inbounds", "new", `{"type":"openvpn","tag":"ovpn-test","listen_port":1194,"volume":100,"autoReset":true,"resetDays":1}`); err != nil {
		t.Fatal(err)
	}
	row := inboundRow(t, "ovpn-test")
	if len(v.applied) != 1 || inCore(row.Tag) {
		t.Fatal("expected only the external driver to start")
	}
	if !nodeInboundTakesUsers(row.Type, []byte("[]")) || nodeInboundTakesUsers(row.Type, nil) {
		t.Fatal("unexpected node assignment policy")
	}
	if cfg, err := s.InboundService.GetAllConfig(db); err != nil || len(cfg) != 0 {
		t.Fatalf("unexpected core config %s (%v)", cfg, err)
	}
	if err := s.InboundService.UpdateInboundsUsers(db, []uint{row.Id}); err != nil {
		t.Fatal(err)
	}
	if err := s.InboundService.RestartInbounds(db, []uint{row.Id}); err != nil {
		t.Fatal(err)
	}
	setTraffic(t, row.Tag, 60, 41)
	if _, err := s.InboundService.DepleteInbounds(); err != nil {
		t.Fatal(err)
	}
	if len(v.removed) != 1 || inboundRow(t, row.Tag).Enable {
		t.Fatal("quota did not stop OpenVPN")
	}
	if row.NextReset <= time.Now().Unix() {
		t.Fatal("missing scheduled reset")
	}
	if err := s.InboundService.ResetDueInbounds(row.NextReset); err != nil {
		t.Fatal(err)
	}
	if len(v.applied) != 2 || !inboundRow(t, row.Tag).Enable || inCore(row.Tag) {
		t.Fatal("reset did not restore the external listener")
	}
	nodeID := uint(47)
	replica := model.Inbound{Tag: "ovpn-copy", Type: "openvpn", NodeId: &nodeID, Options: json.RawMessage("{}")}
	if err := db.Create(&replica).Error; err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{replica.Tag, row.Tag} {
		if err := save(t, s, "inbounds", "del", `"`+tag+`"`); err != nil {
			t.Fatal(err)
		}
	}
	if len(v.removed) != 2 || v.removed[1] != row.Tag {
		t.Fatalf("unexpected removals %v", v.removed)
	}
}

func TestGroupOpenVPNAssignmentDoesNotReachCore(t *testing.T) {
	s := maintenanceEnv(t)
	maintenanceMode.Store(true)
	db := database.GetDB()
	in := model.Inbound{Type: "openvpn", Tag: "ovpn-group", Enable: true, Options: json.RawMessage(`{"listen_port":1194}`)}
	if err := db.Create(&in).Error; err != nil {
		t.Fatal(err)
	}
	c := seedLinkClient(t)
	if err := db.Model(&c).UpdateColumn("group", "team").Error; err != nil {
		t.Fatal(err)
	}
	patch := groupInbounds{Group: "team", Before: map[uint][]uint{c.Id: {}}, Add: []uint{in.Id}}
	if _, err := s.Save("clients", "groupinbounds", mustJSONRaw(t, patch), "", "test", "panel.example.org", ""); err != nil {
		t.Fatal(err)
	}
	var stored model.Client
	if err := db.First(&stored, c.Id).Error; err != nil {
		t.Fatal(err)
	}
	var ids []uint
	if err := json.Unmarshal(stored.Inbounds, &ids); err != nil || len(ids) != 1 || ids[0] != in.Id {
		t.Fatalf("assigned inbounds = %s, err=%v", stored.Inbounds, err)
	}
	if inCoreConfig(t, s, in.Tag) {
		t.Fatal("external OpenVPN listener included in sing-box config")
	}
}
