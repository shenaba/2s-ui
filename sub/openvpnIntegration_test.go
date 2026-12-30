package sub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/service/openvpn"
)

func TestOpenVPNSubscriptions(t *testing.T) {
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	setupSubDB(t)
	if _, _, err := openvpn.EnsureCA(); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	in := model.Inbound{Tag: "ovpn-test", Type: "openvpn", Options: pritunlTestOpts(1194, "udp", "Test"), Addrs: json.RawMessage(`[{"server":"localhost"},{"server":"203.0.113.5"}]`)}
	if err := db.Create(&in).Error; err != nil {
		t.Fatal(err)
	}
	client := model.Client{Name: "example-user", Enable: true, Inbounds: json.RawMessage(fmt.Sprintf("[%d]", in.Id)), Links: json.RawMessage("[]"), Config: json.RawMessage("{}")}
	if err := db.Create(&client).Error; err != nil {
		t.Fatal(err)
	}
	engine, base := antiProbingSubEngine(t)
	get := func(path string, want int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1"+base+path, nil))
		if rec.Code != want || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s status %d, expected %d and no-store", path, rec.Code, want)
		}
		return rec.Body.String()
	}
	var profiles map[string]string
	if err := json.Unmarshal([]byte(get("pritunl/example-user", 200)), &profiles); err != nil {
		t.Fatal(err)
	}
	profile := get("ovpn/example-user/test", 200)
	if len(profiles) != 1 || profiles["test.ovpn"] != profile || !strings.Contains(profile, "remote 203.0.113.5 1194 udp\n") {
		t.Fatal("unexpected profile or remote")
	}
	if body := get("singbox/example-user", 200); !json.Valid([]byte(body)) || !strings.Contains(body, "openvpn-client") {
		t.Fatal("invalid sing-box document")
	}
	if err := db.Model(&client).Update("inbounds", json.RawMessage("[]")).Error; err != nil {
		t.Fatal(err)
	}
	get("pritunl/example-user", 400)
	get("ovpn/example-user/test", 404)
	get("singbox/example-user", 400)
}

func TestNodeProfilesOnlyFetchGrantedNodes(t *testing.T) {
	setupSubDB(t)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/app/apiv2/settings":
			if r.Header.Get("Token") != "test-token" {
				t.Error("missing node token")
			}
			u, _ := url.Parse("http://" + r.Host)
			fmt.Fprintf(w, `{"success":true,"obj":{"subPath":"profiles","subPort":%q}}`, u.Port())
		case "/profiles/pritunl/user #1":
			if r.Header.Get("Token") != "" {
				t.Error("token sent to subscription")
			}
			fmt.Fprint(w, `{"alpha.ovpn":"allowed","extra.ovpn":"unexpected"}`)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	bound := map[uint]bool{}
	for _, name := range []string{"alpha", "extra"} {
		node := model.Node{Name: name, BaseUrl: srv.URL, Token: "test-token", Enable: true}
		if err := database.GetDB().Create(&node).Error; err != nil {
			t.Fatal(err)
		}
		in := model.Inbound{Type: "openvpn", NodeId: &node.Id, Tag: "ovpn-" + name, Options: pritunlTestOpts(1194, "udp", "same description")}
		if err := database.GetDB().Create(&in).Error; err != nil {
			t.Fatal(err)
		}
		bound[in.Id] = name == "alpha"
	}
	out := map[string]string{}
	if err := mergeNodeProfiles(t.Context(), out, "user #1", bound); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 || len(out) != 1 || out["alpha.ovpn"] != "allowed" {
		t.Fatalf("requests=%d, result=%v", requests.Load(), out)
	}
}
