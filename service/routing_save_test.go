package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestRoutingMigrationPreservesConfigAndReset(t *testing.T) {
	s := maintenanceEnv(t)
	db := database.GetDB()
	full := `{"log":{"level":"warn"},"dns":{"final":"0","servers":[{"type":"local"}],"rules":[{"domain":"a","server":"0"}]},"route":{"final":"direct","rules":[{"action":"sniff"},{"domain":"b","outbound":"direct"}]}}`
	if err := s.SettingService.SetConfig(full); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := MigrateRouting(); err != nil {
			t.Fatal(err)
		}
	}
	base, err := readBaseConfig(db)
	if err != nil || checkBaseConfigLists([]byte(base)) != nil || !strings.Contains(base, "warn") {
		t.Fatalf("base: %s, %v", base, err)
	}
	rows, err := routeRuleTable.list(db)
	if err != nil || len(rows) != 2 || rows[0].Position != 0 || rows[1].Position != 1 || !rows[1].Enable {
		t.Fatalf("route: %+v %v", rows, err)
	}
	cfg := builtConfig(t)
	if string(cfg["dns"]["final"]) != `"0"` || string(cfg["route"]["final"]) != `"direct"` || !strings.Contains(string(cfg["dns"]["servers"]), `"tag": "0"`) {
		t.Fatalf("assembled: %+v", cfg)
	}
	if err := save(t, s, "config", "set", full); err == nil {
		t.Fatal("embedded lists allowed after migration")
	}
	if err := s.SettingService.ResetSettings(); err != nil {
		t.Fatal(err)
	}
	if err := MigrateRouting(); err != nil {
		t.Fatal(err)
	}
	defaults, _ := routeRuleTable.list(db)
	if len(defaults) != 5 {
		t.Fatalf("fresh profile reset got %+v", defaults)
	}
}

func TestRoutingMigrationRollback(t *testing.T) {
	s := maintenanceEnv(t)
	bad := `{"route":{"rules":[{"action":"sniff"}]},"dns":{"servers":[{"type":"local","tag":"same"},{"type":"local","tag":"same"}]}}`
	if err := s.SettingService.SetConfig(bad); err != nil {
		t.Fatal(err)
	}
	if err := MigrateRouting(); err == nil {
		t.Fatal("duplicate tags silently dropped")
	}
	if got, _ := s.SettingService.GetConfig(); got != bad {
		t.Fatal("failed migration changed the original")
	}
	if rows, _ := routeRuleTable.list(database.GetDB()); len(rows) > 0 {
		t.Fatal("partial route migration")
	}
}

func TestRoutingChecksTargetsEvenWhenAnotherRowIsBroken(t *testing.T) {
	s := maintenanceEnv(t)
	if err := MigrateRouting(); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	bad := model.Outbound{Type: "direct", Tag: "broken", Options: json.RawMessage(`{"bogus":true}`)}
	if err := db.Create(&bad).Error; err != nil {
		t.Fatal(err)
	}
	err := save(t, s, "rules", "new", `{"rule":{"domain":"one.example","outbound":"missing"}}`)
	if err == nil || !strings.Contains(err.Error(), "outbound not found: missing") {
		t.Fatalf("rule referring to a missing outbound: %v", err)
	}
}

