package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestOpenVPNExportRequiresPanelLoginAndDisablesCaching(t *testing.T) {
	seedUser(t, "admin", "correct-password")
	ep := model.Endpoint{
		Type:    "openvpn-server",
		Tag:     "test-openvpn",
		Options: []byte(`{"mode":"tls","listen_port":1194,"users":[{"username":"alice","password":"test-profile-only"},{"username":"bob","password":"not-alice-profile"}],"tls":{"verify_client_certificate":"none"}}`),
		Ext:     []byte(`{"openvpn_server_fingerprint":"` + strings.Repeat("22", 32) + `"}`),
	}
	if err := database.GetDB().Create(&ep).Error; err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(sessions.Sessions("s-ui-openvpn", cookie.NewStore([]byte("test-secret"))))
	NewAPIHandler(router.Group("/api"), nil)
	request := func(path string, fields url.Values, session *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://vpn.example.org"+path, strings.NewReader(fields.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
		if session != nil {
			r.AddCookie(session)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	form := url.Values{"id": {strconv.FormatUint(uint64(ep.Id), 10)}, "username": {"alice"}}
	rejected := request("/api/exportOpenVPNProfile", form, nil)
	if rejected.Code != http.StatusUnauthorized || strings.Contains(rejected.Body.String(), "test-profile-only") {
		t.Fatal("unauthenticated request was not denied")
	}
	signedIn := request("/api/login", url.Values{"user": {"admin"}, "pass": {"correct-password"}}, nil)
	cookies := signedIn.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("panel login did not issue a session")
	}
	exported := request("/api/exportOpenVPNProfile", form, cookies[0])
	if exported.Code != http.StatusOK || exported.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(exported.Body.String(), "test-profile-only") ||
		strings.Contains(exported.Body.String(), "not-alice-profile") {
		t.Fatal("selected profile not returned safely")
	}
}
