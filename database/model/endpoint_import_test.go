package model

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestImportedEndpointInlineTLSRoundTrips(t *testing.T) {
	for _, typ := range []string{"openvpn-client", "openvpn-server", "openconnect"} {
		t.Run(typ, func(t *testing.T) {
			var ep Endpoint
			input := []byte(`{"type":"` + typ + `","tag":"profile","tls":{"certificate":["synthetic-inline-ca"]}}`)
			if err := json.Unmarshal(input, &ep); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(ep)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(encoded, []byte(`"certificate":["synthetic-inline-ca"]`)) {
				t.Fatalf("inline TLS missing after round trip: %s", encoded)
			}
		})
	}
}

func TestEndpointInlineTLSNotPersistedForUnrelatedType(t *testing.T) {
	var ep Endpoint
	if err := json.Unmarshal([]byte(`{"type":"wireguard","tag":"wg","tls":{"certificate":["fixture"]}}`), &ep); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(ep)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte(`"tls"`)) {
		t.Fatal("wireguard must not carry an inline TLS block")
	}
}
