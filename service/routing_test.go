package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/gorm"
)

func routingTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	maintenanceEnv(t)
	db := database.GetDB()
	// A stored config: without one the default stands in, with its own rows.
	if err := (&SettingService{}).SetConfig(`{}`); err != nil {
		t.Fatal(err)
	}
	if err := MigrateRouting(); err != nil {
		t.Fatal(err)
	}
	return db
}

func mustRoutingJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// builtConfig decodes the config GetConfig builds.
func builtConfig(t *testing.T) map[string]map[string]json.RawMessage {
	t.Helper()
	config, err := (&ConfigService{}).GetConfig("")
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(*config, &root); err != nil {
		t.Fatal(err)
	}
	sections := map[string]map[string]json.RawMessage{}
	for _, key := range []string{"dns", "route"} {
		var obj map[string]json.RawMessage
		_ = json.Unmarshal(root[key], &obj)
		sections[key] = obj
	}
	return sections
}

func ruleOutbounds(t *testing.T, rules json.RawMessage) []string {
	t.Helper()
	var list []map[string]any
	if err := json.Unmarshal(rules, &list); err != nil {
		t.Fatal(err)
	}
	var outbounds []string
	for _, rule := range list {
		if _, named := rule["name"]; named {
			t.Errorf("a rule reached the config with the panel's name: %v", rule)
		}
		outbound, _ := rule["outbound"].(string)
		outbounds = append(outbounds, outbound)
	}
	return outbounds
}

// The rules come out in the order the table keeps, and every action that
// changes that order does what it says.
func TestRouteRuleActions(t *testing.T) {
	db := routingTestDB(t)
	rules := RouteRuleService{}
	save := func(act string, data any) error {
		return db.Transaction(func(tx *gorm.DB) error { return rules.Save(tx, act, mustRoutingJSON(t, data)) })
	}
	rule := func(outbound string) map[string]any {
		return map[string]any{"domain": []string{outbound + ".example"}, "outbound": outbound}
	}
	order := func() string {
		return strings.Join(ruleOutbounds(t, builtConfig(t)["route"]["rules"]), ",")
	}

	for _, out := range []string{"a", "b", "c"} {
		if err := save("new", map[string]any{"name": " rule " + out + " ", "rule": rule(out)}); err != nil {
			t.Fatalf("new %s: %v", out, err)
		}
	}
	if got := order(); got != "a,b,c" {
		t.Fatalf("got %s", got)
	}
	stored, err := rules.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	if stored[0].Name != "rule a" {
		t.Errorf("the name was not trimmed: %q", stored[0].Name)
	}

	ids := []uint{stored[2].Id, stored[0].Id, stored[1].Id}
	if err := save("sort", ids); err != nil {
		t.Fatal(err)
	}
	if got := order(); got != "c,a,b" {
		t.Fatalf("after sort got %s", got)
	}
	from := []uint{stored[0].Id, stored[1].Id, stored[2].Id}
	if err := save("sort", map[string]any{"ids": []uint{from[1], from[0], from[2]}, "from": from}); err == nil {
		t.Error("an order made from an old one undid the last")
	}
	if err := save("sort", map[string]any{"ids": ids, "from": ids}); err != nil {
		t.Errorf("an order made from the current one: %v", err)
	}
	if err := save("sort", ids[:2]); err == nil {
		t.Error("a sort that leaves a rule out was accepted")
	}

	if err := save("edit", map[string]any{"id": stored[0].Id, "name": "first", "rule": rule("x")}); err != nil {
		t.Fatal(err)
	}
	if got := order(); got != "c,x,b" {
		t.Fatalf("after edit got %s", got)
	}
	if err := save("edit", map[string]any{"id": 999, "rule": rule("y")}); err == nil {
		t.Error("an edit of a deleted rule was accepted")
	}

	if err := save("del", stored[2].Id); err != nil {
		t.Fatal(err)
	}
	if err := save("addbulk", []map[string]any{{"rule": rule("d")}, {"name": "e", "rule": rule("e")}}); err != nil {
		t.Fatal(err)
	}
	if got := order(); got != "x,b,d,e" {
		t.Fatalf("after del and addbulk got %s", got)
	}

	if err := save("replace", []map[string]any{{"rule": rule("z")}}); err != nil {
		t.Fatal(err)
	}
	if got := order(); got != "z" {
		t.Fatalf("after replace got %s", got)
	}

	// What sing-box cannot read is refused, and nothing of it is kept.
	for _, bad := range []any{
		map[string]any{"rule": map[string]any{"domian": []string{"typo.example"}, "outbound": "z"}},
		map[string]any{"rule": map[string]any{"domain": "a.example", "action": "teleport"}},
		map[string]any{"rule": "sniff"},
	} {
		if err := save("new", bad); err == nil {
			t.Errorf("an invalid rule was saved: %v", bad)
		}
	}
	if err := save("replace", []map[string]any{{"rule": rule("ok")}, {"rule": map[string]any{"bad": true}}}); err == nil {
		t.Error("a replace with an invalid rule was saved")
	}
	if got := order(); got != "z" {
		t.Fatalf("a refused save changed the rules: %s", got)
	}
	dns := builtConfig(t)["dns"]
	if _, ok := dns["servers"]; ok {
		t.Error("empty tables were given lists in the config")
	}
	if _, ok := dns["rules"]; ok {
		t.Error("empty tables were given lists in the config")
	}
}

