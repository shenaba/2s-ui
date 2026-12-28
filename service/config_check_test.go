package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestConfigPreflightRefusesNewFaults(t *testing.T) {
	for _, running := range []bool{false, true} {
		t.Run(fmt.Sprintf("running=%v", running), func(t *testing.T) {
			var s *ConfigService
			if running {
				s = runningPanel(t)
			} else {
				s = stampEnv(t)
			}
			before := corePtr.GetInstance()
			stored, err := s.SettingService.GetConfig()
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct{ name, config, want string }{
				{"missing rule set", `{"route":{"rules":[{"rule_set":["gone"],"action":"reject"}]}}`, "rule-set not found"},
				{"logical rule", `{"route":{"rules":[{"type":"logical","mode":"or","rules":[{"rule_set":"gone"}],"action":"reject"}]}}`, "rule-set not found"},
				{"missing default outbound", `{"route":{"final":"gone"}}`, "default outbound not found"},
				{"missing default DNS", `{"dns":{"servers":[{"type":"local","tag":"a"}],"final":"gone"}}`, "default DNS server not found"},
				{"optimistic cache", `{"dns":{"optimistic":{"enabled":true},"disable_cache":true}}`, "disable_cache"},
				{"optimistic expiry", `{"dns":{"optimistic":true,"disable_expire":true}}`, "disable_expire"},
				{"detour", `{"dns":{"servers":[{"type":"https","tag":"a","server":"192.0.2.1","detour":"gone"}]}}`, "gone"},
				{"DNS source", `{"dns":{"servers":[{"type":"resolved","tag":"a","service":"gone"}]}}`, "gone"},
				{"missing HTTP client", `{"route":{"rule_set":[{"type":"remote","tag":"set","format":"binary","url":"https://example.invalid/test.srs","http_client":"gone"}]}}`, "gone"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					err := save(t, s, "config", "set", tc.config)
					if tc.name == "DNS source" && runtime.GOOS != "linux" {
						// The resolved transport itself is a stub on these builds.
						tc.want = "only supported on Linux"
					}
					if err == nil || !strings.Contains(err.Error(), tc.want) {
						t.Fatalf("save = %v, want %q", err, tc.want)
					}
					if got, err := s.SettingService.GetConfig(); err != nil || got != stored {
						t.Fatalf("stored config changed: %s, %v", got, err)
					}
					if corePtr.GetInstance() != before {
						t.Fatal("replaced live box")
					}
				})
			}
			if rows := s.GetChanges("test", "config", "100"); len(rows) > 0 {
				t.Fatal("refused saves entered history")
			}
		})
	}
}

