package service

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestRuntimeInboundAuthenticationGuard(t *testing.T) {
	clientService := newResetDB(t)
	db := database.GetDB()
	s := &InboundService{}
	for _, typ := range []string{"mixed", "socks", "http", "snell", "shadowsocks"} {
		t.Run(typ, func(t *testing.T) {
			in := model.Inbound{Type: typ, Tag: typ, Enable: true, Options: json.RawMessage(`{}`)}
			if err := db.Create(&in).Error; err != nil {
				t.Fatal(err)
			}
			check := func(wantListener bool) {
				t.Helper()
				if err := db.First(&in, in.Id).Error; err != nil {
					t.Fatal(err)
				}
				out, err := s.runtimeInboundConfig(db, &in, "")
				if err != nil || (out != nil) != wantListener {
					t.Fatalf("listener available=%v, want %v; err=%v", out != nil, wantListener, err)
				}
			}
			// An intentionally clientless listener is not changed.
			check(true)
			client := &model.Client{
				Name: typ + "-user", Enable: true,
				Inbounds: json.RawMessage(fmt.Sprintf("[%d]", in.Id)),
				Config:   json.RawMessage(fmt.Sprintf(`{"%s":{"name":"fixture","username":"fixture","password":"fixture","user_key":"fixture"}}`, typ)),
			}
			if typ == "mixed" {
				// Older panel rows only carried the two protocol-specific accounts.
				client.Config = json.RawMessage(`{"socks":{"username":"fixture","password":"fixture"},"http":{"username":"fixture","password":"fixture"}}`)
			}
			// Shadowsocks chooses a different config key for 2022 methods.
			seedClient(t, client)
			if err := markClientInbounds(db, []uint{in.Id}); err != nil {
				t.Fatal(err)
			}
			check(true)

			// Keep the DB row enabled while omitting the runtime listener.
			if err := db.Model(client).UpdateColumn("enable", false).Error; err != nil {
				t.Fatal(err)
			}
			check(false)
			if err := db.Model(client).UpdateColumns(map[string]any{
				"enable": true, "expiry": time.Now().Unix() - 120,
			}).Error; err != nil {
				t.Fatal(err)
			}
			check(false)
			if _, err := clientService.Save(db, "del", json.RawMessage(fmt.Sprint(client.Id)), ""); err != nil {
				t.Fatal(err)
			}
			check(false)

			// Adding a new eligible client can resume the same inbound.
			replacement := &model.Client{
				Name: typ + "-replacement", Enable: true,
				Inbounds: client.Inbounds, Config: client.Config,
			}
			seedClient(t, replacement)
			check(true)
		})
	}
}

func TestInitialInboundAuthGuardPreservesIndependentModes(t *testing.T) {
	newResetDB(t)
	db := database.GetDB()
	s := &InboundService{}
	for _, tc := range []struct {
		typ, options string
		require      bool
		available    bool
	}{
		{"socks", `{}`, false, true},
		{"socks", `{}`, true, false},
		{"naive", `{}`, false, false},
		{"shadowsocks", `{"managed":true}`, true, true},
		{"shadowsocks", `{"method":"none"}`, true, true},
		{"shadowsocks", `{"destinations":[{"name":"relay"}]}`, true, true},
		{"vless", `{}`, true, true},
	} {
		t.Run(tc.typ+"/"+tc.options, func(t *testing.T) {
			in := model.Inbound{Type: tc.typ, Tag: "fixture", RequireClients: tc.require, Options: json.RawMessage(tc.options)}
			raw, err := s.runtimeInboundConfig(db, &in, "")
			if err != nil || (raw != nil) != tc.available {
				t.Fatalf("listener available=%v, want %v; err=%v", raw != nil, tc.available, err)
			}
		})
	}
}
