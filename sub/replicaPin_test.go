package sub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
)

func TestReplicaLeafPinExportedOnlyToClash(t *testing.T) {
	leafPin := strings.Repeat("ab", 32)
	nodeID := uint(7)
	replica := &model.Inbound{
		Type: "anytls", Tag: "anytls-node", NodeId: &nodeID,
		Options: json.RawMessage(`{"listen_port":443}`),
		OutJson: json.RawMessage(`{"type":"anytls","tag":"anytls-node","server":"node.example","server_port":443,` +
			`"tls":{"enabled":true,"server_name":"www.bing.com","insecure":true,` +
			`"certificate_public_key_sha256":["cGtp"],"pinSHA256":"` + leafPin + `"}}`),
		Addrs: json.RawMessage(`[]`),
	}
	clientConfig := json.RawMessage(`{"anytls":{"password":"secret"}}`)

	singBox, _, _, err := (&JsonService{}).getOutbounds(clientConfig, []*model.Inbound{replica}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(*singBox) != 1 {
		t.Fatalf("got %d sing-box outbounds, want one", len(*singBox))
	}
	singTls, _ := (*singBox)[0]["tls"].(map[string]interface{})
	if _, ok := singTls[util.ClashCertificateFingerprintKey]; ok {
		t.Errorf("sing-box JSON received link-only %s: %v", util.ClashCertificateFingerprintKey, singTls)
	}
	if singTls["certificate_public_key_sha256"] == nil {
		t.Errorf("sing-box JSON lost its SPKI pin: %v", singTls)
	}

	clashOutbounds, _, _, err := (&JsonService{}).getOutboundsWith(clientConfig, []*model.Inbound{replica}, "", outboundOpts{clashCertificatePin: true})
	if err != nil {
		t.Fatal(err)
	}
	clashTls, _ := (*clashOutbounds)[0]["tls"].(map[string]interface{})
	if clashTls[util.ClashCertificateFingerprintKey] != leafPin {
		t.Errorf("Clash snapshot lost leaf pin: %v", clashTls)
	}
}
