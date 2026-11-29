package sub

import (
	"encoding/json"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

// A naive out_json stored before naiveOut filtered its TLS still carries alpn,
// and a per-address TLS override is a free-form map that can add utls back.
// sing-box refuses the whole config over either (upstream #1360), so the JSON
// subscription filters every naive outbound it serves, whatever wrote it.
func TestJsonNaiveDropsUnsupportedTls(t *testing.T) {
	setupSubDB(t)
	naive := &model.Inbound{
		Type: "naive", Tag: "naive-in",
		Addrs: json.RawMessage(`[{"server":"cdn.example.com","server_port":443,"remark":"-cdn","tls":{"utls":{"enabled":true,"fingerprint":"chrome"},"server_name":"cdn.example.com"}}]`),
		OutJson: json.RawMessage(`{"type":"naive","tag":"naive-in","server":"panel.example.com","server_port":443,` +
			`"tls":{"enabled":true,"server_name":"panel.example.com","alpn":["h2"],"min_version":"1.2"}}`),
		Options: json.RawMessage(`{"listen_port":443}`),
	}
	if err := database.GetDB().Create(naive).Error; err != nil {
		t.Fatal(err)
	}
	seedClientOn(t, "subnaive", "", `[]`, naive.Id)

	raw, _, err := (&JsonService{}).GetJson("subnaive", "json")
	if err != nil {
		t.Fatalf("GetJson: %v", err)
	}
	found := false
	for _, out := range outboundsOf(t, *raw) {
		if out["type"] != "naive" {
			continue
		}
		found = true
		tls, _ := out["tls"].(map[string]interface{})
		for _, refused := range []string{"alpn", "min_version", "utls"} {
			if _, ok := tls[refused]; ok {
				t.Errorf("%v: tls.%s reached the subscription: %v", out["tag"], refused, tls)
			}
		}
		if tls["server_name"] != "cdn.example.com" {
			t.Errorf("%v: the address's own server_name was lost: %v", out["tag"], tls)
		}
	}
	if !found {
		t.Fatalf("no naive outbound in the subscription:\n%s", *raw)
	}
}
