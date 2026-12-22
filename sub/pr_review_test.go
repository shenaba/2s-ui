package sub

import (
	"reflect"
	"testing"
)

func TestReviewDanglingMatch(t *testing.T) {
	nested := map[string]any{"one": []any{"MATCH,missing"}, "two": []any{"MATCH,available"}}
	output := map[string]any{
		"proxies":      []any{map[string]any{"name": "available"}},
		"rules":        []any{"DOMAIN,example.org,missing", "MATCH,missing"},
		"sub-rules":    nested,
		"proxy-groups": []any{map[string]any{"name": "filtered", "type": "select", "filter": "^other-"}},
	}
	if err := buildProxyGroups(output, []string{"available"}, false, true); err != nil {
		t.Fatal(err)
	}
	for _, rules := range []any{output["rules"], nested["one"]} {
		if !reflect.DeepEqual(rules, []any{"MATCH,REJECT"}) {
			t.Fatalf("missing target did not fail closed: %v", rules)
		}
	}
	if !reflect.DeepEqual(nested["two"], []any{"MATCH,available"}) {
		t.Fatal("valid fallback changed")
	}
	groups := proxyGroupList(output["proxy-groups"])
	if !reflect.DeepEqual(groups[len(groups)-1]["proxies"], []string{"REJECT"}) {
		t.Fatal("empty filter expanded to unrelated nodes")
	}
}
