package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestLocalSaveWithExplicitAddress(t *testing.T) {
	s := maintenanceEnv(t)
	maintenanceMode.Store(true) // Exercise the save without starting a listener.
	data := []byte(`{"type":"mixed","tag":"explicit","listen_port":1080,"addrs":[{"server":"edge.example.org","server_port":443}]}`)
	if _, err := s.Save("inbounds", "new", data, "", "test", "127.0.0.1", ""); err != nil {
		t.Fatal(err)
	}
	var stored struct{ Server string }
	if err := json.Unmarshal(inboundRow(t, "explicit").OutJson, &stored); err != nil || stored.Server != "edge.example.org" {
		t.Fatalf("stored host = %q, err = %v", stored.Server, err)
	}
}

func TestLegacyLinkRegeneratedAfterCredentialRotation(t *testing.T) {
	s := maintenanceEnv(t)
	maintenanceMode.Store(true) // Exercise the save without starting a listener.
	db := database.GetDB()
	in := model.Inbound{Type: "vless", Tag: "legacy", Options: json.RawMessage(`{"listen_port":443}`),
		Addrs: json.RawMessage("[]"), OutJson: json.RawMessage(`{"server":"127.0.0.1"}`)}
	if err := db.Create(&in).Error; err != nil {
		t.Fatal(err)
	}
	c := model.Client{Name: "c1", Enable: true, Inbounds: json.RawMessage(fmt.Sprintf("[%d]", in.Id)),
		Config: json.RawMessage(`{"vless":{"name":"c1","uuid":"8b5e6d3c-3f3e-4c1a-9b1e-2b8a4f6f0a11"}}`),
		Links:  json.RawMessage(`[{"type":"local","remark":"legacy","uri":"vless://8b5e6d3c-3f3e-4c1a-9b1e-2b8a4f6f0a11@edge.example.org:443#legacy"}]`)}
	if err := db.Create(&c).Error; err != nil {
		t.Fatal(err)
	}
	const replacement = "11111111-1111-4111-8111-111111111111"
	edit := fmt.Sprintf(`{"id":%d,"config":{"vless":{"name":"c1","uuid":%q}}}`, c.Id, replacement)
	if _, err := s.Save("clients", "edit", []byte(edit), "", "test", "127.0.0.1", ""); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		var saved model.Client
		if err := db.First(&saved, c.Id).Error; err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(saved.Links), replacement+"@edge.example.org:"+want) || strings.Contains(string(saved.Links), "8b5e6d3c") {
			t.Fatalf("expected current credentials and port %s, got %s", want, saved.Links)
		}
	}
	check("443")
	in.Options = json.RawMessage(`{"listen_port":8443}`)
	in.Tag = "renamed"
	if err := s.ClientService.UpdateLinksByInboundChange(db, &[]model.Inbound{in}, "::1", "legacy"); err != nil {
		t.Fatal(err)
	}
	check("8443")
}
