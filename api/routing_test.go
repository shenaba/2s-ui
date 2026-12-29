package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/shenaba/2s-ui/core"
	"github.com/shenaba/2s-ui/service"
)

func TestRoutingV2SaveAndLoad(t *testing.T) {
	newSavedRowsDB(t)
	s := service.NewConfigService(core.NewCore())
	t.Cleanup(func() { _ = s.StopCore() })
	if err := s.SettingService.SetConfig(`{"log":{"disabled":true}}`); err != nil {
		t.Fatal(err)
	}
	if err := service.MigrateRouting(); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	h := APIv2Handler{tokens: &[]TokenInMemory{{Username: "test", Token: "test-token"}}}
	h.initRouter(router.Group("/custom/apiv2"))
	request := func(action string, form url.Values, success bool) map[string]json.RawMessage {
		t.Helper()
		method := http.MethodGet
		if form != nil {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, "/custom/apiv2/"+action, strings.NewReader(form.Encode()))
		r.Header.Set("Token", "test-token")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		var result struct {
			Success bool
			Obj     map[string]json.RawMessage
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Success != success || result.Obj == nil {
			t.Fatalf("%s: %s (%v)", action, w.Body, err)
		}
		return result.Obj
	}
	for _, tc := range []struct{ obj, data string }{
		{"dnsservers", `{"type":"local","tag":"resolver"}`},
		{"dnsrules", `{"rule":{"domain":"a.example","server":"resolver"}}`},
		{"rules", `{"rule":{"domain":"b.example","action":"reject"},"enable":false}`},
	} {
		request("save", url.Values{"object": {tc.obj}, "action": {"new"}, "data": {tc.data}}, true)
		var rows []struct {
			Id    uint
			Stamp string
		}
		data := request(tc.obj, nil, true)[tc.obj]
		if err := json.Unmarshal(data, &rows); err != nil || len(rows) != 1 || rows[0].Id == 0 || rows[0].Stamp == "" {
			t.Fatalf("%s: missing row identity: %s (%v)", tc.obj, data, err)
		}
	}
	full := request("load", nil, true)
	for _, obj := range []string{"rules", "dnsrules", "dnsservers"} {
		var rows []map[string]any
		if err := json.Unmarshal(full[obj], &rows); err != nil || len(rows) != 1 {
			t.Fatalf("load %s: %s (%v)", obj, full[obj], err)
		}
		if obj == "rules" {
			if rows[0]["enable"] != false {
				t.Fatal("disabled rule lost its state")
			}
			rows[0]["stamp"] = "stale"
			del, err := json.Marshal(rows[0])
			if err != nil {
				t.Fatal(err)
			}
			got := request("save", url.Values{"object": {obj}, "action": {"del"}, "data": {string(del)}}, false)
			if string(got["configChanged"]) != "true" {
				t.Fatal("missing stale page signal")
			}
		}
	}
}
