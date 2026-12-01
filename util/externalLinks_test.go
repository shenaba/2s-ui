package util

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// vmess payloads come in every base64 form, and the panel's own are standard
// base64 -- whose '/' url.Parse took for the start of a path, cutting the
// payload short. A non-ASCII remark is enough to put one there (#1281).
func TestVmessLinkPayloadForms(t *testing.T) {
	const payload = `{"v":"2","ps":"香港节点🇭🇰","add":"1.2.3.4","port":"443","id":"b831381d-6324-4d53-ad4f-8cda48b30811","net":"ws","path":"/a?ed=2048"}`
	std := base64.StdEncoding.EncodeToString([]byte(payload))
	if !strings.Contains(std, "/") {
		t.Fatalf("test payload encodes without a '/', so it proves nothing: %s", std)
	}

	cases := map[string]string{
		"standard with a slash": std,
		"unpadded":              base64.RawStdEncoding.EncodeToString([]byte(payload)),
		"url-safe unpadded":     base64.RawURLEncoding.EncodeToString([]byte(payload)),
		"remark appended":       std + "#extra",
		"query appended":        std + "?remarks=x",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			out, tag, err := GetOutbound("vmess://"+body, 0)
			if err != nil {
				t.Fatalf("GetOutbound: %v", err)
			}
			o := *out
			if tag != "香港节点🇭🇰" || o["server"] != "1.2.3.4" || o["uuid"] != "b831381d-6324-4d53-ad4f-8cda48b30811" {
				t.Errorf("tag %q, got %v", tag, o)
			}
		})
	}
}

// Every shape of ss link url.Parse finds no userinfo in, and the ones it reads
// already, which must come through unchanged (#1281).
func TestShadowsocksLinkForms(t *testing.T) {
	// Three '?' in a row put one at a position that encodes to '/' in the
	// standard alphabet, wherever the run starts.
	const method, password = "aes-256-gcm", "pw???x"
	userInfo := method + ":" + password
	if !strings.Contains(base64.StdEncoding.EncodeToString([]byte(userInfo)), "/") {
		t.Fatal("test userinfo encodes without a '/', so it proves nothing")
	}
	const v6 = "[240e:1:2::1234]:22851"
	legacyStd := base64.StdEncoding.EncodeToString([]byte(userInfo + "@" + v6))
	if !strings.Contains(legacyStd, "/") {
		t.Fatal("test legacy blob encodes without a '/', so it proves nothing")
	}

	cases := map[string]string{
		"sip002 base64url":            base64.RawURLEncoding.EncodeToString([]byte(userInfo)) + "@" + v6,
		"sip002 base64url with query": base64.RawURLEncoding.EncodeToString([]byte(userInfo)) + "@" + v6 + "/?plugin=none",
		"sip002 standard with slash":  base64.StdEncoding.EncodeToString([]byte(userInfo)) + "@" + v6,
		"legacy standard with slash":  legacyStd,
		"legacy trailing slash":       legacyStd + "/",
		"legacy url-safe unpadded":    base64.RawURLEncoding.EncodeToString([]byte(userInfo + "@" + v6)),
		"legacy with plugin query":    base64.RawURLEncoding.EncodeToString([]byte(userInfo+"@"+v6)) + "/?plugin=none",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			out, tag, err := GetOutbound("ss://"+body+"#node", 0)
			if err != nil {
				t.Fatalf("GetOutbound: %v", err)
			}
			o := *out
			if tag != "node" || o["method"] != method || o["password"] != password ||
				o["server"] != "240e:1:2::1234" || o["server_port"] != 22851 {
				t.Errorf("tag %q, got %v", tag, o)
			}
		})
	}

	// A 2022 key is standard base64, and SIP002 wants it percent-encoded in a
	// plain userinfo; some generators leave its '/' as it is, which url.Parse
	// reads as an invalid port.
	const key = "abc/def+ghijklmnopqrstuvwxyz0123456789ABCDE="
	out, _, err := GetOutbound("ss://2022-blake3-aes-256-gcm:"+key+"@1.2.3.4:443#n", 0)
	if err != nil {
		t.Fatalf("plain 2022 userinfo with a slash: %v", err)
	}
	if o := *out; o["method"] != "2022-blake3-aes-256-gcm" || o["password"] != key || o["server"] != "1.2.3.4" {
		t.Errorf("plain 2022 userinfo with a slash: got %v", o)
	}

	for _, bad := range []string{
		"ss://" + base64.StdEncoding.EncodeToString([]byte("no-at-sign:1.2.3.4:443")),
		"ss://" + base64.StdEncoding.EncodeToString([]byte("nocolon@1.2.3.4:443")),
		"ss://1.2.3.4:443",
	} {
		if _, _, err := GetOutbound(bad, 0); err == nil {
			t.Errorf("%q: want it refused", bad)
		}
	}
}

// Providers serve unpadded and URL-safe subscription bodies, and CRLF line
// ends: standard-only decoding read the first as one line of base64, and the
// '\r' made url.Parse refuse every line of the second (#1281).
func TestGetExternalSubBodyForms(t *testing.T) {
	links := "trojan://pw@e.com:443#one\r\nvless://11111111-1111-1111-1111-111111111111@e.com:443#two\r\n"
	bodies := map[string]string{
		"plain crlf":        links,
		"url-safe unpadded": base64.RawURLEncoding.EncodeToString([]byte(links)),
		"standard padded":   base64.StdEncoding.EncodeToString([]byte(links)) + "\n",
		"json with newline": `{"outbounds":[{"type":"trojan","tag":"one"},{"type":"vless","tag":"two"}]}` + "\n",
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()

			got, err := GetExternalSub(srv.URL)
			if err != nil {
				t.Fatalf("GetExternalSub: %v", err)
			}
			if len(got) != 2 || got[0]["tag"] != "one" || got[1]["tag"] != "two" {
				t.Errorf("got %v, want the two nodes", got)
			}
		})
	}
}

