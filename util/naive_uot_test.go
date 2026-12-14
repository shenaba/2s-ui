package util

import (
	"encoding/json"
	"strings"
	"testing"
)

// The client side's UDP over TCP, set on the inbound form and stored in
// out_json, reaches every naive link the inbound serves, and an import of any
// of them turns it back on.
func TestNaiveLinkCarriesUDPOverTCP(t *testing.T) {
	addrs := []map[string]interface{}{{
		"server":      "example.com",
		"server_port": float64(443),
		"remark":      "naive-in",
	}}
	user := map[string]interface{}{"username": "u", "password": "p"}

	for _, outJson := range []string{
		`{"udp_over_tcp":true}`,
		`{"udp_over_tcp":{"enabled":true}}`,
	} {
		t.Run(outJson, func(t *testing.T) {
			inbound := map[string]interface{}{"out_json": json.RawMessage(outJson)}
			links := naiveLink(user, inbound, addrs)
			if len(links) != 3 {
				t.Fatalf("got %d links %v, want the http2 and both naive+ forms", len(links), links)
			}
			for _, link := range links {
				if !strings.Contains(link, "uot=1") {
					t.Errorf("link %q lost UDP over TCP", link)
					continue
				}
				out, _, err := GetOutbound(link, 0)
				if err != nil {
					t.Fatalf("import %q: %v", link, err)
				}
				if (*out)["udp_over_tcp"] != true {
					t.Errorf("import of %q: udp_over_tcp = %v, want true", link, (*out)["udp_over_tcp"])
				}
			}
		})
	}

	for _, outJson := range []string{
		``,
		`{}`,
		`{"udp_over_tcp":false}`,
		`{"udp_over_tcp":{"enabled":false}}`,
		`not json`,
	} {
		t.Run("off "+outJson, func(t *testing.T) {
			inbound := map[string]interface{}{}
			if outJson != "" {
				inbound["out_json"] = json.RawMessage(outJson)
			}
			for _, link := range naiveLink(user, inbound, addrs) {
				if strings.Contains(link, "uot=") {
					t.Errorf("link %q carries uot with it off", link)
				}
				out, _, err := GetOutbound(link, 0)
				if err != nil {
					t.Fatalf("import %q: %v", link, err)
				}
				if _, ok := (*out)["udp_over_tcp"]; ok {
					t.Errorf("import of %q set udp_over_tcp", link)
				}
			}
		})
	}
}
