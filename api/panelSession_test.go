package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"github.com/shenaba/2s-ui/service"
)

func TestPanelSessionLifecycle(t *testing.T) {
	seedUser(t, "admin", "correct-password")
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(sessions.Sessions("s-ui-lifecycle", cookie.NewStore([]byte("test-secret"))))
	api := &ApiService{}
	router.POST("/login", api.Login)
	router.POST("/logout", api.Logout)
	router.GET("/private", func(c *gin.Context) {
		if !IsLogin(c) {
			c.Status(http.StatusUnauthorized)
			return
		}
		c.Status(http.StatusNoContent)
	})

	request := func(method, path string, form url.Values, sessionCookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		if len(form) > 0 {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if sessionCookie != nil {
			r.AddCookie(sessionCookie)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	login := func(password string, previous *http.Cookie) *http.Cookie {
		t.Helper()
		response := request(http.MethodPost, "/login", url.Values{"user": {"admin"}, "pass": {password}}, previous)
		cookies := response.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatalf("login failed: %s", response.Body)
		}
		return cookies[0]
	}
	requireStatus := func(sessionCookie *http.Cookie, want int) {
		t.Helper()
		if got := request(http.MethodGet, "/private", nil, sessionCookie).Code; got != want {
			t.Fatalf("session access status = %d, want %d", got, want)
		}
	}

	first := login("correct-password", nil)
	second := login("correct-password", nil)
	requireStatus(first, http.StatusNoContent)
	requireStatus(second, http.StatusNoContent)
	request(http.MethodPost, "/logout", nil, first)
	requireStatus(first, http.StatusUnauthorized)
	requireStatus(second, http.StatusNoContent)

	rotated := login("correct-password", second)
	requireStatus(second, http.StatusUnauthorized)
	requireStatus(rotated, http.StatusNoContent)
	users := service.UserService{}
	if err := users.UpdateFirstUser("admin", "new-password"); err != nil {
		t.Fatal(err)
	}
	requireStatus(rotated, http.StatusUnauthorized)
	requireStatus(login("new-password", nil), http.StatusNoContent)
}

func TestPanelSessionRegistryBoundsAndCancellation(t *testing.T) {
	var registry panelSessionRegistry
	deadline := time.Now().Add(time.Hour)
	registry.add("first", "", "admin", "credentials", deadline)
	registry.add("other", "", "other-user", "credentials", deadline)
	first, ok := registry.lookup("first")
	if !ok {
		t.Fatal("first session was not registered")
	}
	for i := 0; i < maxPanelSessions; i++ {
		registry.add(fmt.Sprintf("session-%d", i), "", "admin", "credentials", deadline)
	}
	if _, ok := registry.lookup("first"); ok || first.ctx.Err() == nil {
		t.Fatal("oldest session was not revoked")
	}
	if _, ok := registry.lookup("other"); !ok {
		t.Fatal("other user's session was evicted")
	}
	registry.add("expired", "", "third-user", "credentials", time.Now().Add(-time.Second))
	if _, ok := registry.lookup("expired"); ok {
		t.Fatal("expired session was accepted")
	}
	registry.revokeUser("admin")
	if _, ok := registry.lookup("session-0"); ok {
		t.Fatal("account revocation left a session active")
	}
	t.Cleanup(func() { registry.revokeUser("other-user") })
}

func TestBrowserSessionLifetime(t *testing.T) {
	if got := panelSessionLifetime(0); got != browserSessionLifetime {
		t.Fatalf("browser-session lifetime = %s", got)
	}
	if got := panelSessionLifetime(25); got != 25*time.Minute {
		t.Fatalf("configured lifetime = %s", got)
	}
}
