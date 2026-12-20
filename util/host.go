package util

import (
	"net"
	"net/netip"
	"strings"
)

// BareHost strips the port and any IPv6 brackets, so the result is the host on
// its own — the shape a config file wants (sing-box's "server", Clash's
// "server", the vmess "add"). Whoever builds a URL out of it brackets it back
// with HostForURI; doing that here instead would mean every config-shaped
// consumer had to undo it, which is how "[2001:db8::1]" ended up in generated
// configs in the first place (#1220).
//
// Anything reaching link generation must pass through here — a configured
// domain included, since the settings form accepts whatever was pasted in.
func BareHost(host string) string {
	host = strings.TrimSpace(host)
	// A pasted URL is rejected outright rather than trimmed into shape:
	// SplitHostPort on "https://example.com" splits at the scheme's colon and
	// hands back "https", which would then be baked into every generated link
	// as the server name. Returning empty lets the caller fall back to the
	// request Host, which is at least reachable.
	if strings.ContainsAny(host, "/\\") {
		return ""
	}
	if strings.Contains(host, ":") {
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		} else {
			// No port to split off, so this is a bare IPv6 literal — a Host
			// header always brackets one, but the settings field takes it
			// either way. Unwrapping here is what makes the result uniform;
			// discarding the value (what SplitHostPort's zero return used to
			// do) silently blanked the host instead.
			host = NormalizeHost(host)
		}
	}
	return host
}

// NormalizeHost strips URI brackets from an IPv6 literal ("[::1]" -> "::1").
// Bare hosts, IPv4 addresses and domains are returned unchanged. Config
// formats -- sing-box JSON, Clash YAML, the vmess "add" field -- want the bare
// form; only a URI authority needs the brackets (#1220).
func NormalizeHost(host string) string {
	if len(host) > 2 && strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		return host[1 : len(host)-1]
	}
	return host
}

// HostForURI returns the host formatted for a URI authority: an IPv6 literal
// is wrapped in brackets so "host:port" stays parseable, everything else is
// returned unchanged. Bracketing is idempotent -- the input is normalized
// first, so an already-bracketed literal does not gain a second pair.
//
// The colon test is a real address parse, not a substring check: an address
// row's server field takes free text, and something like "example.com:443"
// contains a colon without being an IPv6 literal. Bracketing that would turn
// one malformed authority into a different malformed authority; leaving it
// alone at least keeps the operator's own spelling visible in the link.
func HostForURI(host string) string {
	h := NormalizeHost(host)
	if addr, err := netip.ParseAddr(h); err == nil && addr.Is6() {
		return "[" + h + "]"
	}
	return h
}
