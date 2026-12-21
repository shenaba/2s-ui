package service

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestEndpointAuditMasksOnlyCredentials(t *testing.T) {
	cases := []struct {
		name, data string
		mustKeep   []string
	}{
		{
			name:     "OpenVPN client",
			data:     `{"tag":"imported-vpn","type":"openvpn-client","username":"operator","password":"secret:password","static_key":["secret:static"],"tls":{"client_key":["secret:client-key"],"client_certificate":["public-cert"],"control_wrap":{"type":"tls_crypt","key":"secret:control"}}}`,
			mustKeep: []string{"imported-vpn", "openvpn-client", "operator", "public-cert", "tls_crypt"},
		},
		{
			name:     "OpenVPN server",
			data:     `{"type":"openvpn-server","tag":"vpn-server","users":[{"username":"first-user","password":"secret:one"},{"username":"second-user","password":"secret:two"}],"tls":{"key":"secret:tls-key","certificate":["public-server"],"control_wrap":{"type":"tls_crypt_v2","key":["secret:wrap"]}}}`,
			mustKeep: []string{"vpn-server", "first-user", "second-user", "public-server", "tls_crypt_v2"},
		},
		{
			name:     "WireGuard",
			data:     `{"type":"wireguard","tag":"wg-office","private_key":"secret:wg","peers":[{"public_key":"peer-public","pre_shared_key":"secret:wg-psk","address":"example.test"}],"ext":{"keys":[{"name":"test-peer","private_key":"secret:generated","public_key":"generated-public"}]}}`,
			mustKeep: []string{"wg-office", "example.test", "peer-public", "test-peer", "generated-public"},
		},
		{
			name:     "OpenConnect",
			data:     `{"type":"openconnect","tag":"office-vpn","password":"secret:account","cookie":"secret:cookie","tls":{"client_key":"secret:openconnect-key","client_key_password":"secret:key-password","server_name":"vpn.example.test"}}`,
			mustKeep: []string{"office-vpn", "vpn.example.test"},
		},
		{
			name:     "Tailscale",
			data:     `{"type":"tailscale","auth_key":"secret:tailscale","hostname":"test-host"}`,
			mustKeep: []string{"tailscale", "test-host"},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			raw := json.RawMessage(tt.data)
			result := redactEndpointAudit(raw)
			if !json.Valid(result) || bytes.Contains(result, []byte("secret:")) {
				t.Fatalf("audit contains unmasked credentials or invalid JSON: %s", result)
			}
			for _, metadata := range tt.mustKeep {
				if !bytes.Contains(result, []byte(metadata)) {
					t.Errorf("ordinary metadata %q was lost: %s", metadata, result)
				}
			}
			if string(raw) != tt.data {
				t.Fatal("redaction changed the original payload")
			}
		})
	}
}

func TestEndpointChangeHistoryKeepsRuntimeCredentialsOutOfAudit(t *testing.T) {
	s := stampEnv(t)
	const tag = "wireguard-audit-fixture"
	raw := json.RawMessage(`{"type":"wireguard","tag":"wireguard-audit-fixture","private_key":"synthetic-private-key","peers":[{"public_key":"synthetic-public-key","pre_shared_key":"synthetic-shared-key"}]}`)
	if _, err := s.Save("endpoints", "new", raw, "", "test", "localhost", ""); err != nil {
		t.Fatal(err)
	}

	var endpoint model.Endpoint
	if err := database.GetDB().Where("tag = ?", tag).Take(&endpoint).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(endpoint.Options), "synthetic-private-key") ||
		!strings.Contains(string(endpoint.Options), "synthetic-shared-key") {
		t.Fatal("expected credentials were removed from runtime settings")
	}
	rows := s.GetChanges("test", "endpoints", "10")
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rows))
	}
	for _, credential := range []string{"synthetic-private-key", "synthetic-shared-key"} {
		if strings.Contains(string(rows[0].Obj), credential) {
			t.Fatalf("endpoint audit persisted a private credential: %s", rows[0].Obj)
		}
	}
	if !strings.Contains(string(rows[0].Obj), tag) || !strings.Contains(string(rows[0].Obj), "synthetic-public-key") {
		t.Fatalf("endpoint audit lost ordinary metadata: %s", rows[0].Obj)
	}
}
