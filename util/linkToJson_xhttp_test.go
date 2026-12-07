package util

import (
	"encoding/json"
	"net/url"
	"reflect"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
)

func xhttpTestURI(values url.Values) string {
	return "vless://00000000-0000-4000-8000-000000000001@192.0.2.1:2053?" + values.Encode() + "#XHTTP%20test"
}

func TestGetOutboundForClashXHTTP(t *testing.T) {
	for _, transportType := range []string{"xhttp", "splithttp", "XHTTP"} {
		for _, extra := range []string{"", "null", "{}", `{"headers":null,"downloadSettings":null}`, "{invalid", "[]", `"string"`, "42", "true", "{} {}", `{"path":"/extra"} {}`, `{"path":"/extra"} trailing`} {
			t.Run(transportType+"/"+extra, func(t *testing.T) {
				query := url.Values{
					"type": {transportType}, "host": {"example.com"}, "path": {"/api/v1/upload"}, "mode": {"auto"},
					"security": {"tls"}, "sni": {"example.com"}, "alpn": {"h2,http/1.1"}, "fp": {"firefox"},
				}
				if extra != "" {
					query.Set("extra", extra)
				}
				uri := xhttpTestURI(query)
				outbound, tag, err := GetOutboundForClash(uri, 2)
				if err != nil || outbound == nil {
					t.Fatalf("conversion failed: %v", err)
				}
				transport := (*outbound)["transport"].(map[string]interface{})
				if transport["type"] != "xhttp" || transport["host"] != "example.com" || transport["path"] != "/api/v1/upload" || transport["mode"] != "auto" {
					t.Fatalf("lost transport settings: %v", transport)
				}
				if _, present := transport["extra"]; present != (extra == `{"headers":null,"downloadSettings":null}`) {
					t.Fatalf("unexpected Extra parsing for %q: %v", extra, transport)
				}
				if tag != "2.XHTTP test" || (*outbound)["server"] != "192.0.2.1" || (*outbound)["server_port"] != 2053 {
					t.Fatalf("lost endpoint or tag: %v", *outbound)
				}
				tls := (*outbound)["tls"].(map[string]interface{})
				if tls["enabled"] != true || tls["server_name"] != "example.com" || !reflect.DeepEqual(tls["alpn"], []string{"h2", "http/1.1"}) {
					t.Fatalf("lost TLS settings: %v", tls)
				}
				// The ordinary parser and JSON callers must still see their original
				// representation, including the unsupported/empty XHTTP transport.
				ordinary, _, err := GetOutbound(uri, 2)
				if err != nil {
					t.Fatal(err)
				}
				if len((*ordinary)["transport"].(map[string]interface{})) != 0 {
					t.Fatalf("XHTTP leaked into sing-box JSON path: %v", *ordinary)
				}
				if !reflect.DeepEqual((*ordinary)["tls"].(map[string]interface{})["alpn"], []string{"h2", "http/1.1"}) {
					t.Fatal("ordinary parser TLS was changed")
				}
			})
		}
	}
}

func TestGetOutboundForClashKeepsOtherProtocols(t *testing.T) {
	for _, uri := range []string{
		"vless://test@192.0.2.1:443?security=tls&type=ws&host=example.com&path=%2Fws&alpn=h2#ws",
		"vless://test@192.0.2.1:443?security=reality&type=grpc&serviceName=test&pbk=public&sid=1234&fp=chrome#grpc",
		"trojan://test@192.0.2.1:443?security=tls&type=ws&path=%2Ftest#trojan",
		"hy2://test@192.0.2.1:443?sni=example.com&obfs=salamander&obfs-password=test#hy2",
		"tuic://00000000-0000-4000-8000-000000000001:test@192.0.2.1:443?sni=example.com&congestion_control=bbr#tuic",
	} {
		t.Run(uri[:10], func(t *testing.T) {
			want, wantTag, wantErr := GetOutbound(uri, 1)
			got, gotTag, gotErr := GetOutboundForClash(uri, 1)
			if wantErr != nil || gotErr != nil || gotTag != wantTag || !reflect.DeepEqual(got, want) {
				t.Fatalf("changed unrelated URI: want=%v got=%v errors=%v/%v", want, got, wantErr, gotErr)
			}
		})
	}
}

