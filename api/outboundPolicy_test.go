package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

// Route a real panel request back through the node API. Sharing the database
// makes this a no-op at the receiver, including when the password is present.
func TestOutboundPolicyAPI(t *testing.T) {
	seedUser(t, "operator", "test-pass")
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(sessions.Sessions("panel", cookie.NewStore([]byte("test-key"))))
	tokens := []TokenInMemory{{Token: "node-token", Username: "operator"}}
	nodeAPI := &APIv2Handler{tokens: &tokens}
	nodeAPI.initRouter(router.Group("/panel/apiv2"))
	NewAPIHandler(router.Group("/api"), nodeAPI)
	server := httptest.NewTLSServer(router)
	defer server.Close()
	node := model.Node{
		Name: "target", Enable: true, BaseUrl: server.URL, WebPath: "panel", Token: "node-token",
		CertPin: fmt.Sprintf("%x", sha256.Sum256(server.Certificate().Raw)),
	}
	const policy = `{"tag":"test-socks","type":"socks","server":"test.example","server_port":1080,"password":"test-secret"}`
	var out model.Outbound
	if err := json.Unmarshal([]byte(policy), &out); err != nil {
		t.Fatal(err)
	}
	for _, record := range []any{&node, &out} {
		if err := database.GetDB().Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	var session *http.Cookie
	post := func(path, token, body string) (int, Msg) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.Header.Set("Token", token)
		if session != nil {
			req.AddCookie(session)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		var msg Msg
		if json.Unmarshal(w.Body.Bytes(), &msg) != nil || strings.Contains(w.Body.String(), "test-secret") {
			t.Fatal("malformed reply or leaked credential")
		}
		if path == "/api/login" && msg.Success {
			session = w.Result().Cookies()[0]
		}
		return w.Code, msg
	}
	const push = "/api/applyOutboundToNode"
	const receive = "/panel/apiv2/applyOutboundPolicy"
	form := fmt.Sprintf("nodeId=%d&outboundId=%d&includeRules=false", node.Id, out.Id)
	if code, _ := post(push, "node-token", form); code != http.StatusUnauthorized {
		t.Errorf("token alone reached the panel: HTTP %d", code)
	}
	if _, msg := post("/api/login", "", "user=operator&pass=test-pass"); !msg.Success {
		t.Fatal("login failed")
	}
	_, msg := post(push, "", form)
	result, _ := msg.Obj.(map[string]any)
	if !msg.Success || len(result) != 1 || result["changed"] != false {
		t.Fatalf("round trip failed: %+v", msg)
	}
	if _, msg := post(push, "", strings.Replace(form, "false", "invalid", 1)); msg.Success {
		t.Error("accepted malformed includeRules")
	}
	if _, msg := post(receive, "", "data="+url.QueryEscape(policy)); msg.Success || !strings.Contains(msg.Msg, "invalid token") {
		t.Error("a session alone must not authorize the node API")
	}
	for _, invalid := range []string{policy + " {}", `{"url":"test-secret"}`} {
		if _, msg := post(receive, "node-token", "data="+url.QueryEscape(invalid)); msg.Success || msg.Msg != "invalid outbound policy" {
			t.Error("accepted trailing data or unknown fields")
		}
	}
}
