package sub

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/service"
	"gorm.io/gorm"
)

// setSubJsonExt stores the JSON template as it is, past the checks at save.
func setSubJsonExt(t *testing.T, template string) {
	t.Helper()
	db := database.GetDB()
	if err := db.Where("key = ?", "subJsonExt").Delete(&model.Setting{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Setting{Key: "subJsonExt", Value: template}).Error; err != nil {
		t.Fatal(err)
	}
}

// saveSubJsonExt goes through the settings save, checks included.
func saveSubJsonExt(t *testing.T, template string) error {
	t.Helper()
	payload, err := json.Marshal(map[string]string{"subJsonExt": template})
	if err != nil {
		t.Fatal(err)
	}
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		return (&service.SettingService{}).Save(tx, payload)
	})
}

func seedEmptyClient(t *testing.T, subId string) {
	t.Helper()
	if err := database.GetDB().Create(&model.Client{
		Name: subId, Enable: true, Config: json.RawMessage(`{}`),
		Inbounds: json.RawMessage(`[]`), Links: json.RawMessage(`[]`),
	}).Error; err != nil {
		t.Fatal(err)
	}
}

type subOutbound struct {
	Type           string      `json:"type"`
	Tag            string      `json:"tag"`
	Members        []string    `json:"outbounds"`
	Default        string      `json:"default"`
	Interval       string      `json:"interval"`
	Filter         *string     `json:"filter"`
	DomainResolver interface{} `json:"domain_resolver"`
}

func subJson(t *testing.T, subId string) (string, map[string]subOutbound, map[string]interface{}) {
	t.Helper()
	raw, _, err := (&JsonService{}).GetJson(subId, "json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Outbounds []subOutbound          `json:"outbounds"`
		Route     map[string]interface{} `json:"route"`
	}
	if err := json.Unmarshal([]byte(*raw), &doc); err != nil {
		t.Fatal(err)
	}
	byTag := make(map[string]subOutbound, len(doc.Outbounds))
	for _, outbound := range doc.Outbounds {
		if _, dup := byTag[outbound.Tag]; dup {
			t.Fatalf("duplicate outbound tag %q\n%s", outbound.Tag, *raw)
		}
		byTag[outbound.Tag] = outbound
	}
	return *raw, byTag, doc.Route
}

const groupsTemplate = `{
	"outbound_groups": [
		{"type":"selector","tag":"手动","outbounds":["自动","direct","all"],"default":"multi-in-us"},
		{"type":"urltest","tag":"自动","outbounds":["ALL"],"interval":"10m"},
		{"type":"selector","tag":"日本","filter":"-jp$"},
		{"type":"selector","tag":"测速","outbounds":["auto","direct"]},
		{"type":"selector","tag":"屏蔽","outbounds":["proxy","direct","block"]},
		{"type":"selector","tag":"缺失","outbounds":["all","direct","direct"],"default":"nowhere"}
	],
	"rules": [{"action":"route","domain_suffix":["example.org"],"outbound":"日本"}],
	"final": "手动"
}`

