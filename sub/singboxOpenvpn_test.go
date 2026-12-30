package sub

import (
	"encoding/json"
	"strings"
	"testing"
)

const fakeProfile = `#{
#	"name": "成都 · TCP 1195"
#}
client
dev tun
proto udp
remote 203.0.113.9 1196 udp
remote 203.0.113.9 1195 tcp
nobind
remote-cert-tls server
tls-groups X25519
tun-mtu 1150
mssfix 1100
verify-x509-name ovpn-chengdu name-prefix
cipher AES-256-GCM
data-ciphers AES-256-GCM
auth SHA256
<ca>
-----BEGIN CERTIFICATE-----
CA
-----END CERTIFICATE-----
</ca>
<cert>
-----BEGIN CERTIFICATE-----
CERT
-----END CERTIFICATE-----
</cert>
<key>
-----BEGIN PRIVATE KEY-----
KEY
-----END PRIVATE KEY-----
</key>
<tls-crypt>
-----BEGIN OpenVPN Static key V1-----
00112233445566778899aabbccddeeff
-----END OpenVPN Static key V1-----
</tls-crypt>
`

func TestParseOvpn(t *testing.T) {
	n, err := parseOvpn("chengdu", fakeProfile)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if n.tag != "ovpn-chengdu" {
		t.Errorf("tag = %q", n.tag)
	}
	if len(n.remotes) != 2 {
		t.Fatalf("remotes = %d, want 2", len(n.remotes))
	}
	if n.remotes[0].proto != "udp" || n.remotes[1].proto != "tcp" {
		t.Errorf("transport order lost: %+v", n.remotes)
	}
	if n.tunMTU != 1150 || n.mssFix != 1100 {
		t.Errorf("mtu/mssfix = %d/%d", n.tunMTU, n.mssFix)
	}
	if n.namePin != "ovpn-chengdu" || n.namePinType != "name-prefix" {
		t.Errorf("pin = %q/%q", n.namePin, n.namePinType)
	}
	if !strings.Contains(n.tlsCrypt, "OpenVPN Static key") {
		t.Errorf("tls-crypt block not captured")
	}
	if !strings.Contains(n.ca, "BEGIN CERTIFICATE") {
		t.Errorf("ca block not captured")
	}
	if len(n.dataCiphers) != 1 || n.dataCiphers[0] != "AES-256-GCM" {
		t.Errorf("ciphers = %v", n.dataCiphers)
	}
}

func TestParseOvpnRejectsIncomplete(t *testing.T) {
	// A profile without inline material is not ours; guessing a CA from the
	// system store would hand out a config that fails at the handshake.
	if _, err := parseOvpn("x", "client\nremote 1.2.3.4 1194 udp\n"); err == nil {
		t.Fatal("expected an error for a profile without ca/cert/key")
	}
	if _, err := parseOvpn("x", "client\n<ca>a</ca>\n<cert>b</cert>\n<key>c</key>\n"); err == nil {
		t.Fatal("expected an error for a profile without a remote line")
	}
}

func TestBuildSingbox(t *testing.T) {
	out, err := buildSingbox(map[string]string{
		"chengdu.ovpn": fakeProfile,
		"cd1.ovpn":     strings.ReplaceAll(fakeProfile, "203.0.113.9", "198.51.100.7"),
	}, "203.0.113.9")
	if err != nil {
		t.Fatalf("build: %v", err)
	}

	var cfg map[string]interface{}
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("output is not JSON: %v", err)
	}

	eps, _ := cfg["endpoints"].([]interface{})
	if len(eps) != 2 {
		t.Fatalf("endpoints = %d, want 2", len(eps))
	}

	// The selector has to name the endpoints exactly, or sing-box fails at
	// startup with "outbound not found" and the profile is dead on arrival.
	outbounds, _ := cfg["outbounds"].([]interface{})
	sel, _ := outbounds[0].(map[string]interface{})
	if sel["tag"] != proxyTag {
		t.Errorf("selector tag = %v", sel["tag"])
	}
	members, _ := sel["outbounds"].([]interface{})
	if len(members) != 2 {
		t.Fatalf("selector members = %d", len(members))
	}
	for i, ep := range eps {
		m := ep.(map[string]interface{})
		if m["tag"] != members[i] {
			t.Errorf("member %d = %v, endpoint tag = %v", i, members[i], m["tag"])
		}
		if m["mtu"] != float64(1150) || m["mss_fix"] != float64(1100) {
			t.Errorf("endpoint %d mtu/mssfix = %v/%v", i, m["mtu"], m["mss_fix"])
		}
		tls := m["tls"].(map[string]interface{})
		if tls["server_name_type"] != "name-prefix" {
			t.Errorf("endpoint %d lost the name-prefix pin", i)
		}
		if tls["groups"] != "X25519" {
			t.Errorf("endpoint %d lost tls-groups", i)
		}
		cw, _ := tls["control_wrap"].(map[string]interface{})
		if cw["type"] != "tls_crypt" {
			t.Errorf("endpoint %d lost tls-crypt", i)
		}
	}

	route, _ := cfg["route"].(map[string]interface{})
	if route["final"] != proxyTag {
		t.Errorf("route final = %v", route["final"])
	}
}
