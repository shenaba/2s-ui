package middleware

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/shenaba/2s-ui/logger"

	"github.com/gin-gonic/gin"
)

// SameOrigin rejects state-changing requests that did not come from the panel's
// own pages.
//
// The session is a cookie, so without this any page the operator visits while
// logged in can post to the panel in their name -- add a client, change the
// password, import a database. SameSite on the cookie already covers current
// browsers; this is the half that does not depend on the browser being current,
// and it is what answers a request that arrives with an Origin from somewhere
// else.
//
// Only the hostname is compared -- never a hardcoded scheme, and never the
// port. The panel has to work on plain HTTP as well as HTTPS, and behind a
// TLS-terminating proxy the scheme the browser used and the one the panel sees
// differ anyway, so requiring https here would reject every legitimate request
// in two of the three deployments. The port is dropped for the same kind of
// reason: nginx's $host, which the vhost this panel generates forwards as
// Host, carries no port, while the browser's Origin carries the one it
// actually dialled -- so comparing them whole rejects every write on a proxied
// panel reachable on anything but 443. DomainValidator already strips the port
// before its own comparison, for the same deployment.
//
// Options carries what the panel knows about its own public identity. All of it
// is read once when the router is built, the way DomainValidator is: changing
// any of these already needs a panel restart, since that is what rebuilds the
// router.
type Options struct {
	// BehindProxy is the webNginx setting: something in front wrote the Host
	// header, so it is not by itself the browser's statement of where it went.
	BehindProxy bool
	// PanelDomain is webDomain, "" when unset.
	PanelDomain string
	// Port is webPort. Together with an address no browser out on the internet
	// could have dialled, it is what tells the panel's own upstream socket from
	// a name something in front forwarded; see hostIsOwnSocket.
	Port int
}

// Mounted on the cookie-authenticated group only. apiv2 authenticates with a
// Token header, which a cross-site page cannot set without a CORS preflight the
// panel never answers.
func SameOrigin(opt Options) gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet:
			if c.Param("getAction") != "checkOutbound" && c.Param("getAction") != "logout" {
				c.Next()
				return
			}
		case http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}

		if c.GetHeader("Sec-Fetch-Site") == "cross-site" {
			rejectCrossSite(c, "", nil)
			return
		}
		origin := c.GetHeader("Origin")
		if origin == "" {
			origin = c.GetHeader("Referer")
		}
		if origin == "" {
			// Neither header. A cross-site form post cannot set a custom one,
			// so the panel's own XHR marker tells the two apart -- and it is
			// already what checkLogin answers on.
			if c.GetHeader("X-Requested-With") == "XMLHttpRequest" {
				c.Next()
				return
			}
			rejectCrossSite(c, "", nil)
			return
		}

		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || (c.Request.TLS != nil && u.Scheme != "https") {
			rejectCrossSite(c, origin, nil)
			return
		}

		// Match first, and against every name the panel could answer to --
		// c.Request.Host included, whatever wrote it. A proxy that forwards the
		// browser's Host makes this the whole check, and one that rewrote it to
		// the panel's own address can only match an operator browsing that
		// address directly, which is same-origin anyway.
		candidates := candidateHosts(c, opt)
		from := hostname(u.Host)
		for _, candidate := range candidates {
			if strings.EqualFold(from, hostname(candidate)) {
				c.Next()
				return
			}
		}

		// A mismatch only means something if the names it was compared against
		// mean something.
		if inconclusive(opt, candidates) {
			warnProxyHidesHost(c.Request.Host)
			c.Next()
			return
		}
		rejectCrossSite(c, from, candidates)
	}
}

// candidateHosts returns every address a browser may legitimately have dialled
// to reach this panel, each as the raw host[:port] it arrived as -- the port is
// what inconclusive needs to recognise the panel's own socket.
//
// c.Request.Host is always one of them. Directly exposed it is the browser's own
// statement of where it went, and behind a proxy that forwards it, it still is;
// behind one that rewrote it, it names the panel's own socket, which only an
// operator browsing that address directly can match -- and that is same-origin.
//
// X-Forwarded-Host is read only with the reverse-proxy setting on, the same rule
// getRemoteIp applies to X-Forwarded-For. Which entry of a chain is taken does
// not matter, because it is not a CORS-safelisted header: a cross-site page
// cannot set one without a preflight this panel never answers, so a request
// carrying it did not come from the attack this guards against.
//
// The configured domain is accepted too -- though behind a proxy that rewrote
// Host it cannot be reached, because DomainValidator compares that same Host
// against the same domain and aborts first. What it does here is make the answer
// conclusive; see inconclusive.
func candidateHosts(c *gin.Context, opt Options) []string {
	hosts := []string{c.Request.Host}
	if opt.PanelDomain != "" {
		hosts = append(hosts, opt.PanelDomain)
	}
	if opt.BehindProxy {
		for _, forwarded := range strings.Split(c.GetHeader("X-Forwarded-Host"), ",") {
			if forwarded = strings.TrimSpace(forwarded); forwarded != "" {
				hosts = append(hosts, forwarded)
			}
		}
	}
	return hosts
}