// Import uses the same parser as the exports, but refuses lossy server links.
func TestServerOutboundImport(t *testing.T) {
	pin := base64.StdEncoding.EncodeToString(make([]byte, 32))
	vm := base64.StdEncoding.EncodeToString([]byte(`{"add":"example.com","port":"443","id":"test","net":"ws","path":"/ws?ed=1024","aid":"1","scy":"aes-128-gcm","tls":"tls","allowInsecure":false}`))
	for _, c := range []struct {
		name, uri string
		want      map[string]interface{}
	}{
		{"hy2", "hy2://user:pass@example.com:443,10000-11000?obfs=salamander&obfs-password=x&pinSHA256=" + url.QueryEscape(pin), map[string]interface{}{"server_port": 443, "password": "user:pass", "server_ports": []string{"443:443", "10000:11000"}, "tls.certificate_public_key_sha256": []string{pin}, "obfs.password": "x"}},
		{"hy", "hy://example.com?auth=a&upmbps=80&downmbps=100&obfs=x&mport=443,9000-9100", map[string]interface{}{"server_port": 443, "obfs": "x", "auth_str": "a", "server_ports": []string{"443:443", "9000:9100"}}},
		{"vless", "vless://test@example.com?security=tls&type=ws&path=%2Fws%3Ffoo%3D1%26ed%3D2048", map[string]interface{}{"server_port": 443, "transport.path": "/ws?foo=1", "transport.max_early_data": 2048, "transport.early_data_header_name": "Sec-WebSocket-Protocol"}},
		{"vmess", "vmess://" + vm, map[string]interface{}{"security": "aes-128-gcm", "alter_id": 1, "tls.insecure": nil, "transport.max_early_data": 1024}},
		{"vless-tcp", "vless://test@example.com:443?type=tcp", map[string]interface{}{"transport": nil, "tls": nil}},
		{"trojan", "trojan://pw@example.com", map[string]interface{}{"server_port": 443, "tls.enabled": true, "transport": nil}},
		{"trojan-no-tls", "trojan://pw@example.com:80?security=none", map[string]interface{}{"tls.enabled": nil}},
		{"anytls", "anytls://a:b@example.com", map[string]interface{}{"password": "a:b"}},
		{"tuic", "tuic://test:pw@example.com?zero-rtt-handshake=1&udp-over-stream=1&heartbeat=10s", map[string]interface{}{"zero_rtt_handshake": true, "udp_over_stream": true, "heartbeat": "10s"}},
		{"ss", "ss://aes-128-gcm:pw@example.com:8388?type=ws&host=s.example&path=%2Fws&security=tls", map[string]interface{}{"plugin": "v2ray-plugin", "plugin_opts": "tls;host=s.example;path=/ws"}},
		{"ss-plain", "ss://aes-128-gcm:pw@example.com:8388?type=tcp&plugin=none", map[string]interface{}{"plugin": nil}},
		{"naive", "naive+quic://u:p@example.com?sni=s.example&tfo=1", map[string]interface{}{"quic": true, "tcp_fast_open": true, "tls.server_name": "s.example"}},
		{"https", "https://u:p@example.com:443?sni=s.example", map[string]interface{}{"tls.server_name": "s.example"}},
		{"socks", "socks5://u:p@example.com:1080", map[string]interface{}{"server_port": 1080, "username": "u", "password": "p"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, tag, err := GetServerOutbound(c.uri, 0)
			if err != nil {
				t.Fatal(err)
			}
			if (*out)["server"] != "example.com" || tag == "" {
				t.Fatal("missing endpoint or tag")
			}
			for key, want := range c.want {
				var got interface{} = *out
				for _, part := range strings.Split(key, ".") {
					m, _ := got.(map[string]interface{})
					got = m[part]
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %#v, want %#v", key, got, want)
				}
			}
		})
	}
	for _, uri := range []string{
		"vless://test@example.com:443?type=xhttp", "vless://test@example.com:443?encryption=mlkem", "vless://test@example.com:0", "vless://test@example.com:65536", "vless://example.com:443", "hy2://pw@example.com?obfs=gecko", "hy2://pw@example.com?mport=9000-8000", "hy2://pw@example.com?pinSHA256=" + strings.Repeat("a", 64), "naive+https://u:p@example.com?insecure=1",
	} {
		if _, _, err := GetServerOutbound(uri, 0); err == nil {
			t.Errorf("accepted %s", uri)
		}
	}
}

func TestServerOutboundBulkImport(t *testing.T) {
	legacy := "http2://" + base64.StdEncoding.EncodeToString([]byte("u:p@example.com:443")) + "#old"
	modern := "naive+https://u:p@example.com:443#new"
	h3 := "naive+quic://u:p@example.com:443#h3"
	for _, c := range []struct {
		body  string
		count int
	}{{strings.Join([]string{legacy, modern, h3}, "\n"), 2}, {modern + "\ninvalid", 0}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(c.body)) }))
		out, err := GetServerExternalSub(srv.URL)
		srv.Close()
		if c.count == 0 {
			if err == nil || !strings.Contains(err.Error(), "link 2") {
				t.Fatal("expected indexed error", err)
			}
			continue
		}
		if err != nil || len(out) != c.count {
			t.Fatalf("got %d, err %v", len(out), err)
		}
	}
}