func TestGetOutboundForClashTLSVerification(t *testing.T) {
	for _, value := range []string{"", "0", "false", "1", "true"} {
		for _, key := range []string{"allowInsecure", "insecure"} {
			query := url.Values{"type": {"xhttp"}, "security": {"tls"}, key: {value}}
			outbound, _, err := GetOutboundForClash(xhttpTestURI(query), 0)
			if err != nil {
				t.Fatal(err)
			}
			tls := (*outbound)["tls"].(map[string]interface{})
			insecure, _ := tls["insecure"].(bool)
			if insecure != (value == "1" || value == "true") {
				t.Errorf("%s=%q produced insecure=%v", key, value, insecure)
			}
		}
	}
}

func TestGetOutboundForClashExtraNumbersAndPresence(t *testing.T) {
	query := url.Values{
		"type": {"xhttp"}, "host": {""}, "mode": {"packet-up"},
		"extra": {`{"host":"extra.example","path":"/extra","xmux":{"maxConnections":4},"scMaxEachPostBytes":1000000}` + " \r\n\t"},
	}
	outbound, _, err := GetOutboundForClash(xhttpTestURI(query), 0)
	if err != nil {
		t.Fatal(err)
	}
	transport := (*outbound)["transport"].(map[string]interface{})
	if host, exists := transport["host"]; !exists || host != "" {
		t.Fatal("explicit empty top-level host lost its precedence")
	}
	if transport["mode"] != "packet-up" {
		t.Fatal("packet-up changed")
	}
	extra := transport["extra"].(map[string]interface{})
	if extra["scMaxEachPostBytes"] != json.Number("1000000") {
		t.Fatalf("numeric precision/type changed: %v", extra)
	}
}

// VLESS Encryption reaches the Clash export, which mihomo can use, and never the
// sing-box one, which would reject the outbound (upstream #1337).
func TestGetOutboundForClashVlessEncryption(t *testing.T) {
	const enc = "mlkem768x25519plus.native.0rtt.AAAA"
	for _, tc := range []struct {
		query url.Values
		want  interface{}
	}{
		{url.Values{"security": {"tls"}, "encryption": {enc}}, enc},
		{url.Values{"type": {"xhttp"}, "security": {"tls"}, "encryption": {enc}}, enc},
		{url.Values{"security": {"tls"}, "encryption": {"none"}}, nil},
		{url.Values{"security": {"tls"}}, nil},
	} {
		uri := xhttpTestURI(tc.query)
		clash, _, err := GetOutboundForClash(uri, 0)
		if err != nil {
			t.Fatalf("%s: %v", uri, err)
		}
		if got := (*clash)["encryption"]; got != tc.want {
			t.Errorf("%s: clash encryption = %v, want %v", uri, got, tc.want)
		}
		singbox, _, err := GetOutbound(uri, 0)
		if err != nil {
			t.Fatalf("%s: %v", uri, err)
		}
		if _, ok := (*singbox)["encryption"]; ok {
			t.Errorf("%s: encryption reached the sing-box outbound", uri)
		}
	}
}

// REALITY's ML-KEM switch (#346) is read the way mihomo's own link converter
// reads it (MetaCubeX/mihomo#3199), reaches the Clash outbound only, and never
// the sing-box one, whose reality client would reject the field.
func TestGetOutboundForClashRealityMLKEM(t *testing.T) {
	for _, tc := range []struct {
		name, security, pbk, value string
		want                       interface{} // nil = the key must be absent
	}{
		{"absent", "reality", "pk", "", nil},
		{"empty", "reality", "pk", "-", nil},
		{"true", "reality", "pk", "true", true},
		{"one", "reality", "pk", "1", true},
		{"false", "reality", "pk", "false", false},
		{"zero", "reality", "pk", "0", false},
		{"invalid", "reality", "pk", "invalid", nil},
		{"no public key", "reality", "", "true", nil},
		{"not reality", "tls", "pk", "true", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := url.Values{"security": {tc.security}, "pbk": {tc.pbk}, "sid": {"a1"}, "sni": {"example.com"}}
			switch tc.value {
			case "":
			case "-":
				query.Set(RealityMLKEMKey, "")
			default:
				query.Set(RealityMLKEMKey, tc.value)
			}
			uri := xhttpTestURI(query)
			clash, _, err := GetOutboundForClash(uri, 0)
			if err != nil {
				t.Fatalf("%s: %v", uri, err)
			}
			tls := (*clash)["tls"].(map[string]interface{})
			reality, _ := tls["reality"].(map[string]interface{})
			got, present := reality[RealityMLKEMKey]
			if tc.want == nil {
				if present {
					t.Errorf("%s: %s = %v, want it absent", uri, RealityMLKEMKey, got)
				}
			} else if got != tc.want {
				t.Errorf("%s: %s = %v, want %v", uri, RealityMLKEMKey, got, tc.want)
			}
			singbox, _, err := GetOutbound(uri, 0)
			if err != nil {
				t.Fatalf("%s: %v", uri, err)
			}
			sbReality, _ := (*singbox)["tls"].(map[string]interface{})["reality"].(map[string]interface{})
			if _, ok := sbReality[RealityMLKEMKey]; ok {
				t.Errorf("%s: %s reached the sing-box outbound", uri, RealityMLKEMKey)
			}
		})
	}
}

