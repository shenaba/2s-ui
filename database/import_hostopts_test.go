package database

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/op/go-logging"
	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
)

// Cover inline and nested options in addition to the normal panel columns.
func TestStripImportedHostOptionsEverywhere(t *testing.T) {
	logger.InitLogger(logging.ERROR)
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	if err := InitDB(config.GetDBPath()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = CloseDBForTest() })
	db := GetDB()
	options := func(row interface{}) json.RawMessage {
		switch r := row.(type) {
		case *model.Outbound:
			return r.Options
		case *model.Endpoint:
			return r.Options
		case *model.Inbound:
			return r.Options
		case *model.Service:
			return r.Options
		case *model.Setting:
			return json.RawMessage(r.Value)
		}
		t.Fatalf("no options in %T", row)
		return nil
	}
	db.Where("key = ?", "config").Delete(&model.Setting{})

	cases := []struct {
		name string
		row  interface{}
		want string // %d is the id of the row
	}{
		{"tor type among the options",
			&model.Outbound{Type: "socks", Tag: "hidden-tor", Options: json.RawMessage(`{"type":"tor","executable_path":"/imported/program"}`)},
			`{"type":"tor"}`},
		{"nested arrays and integer precision",
			&model.Endpoint{Type: "tailscale", Tag: "nested", Options: json.RawMessage(`{"items":[[{"Wrapper_Path":"old","keep":9007199254740993}]]}`)},
			`{"items":[[{"keep":9007199254740993}]]}`},
		{"taildrop",
			&model.Endpoint{Type: "tailscale", Tag: "ts", Options: json.RawMessage(`{"taildrop_directory":"/imported","hostname":"h"}`)},
			`{"hostname":"h"}`},
		{"tls of an inbound",
			&model.Inbound{Type: "trojan", Tag: "in", Options: json.RawMessage(`{"listen_port":443,"tls":{"enabled":true,"certificate_provider":{"type":"acme","data_directory":"/imported"}}}`)},
			`{"listen_port":443,"tls":{"enabled":true,"certificate_provider":{"type":"acme"}}}`},
		{"ssm-api",
			&model.Service{Type: "ssm-api", Tag: "ssm", Options: json.RawMessage(`{"listen_port":1,"Cache_Path":"/imported/cache","tls":{"acme":{"data_directory":"/imported"}}}`)},
			`{"listen_port":1,"tls":{"acme":{}}}`},
		{"derp keeps a path, for it does not start without one",
			&model.Service{Type: "derp", Tag: "derp", Options: json.RawMessage(`{"config_path":"/imported/x"}`)},
			`{"config_path":"derp-%d.json"}`},
		{"dashboard path",
			&model.Service{Type: "api", Tag: "api-short", Options: json.RawMessage(`{"dashboard":"/etc"}`)},
			`{"dashboard":true}`},
		{"dashboard object",
			&model.Service{Type: "api", Tag: "api-long", Options: json.RawMessage(`{"dashboard":{"enabled":true,"path":"/etc","download_url":"http://x/a.zip","update_interval":"1h"}}`)},
			`{"dashboard":{"enabled":true,"update_interval":"1h"}}`},
		{"dashboard left as it is",
			&model.Service{Type: "api", Tag: "api-plain", Options: json.RawMessage(`{"dashboard":false}`)},
			`{"dashboard":false}`},
		{"lists of the base config",
			&model.Setting{Key: "config", Value: `{"certificate_providers":[{"type":"acme","tag":"a"},{"type":"acme","tag":"b","data_directory":"/imported"}],"network_namespaces":[{"type":"unshare","tag":"n","pid_file":"/etc/x"}]}`},
			`{"certificate_providers":[{"type":"acme","tag":"a"},{"type":"acme","tag":"b"}],"network_namespaces":[{"type":"unshare","tag":"n"}]}`},
		// sing-box reads this one as a cache_file that has the path. It is also a
		// second config row.
		{"key written twice",
			&model.Setting{Key: "config", Value: `{"experimental":{"cache_file":{"enabled":true,"path":"/etc/x"},"cache_file":{}}}`},
			`{"experimental":{"cache_file":{}}}`},
	}
	for _, c := range cases {
		if err := db.Create(c.row).Error; err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	if removed, err := stripImportedHostOptions(db); err != nil || len(removed) != len(cases)-1 {
		t.Fatalf("preview: %v, %v", removed, err)
	}
	for _, c := range cases {
		want := c.want
		if service, ok := c.row.(*model.Service); ok {
			want = strings.ReplaceAll(want, "%d", strconv.FormatUint(uint64(service.Id), 10))
		}
		if err := db.First(c.row).Error; err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, options(c.row)); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		// Compared as text: a repeated key would be lost in decoding.
		var ordered interface{}
		decoder := json.NewDecoder(strings.NewReader(want))
		decoder.UseNumber()
		if err := decoder.Decode(&ordered); err != nil {
			t.Fatal(err)
		}
		sorted, _ := json.Marshal(ordered)
		if got := compact.String(); got != want && got != string(sorted) {
			t.Errorf("%s: got %s, want %s", c.name, got, want)
		}
	}

	// A second run finds nothing: only the derp path is there to be reset.
	removed, err := stripImportedHostOptions(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || !strings.Contains(removed[0], "config_path") {
		t.Errorf("a second run removed %v", removed)
	}
}

func TestImportFileMasquerade(t *testing.T) {
	logger.InitLogger(logging.ERROR)
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	if err := InitDB(config.GetDBPath()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = CloseDBForTest() })
	db := GetDB()
	for _, tc := range []struct {
		tag, options string
		remove       bool
	}{
		{"directory", `{"masquerade":{"type":"file","directory":"fixture"}}`, true},
		{"url", `{"masquerade":"file:///fixture"}`, true},
		{"scheme", `{"Masquerade":"FILE:/fixture"}`, true},
		{"inline", `{"type":"hysteria2","MASQUERADE":{"Type":"File","directory":"fixture"}}`, true},
		{"proxy", `{"masquerade":"https://example.org/"}`, false},
		{"proxy-object", `{"masquerade":{"type":"proxy","url":"https://example.org/"}}`, false},
		{"text", `{"masquerade":{"type":"string","content":"file:///fixture"}}`, false},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			row := model.Inbound{Type: "hysteria2", Tag: tc.tag, Options: json.RawMessage(tc.options)}
			if tc.tag == "inline" {
				row.Type = "direct"
			}
			if err := db.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			removed, err := stripImportedHostOptions(db)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.First(&row, row.Id).Error; err != nil {
				t.Fatal(err)
			}
			if tc.remove {
				if len(removed) != 1 || !strings.Contains(strings.ToLower(removed[0]), "inbound "+tc.tag+": masquerade") || bytes.Contains(bytes.ToLower(row.Options), []byte("masquerade")) {
					t.Fatalf("stored %s, preview %v", row.Options, removed)
				}
			} else if len(removed) != 0 || string(row.Options) != tc.options {
				t.Fatalf("changed safe option %s, preview %v", row.Options, removed)
			}
		})
	}
}

func TestAccessDiskNotEnabledByImport(t *testing.T) {
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	if err := InitDB(config.GetDBPath()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = CloseDBForTest() })
	db := GetDB()
	opt := model.Setting{Key: "accessHistoryDisk", Value: "true"}
	if err := db.Create(&opt).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := stripImportedHostOptions(db); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&opt, opt.Id).Error; err != nil || opt.Value != "false" {
		t.Fatalf("disk opt-in survived restore: %v %v", opt.Value, err)
	}
}
