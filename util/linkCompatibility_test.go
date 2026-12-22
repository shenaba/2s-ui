package util

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestTrojanImplicitTLSAndExplicitCleartext(t *testing.T) {
	for _, tc := range []struct {
		uri  string
		host string
		port int
		tls  bool
	}{
		{"trojan://password@example.com#node", "example.com", 443, true},
		{"trojan://password@[2001:db8::10]#node", "2001:db8::10", 443, true},
		{"trojan://password@example.com:8443?sni=node.example#node", "example.com", 8443, true},
		{"trojan://password@example.com:8080?security=none&type=ws&path=%2Fweb#node", "example.com", 8080, false},
	} {
		out, _, err := GetOutbound(tc.uri, 0)
		if err != nil {
			t.Fatal(err)
		}
		tls, _ := (*out)["tls"].(map[string]interface{})
		if AsBool(tls["enabled"]) != tc.tls || (*out)["server"] != tc.host || (*out)["server_port"] != tc.port {
			t.Errorf("converted %s to %v", tc.uri, *out)
		}
	}
	raw := trojanLink(map[string]interface{}{"password": "example"}, nil, []map[string]interface{}{{"server": "example.com", "server_port": float64(8080)}})
	if len(raw) != 1 {
		t.Fatalf("no link: %v", raw)
	}
	uri, err := url.Parse(raw[0])
	if err != nil || uri.Query().Get("security") != "none" {
		t.Fatalf("cleartext link must be explicit: %v %v", raw, err)
	}
}

func TestVMessReadsInsecureValueAndSeparatesClashPin(t *testing.T) {
	fp := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		value    interface{}
		pin      string
		insecure bool
	}{
		{false, "", false}, {0, "", false}, {"0", "", false},
		{"false", "", false}, {"", "", false}, {true, "", true},
		{1, "", true}, {"true", "", true}, {true, fp, false},
	} {
		data := map[string]interface{}{"ps": "node", "add": "example.com", "id": "uuid", "port": "443", "tls": "tls", "allowInsecure": tc.value, "pcs": tc.pin}
		encoded, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		raw := "vmess://" + base64.StdEncoding.EncodeToString(encoded)
		ordinary, _, err := GetOutbound(raw, 0)
		if err != nil {
			t.Fatal(err)
		}
		clash, _, err := GetOutboundForClash(raw, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, out := range []*map[string]interface{}{ordinary, clash} {
			tls := (*out)["tls"].(map[string]interface{})
			if AsBool(tls["insecure"]) != tc.insecure || (*out)["server_port"] != 443 {
				t.Errorf("allowInsecure=%v pin=%v => %v", tc.value, tc.pin != "", tls)
			}
			if out == ordinary && tls[ClashCertificateFingerprintKey] != nil {
				t.Error("Clash-only pin leaked into sing-box conversion")
			}
			if out == clash && AsString(tls[ClashCertificateFingerprintKey]) != tc.pin {
				t.Errorf("Clash fingerprint mismatch: %v", tls)
			}
		}
	}
	obj := make(map[string]interface{})
	populateVmessTlsParams(obj, map[string]interface{}{"enabled": true, "pinSHA256": fp})
	if obj["pcs"] != fp {
		t.Fatalf("VMess share link lost leaf fingerprint: %v", obj)
	}
}