// The panel's own vless Reality links gain support-x25519mlkem768=true (#346);
// another server's key, a link that already says, and non-vless links do not.
// The rest of the link is kept byte for byte, and the result round-trips into
// the Clash outbound.
func TestWithRealityMLKEM(t *testing.T) {
	tlsRow := &model.Tls{Id: 1,
		Server: json.RawMessage(`{"enabled":true,"server_name":"www.cloudflare.com","reality":{"enabled":true,"private_key":"x","short_id":["a1"]}}`),
		Client: json.RawMessage(`{"reality":{"public_key":"own"}}`)}
	in := &model.Inbound{TlsId: 1, Tls: tlsRow}
	const own = "vless://u@h.example:443?security=reality&pbk=own&sid=a1#name%20x"
	for _, tc := range []struct{ link, want string }{
		{own, "vless://u@h.example:443?security=reality&pbk=own&sid=a1&support-x25519mlkem768=true#name%20x"},
		{"vless://u@h.example:443?security=reality&pbk=other&sid=a1#r", "vless://u@h.example:443?security=reality&pbk=other&sid=a1#r"},
		{"vless://u@h.example:443?security=reality&pbk=own&support-x25519mlkem768=false#r", "vless://u@h.example:443?security=reality&pbk=own&support-x25519mlkem768=false#r"},
		{"vless://u@h.example:443?security=tls&sni=h.example#t", "vless://u@h.example:443?security=tls&sni=h.example#t"},
		{"trojan://p@h.example:443?security=reality&pbk=own#t", "trojan://p@h.example:443?security=reality&pbk=own#t"},
	} {
		if got := WithRealityMLKEM([]string{tc.link}, in)[0]; got != tc.want {
			t.Errorf("WithRealityMLKEM(%s) = %s, want %s", tc.link, got, tc.want)
		}
	}
	if got := WithRealityMLKEM([]string{own}, &model.Inbound{})[0]; got != own {
		t.Errorf("inbound without a Tls record changed the link: %s", got)
	}
	// A node replica's server is the node's. Its tls_id is no key into this
	// panel's table, so even a preloaded local Reality row must not mark it.
	nodeId := uint(7)
	if got := WithRealityMLKEM([]string{own}, &model.Inbound{NodeId: &nodeId, TlsId: 1, Tls: tlsRow})[0]; got != own {
		t.Errorf("node replica's link was marked: %s", got)
	}
	clash, _, err := GetOutboundForClash(WithRealityMLKEM([]string{own}, in)[0], 0)
	if err != nil {
		t.Fatal(err)
	}
	reality := (*clash)["tls"].(map[string]interface{})["reality"].(map[string]interface{})
	if reality[RealityMLKEMKey] != true {
		t.Errorf("marked link did not round-trip: %v", reality)
	}
}