// inconclusive reports whether a mismatch proves nothing, because every name the
// panel had to compare against is one it can see is its own socket rather than
// anything a browser dialled.
//
// nginx's default is `proxy_set_header Host $proxy_host` -- the address the
// vhost dials the panel on -- so on a proxied panel that was not told to forward
// the real one, Host names nothing a browser ever typed and refusing on it
// refuses every write on an install that works, the login POST with them: there
// is then nowhere left to go and fix it from.
//
// Proven, not assumed, and asked of the whole set rather than of Host alone. One
// candidate that is not our own socket -- a forwarded host, the configured
// domain, a Host the vhost passed through -- had to come from something that
// knew the public name, so a mismatch against it is real and the check stands.
// Keying this on "is X-Forwarded-Host absent" instead missed the vhost that sets
// it from $proxy_host by mistake, which then refused every write; keying it on
// Host alone stood down for every proxied panel with no configured domain,
// including the many whose vhost carries `proxy_set_header Host $host;` and were
// checked correctly all along.
//
// candidateHosts always yields at least c.Request.Host, so this is never
// vacuously true.
func inconclusive(opt Options, candidates []string) bool {
	if !opt.BehindProxy {
		return false
	}
	for _, candidate := range candidates {
		if !hostIsOwnSocket(candidate, opt.Port) {
			return false
		}
	}
	return true
}

// hostIsOwnSocket reports whether host is the upstream address a proxy dialled
// this panel on -- what $proxy_host expands to -- rather than anything a browser
// could have put there itself.
//
// Two things have to hold. The port has to be the panel's: a Host carrying some
// other port is not this socket, and one with no port at all is the shape
// nginx's `Host $host` produces for a browser on 443. And the address has to be
// one no browser out on the internet can dial -- loopback, localhost, a private
// or link-local address, or carrier-grade NAT space. The first three are what
// requestIsHTTPS folds when it decides whether a forwarded scheme is worth
// believing; the fourth is not, and is deliberately only here (see cgnat), so
// the two sets are not the same list and syncing them would be a change, not a
// tidy-up.
//
// The address test is the whole point, and it is not webListen. Matching
// webListen was wrong in both directions. A panel bound to 127.0.0.1 behind
// `proxy_pass http://localhost:2095` -- both sides correct -- sees
// "localhost:2095", which is not that string, so every write including the
// login was refused with no way back in through the UI. And a panel bound to a
// public address matched it, which is exactly when the match must not be made:
// a public address is one the browser dials itself, so Host really is its
// statement of where it went and a cross-site Origin against it has to be
// refused, not waved through.
//
// What this does cost is worth stating plainly, because it is the reason to
// widen the set no further. An unroutable address is one no browser out on the
// internet can dial -- but a browser on the panel's own machine, or on the other
// end of a tunnel to it, can. A page on another site posting to
// http://127.0.0.1:2095 makes the browser send exactly the Host a rewriting
// proxy would, with its own Origin beside it, and nothing here can tell the two
// apart. So on a panel that is both reachable at an unroutable address and
// configured as proxied with no domain, SameSite on the cookie is the only thing
// left guarding a cross-site write -- which is the guarantee this middleware
// exists not to depend on. Setting the panel domain, or forwarding a real Host,
// is what takes the guess away.
func hostIsOwnSocket(host string, port int) bool {
	h, p, err := net.SplitHostPort(host)
	if err != nil || p != strconv.Itoa(port) {
		return false
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	// Unmapped first, the same way clientIP folds a peer: a v4-in-v6 Host would
	// otherwise answer false to every test below.
	addr = addr.Unmap()
	return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		cgnat.Contains(addr)
}

// cgnat is RFC 6598 carrier-grade NAT space. Neither net.IP.IsPrivate nor
// netip.Addr.IsPrivate covers it -- both are RFC 1918 plus fc00::/7 -- yet it is
// no more dialable from the internet than 10/8, and it is the range Tailscale
// hands out. Leaving it out refused every write on a panel whose proxy reaches
// it over Tailscale and does not forward the browser's Host, which is the same
// lockout the address test was written to end.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// proxyHostWarned keeps the stand-down to one line in the log. It is reached on
// every write of every session on a panel whose proxy forwards no host, and the
// buffer GetLogs reads holds ten thousand lines in total.
var proxyHostWarned sync.Once

func warnProxyHidesHost(host string) {
	proxyHostWarned.Do(func() {
		// Only the two header fixes. Setting the panel domain looks like a
		// third way out and is the opposite: it mounts DomainValidator, which
		// compares this same rewritten Host and aborts *every* request, GETs
		// included, so the panel stops serving the login page at all.
		// "usable" carries its weight: this also fires for a vhost that does set
		// X-Forwarded-Host but from $proxy_host, so it only repeats the upstream
		// address. Saying the header is absent would send that operator looking
		// for a line their config already has.
		logger.Warning("the reverse proxy in front of this panel forwards neither",
			" the browser's Host nor a usable X-Forwarded-Host (this request arrived as \"", host,
			"\"), so the same-origin check cannot run. Add",
			" `proxy_set_header Host $host;` or `proxy_set_header X-Forwarded-Host $host;`",
			" to the vhost.")
	})
}

// rejectCrossSite answers in the panel's own {success, msg, obj} shape rather
// than with a bare status. The body is what reaches the operator: an empty 403
// surfaces in the UI as "Request failed with status code 403", which says
// nothing about which two names failed to match or what to do about it.
func rejectCrossSite(c *gin.Context, from string, candidates []string) {
	msg := "cross-site request refused"
	if from != "" {
		msg += ": this request says it came from \"" + from + "\""
		if len(candidates) > 0 {
			// The names as compared, so the operator sees the same two strings
			// the check did rather than a port that was never part of it.
			expected := make([]string, 0, len(candidates))
			for _, candidate := range candidates {
				expected = append(expected, hostname(candidate))
			}
			msg += ", but the panel is reachable as \"" + strings.Join(expected, "\", \"") + "\""
		}
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"success": false,
		"msg":     msg,
		"obj":     nil,
	})
}

// hostname drops the port from a host:port, leaving anything without one --
// and an IPv6 literal's brackets -- as it is.
func hostname(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return strings.Trim(host, "[]")
}
