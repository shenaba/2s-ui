package util

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

type externalSubTestTransport func(*http.Request) (*http.Response, error)

func (f externalSubTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func fakeExternalSubClient(body string, status int) *http.Client {
	return &http.Client{Transport: externalSubTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
}

func TestGetExternalLinkRefusesAnOversizedBody(t *testing.T) {
	body := strings.Repeat("x", maxExternalSubBytes+1)
	if got := fetchExternalSub(fakeExternalSubClient(body, 200), "https://example.com/list"); got != "" {
		t.Errorf("got %d bytes back, want the oversized body refused", len(got))
	}
}

func TestExternalSubTransportVerifiesCertificates(t *testing.T) {
	transport, ok := externalSubClient.Transport.(*http.Transport)
	if !ok || transport.TLSClientConfig == nil ||
		transport.TLSClientConfig.InsecureSkipVerify ||
		transport.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		t.Fatal("external subscription transport must verify HTTPS certificates and require TLS 1.2 or newer")
	}
}

func TestGetExternalLinkReadsAnOrdinaryBody(t *testing.T) {
	const body = "trojan://pw@e.com:443#one\nvless://11111111-1111-1111-1111-111111111111@e.com:443#two\n"
	got := fetchExternalSub(fakeExternalSubClient(body, 200), "https://example.com/list")
	if got != body {
		t.Errorf("got %q, want the body unchanged", got)
	}
	if got := fetchExternalSub(fakeExternalSubClient(body, 404), "https://example.com/list"); got != "" {
		t.Errorf("got %q, want non-successful response rejected", got)
	}
}

func TestExternalSubAddressPolicy(t *testing.T) {
	for _, tc := range []struct {
		address string
		public  bool
	}{
		{"1.1.1.1", true}, {"2606:4700:4700::1111", true},
		{"127.0.0.1", false}, {"10.0.0.1", false}, {"169.254.1.1", false},
		{"100.64.0.1", false}, {"::1", false}, {"fd00::3", false},
		{"::ffff:192.168.1.1", false}, {"fe80::1%eth0", false},
	} {
		if got := isExternalSubPublicIP(netip.MustParseAddr(tc.address)); got != tc.public {
			t.Errorf("isExternalSubPublicIP(%q) = %v, want %v", tc.address, got, tc.public)
		}
	}
	called := false
	lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
		called = true
		if network != "ip" || host != "example.com." {
			t.Fatalf("unexpected DNS input %q %q", network, host)
		}
		return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("fd00::3")}, nil
	}
	if ips, err := resolveExternalSubIPs(context.Background(), "example.com", lookup); err == nil || len(ips) != 0 || !called {
		t.Fatalf("mixed public/private result should be rejected: %v %v", ips, err)
	}
}

func TestExternalSubRedirectPolicy(t *testing.T) {
	makeRequest := func(src string) *http.Request {
		t.Helper()
		u, err := url.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: u, Header: make(http.Header)}
	}
	first := makeRequest("https://example.com/subscription")
	for _, dst := range []string{"https://127.0.0.1/subscription", "file:///nothing", "http://example.com/subscription"} {
		if err := checkExternalSubRedirect(makeRequest(dst), []*http.Request{first}); err == nil {
			t.Errorf("redirect to %s should be rejected", dst)
		}
	}
	req := makeRequest("https://second.example.com/subscription")
	req.Header.Set("Referer", first.URL.String())
	req.Header.Set("Authorization", "Basic fixture")
	if err := checkExternalSubRedirect(req, []*http.Request{first}); err != nil || req.Header.Get("Referer") != "" || req.Header.Get("Authorization") != "" {
		t.Fatalf("public cross-origin redirect did not drop origin headers: %v %v", err, req.Header)
	}
}

