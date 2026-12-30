package openvpn

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
