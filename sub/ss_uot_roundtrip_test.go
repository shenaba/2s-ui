package sub

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
	"gopkg.in/yaml.v3"
)

func TestSSUoTRoundTrip(t *testing.T) {
	openClashTestSettings(t)
	for _, tc := range []struct {
		name     string
		settings string
		wantUoT  bool
	}{
		{"enabled", `{"udp_over_tcp":true}`, true},
		{"disabled", `{"udp_over_tcp":false}`, false},
		{"object enabled", `{"udp_over_tcp":{"enabled":true,"version":2}}`, true},
		{"object disabled", `{"udp_over_tcp":{"enabled":false,"version":2}}`, false},
		{"unset", `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inbound := model.Inbound{
				Type:    "shadowsocks",
				Tag:     "test-ss",
				Options: json.RawMessage(`{"listen_port":8443,"method":"2022-blake3-aes-128-gcm","password":"AAAAAAAAAAAAAAAAAAAAAA=="}`),
				Addrs:   json.RawMessage(`[]`),
				OutJson: json.RawMessage(tc.settings),
			}
			client := json.RawMessage(`{"shadowsocks16":{"password":"AQEBAQEBAQEBAQEBAQEBAQ=="}}`)
			links := util.LinkGenerator(client, &inbound, "node.example", "")
			if len(links) != 1 {
				t.Fatalf("got %d links, want one", len(links))
			}
			uri, err := url.Parse(links[0])
			if err != nil {
				t.Fatal(err)
			}
			q := uri.Query()
			if q.Has("uot") != tc.wantUoT || (tc.wantUoT && q.Get("uot") != "1") {
				t.Fatalf("unexpected uot parameter: %v", q["uot"])
			}
			outbound, _, err := util.GetOutboundForClash(links[0], 0)
			if err != nil || outbound == nil {
				t.Fatalf("parse generated link: %v", err)
			}
			proxies := []map[string]interface{}{*outbound}
			result, err := (&ClashService{}).ConvertToClashMeta(&proxies, "mode: rule\n")
			if err != nil {
				t.Fatal(err)
			}
			var config struct {
				Proxies []map[string]interface{} `yaml:"proxies"`
			}
			if err := yaml.Unmarshal([]byte(result), &config); err != nil {
				t.Fatal(err)
			}
			if len(config.Proxies) != 1 {
				t.Fatalf("got %d proxies, want one", len(config.Proxies))
			}
			proxy := config.Proxies[0]
			if (proxy["udp-over-tcp"] == true) != tc.wantUoT || (tc.wantUoT && proxy["udp"] != true) {
				t.Fatalf("udp-over-tcp = %v, udp = %v", proxy["udp-over-tcp"], proxy["udp"])
			}
		})
	}
}

func TestClashSSUoTObject(t *testing.T) {
	openClashTestSettings(t)
	for _, enabled := range []bool{true, false} {
		outbounds := []map[string]interface{}{{
			"type": "shadowsocks", "tag": "test-ss", "server": "node.example", "server_port": 8443,
			"method": "aes-128-gcm", "password": "test",
			"udp_over_tcp": map[string]interface{}{"enabled": enabled, "version": 2},
		}}
		result, err := (&ClashService{}).ConvertToClashMeta(&outbounds, "mode: rule\n")
		if err != nil {
			t.Fatal(err)
		}
		proxy := clashProxy(t, result, "test-ss")
		for _, key := range []string{"udp", "udp-over-tcp"} {
			value, present := proxy[key]
			if present != enabled || (enabled && value != true) {
				t.Errorf("enabled=%v: %s = %v (present=%v)", enabled, key, value, present)
			}
		}
	}
}