func TestRoutingRowSaveAndStaleDelete(t *testing.T) {
	s := runningPanel(t)
	if err := MigrateRouting(); err != nil {
		t.Fatal(err)
	}
	box := corePtr.GetInstance()
	apply := func(obj, action, data string) {
		t.Helper()
		if err := save(t, s, obj, action, data); err != nil {
			t.Fatal(err)
		}
		if box != corePtr.GetInstance() {
			t.Fatal("restarted box on routing-only change")
		}
	}
	apply("rules", "new", `{"name":"block","rule":{"domain":"one.example","action":"reject"}}`)
	if len(box.Router().Rules()) != 1 {
		t.Fatal("live rule not applied")
	}
	rows, _ := routeRuleTable.list(database.GetDB())
	r := rows[0]
	apply("rules", "edit", fmt.Sprintf(`{"id":%d,"stamp":%q,"enable":false,"name":"hold","rule":%s}`, r.Id, r.Stamp, r.Rule))
	if len(box.Router().Rules()) != 0 {
		t.Fatal("disabled rule still active")
	}
	if err := save(t, s, "rules", "del", string(mustRoutingJSON(t, r))); !errors.Is(err, ErrConfigChanged) {
		t.Fatalf("stale deletion: %v", err)
	}
	if err := save(t, s, "rules", "import", fmt.Sprintf(`{"mode":"replace","from":[{"id":%d,"stamp":%q}],"rules":[]}`, r.Id, r.Stamp)); !errors.Is(err, ErrConfigChanged) {
		t.Fatalf("stale import: %v", err)
	}
	apply("dnsservers", "new", `{"type":"local","tag":"home"}`)
	servers, err := (&DnsServerService{}).GetAll()
	if err != nil {
		t.Fatal(err)
	}
	old := servers[0]
	apply("dnsservers", "edit", fmt.Sprintf(`{"id":%s,"stamp":%s,"type":"local","tag":"home","prefer_go":true}`, old["id"], old["stamp"]))
	if err = save(t, s, "dnsservers", "del", string(mustRoutingJSON(t, old))); !errors.Is(err, ErrConfigChanged) {
		t.Fatalf("deleted a stale DNS server: %v", err)
	}
	apply("dnsrules", "new", `{"name":"internal","rule":{"domain":"example.org","server":"home"}}`)
	if err = save(t, s, "dnsservers", "del", `"home"`); err == nil || !strings.Contains(err.Error(), "internal") {
		t.Fatalf("removed a referenced server: %v", err)
	}
	if err = save(t, s, "rules", "new", `{"rule":{"domain":"a","outbound":"missing"}}`); err == nil {
		t.Fatal("unknown target applied")
	}
	if rows, _ = routeRuleTable.list(database.GetDB()); len(rows) != 1 || rows[0].Enable {
		t.Fatal("failed writes changed rules")
	}
}

func TestRoutingImportAtomicAndNonblocking(t *testing.T) {
	s := runningPanel(t)
	if err := MigrateRouting(); err != nil {
		t.Fatal(err)
	}
	box := corePtr.GetInstance()
	db := database.GetDB()
	if err := save(t, s, "rules", "import", `{"mode":"merge","rules":[{"rule":{"rule_set":"fixture","action":"reject"}}],"rule_set":[{"type":"inline","tag":"fixture","rules":[{"domain":"one.example"}]}]}`); err != nil {
		t.Fatal(err)
	}
	original, _ := readBaseConfig(db)
	routes, _ := routeRuleTable.list(db)
	if len(routes) != 1 || !strings.Contains(original, "fixture") || len(box.Router().Rules()) != 1 {
		t.Fatal("incomplete import")
	}
	request, done := make(chan struct{}, 1), make(chan struct{})
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case request <- struct{}{}:
		default:
		}
		<-done
		http.Error(w, "no list", http.StatusNotFound)
	}))
	defer host.Close()
	payload := fmt.Sprintf(`{"mode":"replace","rules":[{"rule":{"rule_set":"lost","action":"reject"}}],"rule_set":[{"type":"remote","tag":"lost","format":"source","url":%q,"http_client":{"engine":"go"}}]}`, host.URL)
	result := make(chan error, 1)
	go func() { result <- save(t, s, "rules", "import", payload) }()
	select {
	case <-request:
	case err := <-result:
		close(done)
		t.Fatalf("import did not reach the download: %v", err)
	case <-time.After(5 * time.Second):
		close(done)
		t.Fatal("no download")
	}
	writer := make(chan error, 1)
	go func() { writer <- db.Create(&model.Setting{Key: "concurrent", Value: "test"}).Error }()
	select {
	case err := <-writer:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(time.Second):
		t.Error("SQLite writer blocked during download")
	}
	close(done)
	if err := <-result; err == nil {
		t.Fatal("failed download accepted")
	}
	after, _ := readBaseConfig(db)
	current, _ := routeRuleTable.list(db)
	if original != after || len(current) != 1 || current[0].Stamp != routes[0].Stamp || corePtr.GetInstance() != box || len(box.Router().Rules()) != 1 {
		t.Fatal("failed import changed live or stored routes")
	}
	var audit []model.Changes
	if err := db.Where("key = ?", "rules").Find(&audit).Error; err != nil || len(audit) != 1 || !json.Valid(audit[0].Obj) {
		t.Fatalf("audit: %v %v", audit, err)
	}
}
