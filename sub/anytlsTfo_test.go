package sub

import (
	"encoding/json"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

// A stored anytls out_json may carry tcp_fast_open from before the form stopped
// offering it. sing-box refuses anytls outbounds with TCP Fast Open (upstream
// ef14c8ca0e, v1.12.10+), so the JSON subscription must drop it while keeping
// the other dial options that anytls does accept.
func TestJsonAnyTLSDropsTcpFastOpen(t *testing.T) {
	setupSubDB(t)
	anytls := &model.Inbound{
		Type: "anytls", Tag: "anytls-in",
		Addrs:   json.RawMessage(`[]`),
		Options: json.RawMessage(`{"listen_port":443,"password":"p"}`),
		OutJson: json.RawMessage(`{"type":"anytls","tag":"anytls-in","server":"panel.example.com","server_port":443,"password":"p","tcp_fast_open":true,"tcp_multi_path":true,"udp_fragment":true,"tls":{"enabled":true,"server_name":"panel.example.com"}}`),
	}
	if err := database.GetDB().Create(anytls).Error; err != nil {
		t.Fatal(err)
	}
	seedClientOn(t, "subanytls", "", `[]`, anytls.Id)

	raw, _, err := (&JsonService{}).GetJson("subanytls", "json")
	if err != nil {
		t.Fatalf("GetJson: %v", err)
	}
	found := false
	for _, out := range outboundsOf(t, *raw) {
		if out["type"] != "anytls" {
			continue
		}
		found = true
		if _, ok := out["tcp_fast_open"]; ok {
			t.Errorf("%v: tcp_fast_open reached the subscription: %v", out["tag"], out)
		}
		if out["tcp_multi_path"] != true || out["udp_fragment"] != true {
			t.Errorf("%v: other dial options were dropped: %v", out["tag"], out)
		}
	}
	if !found {
		t.Fatalf("no anytls outbound in the subscription:\n%s", *raw)
	}
}