// DNS rules are kept like route rules, under dns.rules.
func TestDnsRuleActions(t *testing.T) {
	db := routingTestDB(t)
	if err := (&DnsRuleService{}).Save(db, "new", mustRoutingJSON(t, map[string]any{
		"name": "block ads", "rule": map[string]any{"domain_suffix": []string{"ads.example"}, "action": "reject"},
	})); err != nil {
		t.Fatal(err)
	}
	if err := (&DnsRuleService{}).Save(db, "new", mustRoutingJSON(t, map[string]any{
		"rule": map[string]any{"domain_suffix": []string{"x"}, "action": "route", "srever": "local"},
	})); err == nil {
		t.Error("a DNS rule with an unknown key was saved")
	}
	var rules []map[string]any
	if err := json.Unmarshal(builtConfig(t)["dns"]["rules"], &rules); err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0]["action"] != "reject" || rules[0]["name"] != nil {
		t.Errorf("got %v", rules)
	}
}

// A DNS server is stored like an outbound, and one that something still names
// cannot be deleted or renamed away.
func TestDnsServerSave(t *testing.T) {
	db := routingTestDB(t)
	servers := DnsServerService{}
	save := func(act string, data any) error {
		return db.Transaction(func(tx *gorm.DB) error { return servers.Save(tx, act, mustRoutingJSON(t, data)) })
	}
	if err := save("new", map[string]any{"type": "local", "tag": "local"}); err != nil {
		t.Fatal(err)
	}
	if err := save("new", map[string]any{"type": "https", "tag": "public", "server": "1.1.1.1", "domain_resolver": "local"}); err != nil {
		t.Fatal(err)
	}
	if err := save("new", map[string]any{"type": "udp", "tag": "public", "server": "8.8.8.8"}); err == nil {
		t.Error("a second server with the same tag was saved")
	}
	if err := save("new", map[string]any{"type": "carrier-pigeon", "tag": "slow"}); err == nil {
		t.Error("a server of an unknown type was saved")
	}
	if err := save("new", map[string]any{"type": "local"}); err == nil {
		t.Error("a server without a tag was saved")
	}

	var built []map[string]any
	if err := json.Unmarshal(builtConfig(t)["dns"]["servers"], &built); err != nil {
		t.Fatal(err)
	}
	if len(built) != 2 || built[1]["tag"] != "public" || built[1]["server"] != "1.1.1.1" || built[1]["id"] != nil {
		t.Fatalf("got %v", built)
	}

	expectUsed := func(t *testing.T, err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("expected %q, got %v", want, err)
		}
	}
	// public names local as its resolver
	expectUsed(t, save("del", "local"), "DNS server [public]")
	var local model.DnsServer
	if err := db.Where("tag = ?", "local").First(&local).Error; err != nil {
		t.Fatal(err)
	}
	expectUsed(t, save("edit", map[string]any{"id": local.Id, "type": "local", "tag": "host"}), "DNS server [public]")
	if err := save("edit", map[string]any{"id": local.Id, "type": "local", "tag": "local", "prefer_go": true}); err != nil {
		t.Fatalf("an edit keeping the tag was refused: %v", err)
	}

	if err := db.Create(&model.Outbound{Type: "direct", Tag: "out", Options: json.RawMessage(`{"domain_resolver":{"server":"public"}}`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Inbound{Type: "hysteria2", Tag: "hy", Options: json.RawMessage(`{"realm":{"stun_servers":["stun.example"],"stun_domain_resolver":"public"}}`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := (&SettingService{}).ResetSettings(); err != nil {
		t.Fatal(err)
	}
	if err := (&SettingService{}).SetConfig(`{
		"dns": {"final": "public", "rules": [{"domain": ["a.example"], "action": "route", "server": "public"}]},
		"route": {"default_domain_resolver": "public", "rules": [{"action": "resolve", "server": "public"}]},
		"ntp": {"enabled": true, "server": "time.example", "domain_resolver": "public"}
	}`); err != nil {
		t.Fatal(err)
	}
	if err := MigrateRouting(); err != nil {
		t.Fatal(err)
	}
	if err := save("new", map[string]any{"type": "https", "tag": "public", "server": "1.1.1.1"}); err != nil {
		t.Fatal(err)
	}
	refs, err := dnsServerReferences(db, "public")
	if err != nil {
		t.Fatal(err)
	}
	want := "dns.final, route.default_domain_resolver, the base config, DNS rule #1, route rule #1, outbound [out], inbound [hy]"
	if got := strings.Join(refs, ", "); got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
	if refs, _ := dnsServerReferences(db, "other"); len(refs) != 0 {
		t.Errorf("an unused server is reported as used: %v", refs)
	}
}

// A base config posted with one of the lists the tables hold is refused: the
// list would be dropped without a word when the core is built.

// A rule that is off stays in the list, at its place, and out of the config.
func TestDisabledRuleIsLeftOut(t *testing.T) {
	db := routingTestDB(t)
	for _, table := range []struct {
		ruleTable
		section, action string
	}{{routeRuleTable, "route", "sniff"}, {dnsRuleTable, "dns", "reject"}} {
		save := func(act, data string) error { return table.Save(db, act, json.RawMessage(data)) }
		built := func() int {
			var rules []map[string]any
			if raw, ok := builtConfig(t)[table.section]["rules"]; ok {
				if err := json.Unmarshal(raw, &rules); err != nil {
					t.Fatal(err)
				}
			}
			for _, rule := range rules {
				if _, named := rule["enable"]; named {
					t.Errorf("%s: the switch of the panel reached the config: %v", table.label, rule)
				}
			}
			return len(rules)
		}
		rule := fmt.Sprintf(`{"action":%q}`, table.action)
		if err := save("addbulk", `[{"name":"a","rule":`+rule+`},{"name":"b","enable":false,"rule":`+rule+`}]`); err != nil {
			t.Fatal(err)
		}
		if got := built(); got != 1 {
			t.Errorf("%s: %d rules built, want the one that is on", table.label, got)
		}
		rows, _ := table.list(db)
		if !rows[0].Enable || rows[1].Enable {
			t.Fatalf("%s: got %+v", table.label, rows)
		}

		if err := save("edit", fmt.Sprintf(`{"id":%d,"stamp":%q,"name":"a","enable":false,"rule":%s}`, rows[0].Id, rows[0].Stamp, rule)); err != nil {
			t.Fatal(err)
		}
		if got := built(); got != 0 {
			t.Errorf("%s: %d rules built with all of them off", table.label, got)
		}
		if err := save("edit", fmt.Sprintf(`{"id":%d,"stamp":%q,"name":"a","rule":%s}`, rows[0].Id, rows[0].Stamp, rule)); err == nil {
			t.Errorf("%s: a page that shows the rule on edited it", table.label)
		}
		// The form of the rule does not know of the switch.
		if err := save("edit", fmt.Sprintf(`{"id":%d,"name":"c","rule":%s}`, rows[0].Id, rule)); err != nil {
			t.Fatal(err)
		}
		if after, _ := table.list(db); after[0].Enable || after[0].Name != "c" || after[0].Id != rows[0].Id {
			t.Errorf("%s: got %+v", table.label, after[0])
		}
	}
}

// Turning a rule off is a way out for one sing-box does not take any more. It
// cannot be turned on like that.
func TestInvalidRuleCanBeTurnedOff(t *testing.T) {
	db := routingTestDB(t)
	if err := db.Create(&model.RouteRule{Rule: json.RawMessage(`{"gone_option":true}`)}).Error; err != nil {
		t.Fatal(err)
	}
	set := func(enable bool) error {
		return routeRuleTable.Save(db, "edit", json.RawMessage(fmt.Sprintf(`{"id":1,"enable":%v,"rule":{"gone_option":true}}`, enable)))
	}
	if err := set(false); err != nil {
		t.Errorf("turning it off: %v", err)
	}
	if err := set(true); err == nil {
		t.Error("a rule sing-box cannot read was turned on")
	}
}

func TestNameRules(t *testing.T) {
	lists := &routingLists{routeRuleNames: []string{"route rule #2 (a)", "route rule #4"}, dnsRuleNames: []string{"DNS rule #3"}}
	for in, want := range map[string]string{
		"initialize router: parse rule[1]: x": "initialize router: parse route rule #4: x",
		"route rule[0]: gone":                 "route rule #2 (a): gone",
		"parse dns rule[0]: sub rule[1]: x":   "parse DNS rule #3: sub rule[1]: x",
		"DNS rule[0]: x":                      "DNS rule #3: x",
		"rule[9]: x":                          "rule[9]: x",
		"rule-set[0]: x":                      "rule-set[0]: x",
	} {
		if got := lists.nameRules(errors.New(in)).Error(); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}