func TestExternalSubBasicAuthRequiresHTTPS(t *testing.T) {
	called := false
	const body = "fixture!"
	client := &http.Client{Transport: externalSubTestTransport(func(req *http.Request) (*http.Response, error) {
		called = true
		if user, password, ok := req.BasicAuth(); !ok || user != "user" || password != "password" {
			t.Fatal("HTTPS subscription request lost its Basic authentication")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if got := fetchExternalSub(client, "http://user:password@example.com/sub"); got != "" || called {
		t.Fatal("plain HTTP source should not send credentials")
	}
	if got := fetchExternalSub(client, "https://user:password@example.com/sub"); got != body || !called {
		t.Fatal("existing HTTPS Basic authentication should remain available")
	}
}

func TestRawExternalSubsKeepProxyFormatsAndFilterUnrelatedLinks(t *testing.T) {
	want := []string{
		"mierus://fixture", "vmess://fixture", "naive+quic://example.com:443",
		"vless://uuid@example.com:443?type=xhttp", "ss://fixture", "https://example.com:8443/",
	}
	data := strings.Join(append(append([]string{}, want...),
		"file:///fixture", "https://example.com:443/not-a-proxy", "ssh://user@example.com:22?privateKeyPath=fixture",
	), "\n")
	got, err := ExternalSubLinkURIs(data)
	if err != nil || strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("unexpected raw proxy URI export: %v %v", got, err)
	}
}

func TestExternalSubNodeLimit(t *testing.T) {
	lines := strings.Repeat("trojan://pw@e.com:443#node\n", MaxExternalSubNodes)
	if got, err := ParseExternalSubBody(lines, false); err != nil || len(got) != MaxExternalSubNodes {
		t.Fatalf("at limit: got %d nodes, err=%v", len(got), err)
	}
	if got, err := ParseExternalSubBody(lines+"trojan://pw@e.com:443#extra", false); err == nil || got != nil {
		t.Fatalf("over line limit: got %d nodes, err=%v", len(got), err)
	}
	nodes := `{"outbounds":[` + strings.Repeat(`{"type":"trojan","tag":"node"},`, MaxExternalSubNodes) + `{"type":"trojan","tag":"extra"}]}`
	if got, err := ParseExternalSubBody(nodes, true); err == nil || got != nil {
		t.Fatalf("over JSON limit: got %d nodes, err=%v", len(got), err)
	}
}

func TestExternalSubFiltersLocalOptionsWithoutChangingOrdinaryNodes(t *testing.T) {
	const body = `{"outbounds":[
		{"type":"selector","tag":"select"},
		{"type":"trojan","tag":"local-tls","tls":{"certificate_path":"fixture.pem"}},
		{"type":"vless","tag":"local-bind","bind_interface":"fixture"},
		{"type":"ssh","tag":"local-key","private_key_path":"fixture.key"},
		{"type":"tor","tag":"unsolicited-local-process"},
		{"type":"bridge","tag":"local-interface"},
		{"type":"trojan","tag":"alternate-field-case","TLS":{"Certificate_Path":"fixture.pem"}},
		{"type":"trojan","tag":"ordinary","tls":{"enabled":true,"certificate":["fixture"]},"custom_field":{"keep":true}}
	]}`
	got, err := ParseExternalSubBody(body, false)
	if err != nil || len(got) != 1 || got[0]["tag"] != "ordinary" || got[0]["custom_field"] == nil {
		t.Fatalf("valid provider settings should survive filtering: %v %v", got, err)
	}
}

func TestLANSubscriptionRequiresExactOperatorOrigin(t *testing.T) {
	t.Setenv("SUI_EXTERNAL_SUB_LAN_ORIGINS", "https://192.168.1.8:8443, http://[fd00::1]:8000")
	for raw, want := range map[string]bool{
		"https://192.168.1.8:8443/list": true, "http://[fd00::1]:8000/list": true,
		"https://192.168.1.8:443/list": false, "http://192.168.1.8:8443/": false, "http://user:password@[fd00::1]:8000": false,
		"https://example.com:8443/list": false, "http://169.254.169.254:80": false,
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := allowedLANSubscription(u); got != want {
			t.Errorf("allow %s: %t", raw, got)
		}
		if want {
			if err := checkExternalSubRedirect(&http.Request{URL: u}, nil); err == nil {
				t.Error("private destination accepted on redirect")
			}
			if err := lanSubscriptionClient(u).CheckRedirect(nil, nil); err == nil {
				t.Error("private transport followed a redirect")
			}
		}
	}
}

func TestBoundNestedSubscription(t *testing.T) {
	if !shallowSubscriptionJSON([]byte(`{"tag":"[[[","list":[1]}`)) || shallowSubscriptionJSON([]byte(strings.Repeat("[", 33)+strings.Repeat("]", 33))) {
		t.Fatal("depth guard")
	}
}