// ownRealityPublicKey reads what prepareTls would hand a link -- the server
// half's switch, the client half's key -- and nothing else.
func TestOwnRealityPublicKey(t *testing.T) {
	for _, tc := range []struct {
		name, server, client, want string
	}{
		{"reality", `{"enabled":true,"reality":{"enabled":true,"private_key":"x"}}`, `{"reality":{"public_key":"own"}}`, "own"},
		{"switched off on the server", `{"enabled":true,"reality":{"enabled":false}}`, `{"reality":{"public_key":"own"}}`, ""},
		{"client half only", `{"enabled":true}`, `{"reality":{"public_key":"own"}}`, ""},
		{"server half only", `{"enabled":true,"reality":{"enabled":true}}`, `{}`, ""},
		{"reality not an object", `{"enabled":true,"reality":true}`, `{"reality":{"public_key":"own"}}`, ""},
		{"plain tls with a pin", `{"enabled":true,"certificate_path":"/nonexistent/cert.pem"}`, `{"certificate_public_key_sha256":["x"]}`, ""},
	} {
		in := &model.Inbound{TlsId: 1, Tls: &model.Tls{Id: 1, Server: json.RawMessage(tc.server), Client: json.RawMessage(tc.client)}}
		if got := ownRealityPublicKey(in); got != tc.want {
			t.Errorf("%s: ownRealityPublicKey = %q, want %q", tc.name, got, tc.want)
		}
		tls := prepareTls(in.Tls)
		reality, _ := tls["reality"].(map[string]interface{})
		prepared := ""
		if reality != nil && AsBool(reality["enabled"]) {
			prepared, _ = reality["public_key"].(string)
		}
		if prepared != tc.want {
			t.Errorf("%s: prepareTls hands links %q, ownRealityPublicKey %q", tc.name, prepared, tc.want)
		}
	}
}

// An address's reality override is merged one level deeper (MergeAddrTls): the
// form starts it with empty public_key/short_id, and an empty string there
// means "not set", so an address that only changes its short_id keeps the
// inbound's key. Neither argument is changed.
func TestMergeAddrTls(t *testing.T) {
	base := map[string]interface{}{
		"enabled": true, "server_name": "www.cloudflare.com",
		"reality": map[string]interface{}{"enabled": true, "public_key": "own", "short_id": "a1"},
	}
	for _, tc := range []struct {
		name     string
		override map[string]interface{}
		want     map[string]interface{}
	}{
		{"short_id only", map[string]interface{}{"reality": map[string]interface{}{"enabled": true, "public_key": "", "short_id": "b2"}},
			map[string]interface{}{"enabled": true, "public_key": "own", "short_id": "b2"}},
		{"another server", map[string]interface{}{"reality": map[string]interface{}{"enabled": true, "public_key": "relay", "short_id": "c3"}},
			map[string]interface{}{"enabled": true, "public_key": "relay", "short_id": "c3"}},
		{"untouched defaults", map[string]interface{}{"reality": map[string]interface{}{"enabled": true, "public_key": "", "short_id": ""}},
			map[string]interface{}{"enabled": true, "public_key": "own", "short_id": "a1"}},
		{"switched off", map[string]interface{}{"reality": map[string]interface{}{"enabled": false}},
			map[string]interface{}{"enabled": false, "public_key": "own", "short_id": "a1"}},
		{"no reality override", map[string]interface{}{"server_name": "cdn.example.com"},
			map[string]interface{}{"enabled": true, "public_key": "own", "short_id": "a1"}},
	} {
		merged := MergeAddrTls(base, tc.override)
		if got := merged["reality"]; !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: reality = %v, want %v", tc.name, got, tc.want)
		}
	}
	if sni := MergeAddrTls(base, map[string]interface{}{"server_name": "cdn.example.com"})["server_name"]; sni != "cdn.example.com" {
		t.Errorf("a plain key no longer overrides: server_name = %v", sni)
	}
	if r := base["reality"].(map[string]interface{}); r["short_id"] != "a1" || r["public_key"] != "own" {
		t.Errorf("MergeAddrTls changed the inbound's own block: %v", r)
	}
	if got := MergeAddrTls(nil, map[string]interface{}{"enabled": true}); got["enabled"] != true {
		t.Errorf("an inbound without TLS loses the address's: %v", got)
	}
}

// LinkHost reads the server back out of every link shape LinkGenerator emits.
func TestLinkHost(t *testing.T) {
	vmess := "vmess://" + toBase64([]byte(`{"v":"2","add":"vm.example.com","port":"443","id":"x"}`))
	for uri, want := range map[string]string{
		"vless://u@h.example.com:443?security=reality#n": "h.example.com",
		"ss://bWV0aG9kOnB3@ss.example.com:8388#n":        "ss.example.com",
		"hysteria2://p@[2001:db8::1]:443?sni=x#n":        "2001:db8::1",
		vmess:                 "vm.example.com",
		"vmess://not-base64!": "",
		"not a link":          "",
	} {
		if got := LinkHost(uri); got != want {
			t.Errorf("LinkHost(%q) = %q, want %q", uri, got, want)
		}
	}
}
