package service

import (
	"encoding/json"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

// sing-box refuses TCP Fast Open on anytls outbounds. New saves drop it before
// storing or handing it to the core, and rows saved before the filter are
// stripped from the config the core receives.
func TestAnyTLSTcpFastOpenIsStrippedFromOutbounds(t *testing.T) {
	s := maintenanceEnv(t)
	if err := s.SetMaintenance(true); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()

	old := &model.Outbound{Type: "anytls", Tag: "old-anytls"}
	if err := old.UnmarshalJSON([]byte(`{"type":"anytls","tag":"old-anytls","server":"example.com","server_port":443,"password":"p","tcp_fast_open":true}`)); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(old).Error; err != nil {
		t.Fatal(err)
	}

	raws, err := (&OutboundService{}).GetAllConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	var oldCfg map[string]interface{}
	foundOld := false
	for _, raw := range raws {
		var obj map[string]interface{}
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatal(err)
		}
		if obj["tag"] != "old-anytls" {
			continue
		}
		foundOld = true
		oldCfg = obj
	}
	if !foundOld {
		t.Fatal("old-anytls missing from GetAllConfig")
	}
	if _, ok := oldCfg["tcp_fast_open"]; ok {
		t.Fatalf("stored anytls outbound kept tcp_fast_open in core config: %v", oldCfg)
	}

	if err := save(t, s, "outbounds", "new", `{"type":"anytls","tag":"new-anytls","server":"example.com","server_port":443,"password":"p","tcp_fast_open":true}`); err != nil {
		t.Fatalf("save anytls: %v", err)
	}
	var saved model.Outbound
	if err := db.Where("tag = ?", "new-anytls").First(&saved).Error; err != nil {
		t.Fatal(err)
	}
	var opts map[string]interface{}
	if err := json.Unmarshal(saved.Options, &opts); err != nil {
		t.Fatal(err)
	}
	if _, ok := opts["tcp_fast_open"]; ok {
		t.Fatalf("tcp_fast_open was persisted: %s", saved.Options)
	}
}
