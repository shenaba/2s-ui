package core

import (
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/shenaba/2s-ui/internal/accesshistory"
)

// The panel owns the ring. A core restart replaces every ConnTracker, but
// should neither erase recent history nor enable collection on a disabled node.
var accessHistory atomic.Pointer[accesshistory.History]

// SetAccessHistory installs the panel's history, or nil to stop recording.
func SetAccessHistory(history *accesshistory.History) {
	accessHistory.Store(history)
}

func recordRoute(info *ConnectionInfo) {
	history := accessHistory.Load()
	if history == nil {
		return
	}
	history.Add(accesshistory.Record{
		User: accessLabel(info.User), Node: "local", Domain: accessTarget(info),
		Inbound: accessLabel(info.Inbound), Outbound: accessLabel(info.Outbound),
		Network: info.Type, Source: "routed",
	})
}

func accessLabel(label string) string {
	if len(label) > 512 || strings.Contains(label, "://") || strings.ContainsAny(label, "\r\n\x00") {
		return ""
	}
	return strings.Clone(label)
}

// Sniffed Host headers and fallback FQDNs are both untrusted. Keep a host
// only, and apply the same IP masking when a literal arrived as a string.
func accessTarget(info *ConnectionInfo) string {
	host := info.Domain
	if host == "" {
		host = info.Destination.Fqdn
	}
	if host == "" {
		if !info.Destination.Addr.IsValid() {
			return ""
		}
		return maskedAccessIP(info.Destination.Addr)
	}
	if len(host) > 512 {
		return ""
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(host, ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		return maskedAccessIP(ip)
	}
	if len(host) > 253 {
		return ""
	}
	for _, ch := range host {
		if ch != '.' && ch != '-' && ch != '_' && !unicode.IsLetter(ch) && !unicode.IsNumber(ch) && !unicode.IsMark(ch) {
			return ""
		}
	}
	return strings.Clone(strings.ToLower(host))
}

func maskedAccessIP(ip netip.Addr) string {
	ip = ip.Unmap()
	bits := 48
	if ip.Is4() {
		bits = 24
	}
	return netip.PrefixFrom(ip, bits).Masked().String()
}
