package service

import (
	"encoding/json"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

const policyOptions = `{"server":"old.example","server_port":8080,"username":"old","password":"old","connect_timeout":"3s","tls":{}}`
const policyConfig = `{"log":{"disabled":true},"route":{"rules":[
    {"action":"reject","domain":"first.example"},
    {"action":"route","outbound":"web","auth_user":["client"],"domain":"old.example"},
    {"action":"reject","domain":"last.example"}
]}}`

func policyPanel(t *testing.T) (*ConfigService, model.Outbound) {
	t.Helper()
	svc := maintenanceEnv(t)
	out := model.Outbound{Tag: "web", Type: "http", Options: json.RawMessage(policyOptions)}
	if err := database.GetDB().Create(&out).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.SettingService.SetConfig(policyConfig); err != nil {
		t.Fatal(err)
	}
	return svc, out
}

func TestOutboundPolicyAppliesOnceAndKeepsNodeSettings(t *testing.T) {
	svc, out := policyPanel(t)
	p, err := svc.OutboundPolicyForNode(out.Id, false)
	if err != nil || p.Rules != nil || p.Tag != "web" || p.Password != "old" {
		t.Fatalf("extract without rules: %v", err)
	}
	if changed, err := svc.ApplyOutboundPolicy(p, "operator"); changed || err != nil {
		t.Fatalf("unchanged plain HTTP from the editor: changed=%v err=%v", changed, err)
	}
	p, err = svc.OutboundPolicyForNode(out.Id, true)
	if err != nil || len(p.Rules) != 1 {
		t.Fatalf("extract with rules: %v", err)
	}
	p.Server, p.ServerPort, p.Username, p.Password = "new.example", 443, "client", "test-secret"
	p.TLS = json.RawMessage(`{"enabled":true,"server_name":"new.example","insecure":false}`)
	p.Rules = []json.RawMessage{
		json.RawMessage(`{"action":"route","outbound":"web","auth_user":"client","domain_suffix":"example.org"}`),
		json.RawMessage(`{"action":"route","outbound":"web","auth_user":"client","ip_cidr":"192.0.2.0/24"}`),
	}
	for _, wantChange := range []bool{true, false} {
		changed, err := svc.ApplyOutboundPolicy(p, "operator")
		if err != nil || changed != wantChange {
			t.Fatalf("apply: changed=%v, err=%v, want change=%v", changed, err, wantChange)
		}
	}
	if err := database.GetDB().First(&out, out.Id).Error; err != nil {
		t.Fatal(err)
	}
	want := json.RawMessage(`{"connect_timeout":"3s","server":"new.example","server_port":443,"username":"client","password":"test-secret","tls":{"enabled":true,"server_name":"new.example","insecure":false}}`)
	if !jsonEqual(out.Options, want) {
		t.Fatal("stored connection fields differ or local option was lost")
	}
	stored, err := svc.SettingService.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	wantBase := json.RawMessage(`{"log":{"disabled":true},"route":{"rules":[
        {"action":"reject","domain":"first.example"},
        {"action":"route","outbound":"web","auth_user":"client","domain_suffix":"example.org"},
        {"action":"route","outbound":"web","auth_user":"client","ip_cidr":"192.0.2.0/24"},
        {"action":"reject","domain":"last.example"}
    ]}}`)
	if !jsonEqual([]byte(stored), wantBase) {
		t.Fatal("surrounding rule order or fields changed")
	}
	changes := svc.GetChanges("operator", "outbounds", "10")
	if len(changes) != 1 || !jsonEqual(changes[0].Obj, json.RawMessage(`{"tag":"web"}`)) {
		t.Fatal("expected one credential-free audit entry")
	}
	if corePtr.IsRunning() {
		t.Fatal("an idle core was started")
	}
	p.TLS = nil
	if changed, err := svc.ApplyOutboundPolicy(p, "operator"); changed || err != errPolicyTLS {
		t.Fatalf("downgrade: changed=%v err=%v", changed, err)
	}
}

func TestOutboundPolicyRejectsUnsafeChanges(t *testing.T) {
	svc, out := policyPanel(t)
	original, err := svc.OutboundPolicyForNode(out.Id, true)
	if err != nil {
		t.Fatal(err)
	}
	original.Password = "new"
	for name, rule := range map[string]string{
		"other user":     `{"auth_user":"other","domain":"example.org","outbound":"web"}`,
		"other outbound": `{"auth_user":"client","domain":"example.org","outbound":"elsewhere"}`,
		"no user":        `{"domain":"example.org","outbound":"web"}`,
		"no destination": `{"auth_user":"client","outbound":"web"}`,
		"node local tag": `{"auth_user":"client","domain":"example.org","inbound":"local","outbound":"web"}`,
		"invalid regex":  `{"auth_user":"client","domain_regex":"[","outbound":"web"}`,
	} {
		p := original
		p.Rules = []json.RawMessage{json.RawMessage(rule)}
		if changed, err := svc.ApplyOutboundPolicy(p, "operator"); changed || err == nil {
			t.Errorf("%s: changed=%v err=%v", name, changed, err)
		}
	}
	for _, tls := range []string{`{"enabled":true,"insecure":true}`, `{"enabled":true,"client_key_path":"/local/key"}`, `{"enabled":"true"}`} {
		p := original
		p.TLS = json.RawMessage(tls)
		if changed, err := svc.ApplyOutboundPolicy(p, "operator"); changed || err != errPolicyTLS {
			t.Errorf("unsupported TLS: changed=%v err=%v", changed, err)
		}
	}
	// The candidate is checked after both writes. A parse failure must roll back both.
	broken := model.Outbound{Type: "direct", Tag: "broken", Options: json.RawMessage(`{"bogus":true}`)}
	if err := database.GetDB().Create(&broken).Error; err != nil {
		t.Fatal(err)
	}
	original.Rules = []json.RawMessage{json.RawMessage(`{"action":"route","outbound":"web","auth_user":"client","domain":"new.example"}`)}
	if changed, err := svc.ApplyOutboundPolicy(original, "operator"); changed || err != errPolicyConfig {
		t.Fatalf("invalid candidate: changed=%v err=%v", changed, err)
	}
	stored, err := svc.SettingService.GetConfig()
	if err != nil || !jsonEqual([]byte(stored), json.RawMessage(policyConfig)) {
		t.Fatal("failed apply wrote route changes")
	}
	if err := database.GetDB().First(&out, out.Id).Error; err != nil || !jsonEqual(out.Options, json.RawMessage(policyOptions)) {
		t.Fatal("failed apply wrote credentials")
	}
	if len(svc.GetChanges("operator", "outbounds", "10")) != 0 {
		t.Fatal("failed apply created a change record")
	}
}

func TestOutboundPolicyDoesNotMoveRulesAcrossOtherActions(t *testing.T) {
	svc, out := policyPanel(t)
	p, err := svc.OutboundPolicyForNode(out.Id, true)
	if err != nil {
		t.Fatal(err)
	}
	const split = `{"route":{"rules":[
		{"outbound":"web","auth_user":"client","domain":"one.example"},
		{"action":"reject","domain":"private.example"},
		{"outbound":"web","auth_user":"client","domain":"two.example"}
	]}}`
	if err := svc.SettingService.SetConfig(split); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.OutboundPolicyForNode(out.Id, true); err != errPolicyRules {
		t.Fatalf("split source block: %v", err)
	}
	p.Password = "replacement"
	if changed, err := svc.ApplyOutboundPolicy(p, "operator"); changed || err != errPolicyRules {
		t.Fatalf("split target block: changed=%v err=%v", changed, err)
	}
	if err := database.GetDB().First(&out, out.Id).Error; err != nil || !jsonEqual(out.Options, json.RawMessage(policyOptions)) {
		t.Fatal("failed route replacement changed connection settings")
	}
}

func TestOutboundPolicyProtectsNodeCredentials(t *testing.T) {
	svc, out := policyPanel(t)
	p, err := svc.OutboundPolicyForNode(out.Id, true)
	if err != nil {
		t.Fatal(err)
	}
	p.Username, p.Password = "", ""
	p.Rules = []json.RawMessage{json.RawMessage(`{"outbound":"web","auth_user":"client","domain":"new.example"}`)}
	for name, edit := range map[string]func(*OutboundPolicy){
		"new server":    func(q *OutboundPolicy) { q.Server = "other.example" },
		"new port":      func(q *OutboundPolicy) { q.ServerPort++ },
		"username only": func(q *OutboundPolicy) { q.Username = "updated" },
		"password only": func(q *OutboundPolicy) { q.Password = "updated" },
	} {
		q := p
		edit(&q)
		if changed, err := svc.ApplyOutboundPolicy(q, "operator"); changed || err != errPolicyCredentials {
			t.Errorf("%s: changed=%v err=%v", name, changed, err)
		}
	}
	if stored, err := svc.SettingService.GetConfig(); err != nil || !jsonEqual([]byte(stored), json.RawMessage(policyConfig)) {
		t.Fatal("refused credential change updated the rules")
	}
	// A routing-only change can keep the credentials for the same upstream.
	if changed, err := svc.ApplyOutboundPolicy(p, "operator"); !changed || err != nil {
		t.Fatalf("routing update: changed=%v err=%v", changed, err)
	}
	if err := database.GetDB().First(&out, out.Id).Error; err != nil || !jsonEqual(out.Options, json.RawMessage(policyOptions)) {
		t.Fatal("blank master credentials changed local credentials")
	}
}

func TestOutboundPolicyWithoutRules(t *testing.T) {
	svc, out := policyPanel(t)
	p := OutboundPolicy{Tag: out.Tag, Type: "socks", Server: "proxy.example", ServerPort: 1080}
	if changed, err := svc.ApplyOutboundPolicy(p, "operator"); changed || err != errPolicyTarget {
		t.Fatalf("type mismatch: changed=%v err=%v", changed, err)
	}
	socks := model.Outbound{Type: "socks", Tag: "socks", Options: json.RawMessage(`{"server":"old.example","server_port":1080,"version":"5","udp_over_tcp":true}`)}
	if err := database.GetDB().Create(&socks).Error; err != nil {
		t.Fatal(err)
	}
	p.Tag = socks.Tag
	if changed, err := svc.ApplyOutboundPolicy(p, "operator"); !changed || err != nil {
		t.Fatalf("apply SOCKS: changed=%v err=%v", changed, err)
	}
	if err := database.GetDB().First(&socks, socks.Id).Error; err != nil {
		t.Fatal(err)
	}
	if !jsonEqual(socks.Options, json.RawMessage(`{"version":"5","server":"proxy.example","server_port":1080,"udp_over_tcp":true}`)) {
		t.Fatal("expected local SOCKS version and UDP over TCP settings")
	}
	stored, err := svc.SettingService.GetConfig()
	if err != nil || !jsonEqual([]byte(stored), json.RawMessage(policyConfig)) {
		t.Fatal("connection-only apply touched routes")
	}
	if _, err := svc.OutboundPolicyForNode(socks.Id, true); err != errPolicyRules {
		t.Fatalf("no source rule: %v", err)
	}
}

func TestNodePolicyWithSeparateRoutingTables(t *testing.T) {
	s, out := policyPanel(t)
	if err := MigrateRouting(); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	rows, _ := routeRuleTable.list(db)
	if err := db.Model(&model.RouteRule{}).Where("id=?", rows[0].Id).Update("enable", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.RouteRule{}).Where("id=?", rows[1].Id).Update("name", "local label").Error; err != nil {
		t.Fatal(err)
	}
	p, err := s.OutboundPolicyForNode(out.Id, true)
	if err != nil || len(p.Rules) != 1 {
		t.Fatalf("extract: %v", err)
	}
	p.Rules = append(p.Rules, json.RawMessage(`{"outbound":"web","auth_user":"client","domain":"added.example"}`))
	for _, count := range []int{2, 1} {
		p.Rules = p.Rules[:count]
		if changed, err := s.ApplyOutboundPolicy(p, "admin"); !changed || err != nil {
			t.Fatalf("apply: %v %v", changed, err)
		}
		got, err := routeRuleTable.list(db)
		if err != nil || len(got) != count+2 || got[0].Enable || got[1].Id != rows[1].Id || got[1].Name != "local label" || got[count+1].Id != rows[2].Id {
			t.Fatalf("unexpected rule order: %+v, %v", got, err)
		}
		if base, err := readBaseConfig(db); err != nil || checkBaseConfigLists([]byte(base)) != nil {
			t.Fatal("policy restored embedded rules")
		}
	}
}
