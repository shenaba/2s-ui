package api

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"

	"github.com/gin-gonic/gin"
	logging "github.com/op/go-logging"
)

// The session is the whole authentication story here, so the cookie carrying it
// must be out of reach of script and must not ride along on a cross-site
// request. Nothing in this frontend reads the cookie, so HttpOnly costs nothing.
func TestBaseSessionOptions(t *testing.T) {
	o := BaseSessionOptions(60)
	if !o.HttpOnly {
		t.Error("the session cookie must be HttpOnly: an XSS anywhere in the panel would otherwise hand the session over")
	}
	// Lax, not Strict: the two differ only on a top-level navigation the user
	// performed themselves, and Strict withholds the cookie there too -- so
	// following a link to the panel from anywhere else lands on the login form
	// despite a live session. Lax still withholds it from every cross-site
	// POST, which is the shape of the attack.
	if o.SameSite != http.SameSiteLaxMode {
		t.Errorf("SameSite = %v, want Lax", o.SameSite)
	}
	if o.Path != "/" {
		t.Errorf("Path = %q, want /", o.Path)
	}
	if o.MaxAge != 60*60 {
		t.Errorf("MaxAge = %d, want %d", o.MaxAge, 60*60)
	}
	// Zero means a session cookie, not an immediately expired one.
	if got := BaseSessionOptions(0).MaxAge; got != 0 {
		t.Errorf("MaxAge for an unset lifetime = %d, want 0", got)
	}
}

func requestIsHTTPSFor(t *testing.T, remoteAddr string, overTLS bool, proto string) bool {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	c.Request.RemoteAddr = remoteAddr
	if overTLS {
		c.Request.TLS = &tls.ConnectionState{}
	}
	if proto != "" {
		c.Request.Header.Set("X-Forwarded-Proto", proto)
	}
	return requestIsHTTPS(c)
}

// The answers that never reach the peer check, and so never read a setting.
func TestRequestIsHTTPSWithoutAForwardedScheme(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		overTLS    bool
		proto      string
		want       bool
	}{
		{"direct TLS", "203.0.113.9:40000", true, "", true},
		{"direct plain HTTP", "203.0.113.9:40000", false, "", false},
		{"http forwarded scheme", "127.0.0.1:40000", false, "http", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := requestIsHTTPSFor(t, tt.remoteAddr, tt.overTLS, tt.proto); got != tt.want {
				t.Errorf("requestIsHTTPS = %v, want %v", got, tt.want)
			}
		})
	}
}

// A loopback, private or link-local peer is believed without being named; a
// public one only once the panel believes it for X-Forwarded-For.
func TestRequestIsHTTPSTrustsPrivatePeersAndNamedProxies(t *testing.T) {
	logger.InitLogger(logging.ERROR)
	if err := database.InitDB(filepath.Join(t.TempDir(), "proto.db")); err != nil {
		t.Fatalf("init db: %v", err)
	}
	t.Cleanup(func() {
		if err := database.CloseDBForTest(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})
	set := func(key, value string) {
		t.Helper()
		if err := database.GetDB().Create(&model.Setting{Key: key, Value: value}).Error; err != nil {
			t.Fatalf("set %s: %v", key, err)
		}
	}

	unnamed := []struct {
		name       string
		remoteAddr string
		want       bool
	}{
		{"loopback proxy", "127.0.0.1:40000", true},
		{"ipv6 loopback proxy", "[::1]:40000", true},
		{"v4-mapped loopback", "[::ffff:127.0.0.1]:40000", true},
		// Under the shipped docker-compose a host nginx reaches the container
		// from the bridge gateway. Dropping it took Secure off the cookie, which
		// the browser then sends in clear to the published HTTP port.
		{"docker bridge gateway", "172.17.0.1:40000", true},
		{"private proxy", "10.1.2.3:40000", true},
		{"link-local proxy", "[fe80::1]:40000", true},
		// A client on the internet setting this header on an HTTP-only panel
		// would otherwise make the browser refuse to send the cookie back.
		{"a public peer", "203.0.113.9:40000", false},
		{"unparsable peer", "not-an-address", false},
	}
	for _, tt := range unnamed {
		t.Run(tt.name, func(t *testing.T) {
			if got := requestIsHTTPSFor(t, tt.remoteAddr, false, "https"); got != tt.want {
				t.Errorf("requestIsHTTPS = %v, want %v", got, tt.want)
			}
		})
	}

	// A public proxy counts once it is named in webTrustedProxies...
	set("webTrustedProxies", "198.51.100.0/24")
	if !requestIsHTTPSFor(t, "198.51.100.7:40000", false, "https") {
		t.Error("a proxy named in webTrustedProxies was not believed")
	}
	if requestIsHTTPSFor(t, "203.0.113.9:40000", false, "https") {
		t.Error("an unnamed public peer was believed")
	}
	// ...or is the address the generated nginx dials the panel from.
	set("webNginx", "true")
	set("webListen", "203.0.113.9")
	if !requestIsHTTPSFor(t, "203.0.113.9:40000", false, "https") {
		t.Error("the generated nginx's peer was not believed with webNginx on")
	}
}