// The groups are expanded the way the Clash template's are: "all" (any case)
// is every route, a filter adds the routes it matches, and neither key reaches
// the subscriber's sing-box.
func TestJsonOutboundGroupsExpand(t *testing.T) {
	setupSubDB(t)
	seedMultiAddrClient(t, "multi", `[{"server":"192.0.2.1","server_port":443,"remark":"-jp"},
		{"server":"192.0.2.2","server_port":443,"remark":"-us"}]`)
	setSubJsonExt(t, groupsTemplate)

	raw, outbounds, route := subJson(t, "multi")
	nodes := []string{"multi-in-jp", "multi-in-us"}
	for tag, want := range map[string]subOutbound{
		"手动": {Type: "selector", Members: append([]string{"自动", "direct"}, nodes...), Default: "multi-in-us"},
		"自动": {Type: "urltest", Members: nodes, Interval: "10m"},
		"日本": {Type: "selector", Members: []string{"multi-in-jp"}},
		"测速": {Type: "selector", Members: []string{"auto", "direct"}},
		"屏蔽": {Type: "selector", Members: []string{"proxy", "direct", "block"}},
		// A default naming a route this subscriber lacks is left out:
		// sing-box refuses a default outside the group.
		"缺失": {Type: "selector", Members: append(append([]string{}, nodes...), "direct")},
	} {
		got := outbounds[tag]
		if got.Filter != nil {
			t.Errorf("%s: filter must not reach sing-box", tag)
		}
		got.Tag, got.Filter = "", nil
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: want %+v, got %+v", tag, want, got)
		}
	}
	if route["final"] != "手动" {
		t.Errorf("route.final: want the group, got %v", route["final"])
	}
	if got := outbounds["block"]; got.Type != "block" {
		t.Fatalf("explicit member must emit the built-in block outbound, got %+v", got)
	}
	buildSingBox(t, raw)
}

// A subscriber with no routes still gets every group, or the rules naming them
// would fail the config: a group left with nothing becomes a selector over
// direct, and "auto" -- not built without routes -- is skipped.
func TestJsonOutboundGroupsWithoutRoutes(t *testing.T) {
	setupSubDB(t)
	seedEmptyClient(t, "empty")
	setSubJsonExt(t, groupsTemplate)

	raw, outbounds, _ := subJson(t, "empty")
	for tag, want := range map[string]subOutbound{
		"手动": {Type: "selector", Members: []string{"自动", "direct"}},
		"自动": {Type: "selector", Members: []string{"direct"}},
		"日本": {Type: "selector", Members: []string{"direct"}},
		"测速": {Type: "selector", Members: []string{"direct"}},
		"屏蔽": {Type: "selector", Members: []string{"proxy", "direct", "block"}},
		"缺失": {Type: "selector", Members: []string{"direct"}},
	} {
		got := outbounds[tag]
		got.Tag = ""
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: want %+v, got %+v", tag, want, got)
		}
	}
	if got := outbounds["block"]; got.Type != "block" {
		t.Fatalf("explicit member must emit the built-in block outbound, got %+v", got)
	}
	buildSingBox(t, raw)
}

// This template was valid before block became a built-in member. Seed the
// persisted settings directly: an upgrade must work without saving them again.
func TestJsonOutboundGroupsKeepsStoredBlockSelector(t *testing.T) {
	setupSubDB(t)
	seedEmptyClient(t, "legacy")
	setSubJsonExt(t, `{
		"outbound_groups":[
			{"type":"selector","tag":"choice","outbounds":["block","direct"],"default":"block"},
			{"type":"selector","tag":"block","outbounds":["direct"]}
		],
		"final":"choice"
	}`)

	raw, outbounds, route := subJson(t, "legacy")
	if got := outbounds["block"]; got.Type != "selector" || !reflect.DeepEqual(got.Members, []string{"direct"}) {
		t.Fatalf("stored block group must keep its original behavior, got %+v", got)
	}
	if got := outbounds["choice"]; got.Default != "block" || !reflect.DeepEqual(got.Members, []string{"block", "direct"}) {
		t.Fatalf("references must still resolve to the stored block group, got %+v", got)
	}
	if route["final"] != "choice" {
		t.Fatalf("route.final: got %v", route["final"])
	}
	buildSingBox(t, raw)
}

