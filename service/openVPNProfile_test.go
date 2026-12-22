package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
)

func fixtureOpenVPNEndpoint() model.Endpoint {
	return model.Endpoint{Type: "openvpn-server", Tag: "vpn", Options: json.RawMessage(`{
        "mode":"tls","network":"tcp","listen_port":1194,"address":["10.8.0.1/24","fd00::1/64"],
        "data_ciphers":["AES-256-GCM","AES-128-GCM"],
        "users":[{"username":"first","password":"one-example"},{"username":"second","password":"two-example"}],
        "tls":{"verify_client_certificate":"none","key":"server-key-never-exported"}
    }`), Ext: json.RawMessage(`{"server":"vpn.example.org","openvpn_export_port":443,"dns":"9.9.9.9, 2620:fe::fe","redirect_gateway":true,"openvpn_server_fingerprint":"` + strings.Repeat("aa", 32) + `"}`)}
}

func TestOpenVPNProfileRendersOnlySelectedUser(t *testing.T) {
	ep := fixtureOpenVPNEndpoint()
	result, err := buildOpenVPNProfile(ep, "first", "ignored.example.org")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Missing) != 0 {
		t.Fatalf("complete profile marked incomplete: %v", result.Missing)
	}
	for _, s := range []string{
		"proto tcp-client\nremote vpn.example.org 443\n",
		"remote-cert-tls server\n",
		"data-ciphers AES-256-GCM:AES-128-GCM\n",
		"redirect-gateway def1 ipv6\n",
		"dhcp-option DNS 9.9.9.9\n",
		"dhcp-option DNS6 2620:fe::fe\n",
		"peer-fingerprint " + strings.Repeat("AA:", 31) + "AA\n",
		"<auth-user-pass>\nfirst\none-example\n</auth-user-pass>\n",
	} {
		if !strings.Contains(result.Text, s) {
			t.Errorf("profile missing %q", s)
		}
	}
	for _, s := range []string{"two-example", "server-key-never-exported", "ignored.example.org"} {
		if strings.Contains(result.Text, s) {
			t.Error("profile contains unrelated endpoint material")
		}
	}
}

func TestOpenVPNProfileIndicatesMissingPrivateClientMaterial(t *testing.T) {
	ep := fixtureOpenVPNEndpoint()
	ep.Ext = nil
	ep.Options = json.RawMessage(strings.Replace(string(ep.Options),
		`"verify_client_certificate":"none","key":"server-key-never-exported"`,
		`"certificate_path":"/unused/cert.pem","control_wrap":{"type":"tls_crypt_v2","key":"server-wrap-never-exported"}`, 1))
	result, err := buildOpenVPNProfile(ep, "second", "vpn.example.org")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(result.Missing, ","); got != "trust,clientCertificate,clientKey" {
		t.Fatalf("missing requirements = %q", got)
	}
	for _, s := range []string{"server-wrap-never-exported", "/unused/", "peer-fingerprint ", "one-example"} {
		if strings.Contains(result.Text, s) {
			t.Error("profile includes data that should stay server-side")
		}
	}
}

func TestOpenVPNProfileUsesProjectedLeafFingerprint(t *testing.T) {
	ep := fixtureOpenVPNEndpoint()
	ep.Ext = nil
	// Use the existing certificate generator, then attach the result as a panel
	// TLS row, to exercise the runtime TLS precedence over inline options.
	var generator ServerService
	cert, err := generator.generateTLSKeyPair("vpn.example.org")
	if err != nil {
		t.Fatal(err)
	}
	certPEM := strings.Join(cert, "\n")
	fp := openVPNFingerprint(util.CertSha256Hex(certPEM))
	if fp == "" {
		t.Fatal("test certificate has no fingerprint")
	}
	tls, err := json.Marshal(map[string]string{"certificate": certPEM, "client_authentication": "require-and-verify"})
	if err != nil {
		t.Fatal(err)
	}
	ep.Tls = &model.Tls{Server: tls}

	result, err := buildOpenVPNProfile(ep, "first", "[2001:edb::10]")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "remote 2001:edb::10 1194\n") ||
		!strings.Contains(result.Text, "peer-fingerprint "+fp+"\n") ||
		strings.Join(result.Missing, ",") != "clientCertificate" {
		t.Fatal("did not use attached TLS server trust")
	}
	if strings.Contains(result.Text, "PRIVATE KEY") || strings.Contains(result.Text, "BEGIN CERTIFICATE") {
		t.Fatal("embedded server key or certificate instead of its fingerprint")
	}
}

func TestOpenVPNProfileStaticKeyAndDirectiveValidation(t *testing.T) {
	ep := fixtureOpenVPNEndpoint()
	validKey := "-----BEGIN OpenVPN Static key V1-----\n" + strings.Repeat("ab", 256) + "\n-----END OpenVPN Static key V1-----"
	encoded, _ := json.Marshal(validKey)
	ep.Options = json.RawMessage(strings.Replace(string(ep.Options), `"key":"server-key-never-exported"`,
		`"control_wrap":{"type":"tls_auth","direction":"server","key":`+string(encoded)+`}`, 1))
	result, err := buildOpenVPNProfile(ep, "first", "vpn.example.org")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "key-direction 1\n<tls-auth>\n-----BEGIN OpenVPN Static key V1-----") {
		t.Fatal("missing client-direction TLS authentication block")
	}
	for _, tt := range []struct {
		name, from, to string
		ext            bool
	}{
		{"line break in credentials", "one-example", `one\ntwo`, false},
		{"inline marker in credentials", "one-example", "<marker>", false},
		{"invalid cipher", "AES-256-GCM", `AES 256 GCM`, false},
		{"static mode", `"mode":"tls"`, `"mode":"static_key"`, false},
		{"unsafe host", "vpn.example.org", `vpn.example.org\nwrong`, true},
		{"wildcard host", "vpn.example.org", "0.0.0.0", true},
		{"invalid DNS", "9.9.9.9", "not-an-address", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			candidate := ep
			if tt.ext {
				candidate.Ext = json.RawMessage(strings.Replace(string(ep.Ext), tt.from, tt.to, 1))
			} else {
				candidate.Options = json.RawMessage(strings.Replace(string(ep.Options), tt.from, tt.to, 1))
			}
			if profile, err := buildOpenVPNProfile(candidate, "first", "vpn.example.org"); err == nil || profile.Text != "" {
				t.Fatal("invalid profile was exported")
			}
		})
	}
}

func TestOpenVPNProfileCannotIntroducePasswordlessServer(t *testing.T) {
	withUser := fixtureOpenVPNEndpoint()
	noUsers := withUser
	noUsers.Options = []byte(`{"mode":"tls","tls":{"verify_client_certificate":"none"}}`)
	if err := allowOpenVPNPasswordUsersChange(noUsers, withUser); err == nil {
		t.Fatal("final password user was removed without requiring another authentication method")
	}
	if err := allowOpenVPNPasswordUsersChange(noUsers, model.Endpoint{}); err == nil {
		t.Fatal("new TLS endpoint needs an authentication method")
	}
	if err := allowOpenVPNPasswordUsersChange(noUsers, noUsers); err != nil {
		t.Fatalf("existing passwordless endpoint edit: %v", err)
	}
	clientCert := noUsers
	clientCert.Options = []byte(`{"mode":"tls","tls":{"verify_client_certificate":"require"}}`)
	if err := allowOpenVPNPasswordUsersChange(clientCert, withUser); err != nil {
		t.Fatalf("certificate-required server: %v", err)
	}
}
