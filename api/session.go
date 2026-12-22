package api

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/service"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

const (
	// The cookie is signed but carries only the opaque registry key.
	loginSessionID = "LOGIN_SESSION_ID"

	// Keep multi-device sign-in, while bounding the number of remembered
	// panel logins. The oldest session is evicted rather than locking out
	// an admin who no longer has access to its browser.
	maxPanelSessions = 16

	// A configured age of zero still produces a browser-session cookie.
	// The server keeps it for no more than this fallback lifetime because
	// browser closure cannot be observed and browser session restore
	// may retain cookies across restarts.
	browserSessionLifetime = 30 * 24 * time.Hour
)

type panelSession struct {
	username   string
	credential string
	ctx        context.Context
	cancel     context.CancelFunc
}

type panelSessionRegistry struct {
	mu       sync.Mutex
	sessions map[string]panelSession
	order    []string // oldest first
}

var panelSessions panelSessionRegistry

func panelSessionLifetime(maxAgeMinutes int) time.Duration {
	if maxAgeMinutes <= 0 {
		return browserSessionLifetime
	}
	// Avoid wrapping a malformed oversized setting into an expired session.
	if int64(maxAgeMinutes) > int64((1<<63-1)/time.Minute) {
		return browserSessionLifetime
	}
	return time.Duration(maxAgeMinutes) * time.Minute
}

func (r *panelSessionRegistry) add(id, replaceID, username, credential string, deadline time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.sessions == nil {
		r.sessions = make(map[string]panelSession)
	}
	kept := r.order[:0]
	count, oldest := 0, ""
	for _, activeID := range r.order {
		s := r.sessions[activeID]
		if s.ctx.Err() != nil || activeID == replaceID {
			s.cancel()
			delete(r.sessions, activeID)
			continue
		}
		kept = append(kept, activeID)
		if s.username == username {
			if count == 0 {
				oldest = activeID
			}
			count++
		}
	}
	r.order = kept
	if count >= maxPanelSessions {
		r.revokeLocked(oldest)
	}

	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	r.sessions[id] = panelSession{username: username, credential: credential, ctx: ctx, cancel: cancel}
	r.order = append(r.order, id)
}

func (r *panelSessionRegistry) lookup(id string) (panelSession, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, found := r.sessions[id]
	if !found {
		return panelSession{}, false
	}
	if s.ctx.Err() != nil {
		r.revokeLocked(id)
		return panelSession{}, false
	}
	return s, true
}

func (r *panelSessionRegistry) revokeLocked(id string) {
	if s, found := r.sessions[id]; found {
		s.cancel()
		delete(r.sessions, id)
		for i, key := range r.order {
			if key == id {
				copy(r.order[i:], r.order[i+1:])
				r.order[len(r.order)-1] = ""
				r.order = r.order[:len(r.order)-1]
				break
			}
		}
	}
}

func (r *panelSessionRegistry) revoke(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revokeLocked(id)
}

func (r *panelSessionRegistry) revokeUser(username string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := r.order[:0]
	for _, id := range r.order {
		s := r.sessions[id]
		if s.username == username {
			s.cancel()
			delete(r.sessions, id)
		} else {
			kept = append(kept, id)
		}
	}
	r.order = kept
}

