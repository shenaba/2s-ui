package service

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

const wgPolicyConfig = `{"route":{"rules":[
	{"action":"reject","domain":"first.example"},
	{"outbound":"wg","auth_user":"client","domain":"old.example"},
	{"action":"reject","domain":"last.example"}
]}}`

func wireGuardPanel(t *testing.T) (*ConfigService, model.Endpoint) {
	t.Helper()
	s := maintenanceEnv(t)
	ep := model.Endpoint{
		Type: "wireguard", Tag: "wg",
		Options: json.RawMessage(`{"address":["192.0.2.1/32"],"private_key":"local-key","mtu":1280,
			"peers":[{"address":"peer.example","port":51820,"public_key":"peer-key","pre_shared_key":"local-psk","allowed_ips":["0.0.0.0/0"]}]}`),
		Ext: json.RawMessage(`{"keys":[{"private_key":"generated-key"}]}`),
	}
	if err := database.GetDB().Create(&ep).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.SettingService.SetConfig(wgPolicyConfig); err != nil {
		t.Fatal(err)
	}
	return s, ep
}

func TestWireGuardRoutesPreserveEndpointAndOrder(t *testing.T) {
	s, ep := wireGuardPanel(t)
	if err := MigrateRouting(); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	before, err := routeRuleTable.list(db)
	if err != nil || len(before) != 3 {
		t.Fatalf("initial routes: %v", err)
	}
	routes, err := s.WireGuardRoutesForNode(ep.Id)
	if err != nil || routes.Tag != ep.Tag || len(routes.Rules) != 1 {
		t.Fatalf("source: %v", err)
	}
	routes.Rules = []json.RawMessage{
		json.RawMessage(`{"outbound":"wg","auth_user":"client","domain_suffix":"new.example"}`),
		json.RawMessage(`{"outbound":"wg","auth_user":"client","ip_cidr":"198.51.100.0/24"}`),
	}
	for _, wantChange := range []bool{true, false} {
		if changed, err := s.ApplyWireGuardRoutes(routes, "operator"); err != nil || changed != wantChange {
			t.Fatalf("apply: changed=%v err=%v, want changed=%v", changed, err, wantChange)
		}
	}
	after, err := routeRuleTable.list(db)
	if err != nil || len(after) != 4 || after[0].Id != before[0].Id || after[1].Id != before[1].Id || after[3].Id != before[2].Id ||
		!jsonEqual(after[0].Rule, before[0].Rule) || !jsonEqual(after[3].Rule, before[2].Rule) ||
		!jsonEqual(after[1].Rule, routes.Rules[0]) || !jsonEqual(after[2].Rule, routes.Rules[1]) {
		t.Fatal("unexpected rule changes or order")
	}
	var stored model.Endpoint
	if err := db.Take(&stored, ep.Id).Error; err != nil || stored.Type != ep.Type || stored.Tag != ep.Tag ||
		!bytes.Equal(stored.Options, ep.Options) || !bytes.Equal(stored.Ext, ep.Ext) {
		t.Fatal("local endpoint changed")
	}
	changes := s.GetChanges("operator", "", "10")
	if len(changes) != 1 || changes[0].Key != "rules" || !jsonEqual(changes[0].Obj, json.RawMessage(`{"tag":"wg"}`)) {
		t.Fatal("expected one tag-only routing audit entry")
	}
}

func TestWireGuardRoutesRequireMatchingEndpoint(t *testing.T) {
	s, ep := wireGuardPanel(t)
	routes, err := s.WireGuardRoutesForNode(ep.Id)
	if err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	rejected := func(reason string) {
		t.Helper()
		if _, err := s.WireGuardRoutesForNode(ep.Id); err != errWireGuardTarget {
			t.Errorf("%s source: %v", reason, err)
		}
		if changed, err := s.ApplyWireGuardRoutes(routes, "operator"); changed || err != errWireGuardTarget {
			t.Errorf("%s target: changed=%v err=%v", reason, changed, err)
		}
	}
	if err := db.Model(&ep).Update("type", "warp").Error; err != nil {
		t.Fatal(err)
	}
	rejected("wrong type")
	if err := db.Model(&ep).Update("type", "wireguard").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Outbound{Tag: ep.Tag, Type: "direct"}).Error; err != nil {
		t.Fatal(err)
	}
	rejected("ambiguous tag")
	if err := db.Delete(&ep).Error; err != nil {
		t.Fatal(err)
	}
	rejected("missing endpoint")
}

func TestWireGuardRoutesRejectUnsafeChanges(t *testing.T) {
	s, ep := wireGuardPanel(t)
	for name, rules := range map[string][]json.RawMessage{
		"omitted":        nil,
		"empty":          {},
		"different user": {json.RawMessage(`{"outbound":"wg","auth_user":"other","domain":"test.example"}`)},
		"unscoped":       {json.RawMessage(`{"outbound":"wg","domain":"test.example"}`)},
		"other tag":      {json.RawMessage(`{"outbound":"other","auth_user":"client","domain":"test.example"}`)},
		"local field":    {json.RawMessage(`{"outbound":"wg","auth_user":"client","domain":"test.example","private_key":"secret"}`)},
	} {
		if changed, err := s.ApplyWireGuardRoutes(WireGuardRoutes{Tag: ep.Tag, Rules: rules}, "operator"); changed || err == nil {
			t.Errorf("%s: changed=%v err=%v", name, changed, err)
		}
	}
	routes, err := s.WireGuardRoutesForNode(ep.Id)
	if err != nil {
		t.Fatal(err)
	}
	routes.Rules[0] = json.RawMessage(`{"outbound":"wg","auth_user":"client","domain":"new.example"}`)
	if err := database.GetDB().Create(&model.Outbound{Tag: "broken", Type: "direct", Options: json.RawMessage(`{"bogus":true}`)}).Error; err != nil {
		t.Fatal(err)
	}
	if changed, err := s.ApplyWireGuardRoutes(routes, "operator"); changed || err != errPolicyConfig {
		t.Fatalf("invalid candidate: changed=%v err=%v", changed, err)
	}
	if stored, err := s.SettingService.GetConfig(); err != nil || !jsonEqual([]byte(stored), json.RawMessage(wgPolicyConfig)) ||
		len(s.GetChanges("operator", "", "10")) != 0 {
		t.Fatal("rejected policy committed changes")
	}
	if err := s.SettingService.SetConfig(strings.ReplaceAll(wgPolicyConfig, `"wg"`, `"other"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WireGuardRoutesForNode(ep.Id); err != errPolicyRules {
		t.Errorf("missing source block: %v", err)
	}
	if changed, err := s.ApplyWireGuardRoutes(routes, "operator"); changed || err != errPolicyRules {
		t.Errorf("missing target block: changed=%v err=%v", changed, err)
	}
}
