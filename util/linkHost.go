package util

import (
	"encoding/json"
	"net/netip"
	"strings"
	"unicode"
)

// LinkHostUsable reports whether host may be baked into a snapshot that
// outlives the request that produced it (out_json, then every subscription
// built from it). A loopback or unspecified address may not: nothing but this
// machine can dial it, so the link would send a client to itself.
//
// Only the literal forms are known-bad; a hostname is trusted, since guessing
// wrong would break LAN deployments that legitimately advertise a private
// address.
func LinkHostUsable(host string) bool {
	host = NormalizeHost(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" || strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return !strings.ContainsAny(host, ":/\\[]?#@%") && strings.IndexFunc(host, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) == -1
	}
	addr = addr.Unmap()
	return !addr.IsLoopback() && !addr.IsUnspecified()
}

func firstLinkHost(raw json.RawMessage) string {
	var addrs []struct{ Server string }
	if json.Unmarshal(raw, &addrs) != nil {
		return ""
	}
	for _, addr := range addrs {
		if host := NormalizeHost(strings.TrimSpace(addr.Server)); LinkHostUsable(host) {
			return host
		}
	}
	return ""
}
