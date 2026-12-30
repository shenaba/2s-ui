package openvpn

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestRuntimeInputs(t *testing.T) {
	for _, raw := range []string{`{"listen_port":65536}`, `{"pool":"::/64"}`, `{"pool":"10.0.0.0/31"}`, `{"auth":"SHA256\nextra"}`, `{"dns":"invalid"}`} {
		if _, err := ParseOptions([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	if !validTag("ovpn-上海_67") || validTag("..") || validTag("a/b") || validName("../bad") {
		t.Fatal("invalid runtime name policy")
	}
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	if err := writeCcd("ovpn-test", []byte(`{"pool":"10.1.2.128/29"}`), "user", 252); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(runDir("ovpn-test"), "ccd", "user"))
	if err != nil || !strings.Contains(string(data), "10.1.2.132 255.255.255.248") {
		t.Fatalf("address outside expected pool: %s %v", data, err)
	}
}

func TestStatusAccountsForBothDirections(t *testing.T) {
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	tag := "ovpn-stats-test"
	if err := os.MkdirAll(runDir(tag), 0700); err != nil {
		t.Fatal(err)
	}
	data := "HEADER\tCLIENT_LIST\tCommon Name\tBytes Sent\tBytes Received\nCLIENT_LIST\talice\t120\t45\nEND\n"
	if err := os.WriteFile(filepath.Join(runDir(tag), "status.log"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { delete(lastSeen, tag) })
	rows := deltaFor(tag)
	if len(rows) != 4 {
		t.Fatalf("expected 4 rows, got %v", rows)
	}
	for _, r := range rows {
		if (r.Direction && r.Traffic != 45) || (!r.Direction && r.Traffic != 120) {
			t.Fatalf("wrong direction: %v", r)
		}
	}
	for _, content := range []string{"", data} {
		if err := os.WriteFile(filepath.Join(runDir(tag), "status.log"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if len(deltaFor(tag)) != 0 {
			t.Fatal("identical sample counted twice")
		}
	}
}

func TestMembershipRequiresExplicitBinding(t *testing.T) {
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	if err := database.InitDB(filepath.Join(t.TempDir(), "test.db")); err != nil {
		t.Fatal(err)
	}
	defer database.CloseDBForTest()
	first := model.Inbound{Type: "openvpn", Tag: "employee", Enable: true, Options: json.RawMessage(`{"description":"Tokyo","proto":"udp","listen_port":1194,"pool":"10.8.0.0/24"}`)}
	other := model.Inbound{Type: "openvpn", Tag: "other", Enable: true, Options: json.RawMessage(`{"description":"Tokyo","proto":"udp","listen_port":1195,"pool":"10.9.0.0/24"}`)}
	for _, in := range []*model.Inbound{&first, &other} {
		if err := database.GetDB().Create(in).Error; err != nil {
			t.Fatal(err)
		}
	}
	ids, _ := json.Marshal([]uint{first.Id})
	client := model.Client{Name: "example", Enable: true, Inbounds: ids}
	if err := checkMembership(first, client); err != nil {
		t.Fatal(err)
	}
	if err := checkMembership(other, client); err == nil {
		t.Fatal("a shared description granted access to an unassigned listener")
	}
}

func TestServerUsesScopedTunnelAndPanelDB(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "panel's data")
	t.Setenv("SUI_DB_FOLDER", dir)
	const tag = "ovpn-test"
	opts, err := ParseOptions(nil)
	if err != nil {
		t.Fatal(err)
	}
	conf, err := RenderServerConf(tag, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conf, "dev "+tunnelName(tag)+"\n") || strings.Contains(conf, "management ") {
		t.Fatal("unexpected OpenVPN listener configuration")
	}
	if err := writeHookScripts(tag); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join(runDir(tag), "connect.sh"))
	if err != nil || !strings.Contains(string(script), "export SUI_DB_FOLDER='") || !strings.Contains(string(script), `panel'\''s data`) {
		t.Fatalf("hook did not keep the panel DB path: %s, %v", script, err)
	}
}