// A routing target can name block without a selector referencing it.
// Keep the target and resolve it to the custom group or the built-in.
func TestJsonBlockRoutingTargets(t *testing.T) {
	for _, tt := range []struct {
		name, template, want string
	}{
		{"rule", `{"rules":[{"action":"route","domain_suffix":["example.org"],"outbound":"block"}]}`, "block"},
		{"final", `{"final":"block"}`, "block"},
		{"rule with unrelated group", `{"outbound_groups":[{"type":"selector","tag":"pick","outbounds":["all"]}],"rules":[{"outbound":"block"}]}`, "block"},
		{"group owns final", `{"final":"block","outbound_groups":[{"type":"selector","tag":"block","outbounds":["direct"]}]}`, "selector"},
		{"group owns rule target", `{"rules":[{"outbound":"block"}],"outbound_groups":[{"type":"selector","tag":"block","outbounds":["direct"]}]}`, "selector"},
		{"reject needs no outbound", `{"rules":[{"action":"reject","domain_suffix":["example.org"]}]}`, ""},
		{"unused", `{}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setupSubDB(t)
			setSubJsonExt(t, `{}`)
			seedEmptyClient(t, "empty")
			seedLocalIPv6Client(t, "local", "")
			if err := saveSubJsonExt(t, tt.template); err != nil {
				t.Fatal(err)
			}
			var template map[string]interface{}
			if err := json.Unmarshal([]byte(tt.template), &template); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"empty", "local"} {
				t.Run(id, func(t *testing.T) {
					raw, outbounds, route := subJson(t, id)
					for _, key := range []string{"rules", "final"} {
						if want, ok := template[key]; ok && !reflect.DeepEqual(route[key], want) {
							t.Errorf("route.%s = %v, want %v", key, route[key], want)
						}
					}
					if got := outbounds["block"].Type; got != tt.want {
						t.Errorf("block type = %q, want %q", got, tt.want)
					}
					buildSingBox(t, raw)
				})
			}
		})
	}
}

// Custom direct and block outbounds in outbound_groups ship as written -- with
// their sing-box options intact and without degrading to a selector when a
// subscriber has no routes -- and do not trigger injection of the built-in
// "block" outbound unless "block" itself is referenced.
func TestJsonOutboundGroupsDirectAndBlock(t *testing.T) {
	const directBlockTemplate = `{
		"dns": {
			"servers": [{"type":"local","tag":"dns-direct"}]
		},
		"outbound_groups": [
			{"type":"direct","tag":"🎯 Direct","domain_resolver":"dns-direct"},
			{"type":"block","tag":"🚫 Block"},
			{"type":"selector","tag":"选择","outbounds":["proxy","🎯 Direct","🚫 Block","all"],"default":"🎯 Direct"},
			{"type":"selector","tag":"拦截","outbounds":["🚫 Block","🎯 Direct"],"default":"🚫 Block"}
		],
		"rules": [
			{"action":"route","domain_suffix":["direct.example.org"],"outbound":"🎯 Direct"},
			{"action":"route","domain_suffix":["ads.example.org"],"outbound":"🚫 Block"}
		],
		"final": "🎯 Direct"
	}`

	setupSubDB(t)
	setSubJsonExt(t, `{}`)
	if err := saveSubJsonExt(t, directBlockTemplate); err != nil {
		t.Fatal(err)
	}
	seedMultiAddrClient(t, "multi", `[{"server":"192.0.2.1","server_port":443,"remark":"-jp"},
		{"server":"192.0.2.2","server_port":443,"remark":"-us"}]`)
	seedEmptyClient(t, "empty")

	for _, tc := range []struct {
		id         string
		wantChoice []string
	}{
		{"multi", []string{"proxy", "🎯 Direct", "🚫 Block", "multi-in-jp", "multi-in-us"}},
		{"empty", []string{"proxy", "🎯 Direct", "🚫 Block"}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			raw, outbounds, route := subJson(t, tc.id)
			if got := outbounds["🎯 Direct"]; got.Type != "direct" || got.DomainResolver != "dns-direct" || got.Members != nil {
				t.Errorf("🎯 Direct: got %+v", got)
			}
			if got := outbounds["🚫 Block"]; got.Type != "block" || got.Members != nil {
				t.Errorf("🚫 Block: got %+v", got)
			}
			if _, hasBuiltinBlock := outbounds["block"]; hasBuiltinBlock {
				t.Errorf("built-in block outbound must not be injected when only custom block tag is referenced")
			}
			if got := outbounds["选择"]; got.Type != "selector" || got.Default != "🎯 Direct" || !reflect.DeepEqual(got.Members, tc.wantChoice) {
				t.Errorf("选择: got %+v, want members %v", got, tc.wantChoice)
			}
			if got := outbounds["拦截"]; got.Type != "selector" || got.Default != "🚫 Block" || !reflect.DeepEqual(got.Members, []string{"🚫 Block", "🎯 Direct"}) {
				t.Errorf("拦截: got %+v", got)
			}
			if route["final"] != "🎯 Direct" {
				t.Errorf("route.final: want 🎯 Direct, got %v", route["final"])
			}
			rules, _ := route["rules"].([]interface{})
			if len(rules) != 2 {
				t.Fatalf("route.rules: want 2 rules, got %v", route["rules"])
			}
			buildSingBox(t, raw)
		})
	}

	t.Run("final custom block and object domain_resolver", func(t *testing.T) {
		const tmpl = `{
			"dns": {
				"servers": [{"type":"local","tag":"dns-direct"}]
			},
			"outbound_groups": [
				{"type":"direct","tag":"🎯 Direct","domain_resolver":{"server":"dns-direct","strategy":"ipv4_only"}},
				{"type":"block","tag":"🚫 Block"}
			],
			"final": "🚫 Block"
		}`
		if err := saveSubJsonExt(t, tmpl); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"multi", "empty"} {
			raw, outbounds, route := subJson(t, id)
			wantResolver := map[string]interface{}{"server": "dns-direct", "strategy": "ipv4_only"}
			if got := outbounds["🎯 Direct"]; got.Type != "direct" || !reflect.DeepEqual(got.DomainResolver, wantResolver) || got.Members != nil {
				t.Errorf("%s 🎯 Direct: got %+v", id, got)
			}
			if got := outbounds["🚫 Block"]; got.Type != "block" || got.Members != nil {
				t.Errorf("%s 🚫 Block: got %+v", id, got)
			}
			if _, hasBuiltinBlock := outbounds["block"]; hasBuiltinBlock {
				t.Errorf("%s: built-in block outbound must not be injected", id)
			}
			if route["final"] != "🚫 Block" {
				t.Errorf("%s route.final: got %v", id, route["final"])
			}
			buildSingBox(t, raw)
		}
	})
}

// A custom type:"block" outbound named "block" owns the tag and emits a single
// "block" outbound without colliding with the built-in injection path.
func TestJsonOutboundGroupsCustomBlockTag(t *testing.T) {
	const tmpl = `{
		"outbound_groups": [
			{"type":"block","tag":"block"},
			{"type":"selector","tag":"choice","outbounds":["block","direct"],"default":"block"}
		],
		"rules": [{"action":"route","domain_suffix":["ads.example.org"],"outbound":"block"}],
		"final": "block"
	}`
	setupSubDB(t)
	setSubJsonExt(t, `{}`)
	if err := saveSubJsonExt(t, tmpl); err != nil {
		t.Fatal(err)
	}
	seedLocalIPv6Client(t, "local", "")
	seedEmptyClient(t, "empty")

	for _, id := range []string{"local", "empty"} {
		t.Run(id, func(t *testing.T) {
			raw, outbounds, route := subJson(t, id)
			if got := outbounds["block"]; got.Type != "block" || got.Members != nil {
				t.Fatalf("block: got %+v", got)
			}
			if got := outbounds["choice"]; got.Default != "block" || !reflect.DeepEqual(got.Members, []string{"block", "direct"}) {
				t.Errorf("choice: got %+v", got)
			}
			if route["final"] != "block" {
				t.Errorf("route.final: got %v", route["final"])
			}
			buildSingBox(t, raw)
		})
	}
}

// A route named like a custom direct or block outbound is renamed, just like
// one colliding with a selector/urltest group tag.
func TestJsonOutboundDirectBlockTagRenamesRoute(t *testing.T) {
	for _, outboundType := range []string{"direct", "block"} {
		t.Run(outboundType, func(t *testing.T) {
			setupSubDB(t)
			seedLocalIPv6Client(t, "local", "")
			setSubJsonExt(t, `{"outbound_groups":[{"type":"`+outboundType+`","tag":"v6-in"}]}`)

			raw, outbounds, _ := subJson(t, "local")
			if outbounds["v6-in-2"].Type != "vless" {
				t.Fatalf("the route should have been renamed v6-in-2\n%s", raw)
			}
			if got := outbounds["v6-in"]; got.Type != outboundType || got.Members != nil {
				t.Errorf("v6-in: want type %q with no members, got %+v", outboundType, got)
			}
			buildSingBox(t, raw)
		})
	}
}

// A route named like a group is renamed, as one named like "proxy" is: two
// outbounds on one tag would cost the subscriber the whole config.
func TestJsonOutboundGroupTagRenamesRoute(t *testing.T) {
	setupSubDB(t)
	seedLocalIPv6Client(t, "local", "")
	setSubJsonExt(t, `{"outbound_groups":[{"type":"selector","tag":"v6-in","outbounds":["all"]}]}`)

	raw, outbounds, _ := subJson(t, "local")
	if outbounds["v6-in-2"].Type != "vless" {
		t.Fatalf("the route should have been renamed v6-in-2\n%s", raw)
	}
	if got := outbounds["v6-in"]; got.Type != "selector" || !reflect.DeepEqual(got.Members, []string{"v6-in-2"}) {
		t.Errorf("the group should hold the renamed route, got %+v", got)
	}
	buildSingBox(t, raw)
}

// A bad group in a stored template has no partial answer -- rules name the
// groups -- so the fetch fails and says why.
func TestJsonOutboundGroupsStoredInvalid(t *testing.T) {
	setupSubDB(t)
	seedLocalIPv6Client(t, "local", "")
	setSubJsonExt(t, `{"outbound_groups":[{"type":"selector","tag":"proxy","outbounds":["direct"]}]}`)
	if _, _, err := (&JsonService{}).GetJson("local", "json"); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("want the reserved tag reported, got %v", err)
	}
}

func TestSubJsonExtSaveChecks(t *testing.T) {
	setupSubDB(t)
	setSubJsonExt(t, `{}`)
	for name, template := range map[string]string{
		"not an object":        `[]`,
		"groups not an array":  `{"outbound_groups":{}}`,
		"group not an object":  `{"outbound_groups":["proxy"]}`,
		"no tag":               `{"outbound_groups":[{"type":"selector","outbounds":["direct"]}]}`,
		"reserved tag":         `{"outbound_groups":[{"type":"selector","tag":"auto","outbounds":["direct"]}]}`,
		"reserved keyword":     `{"outbound_groups":[{"type":"selector","tag":"All","outbounds":["direct"]}]}`,
		"member names a route": `{"outbound_groups":[{"type":"selector","tag":"g","outbounds":["v6-in","direct"]}]}`,
		"misspelt group":       `{"outbound_groups":[{"type":"selector","tag":"自动","outbounds":["all"]},{"type":"selector","tag":"g","outbounds":["自动选泽"]}]}`,
		"default not a member": `{"outbound_groups":[{"type":"selector","tag":"g","outbounds":["direct"],"default":"proxy"}]}`,
		// With all or a filter a default may be a route, but not a group or an
		// injected tag left out of the members, nor a near miss of one.
		"default unlisted group":       `{"outbound_groups":[{"type":"selector","tag":"a","outbounds":["all"]},{"type":"selector","tag":"g","outbounds":["all"],"default":"a"}]}`,
		"default unlisted block":       `{"outbound_groups":[{"type":"selector","tag":"a","outbounds":["block"]},{"type":"selector","tag":"g","outbounds":["all"],"default":"block"}]}`,
		"default block used by final":  `{"final":"block","outbound_groups":[{"type":"selector","tag":"g","outbounds":["all"],"default":"block"}]}`,
		"default in other case":        `{"outbound_groups":[{"type":"selector","tag":"g","outbounds":["all"],"default":"Direct"}]}`,
		"default outside filter":       `{"outbound_groups":[{"type":"selector","tag":"g","filter":"-jp$","default":"multi-in-us"}]}`,
		"resolver names nothing":       `{"default_domain_resolver":"dns"}`,
		"resolver names a gone server": `{"dns":{"servers":[{"type":"local","tag":"local"}]},"default_domain_resolver":{"server":"dns","strategy":"ipv4_only"}}`,
		"duplicate tag":                `{"outbound_groups":[{"type":"selector","tag":"g","outbounds":["direct"]},{"type":"urltest","tag":"g","outbounds":["all"]}]}`,
		"unknown type":                 `{"outbound_groups":[{"type":"loadbalance","tag":"g","outbounds":["direct"]}]}`,
		"unknown option":               `{"outbound_groups":[{"type":"selector","tag":"g","outbounds":["direct"],"use":["x"]}]}`,
		"urltest default":              `{"outbound_groups":[{"type":"urltest","tag":"g","outbounds":["all"],"default":"direct"}]}`,
		"no members, no filter":        `{"outbound_groups":[{"type":"selector","tag":"g"}]}`,
		"empty member":                 `{"outbound_groups":[{"type":"selector","tag":"g","outbounds":[""]}]}`,
		"bad filter":                   `{"outbound_groups":[{"type":"selector","tag":"g","filter":"(jp"}]}`,
		"cycle":                        `{"outbound_groups":[{"type":"selector","tag":"a","outbounds":["b"]},{"type":"selector","tag":"b","outbounds":["a"]}]}`,
		"self":                         `{"outbound_groups":[{"type":"selector","tag":"a","outbounds":["a","direct"]}]}`,
		"resolver type":                `{"default_domain_resolver":true}`,
		"resolver no server":           `{"default_domain_resolver":{"strategy":"ipv4_only"}}`,
		"resolver strategy":            `{"default_domain_resolver":{"server":"dns","strategy":"fastest"}}`,
		"resolver typo":                `{"default_domain_resolver":{"server":"dns","stratgy":"ipv4_only"}}`,
		"direct missing resolver":      `{"outbound_groups":[{"type":"direct","tag":"d","domain_resolver":"missing"}]}`,
		"direct resolver typo":         `{"dns":{"servers":[{"type":"local","tag":"d"}]},"outbound_groups":[{"type":"direct","tag":"out","domain_resolver":{"server":"d","stratgy":"ipv4_only"}}]}`,
		"direct reserved direct":       `{"outbound_groups":[{"type":"direct","tag":"direct"}]}`,
		"direct reserved proxy":        `{"outbound_groups":[{"type":"direct","tag":"proxy"}]}`,
		"direct reserved auto":         `{"outbound_groups":[{"type":"direct","tag":"auto"}]}`,
		"direct reserved all":          `{"outbound_groups":[{"type":"direct","tag":"all"}]}`,
		"block reserved direct":        `{"outbound_groups":[{"type":"block","tag":"direct"}]}`,
		"block reserved proxy":         `{"outbound_groups":[{"type":"block","tag":"proxy"}]}`,
		"block reserved auto":          `{"outbound_groups":[{"type":"block","tag":"auto"}]}`,
		"block reserved all":           `{"outbound_groups":[{"type":"block","tag":"All"}]}`,
		"direct outbounds field":       `{"outbound_groups":[{"type":"direct","tag":"d","outbounds":["proxy"]}]}`,
		"direct filter field":          `{"outbound_groups":[{"type":"direct","tag":"d","filter":".*"}]}`,
		"direct default field":         `{"outbound_groups":[{"type":"direct","tag":"d","default":"proxy"}]}`,
		"direct unknown field":         `{"outbound_groups":[{"type":"direct","tag":"d","foo":"bar"}]}`,
		"direct detour field":          `{"outbound_groups":[{"type":"direct","tag":"d","detour":"proxy"}]}`,
		"direct override_address":      `{"outbound_groups":[{"type":"direct","tag":"d","override_address":"1.1.1.1"}]}`,
		"direct override_port":         `{"outbound_groups":[{"type":"direct","tag":"d","override_port":443}]}`,
		"block outbounds field":        `{"outbound_groups":[{"type":"block","tag":"b","outbounds":["proxy"]}]}`,
		"block filter field":           `{"outbound_groups":[{"type":"block","tag":"b","filter":".*"}]}`,
		"block default field":          `{"outbound_groups":[{"type":"block","tag":"b","default":"proxy"}]}`,
		"block unknown field":          `{"outbound_groups":[{"type":"block","tag":"b","foo":"bar"}]}`,
		"block domain_resolver":        `{"outbound_groups":[{"type":"block","tag":"b","domain_resolver":"dns"}]}`,
		"default unlisted direct tag":  `{"outbound_groups":[{"type":"direct","tag":"🎯 Direct"},{"type":"selector","tag":"g","outbounds":["all"],"default":"🎯 Direct"}]}`,
		"default unlisted block tag":   `{"outbound_groups":[{"type":"block","tag":"🚫 Block"},{"type":"selector","tag":"g","outbounds":["all"],"default":"🚫 Block"}]}`,
		"duplicate direct and group":   `{"outbound_groups":[{"type":"direct","tag":"g"},{"type":"selector","tag":"g","outbounds":["direct"]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			err := saveSubJsonExt(t, template)
			if err == nil {
				t.Fatal("the save should have been refused")
			}
			t.Log(err)
		})
	}
	for name, template := range map[string]string{
		"empty":               ``,
		"groups":              groupsTemplate,
		"resolver tag":        `{"dns":{"servers":[{"type":"local","tag":"dns"}]},"default_domain_resolver":"dns"}`,
		"resolver object":     `{"dns":{"servers":[{"type":"local","tag":"dns"}]},"default_domain_resolver":{"server":"dns","strategy":"ipv4_only","timeout":"5s"}}`,
		"custom block group":  `{"outbound_groups":[{"type":"selector","tag":"block","outbounds":["direct"]}]}`,
		"default block route": `{"outbound_groups":[{"type":"selector","tag":"g","filter":"^block$","default":"block"}]}`,
		"default a route":     `{"outbound_groups":[{"type":"selector","tag":"g","outbounds":["all"],"default":"some-route"}]}`,
		// Tags are case-sensitive: only "all" is matched in any case.
		"tag in other case":            `{"outbound_groups":[{"type":"selector","tag":"Direct","outbounds":["direct","proxy"]}]}`,
		"route by filter":              `{"outbound_groups":[{"type":"selector","tag":"g","filter":"^v6-in$","default":"v6-in"}]}`,
		"custom direct":                `{"outbound_groups":[{"type":"direct","tag":"🎯 Direct"}]}`,
		"custom direct with options":   `{"dns":{"servers":[{"type":"local","tag":"dns-direct"}]},"outbound_groups":[{"type":"direct","tag":"🎯 Direct","domain_resolver":"dns-direct","routing_mark":123}]}`,
		"custom block":                 `{"outbound_groups":[{"type":"block","tag":"🚫 Block"}]}`,
		"custom block tag":             `{"outbound_groups":[{"type":"block","tag":"block"}]}`,
		"selector with direct & block": `{"outbound_groups":[{"type":"direct","tag":"🎯 Direct"},{"type":"block","tag":"🚫 Block"},{"type":"selector","tag":"g","outbounds":["🎯 Direct","🚫 Block"],"default":"🎯 Direct"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := saveSubJsonExt(t, template); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The object form of default_domain_resolver used to be dropped, which put
// dial fields back on dns.final.
func TestJsonDomainResolverObject(t *testing.T) {
	setupSubDB(t)
	seedLocalIPv6Client(t, "local", "")
	setSubJsonExt(t, `{
		"dns": {"servers": [
			{"type":"udp","tag":"dns-proxy","server":"8.8.8.8"},
			{"type":"udp","tag":"dns-direct","server":"223.5.5.5"}
		], "final": "dns-proxy"},
		"default_domain_resolver": {"server":"dns-direct","strategy":"ipv4_only"}
	}`)
	raw, _, route := subJson(t, "local")
	want := map[string]interface{}{"server": "dns-direct", "strategy": "ipv4_only"}
	if !reflect.DeepEqual(route["default_domain_resolver"], want) {
		t.Errorf("want %v, got %v", want, route["default_domain_resolver"])
	}
	buildSingBox(t, raw)
}

// A stored resolver sing-box would refuse -- written before the check, or left
// behind when the dns section went -- falls back to what a template with none
// gets, rather than failing every fetch.
func TestJsonDomainResolverStoredInvalid(t *testing.T) {
	const twoServers = `"dns": {"servers": [
		{"type":"udp","tag":"dns-proxy","server":"8.8.8.8"},
		{"type":"udp","tag":"dns-direct","server":"223.5.5.5"}
	], "final": "dns-proxy"}`
	for name, expect := range map[string]struct {
		template string
		want     interface{}
	}{
		"object without server": {`{` + twoServers + `, "default_domain_resolver": {"strategy":"ipv4_only"}}`, "dns-proxy"},
		"server gone":           {`{` + twoServers + `, "default_domain_resolver": "dns-gone"}`, "dns-proxy"},
		// What turning the settings page's DNS switch off used to leave.
		"dns section gone": {`{"default_domain_resolver": {"server":"dns-direct","strategy":"ipv4_only"}}`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			setupSubDB(t)
			seedLocalIPv6Client(t, "local", "")
			setSubJsonExt(t, expect.template)
			raw, _, route := subJson(t, "local")
			if route["default_domain_resolver"] != expect.want {
				t.Errorf("want %v, got %v", expect.want, route["default_domain_resolver"])
			}
			buildSingBox(t, raw)
		})
	}
}

// The settings page sends every key on every save, and keeps a stored template
// it cannot parse as it is: one written before these checks must not block a
// save that does not touch it -- re-indented by the page, or not at all.
func TestSubJsonExtUnchangedIsNotChecked(t *testing.T) {
	setupSubDB(t)
	for name, stored := range map[string]struct{ stored, sent string }{
		"bad JSON, as it is": {`{bad`, `{bad`},
		"bad object, re-indented": {`{"default_domain_resolver":{"strategy":"ipv4_only"}}`,
			"{\n  \"default_domain_resolver\": {\n    \"strategy\": \"ipv4_only\"\n  }\n}"},
	} {
		t.Run(name, func(t *testing.T) {
			setSubJsonExt(t, stored.stored)
			if err := saveSubJsonExt(t, stored.sent); err != nil {
				t.Fatalf("an unchanged template must not be checked: %v", err)
			}
			if err := saveSubJsonExt(t, stored.sent+" "); err != nil {
				t.Fatalf("surrounding whitespace is not a change: %v", err)
			}
			if err := saveSubJsonExt(t, `{"default_domain_resolver":true}`); err == nil {
				t.Fatal("a changed template must still be checked")
			}
		})
	}
}
