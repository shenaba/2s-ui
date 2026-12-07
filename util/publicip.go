package util

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// PublicIPServices answer a plain GET with the caller's address as text. All
// of them are asked at once and the first valid answer wins. Every one but
// checkip.amazonaws.com serves both families; which family is asked is decided
// by the dial (LookupPublicIP), not by the host name, so a dual-stack name
// cannot answer an IPv6 question over IPv4.
var PublicIPServices = []string{
	"https://api64.ipify.org",
	"https://icanhazip.com",
	"https://ident.me",
	"https://ifconfig.co/ip",
	"https://checkip.amazonaws.com",
}

// maxPublicIPBytes caps an answer: a textual IPv6 address and its line ending
// fit well within it, and anything longer is not a bare address.
const maxPublicIPBytes = 64

// LookupPublicIP asks services, all at once, which address this host reaches
// the internet from over the given family (4 or 6), and returns the first
// answer that is a public address of that family. ctx bounds the whole lookup.
//
// The answer is checked, not trusted: a service behind a fake-IP TUN or a NAT64
// can hand an IPv4 answer to an IPv6 question, and a captive portal answers
// with a page. The environment's HTTP proxy is ignored on purpose, since it
// would report the proxy's address.
func LookupPublicIP(ctx context.Context, family int, services []string) (netip.Addr, error) {
	network := "tcp4"
	if family == 6 {
		network = "tcp6"
	} else if family != 4 {
		return netip.Addr{}, fmt.Errorf("public ip: unknown family %d", family)
	}
	if len(services) == 0 {
		return netip.Addr{}, errors.New("public ip: no services")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // the losers stop once there is a winner
	dialer := &net.Dialer{}
	client := &http.Client{Transport: &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 5 * time.Second,
		DisableKeepAlives:   true,
	}}

	type result struct {
		addr netip.Addr
		err  error
	}
	results := make(chan result, len(services))
	for _, u := range services {
		go func(u string) {
			addr, err := fetchPublicIP(ctx, client, u, family)
			results <- result{addr, err}
		}(u)
	}
	var errs []error
	for range services {
		r := <-results
		if r.err == nil {
			return r.addr, nil
		}
		errs = append(errs, r.err)
	}
	return netip.Addr{}, fmt.Errorf("public ip: no IPv%d answer: %w", family, errors.Join(errs...))
}

func fetchPublicIP(ctx context.Context, client *http.Client, u string, family int) (netip.Addr, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return netip.Addr{}, err
	}
	// Some of them answer a browser with a page and curl with the address.
	req.Header.Set("User-Agent", "curl/8")
	req.Header.Set("Accept", "text/plain")
	resp, err := client.Do(req)
	if err != nil {
		return netip.Addr{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return netip.Addr{}, fmt.Errorf("%s: status %d", u, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPublicIPBytes+1))
	if err != nil {
		return netip.Addr{}, err
	}
	if len(body) > maxPublicIPBytes {
		return netip.Addr{}, fmt.Errorf("%s: answer is not a bare address", u)
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(string(body)))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("%s: answer is not an address", u)
	}
	addr = addr.WithZone("")
	if family == 4 {
		addr = addr.Unmap()
	}
	if (family == 4) != addr.Is4() || addr.Is4In6() {
		return netip.Addr{}, fmt.Errorf("%s: asked for IPv%d, got %s", u, family, addr)
	}
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return netip.Addr{}, fmt.Errorf("%s: %s is not a public address", u, addr)
	}
	return addr, nil
}
