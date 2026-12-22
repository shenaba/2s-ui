package model

import (
	"encoding/json"
	"testing"
)

// Fixture from parseEndpoints: inline client authentication and tls-crypt
// are present, and the operator follows the prompt to pick a CA template.
func TestReviewOpenVPNTemplatePreservesImport(t *testing.T) {
	var ep Endpoint
	if err := json.Unmarshal([]byte(`{"type":"openvpn-client","tag":"vpn","tls_id":1,"server":"vpn.example.org","server_port":1194,"network":"udp","mode":"tls","tls":{"client_certificate":["synthetic-client-cert"],"client_key":["synthetic-client-key"],"control_wrap":{"type":"tls_crypt","key":["synthetic-wrap"]},"remote_certificate_tls":"server"}}`), &ep); err != nil {
		t.Fatal(err)
	}
	ep.Tls = &Tls{Id: 1, Client: json.RawMessage(`{"certificate":["synthetic-ca"]}`)}
	raw, err := ep.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var core struct {
		TLS map[string]json.RawMessage `json:"tls"`
	}
	if err := json.Unmarshal(raw, &core); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"certificate", "client_certificate", "client_key", "control_wrap", "remote_certificate_tls"} {
		if len(core.TLS[field]) == 0 {
			t.Errorf("missing %s in effective configuration: %s", field, raw)
		}
	}
}

func TestVPNTemplateModeIsScopedToNewImports(t *testing.T) {
	const raw = `{"type":"openvpn-client","tag":"vpn","tls_id":1,"tls":{"control_wrap":{"type":"tls_crypt","key":["synthetic"]},"client_key":["old-key"],"client_certificate":["old-cert"]}}`
	var ep Endpoint
	if err := json.Unmarshal([]byte(raw), &ep); err != nil {
		t.Fatal(err)
	}
	ep.Id = 13 // persisted and reloaded
	ep.Tls = &Tls{Id: 1, Client: json.RawMessage(`{"certificate":["ca"],"client_key_path":"key","client_certificate_path":"cert"}`)}
	read := func() map[string]any {
		data, err := ep.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			TLS map[string]any `json:"tls"`
		}
		if err = json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		return out.TLS
	}
	if v := read(); v["client_key"] != nil || v["client_certificate"] != nil || v["client_key_path"] != "key" || v["control_wrap"] == nil {
		t.Fatalf("unexpected merged TLS: %v", v)
	}
	ep.Ext = nil
	if v := read(); v["control_wrap"] != nil || v["client_key_path"] != "key" {
		t.Fatalf("existing endpoint changed: %v", v)
	}
}