// BaseSessionOptions are the cookie attributes that do not depend on the
// request, so the session store and every login share one definition.
//
// HttpOnly keeps the session out of reach of script. The panel renders
// operator-supplied strings in a number of places, and without it any one of
// them turning into an XSS hands the session over outright. Nothing in this
// frontend reads the cookie -- the router has never consulted it, unlike
// upstream's -- so this costs nothing here.
//
// SameSite has nothing to do with TLS and is safe in HTTP mode too. It is the
// half of the CSRF answer that does not depend on the panel checking anything:
// the browser refuses to attach the session to a cross-site POST, which is the
// shape of the attack.
//
// Lax rather than Strict. The two differ only on a top-level navigation the
// user performed themselves -- following a link to the panel from a chat
// message, a wiki, an email -- and Strict withholds the cookie there too, so
// the operator lands on the login form despite a live session and has to reload
// to get past it. That reads as "the panel logged me out" and buys nothing:
// Lax already withholds the cookie from every cross-site POST, and
// middleware.SameOrigin answers the rest.
func BaseSessionOptions(maxAgeMinutes int) sessions.Options {
	o := sessions.Options{
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
	if maxAgeMinutes > 0 && maxAgeMinutes <= int(^uint(0)>>1)/60 {
		o.MaxAge = maxAgeMinutes * 60
	}
	return o
}

// requestIsHTTPS reports whether the browser reached the panel over TLS.
//
// It has to be derived per request rather than hardcoded: a browser will not
// send a Secure cookie over plain HTTP, so a fixed true breaks login on every
// HTTP-only install, and a fixed false gives up the protection on HTTPS ones.
//
// Behind a reverse proxy the panel itself speaks plain HTTP, so the forwarded
// scheme is the only evidence. It is read only from a peer that could plausibly
// be that proxy -- otherwise anyone able to reach an HTTP-only panel directly
// could set the header and make the browser refuse to send the cookie back,
// locking the operator out of their own panel.
//
// A plausible proxy is any loopback, private or link-local peer, or one the
// panel believes for X-Forwarded-For (trustedProxyPeers: webTrustedProxies,
// and the generated nginx's peer), so a proxy on a public address counts once
// it is named.
//
// The private ranges are deliberately not narrowed to the named proxies, as
// getRemoteIp's are. A forged X-Forwarded-For buys a fresh login-limiter
// identity; a forged X-Forwarded-Proto only marks the forger's own cookie
// Secure. Narrowing them would instead drop the flag where a proxy arrives
// from an address nobody names -- under the shipped docker-compose, a host
// nginx reaches the container from the bridge gateway (172.x) -- and a cookie
// without Secure is sent in clear to the same host's published HTTP port.
func requestIsHTTPS(c *gin.Context) bool {
	if c.Request.TLS != nil {
		return true
	}
	if !strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		return false
	}
	peer, ok := remotePeer(c.Request.RemoteAddr)
	if !ok {
		return false
	}
	if privatePeer(peer) {
		return true
	}
	return addressInPrefixes(peer, trustedProxyPeers())
}

// remotePeer is the socket peer's address, v4-mapped addresses unmapped.
func remotePeer(remoteAddr string) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = strings.Trim(remoteAddr, "[]")
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return peer.Unmap(), true
}

// privatePeer reports a peer requestIsHTTPS believes without it being named.
func privatePeer(peer netip.Addr) bool {
	return peer.IsLoopback() || peer.IsPrivate() || peer.IsLinkLocalUnicast()
}

func sessionOptions(c *gin.Context, maxAgeMinutes int) sessions.Options {
	o := BaseSessionOptions(maxAgeMinutes)
	o.Secure = requestIsHTTPS(c)
	return o
}

func setLoginUser(c *gin.Context, user *model.User, maxAge int) error {
	credential := service.UserCredentialFingerprint(user)
	if current := service.CredentialFingerprint(user.Username); current != credential {
		return errors.New("account credentials changed during sign-in")
	}
	cookie := sessions.Default(c)
	previousID, _ := cookie.Get(loginSessionID).(string)
	id := rand.Text()
	cookie.Clear()
	cookie.Set(loginSessionID, id)
	cookie.Options(sessionOptions(c, maxAge))
	if err := cookie.Save(); err != nil {
		return err
	}
	// Use the credential snapshot actually checked at login, not a second
	// read which could pick up a password changed while login was in flight.
	panelSessions.add(id, previousID, user.Username, credential, time.Now().Add(panelSessionLifetime(maxAge)))
	return nil
}

func currentPanelSession(c *gin.Context) (panelSession, bool) {
	id, _ := sessions.Default(c).Get(loginSessionID).(string)
	if id == "" {
		return panelSession{}, false
	}
	s, found := panelSessions.lookup(id)
	if !found {
		return panelSession{}, false
	}
	// Keep querying the account row so CLI password changes, deleted users
	// and a replaced database cannot leave a stale session authorised.
	if want := service.CredentialFingerprint(s.username); want == "" || want != s.credential {
		panelSessions.revoke(id)
		return panelSession{}, false
	}
	if s.ctx.Err() != nil {
		return panelSession{}, false
	}
	return s, true
}

func GetLoginUser(c *gin.Context) string {
	s, _ := currentPanelSession(c)
	return s.username
}

func IsLogin(c *gin.Context) bool {
	return GetLoginUser(c) != ""
}

func ClearSession(c *gin.Context) {
	s := sessions.Default(c)
	if id, _ := s.Get(loginSessionID).(string); id != "" {
		panelSessions.revoke(id)
	}
	s.Clear()
	options := sessionOptions(c, 0)
	options.MaxAge = -1
	s.Options(options)
	_ = s.Save()
}