func TestConfigVerificationRechecksRows(t *testing.T) {
	stampEnv(t)
	db := database.GetDB()
	data := json.RawMessage(`{"log":{"level":"warn"}}`)
	check, err := prepareConfig(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Create(&model.Outbound{Type: "direct", Tag: "new", Options: json.RawMessage(`{}`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := check.confirm(db, data); !errors.Is(err, ErrConfigChanged) {
		t.Fatalf("changed rows: %v", err)
	}
}

func TestPreflightDoesNotListenOrDownload(t *testing.T) {
	stampEnv(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()
	// Even this occupied port must pass a build-only check.
	port := server.Listener.Addr().(*net.TCPAddr).Port
	config := fmt.Sprintf(`{"inbounds":[{"type":"mixed","tag":"listener","listen":"127.0.0.1","listen_port":%d}],
		"route":{"rule_set":[{"type":"remote","tag":"remote","format":"binary","url":"%s/test.srs"}]}}`, port, server.URL)
	if err := corePtr.CheckConfig([]byte(config)); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 0 {
		t.Fatal("preflight fetched a remote rule set")
	}
}

func TestEditingADNSDetourRestartsAfterCommit(t *testing.T) {
	s := runningPanel(t)
	if err := save(t, s, "outbounds", "new", `{"type":"direct","tag":"via","connect_timeout":"3s"}`); err != nil {
		t.Fatal(err)
	}
	before := corePtr.GetInstance()
	if err := save(t, s, "config", "set", `{"dns":{"servers":[{"type":"udp","tag":"resolver","server":"192.0.2.1","detour":"via"}]}}`); err != nil {
		t.Fatal(err)
	}
	waitForRestart(t, before)
	before = corePtr.GetInstance()
	id := rowId(t, model.Outbound{}, "via")
	edit := fmt.Sprintf(`{"id":%d,"type":"direct","tag":"via","connect_timeout":"5s"}`, id)
	if err := save(t, s, "outbounds", "edit", edit); err != nil {
		t.Fatal(err)
	}
	waitForRestart(t, before)
}

func TestConfigCanRepairRuleTargetsInSteps(t *testing.T) {
	s := stampEnv(t)
	if err := s.SettingService.SetConfig(`{"route":{"rules":[{"domain":"a","outbound":"missing"},{"domain":"b","outbound":"gone[1]"}]}}`); err != nil {
		t.Fatal(err)
	}
	if err := save(t, s, "config", "set", `{"route":{"rules":[{"domain":"b","outbound":"gone[1]"}]}}`); err != nil {
		t.Fatal(err)
	}
	if err := save(t, s, "config", "set", `{"route":{"rules":[{"domain":"b","outbound":"gone[2]"}]}}`); err == nil || !strings.Contains(err.Error(), "gone[2]") {
		t.Fatalf("numeric tag mistaken for a rule index: %v", err)
	}
}

func TestConfigCanRepairStoredFaultsInSteps(t *testing.T) {
	s := stampEnv(t)
	if err := s.SettingService.SetConfig(`{"route":{"rules":[{"rule_set":"a","action":"reject"},{"rule_set":"b","action":"reject"}]}}`); err != nil {
		t.Fatal(err)
	}
	if err := save(t, s, "config", "set", `{"route":{"rules":[{"rule_set":"b","action":"reject"}]}}`); err != nil {
		t.Fatalf("repair: %v", err)
	}
	if err := save(t, s, "config", "set", `{"route":{"rules":[{"rule_set":"b","action":"reject"},{"rule_set":"c","action":"reject"}]}}`); err == nil || !strings.Contains(err.Error(), "not found: c") {
		t.Fatalf("new problem obscured by old one: %v", err)
	}
}

func TestStoredTagReferences(t *testing.T) {
	for _, tc := range []struct {
		name, object, config, changedType string
		row                               any
	}{
		{"DNS detour", "outbounds", `{"dns":{"servers":[{"type":"udp","tag":"a","server":"192.0.2.1","detour":"used"}]}}`, "direct", &model.Outbound{Tag: "used", Type: "direct", Options: json.RawMessage(`{"connect_timeout":"3s"}`)}},
		{"default route", "outbounds", `{"route":{"final":"used"}}`, "direct", &model.Outbound{Tag: "used", Type: "direct", Options: json.RawMessage(`{}`)}},
		{"endpoint source", "endpoints", `{"dns":{"servers":[{"type":"tailscale","tag":"a","endpoint":"used"}]}}`, "tailscale", &model.Endpoint{Type: "tailscale", Tag: "used", Options: json.RawMessage(`{}`)}},
		{"certificate source", "endpoints", `{"certificate_providers":[{"type":"tailscale","tag":"cert","endpoint":"used"}]}`, "tailscale", &model.Endpoint{Type: "tailscale", Tag: "used", Options: json.RawMessage(`{}`)}},
		{"service source", "services", `{"dns":{"servers":[{"type":"resolved","tag":"a","service":"used"}]}}`, "resolved", &model.Service{Type: "resolved", Tag: "used", Options: json.RawMessage(`{}`)}},
		{"client detour", "outbounds", `{"http_clients":[{"tag":"http","detour":"used"}]}`, "direct", &model.Outbound{Type: "direct", Tag: "used", Options: json.RawMessage(`{}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := stampEnv(t)
			if err := s.SettingService.SetConfig(tc.config); err != nil {
				t.Fatal(err)
			}
			if err := database.GetDB().Create(tc.row).Error; err != nil {
				t.Fatal(err)
			}
			id := rowId(t, tc.row, "used")
			edit := fmt.Sprintf(`{"id":%d,"type":%q,"tag":"renamed"}`, id, tc.changedType)
			if err := save(t, s, tc.object, "new", edit); err != nil {
				t.Fatalf("import with an old ID: %v", err)
			}
			if got := rowId(t, tc.row, "used"); got != id {
				t.Fatalf("import overwrote referenced object %d", id)
			}
			edit = strings.Replace(edit, "renamed", "moved", 1)
			for action, raw := range map[string]string{"del": `"used"`, "edit": edit} {
				if err := save(t, s, tc.object, action, raw); err == nil || !strings.Contains(err.Error(), "used") {
					t.Fatalf("%s = %v", action, err)
				}
			}
			if tc.name == "DNS detour" {
				if err := save(t, s, tc.object, "edit", fmt.Sprintf(`{"id":%d,"tag":"used","type":"direct"}`, id)); err == nil || !strings.Contains(err.Error(), "empty direct") {
					t.Fatalf("empty direct detour: %v", err)
				}
			}
			if got := rowId(t, tc.row, "used"); got != id {
				t.Fatalf("changed id %v", got)
			}
		})
	}
}

func TestTLSReferencesSurviveWhenNoListenerUsesThem(t *testing.T) {
	s := stampEnv(t)
	if err := s.SettingService.SetConfig(`{"dns":{"servers":[{"type":"local","tag":"a"},{"type":"local","tag":"b"}]}}`); err != nil {
		t.Fatal(err)
	}
	row := model.Tls{Name: "unused", Server: json.RawMessage(`{"reality":{"handshake":{"domain_resolver":{"server":"b"}}}}`)}
	if err := database.GetDB().Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := save(t, s, "config", "set", `{"dns":{"servers":[{"type":"local","tag":"a"}]}}`); err == nil || !strings.Contains(err.Error(), "TLS [unused]") {
		t.Fatalf("removed resolver: %v", err)
	}
}
