package database

import (
	"reflect"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
)

func TestMigrateRuleActionOptions(t *testing.T) {
	openTestDB(t)
	seedConfig(t, `{
		"route":{"rules":[
			{"action":"reject","domain":"example.test","method":"drop","network_strategy":"fallback","fallback_delay":1,"outbound":"direct","unknown":true},
			{"action":"route-options","udp_connect":true,"fallback_delay":9007199254740993,"disable_cache":true,"method":"drop"},
			{"action":"resolve","disable_cache":true,"rewrite_ttl":0},
			{"action":"route","outbound":"direct","tls_fragment":true}
		]},
		"dns":{"rules":[
			{"action":"reject","outbound":["direct"],"server":"dns","disable_cache":true,"no_drop":true},
			{"type":"logical","mode":"or","rules":[{"domain":"example.test"}],"action":"route-options","race":true,"server":"dns","disable_cache":true},
			{"action":"route","server":"dns","disable_cache":true}
		]}
	}`)
	if err := migrateRuleActionOptions(); err != nil {
		t.Fatal(err)
	}
	var row model.Setting
	if err := db.Where("key = ?", "config").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	var got, want any
	if !decodeJSON([]byte(row.Value), &got) || !decodeJSON([]byte(`{
		"route":{"rules":[
			{"action":"reject","domain":"example.test","method":"drop","unknown":true},
			{"action":"route-options","udp_connect":true,"fallback_delay":9007199254740993},
			{"action":"resolve","disable_cache":true,"rewrite_ttl":0},
			{"action":"route","outbound":"direct","tls_fragment":true}
		]},
		"dns":{"rules":[
			{"action":"reject","outbound":["direct"],"no_drop":true},
			{"type":"logical","mode":"or","rules":[{"domain":"example.test"}],"action":"route-options","race":true,"disable_cache":true},
			{"action":"route","server":"dns","disable_cache":true}
		]}
	}`), &want) || !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected migrated config: %s", row.Value)
	}
	if stripStaleRuleOptions(got) {
		t.Error("a second pass changed a repaired config")
	}
}

func TestMigrateRuleActionOptionsLeavesOtherConfigsUntouched(t *testing.T) {
	for _, raw := range []string{
		`{ "route": {"rules":[{"action":"reject","method":"drop"}]} }`,
		`{"route":{"rules":[{"action":"reject","outbound":"direct"}]}} trailing`,
	} {
		t.Run(raw, func(t *testing.T) {
			openTestDB(t)
			seedConfig(t, raw)
			if err := migrateRuleActionOptions(); err != nil {
				t.Fatal(err)
			}
			var row model.Setting
			if err := db.Where("key = ?", "config").First(&row).Error; err != nil || row.Value != raw {
				t.Fatalf("config rewritten: %q, %v", row.Value, err)
			}
		})
	}
}
