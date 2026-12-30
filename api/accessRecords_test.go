package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestAccessRecordsAPI(t *testing.T) {
	seedUser(t, "operator", "test-pass")
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(sessions.Sessions("panel", cookie.NewStore([]byte("test-key"))))
	tokens := []TokenInMemory{{Token: "node-token", Username: "operator"}}
	nodeAPI := &APIv2Handler{tokens: &tokens}
	nodeAPI.initRouter(router.Group("/apiv2"))
	NewAPIHandler(router.Group("/api"), nodeAPI)

	const panel = "/api/accessRecords"
	const node = "/apiv2/accessRecords"
	get := func(path string, session *http.Cookie, token string) (int, Msg) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if session != nil {
			req.AddCookie(session)
		}
		req.Header.Set("Token", token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		var msg Msg
		if err := json.Unmarshal(w.Body.Bytes(), &msg); err != nil {
			t.Fatalf("%s: HTTP %d: %v", path, w.Code, err)
		}
		if msg.Success && w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: missing no-store", path)
		}
		return w.Code, msg
	}
	checkList := func(code int, msg Msg) {
		t.Helper()
		obj, ok := msg.Obj.(map[string]any)
		if code != http.StatusOK || !msg.Success || !ok || obj["page"] != float64(1) || obj["limit"] != float64(50) {
			t.Fatalf("unexpected listing: HTTP %d, %+v", code, msg)
		}
		for _, key := range []string{"items", "users", "nodes", "outbounds", "unavailable"} {
			if _, ok := obj[key].([]any); !ok {
				t.Errorf("%s must be an array, got %v", key, obj[key])
			}
		}
	}

	// A token does not authorize the cluster endpoint. Even a direct GET
	// without the AJAX header must get a JSON failure, never a login page.
	if code, msg := get(panel, nil, "node-token"); code != http.StatusUnauthorized || msg.Success || msg.Obj != nil {
		t.Fatalf("panel without session: HTTP %d, %+v", code, msg)
	}
	login := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader("user=operator&pass=test-pass"))
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, login)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("login did not set a session")
	}
	session := cookies[0]
	checkList(get(panel, session, ""))
	for _, query := range []string{"?page=bad", "?from=bad", "?hideHealthChecks=2", "?hideHealthChecks=1&probeHost=example.com/path"} {
		if _, msg := get(panel+query, session, ""); msg.Success || msg.Obj != nil {
			t.Errorf("accepted malformed filter %s", query)
		}
	}

	// Exercise a live token query as well as the default disabled state.
	if err := database.GetDB().Create(&model.Setting{Key: "accessHistory", Value: "true"}).Error; err != nil {
		t.Fatal(err)
	}
	// A node may itself have peers. Serving the token API must never
	// forward a request to any of them.
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("node API queried a peer")
	}))
	defer peer.Close()
	if err := database.GetDB().Create(&model.Node{Name: "peer", BaseUrl: peer.URL, Enable: true}).Error; err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"", "invalid"} {
		if _, msg := get(node, session, token); msg.Success || msg.Obj != nil || strings.TrimSpace(msg.Msg) != "invalid token" {
			t.Errorf("session alone reached node API: %+v", msg)
		}
	}
	checkList(get(node, nil, "node-token"))
	checkList(get(node+"?hideHealthChecks=1&probeHost=probe.example", nil, "node-token"))
}
