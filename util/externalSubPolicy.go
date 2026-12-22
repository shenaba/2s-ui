package util

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

var errExternalSubAddress = errors.New("external subscription requires a public HTTP(S) address")

// IsGlobalUnicast also returns true for some special-use networks.
var externalSubIPv6Public = netip.MustParsePrefix("2000::/3")

var externalSubNonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"), // Azure platform services
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func isExternalSubPublicIP(addr netip.Addr) bool {
	if addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	// Currently allocated IPv6 public unicast is in 2000::/3.
	if addr.Is6() && !externalSubIPv6Public.Contains(addr) {
		return false
	}
	for _, prefix := range externalSubNonPublic {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

func validateExternalSubURL(u *url.URL) error {
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if (u.Scheme != "http" && u.Scheme != "https") || host == "" ||
		host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.Contains(host, "%") {
		return errExternalSubAddress
	}
	if u.Scheme == "http" && u.User != nil {
		return errors.New("external subscription URL credentials require HTTPS")
	}
	if addr, err := netip.ParseAddr(host); err == nil && !isExternalSubPublicIP(addr) {
		return errExternalSubAddress
	}
	return nil
}

func checkExternalSubRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("external subscription exceeded its redirect limit")
	}
	if err := validateExternalSubURL(req.URL); err != nil {
		return err
	}
	if len(via) != 0 {
		previous := via[len(via)-1].URL
		if previous.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("external subscription cannot redirect from HTTPS to HTTP")
		}
		// Subscription endpoints can use Basic authentication, but the
		// redirect's destination does not get another origin's credentials.
		origin := via[0].URL
		if !strings.EqualFold(origin.Host, req.URL.Host) || origin.Scheme != req.URL.Scheme {
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
		}
		if !strings.EqualFold(previous.Host, req.URL.Host) || previous.Scheme != req.URL.Scheme {
			req.Header.Del("Referer")
		}
	}
	return nil
}

func resolveExternalSubIPs(ctx context.Context, host string, lookup func(context.Context, string, string) ([]netip.Addr, error)) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		if !isExternalSubPublicIP(addr) {
			return nil, errExternalSubAddress
		}
		return []netip.Addr{addr.Unmap()}, nil
	}
	// A trailing dot suppresses the system resolver's local search suffixes.
	ips, err := lookup(ctx, "ip", strings.TrimSuffix(host, ".")+".")
	if err != nil || len(ips) == 0 {
		return nil, errExternalSubAddress
	}
	for _, addr := range ips {
		if !isExternalSubPublicIP(addr) {
			return nil, errExternalSubAddress
		}
	}
	return ips, nil
}

func dialExternalSub(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errExternalSubAddress
	}
	ips, err := resolveExternalSubIPs(ctx, host, net.DefaultResolver.LookupNetIP)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	var lastErr error
	for _, ip := range ips {
		// Dial the same address that passed validation, not its DNS name.
		// The original request URL still supplies the HTTP host and TLS name.
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// Trusted LAN sources are an operator opt-in outside the imported database.
// Match only a private IP literal, scheme and port. DNS and redirects never
// receive this exception. The private transport owns no shared idle pool.
func allowedLANSubscription(u *url.URL) bool {
	addr, err := netip.ParseAddr(u.Hostname())
	if err != nil || !addr.IsPrivate() || addr.Zone() != "" || u.Port() == "" {
		return false
	}
	if u.Scheme != "https" && (u.Scheme != "http" || u.User != nil) {
		return false
	}
	origin := u.Scheme + "://" + u.Host
	for _, entry := range strings.Split(os.Getenv("SUI_EXTERNAL_SUB_LAN_ORIGINS"), ",") {
		if strings.EqualFold(origin, strings.TrimSpace(entry)) {
			return true
		}
	}
	return false
}

func lanSubscriptionClient(u *url.URL) *http.Client {
	transport := externalSubClient.Transport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != u.Host {
			return nil, errExternalSubAddress
		}
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, addr)
	}
	return &http.Client{Transport: transport, Timeout: externalSubClient.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return errExternalSubAddress }}
}
