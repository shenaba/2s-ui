package service

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
)

func TestInboundListTLSEnabled(t *testing.T) {
	nodeID := uint(3)
	for _, tc := range []struct {
		name    string
		inbound model.Inbound
		want    bool
	}{
		{"local tls template", model.Inbound{TlsId: 2}, true},
		{"local plain", model.Inbound{}, false},
		{"replica tls snapshot", model.Inbound{NodeId: &nodeID, OutJson: json.RawMessage(`{"tls":{"enabled":true,"server_name":"www.bing.com"}}`)}, true},
		{"replica tls disabled", model.Inbound{NodeId: &nodeID, OutJson: json.RawMessage(`{"tls":{"enabled":false}}`)}, false},
		{"replica without tls", model.Inbound{NodeId: &nodeID, OutJson: json.RawMessage(`{"server":"node.example"}`)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := inboundListTLSEnabled(tc.inbound); got != tc.want {
				t.Errorf("inboundListTLSEnabled = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGetAllReportsTlsEnabledForReplicas(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "tlslist.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	tlsRow := model.Tls{Name: "edge", Server: json.RawMessage(`{"enabled":true}`), Client: json.RawMessage(`{}`)}
	if err := database.GetDB().Create(&tlsRow).Error; err != nil {
		t.Fatal(err)
	}
	nodeID := uint(3)
	rows := []model.Inbound{
		{Type: "vless", Tag: "local-tls", TlsId: tlsRow.Id, Options: json.RawMessage(`{"listen_port":1}`)},
		{Type: "mixed", Tag: "local-plain", Options: json.RawMessage(`{"listen_port":2}`)},
		{Type: "anytls", Tag: "replica-tls", NodeId: &nodeID, Options: json.RawMessage(`{"listen_port":3}`),
			OutJson: json.RawMessage(`{"tls":{"enabled":true,"server_name":"www.bing.com"}}`)},
		{Type: "anytls", Tag: "replica-plain", NodeId: &nodeID, Options: json.RawMessage(`{"listen_port":4}`),
			OutJson: json.RawMessage(`{"tls":{"enabled":false}}`)},
	}
	for i := range rows {
		if err := database.GetDB().Create(&rows[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	list, err := (&InboundService{}).GetAll()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, ib := range *list {
		got[ib["tag"].(string)] = ib["tls_enabled"].(bool)
	}
	want := map[string]bool{"local-tls": true, "local-plain": false, "replica-tls": true, "replica-plain": false}
	for tag, wantEnabled := range want {
		if got[tag] != wantEnabled {
			t.Errorf("%s tls_enabled = %v, want %v", tag, got[tag], wantEnabled)
		}
	}
}

func TestFullInboundReadBackfillsTlsLinkPin(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "tlsread.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	lines, err := (&ServerService{}).GenKeypair("tls", "www.bing.com")
	if err != nil {
		t.Fatal(err)
	}
	server, err := json.Marshal(map[string]interface{}{"enabled": true, "server_name": "www.bing.com", "certificate": lines})
	if err != nil {
		t.Fatal(err)
	}
	tlsRow := model.Tls{Name: "edge", Server: server}
	setCertFingerprint(&tlsRow)
	if err := database.GetDB().Create(&tlsRow).Error; err != nil {
		t.Fatal(err)
	}
	var client map[string]interface{}
	if err := json.Unmarshal(tlsRow.Client, &client); err != nil {
		t.Fatal(err)
	}
	pins, _ := client["certificate_public_key_sha256"].([]interface{})
	if len(pins) != 1 {
		t.Fatalf("generated TLS row has no SPKI pin: %s", tlsRow.Client)
	}
	legacy, err := json.Marshal(map[string]interface{}{
		"type": "anytls", "tag": "legacy-anytls", "server": "node.example", "server_port": 443,
		"tls": map[string]interface{}{
			"enabled": true, "server_name": "www.bing.com", "insecure": true,
			"certificate_public_key_sha256": []interface{}{pins[0]},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	row := model.Inbound{
		Type: "anytls", Tag: "legacy-anytls", TlsId: tlsRow.Id,
		Options: json.RawMessage(`{"listen_port":443}`),
		Addrs:   json.RawMessage(`[]`), OutJson: legacy,
	}
	if err := database.GetDB().Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	got, err := (&InboundService{}).Get(strconv.FormatUint(uint64(row.Id), 10))
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(*got) != 1 {
		t.Fatalf("full read returned %v", got)
	}
	raw, _ := (*got)[0]["out_json"].(json.RawMessage)
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("out_json is not JSON: %v (%T)", err, (*got)[0]["out_json"])
	}
	tls, _ := out["tls"].(map[string]interface{})
	wantPin := util.CertSha256Hex(strings.Join(lines, "\n"))
	if tls[util.ClashCertificateFingerprintKey] != wantPin {
		t.Errorf("full read out_json pin = %v, want %s", tls[util.ClashCertificateFingerprintKey], wantPin)
	}
}
