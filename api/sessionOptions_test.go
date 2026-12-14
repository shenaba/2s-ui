package api

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/netip"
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

func TestForwardedSchemeTrusted(t *testing.T) {
	named := []netip.Prefix{netip.MustParsePrefix("10.1.2.0/24")}
	tests := []struct {
		name       string
		remoteAddr string
		trusted    []netip.Prefix
		want       bool
	}{
		// A proxy on the same host is believed without being named.
		{"loopback proxy", "127.0.0.1:40000", nil, true},
		{"ipv6 loopback proxy", "[::1]:40000", nil, true},
		{"v4-mapped loopback", "[::ffff:127.0.0.1]:40000", nil, true},

		// A proxy elsewhere only once it is named, in webTrustedProxies or as
		// the generated nginx's peer.
		{"named private proxy", "10.1.2.3:40000", named, true},
		{"v4-mapped named proxy", "[::ffff:10.1.2.3]:40000", named, true},

		// Any private or link-local peer used to be believed: anyone on the
		// LAN, the VPC or a container network could then mark the cookie
		// Secure on an HTTP-only panel.
		{"unnamed private peer", "10.9.9.9:40000", named, false},
		{"private peer, nothing named", "192.168.1.5:40000", nil, false},
		{"link-local peer", "[fe80::1]:40000", nil, false},

		// A client on the internet setting this header on an HTTP-only panel
		// would otherwise make the browser refuse to send the cookie back,
		// locking the operator out of their own panel.
		{"a public peer", "203.0.113.9:40000", named, false},
		{"unparsable peer", "not-an-address", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := forwardedSchemeTrusted(tt.remoteAddr, tt.trusted); got != tt.want {
				t.Errorf("forwardedSchemeTrusted(%q) = %v, want %v", tt.remoteAddr, got, tt.want)
			}
		})
	}
}

// requestIsHTTPS reads the same trust as getRemoteIp: a proxy named in
// webTrustedProxies counts for the scheme, and the generated nginx's own peer
// counts while webNginx is set.
func TestRequestIsHTTPSReadsTheTrustedProxies(t *testing.T) {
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

	if requestIsHTTPSFor(t, "10.1.2.3:40000", false, "https") {
		t.Fatal("an unnamed private peer was believed")
	}
	set("webTrustedProxies", "10.1.2.0/24")
	if !requestIsHTTPSFor(t, "10.1.2.3:40000", false, "https") {
		t.Error("a peer named in webTrustedProxies was not believed")
	}
	if requestIsHTTPSFor(t, "10.0.0.5:40000", false, "https") {
		t.Fatal("the generated nginx's peer was believed with webNginx off")
	}
	set("webNginx", "true")
	set("webListen", "10.0.0.5")
	if !requestIsHTTPSFor(t, "10.0.0.5:40000", false, "https") {
		t.Error("the generated nginx's peer was not believed with webNginx on")
	}
}
