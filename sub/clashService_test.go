package sub

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"

	"github.com/sagernet/sing-box/common/tls"
	C "github.com/sagernet/sing-box/constant"

	"gopkg.in/yaml.v3"
)

// mihomo's ech-opts takes the bare base64 of the ECHConfigList. sing-box stores
// the same thing as PEM, one list entry per line, so the armor has to come off
// -- and it has to come off by content, not by position: the panel's own
// generateECHKeyPair splits a PEM that ends in a newline, so the stored list
// carries a trailing empty entry and a positional slice left "-----END ECH
// CONFIGS-----" glued to the end of the value.
func TestECHConfigBase64StripsPemArmor(t *testing.T) {
	configPem, _, err := tls.ECHKeygenDefault("example.com")
	if err != nil {
		t.Fatalf("ECHKeygenDefault: %v", err)
	}

	// Exactly what generateECHKeyPair stores.
	var stored []interface{}
	for _, line := range strings.Split(configPem, "\n") {
		stored = append(stored, line)
	}

	got := util.ECHConfigBase64(stored)
	if got == "" {
		t.Fatalf("no ech config produced from %q", configPem)
	}
	if strings.Contains(got, "-----") {
		t.Errorf("ech-opts config still carries PEM armor: %q", got)
	}
	decoded, err := base64.StdEncoding.DecodeString(got)
	if err != nil {
		t.Fatalf("ech-opts config does not decode as base64: %q: %v", got, err)
	}
	if len(decoded) == 0 {
		t.Errorf("ech-opts config decodes to nothing: %q", got)
	}
}

// A TLS block with no "enabled" key used to mean "on" here while the share-link
// builders read it as "off", so one hand-written or imported row produced a
// Clash proxy with the full TLS block and a link with none at all. It also wrote
// `tls: null`, where mihomo wants a bool.
func TestClashTlsFollowsEnabled(t *testing.T) {
	setupSubDB(t)
	tests := []struct {
		name    string
		tls     map[string]interface{}
		wantTls interface{} // nil = the key must be absent
		wantSni interface{}
	}{
		{"enabled true", map[string]interface{}{"enabled": true, "server_name": "e.com"}, true, "e.com"},
		{"enabled false", map[string]interface{}{"enabled": false, "server_name": "e.com"}, nil, nil},
		{"enabled absent", map[string]interface{}{"server_name": "e.com"}, nil, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outbounds := []map[string]interface{}{{
				"type": "trojan", "tag": "tr", "server": "e.com",
				"server_port": float64(443), "password": "pw",
				"tls": tt.tls,
			}}
			raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
			if err != nil {
				t.Fatalf("ConvertToClashMeta: %v", err)
			}
			proxy := firstProxy(t, raw)

			if got := proxy["tls"]; got != tt.wantTls {
				t.Errorf("tls = %#v, want %#v", got, tt.wantTls)
			}
			if got := proxy["sni"]; got != tt.wantSni {
				t.Errorf("sni = %#v, want %#v -- TLS params must follow the same switch", got, tt.wantSni)
			}
		})
	}
}

// The bounds check added for the empty-array case routes it to this branch
// instead of panicking, and the branch used to read both keys back
// unconditionally: a transport carrying neither produced `path: [null]` and
// `host: null`, which mihomo decodes as strings.
func TestClashHttpOptsOmitAbsentPathAndHost(t *testing.T) {
	setupSubDB(t)
	for _, transport := range []map[string]interface{}{
		{"type": "http"},
		{"type": "http", "path": []interface{}{}},
		{"type": "http", "host": []interface{}{}},
	} {
		outbounds := []map[string]interface{}{{
			"type": "vmess", "tag": "vm", "server": "e.com",
			"server_port": float64(80), "uuid": "uuid-1",
			"transport": transport,
		}}
		raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
		if err != nil {
			t.Fatalf("ConvertToClashMeta: %v", err)
		}
		opts, ok := firstProxy(t, raw)["http-opts"].(map[string]interface{})
		if !ok {
			t.Fatalf("http-opts missing for %v", transport)
		}
		for key, value := range opts {
			if value == nil {
				t.Errorf("%v: http-opts.%s is null, want the key omitted", transport, key)
			}
			if list, isList := value.([]interface{}); isList {
				for _, item := range list {
					if item == nil {
						t.Errorf("%v: http-opts.%s holds a null entry", transport, key)
					}
				}
			}
		}
	}
}

// GetOutbound assembles an outbound in Go instead of unmarshalling one, and
// GetExternalOutbounds hands that map straight to the Clash converter -- so
// every value arrives in its Go shape: a list is []string where a stored row
// gives []interface{}, a number is int where a stored row gives float64. Each
// assertion here was written for the JSON shape only and silently dropped the
// field for every external and "[node] " replica link.
//
// One table over every such field, so the next one added is caught here rather
// than in a bug report: a field that survives a stored row and vanishes from a
// pasted link is this bug, whatever its name.
func TestClashKeepsGoShapedFieldsOfExternalLinks(t *testing.T) {
	setupSubDB(t)

	tests := []struct {
		name string
		link string
		key  string
		want interface{}
	}{
		{
			// getTls fills alpn with a strings.Split.
			name: "alpn",
			link: "vless://11111111-1111-1111-1111-111111111111@e.com:443" +
				"?security=tls&sni=x.com&alpn=h2,http/1.1&type=tcp#node",
			key:  "alpn",
			want: []interface{}{"h2", "http/1.1"},
		},
		{
			// getTransport splits the host query param the same way.
			name: "http transport host",
			link: "vless://11111111-1111-1111-1111-111111111111@e.com:443" +
				"?security=tls&sni=x.com&type=http&host=a.com&path=/p#node",
			key:  "h2-opts",
			want: map[string]interface{}{"host": "a.com", "path": "/p"},
		},
		{
			// hy2 splits mport into a []string.
			name: "port hopping",
			link: "hysteria2://pw@e.com:443?sni=x.com&mport=443,20000-30000#node",
			key:  "ports",
			want: "443,20000-30000",
		},
		{
			// hy2 builds the obfs object itself, and the hysteria2 branch
			// below reads it back with a type assertion on that exact shape.
			name: "hysteria2 gecko obfs",
			link: "hysteria2://pw@e.com:443?sni=x.com&obfs=gecko&obfs-password=hunter2#node",
			key:  "obfs",
			want: "gecko",
		},
		{
			// hy runs the bandwidths through strconv.Atoi, yielding ints.
			name: "hysteria bandwidth",
			link: "hy://e.com:443?auth=a&upmbps=100&downmbps=200#node",
			key:  "up",
			want: 100,
		},
		{
			// vmess stores alter_id as an int. mihomo, unlike sing-box, still
			// speaks non-AEAD vmess, so the value has to survive.
			name: "vmess alterId",
			link: "vmess://eyJ2IjoiMiIsInBzIjoibiIsImFkZCI6ImUuY29tIiwicG9ydCI6IjQ0MyIsImlkIjoiMTExMTExMTEtMTExMS0xMTExLTExMTEtMTExMTExMTExMTExIiwiYWlkIjo2NCwibmV0IjoidGNwIiwidGxzIjoibm9uZSJ9",
			key:  "alterId",
			want: 64,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outbound, _, err := util.GetOutbound(tt.link, 0)
			if err != nil {
				t.Fatalf("GetOutbound(%q): %v", tt.link, err)
			}
			outbounds := []map[string]interface{}{*outbound}
			raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
			if err != nil {
				t.Fatalf("ConvertToClashMeta: %v", err)
			}
			got, ok := firstProxy(t, raw)[tt.key]
			if !ok {
				t.Fatalf("%s is missing from the proxy entirely:\n%s", tt.key, raw)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("%s = %#v, want %#v:\n%s", tt.key, got, tt.want, raw)
			}
		})
	}
}

// anytls was missing from the UDP default, and its own branch copied sni and
// insecure off the TLS block unconditionally: `skip-cert-verify: null` when
// insecure was unset, and both keys even with TLS off (#1291).
func TestClashAnytlsUdpAndTlsFields(t *testing.T) {
	setupSubDB(t)
	if err := database.GetDB().Create(&model.Setting{Key: "subClashUdp", Value: "true"}).Error; err != nil {
		t.Fatalf("seed setting: %v", err)
	}

	tests := []struct {
		name     string
		tls      map[string]interface{}
		wantSni  interface{} // nil = the key must be absent
		wantSkip interface{}
	}{
		{"insecure unset", map[string]interface{}{"enabled": true, "server_name": "a.com"}, "a.com", nil},
		{"insecure true", map[string]interface{}{"enabled": true, "server_name": "a.com", "insecure": true}, "a.com", true},
		{"tls off", map[string]interface{}{"enabled": false, "server_name": "a.com", "insecure": true}, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outbounds := []map[string]interface{}{{
				"type": "anytls", "tag": "at", "server": "a.com",
				"server_port": float64(443), "password": "pw",
				"tls": tt.tls,
			}}
			raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
			if err != nil {
				t.Fatalf("ConvertToClashMeta: %v", err)
			}
			proxy := firstProxy(t, raw)
			if proxy["udp"] != true {
				t.Errorf("udp = %#v with subClashUdp on, want true", proxy["udp"])
			}
			for key, want := range map[string]interface{}{"sni": tt.wantSni, "skip-cert-verify": tt.wantSkip} {
				got, present := proxy[key]
				if want == nil && present {
					t.Errorf("%s = %#v, want the key omitted", key, got)
				} else if want != nil && got != want {
					t.Errorf("%s = %#v, want %#v", key, got, want)
				}
			}
		})
	}
}

// firstProxy pulls the single generated proxy out of a rendered Clash config.
func firstProxy(t *testing.T, raw string) map[string]interface{} {
	t.Helper()
	var cfg map[string]interface{}
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("unmarshal clash config: %v", err)
	}
	proxies, _ := cfg["proxies"].([]interface{})
	if len(proxies) != 1 {
		t.Fatalf("got %d proxies, want 1:\n%s", len(proxies), raw)
	}
	proxy, ok := proxies[0].(map[string]interface{})
	if !ok {
		t.Fatalf("proxy is not a mapping:\n%s", raw)
	}
	return proxy
}

// pem.Decode is just as happy with an ECH KEYS block as with an ECH CONFIGS
// one, and generateECHKeyPair hands the operator both concatenated into one
// array while the field is a free-text textarea. Without a type check, pasting
// the wrong half published the ECH private key to every subscriber.
func TestECHConfigBase64RefusesTheKeyBlock(t *testing.T) {
	configPem, keyPem, err := tls.ECHKeygenDefault("example.com")
	if err != nil {
		t.Fatalf("ECHKeygenDefault: %v", err)
	}

	list := func(s string) []interface{} {
		out := []interface{}{}
		for _, line := range strings.Split(s, "\n") {
			out = append(out, line)
		}
		return out
	}

	if got := util.ECHConfigBase64(list(keyPem)); got != "" {
		t.Errorf("an ECH KEYS block must never reach a subscriber, got %q", got)
	}
	// The whole generator output, keys first, is what an operator pasting the
	// button's result wholesale would produce.
	if got := util.ECHConfigBase64(list(keyPem + configPem)); got != "" {
		t.Errorf("a key block in front must not be published, got %q", got)
	}
	if got := util.ECHConfigBase64(list(configPem)); got == "" {
		t.Errorf("the config block itself must still be accepted")
	}
}

// Every one of these is a shape the textarea in the TLS drawer can produce, or
// that an older row can hold.
func TestECHConfigBase64HandlesStoredShapes(t *testing.T) {
	const body = "AEb+DQBCAAAgACCcU7maLJBQY8q0VucyTJIVJ9DThF3CI8NjiSMlChH2NQAMAAEA"
	const body2 = "AQABAAIAAQADAAtleGFtcGxlLmNvbQAA"
	want := body + body2

	list := func(lines ...string) []interface{} {
		out := make([]interface{}, 0, len(lines))
		for _, l := range lines {
			out = append(out, l)
		}
		return out
	}

	pem := "-----BEGIN ECH CONFIGS-----\n" + body + "\n" + body2 + "\n-----END ECH CONFIGS-----\n"

	tests := []struct {
		name   string
		stored interface{}
		want   string
	}{
		{"wrapped body with a trailing blank", list(
			"-----BEGIN ECH CONFIGS-----", body, body2, "-----END ECH CONFIGS-----", ""), want},
		{"no trailing blank", list(
			"-----BEGIN ECH CONFIGS-----", body, body2, "-----END ECH CONFIGS-----"), want},
		{"empty list", nil, ""},
		{"not pem at all", list("just some text"), ""},
		// A list holding something that is not a string no longer panics.
		{"non-string entries", []interface{}{
			"-----BEGIN ECH CONFIGS-----", body, body2, float64(7), "-----END ECH CONFIGS-----"}, want},
		// config is Listable[string]: sing-box writes a one-element list back
		// out as a bare scalar, and an operator pasting a PEM types it as one
		// string. Both used to read as absent, and ech-opts was then left out
		// of a profile whose server requires ECH.
		{"a whole PEM in one string", pem, want},
		{"an empty string", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := util.ECHConfigBase64(tt.stored); got != tt.want {
				t.Errorf("ECHConfigBase64 = %q, want %q", got, tt.want)
			}
		})
	}
}

// The hysteria2 branch copied the obfs type and password and stopped there, so
// a gecko inbound's packet sizes never reached a Clash subscriber (#292).
// mihomo spells them obfs-min-packet-size and obfs-max-packet-size.
func TestClashHysteria2GeckoPacketSizes(t *testing.T) {
	setupSubDB(t)

	tests := []struct {
		name    string
		obfs    map[string]interface{}
		wantMin interface{} // nil = the key must be absent
		wantMax interface{}
	}{
		{
			name: "gecko with sizes",
			obfs: map[string]interface{}{
				"type": "gecko", "password": "hunter2",
				"min_packet_size": float64(100), "max_packet_size": float64(1200),
			},
			wantMin: 100, wantMax: 1200,
		},
		{
			// What a decoded link without them holds.
			name: "gecko without sizes",
			obfs: map[string]interface{}{"type": "gecko", "password": "hunter2"},
		},
		{
			name: "gecko with zero sizes",
			obfs: map[string]interface{}{
				"type": "gecko", "password": "hunter2",
				"min_packet_size": float64(0), "max_packet_size": float64(0),
			},
		},
		{
			// A row that kept the sizes after its type was switched back.
			name: "salamander ignores sizes",
			obfs: map[string]interface{}{
				"type": "salamander", "password": "hunter2",
				"min_packet_size": float64(100), "max_packet_size": float64(1200),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outbounds := []map[string]interface{}{{
				"type": "hysteria2", "tag": "hy2", "server": "e.com",
				"server_port": float64(443), "password": "pw",
				"tls":  map[string]interface{}{"enabled": true, "server_name": "e.com"},
				"obfs": tt.obfs,
			}}
			raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
			if err != nil {
				t.Fatalf("ConvertToClashMeta: %v", err)
			}
			proxy := firstProxy(t, raw)
			if proxy["obfs"] != tt.obfs["type"] || proxy["obfs-password"] != "hunter2" {
				t.Errorf("obfs = %v / %v, want %v / hunter2:\n%s",
					proxy["obfs"], proxy["obfs-password"], tt.obfs["type"], raw)
			}
			for key, want := range map[string]interface{}{
				"obfs-min-packet-size": tt.wantMin,
				"obfs-max-packet-size": tt.wantMax,
			} {
				got, ok := proxy[key]
				if want == nil {
					if ok {
						t.Errorf("%s = %#v, want it absent:\n%s", key, got, raw)
					}
					continue
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %#v, want %#v:\n%s", key, got, want, raw)
				}
			}
		})
	}
}

// An external hysteria2 link's gecko range and BBR profile reach a Clash
// subscriber. The decoder stores the sizes as int, where a stored row's are
// float64, which is why the export reads them through util.AsInt64.
func TestClashHysteria2LinkGeckoAndBBR(t *testing.T) {
	setupSubDB(t)

	out, _, err := util.GetOutbound("hy2://pw@e.com:443?sni=e.com&obfs=gecko&obfs-password=hunter2"+
		"&obfs-min-packet-size=600&obfs-max-packet-size=1400&bbr-profile=aggressive#node", 0)
	if err != nil {
		t.Fatal(err)
	}
	outbounds := []map[string]interface{}{*out}
	raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
	if err != nil {
		t.Fatalf("ConvertToClashMeta: %v", err)
	}
	proxy := firstProxy(t, raw)
	for key, want := range map[string]interface{}{
		"obfs":                 "gecko",
		"obfs-password":        "hunter2",
		"obfs-min-packet-size": 600,
		"obfs-max-packet-size": 1400,
		"bbr-profile":          "aggressive",
	} {
		if got := proxy[key]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %#v, want %#v:\n%s", key, got, want, raw)
		}
	}

	// No profile, no key: mihomo's own default stays in charge.
	outbounds = []map[string]interface{}{{
		"type": "hysteria2", "tag": "hy2", "server": "e.com",
		"server_port": float64(443), "password": "pw",
		"tls": map[string]interface{}{"enabled": true, "server_name": "e.com"},
	}}
	raw, err = (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
	if err != nil {
		t.Fatalf("ConvertToClashMeta: %v", err)
	}
	if got, ok := firstProxy(t, raw)["bbr-profile"]; ok {
		t.Errorf("bbr-profile = %#v with none set:\n%s", got, raw)
	}
}

func TestHysteria2EmptyPortsOmittedFromClash(t *testing.T) {
	setupSubDB(t)
	outbounds := []map[string]interface{}{{
		"type": "hysteria2", "tag": "hy2", "server": "example.org",
		"server_port": float64(443), "server_ports": []any{}, "password": "pw",
		"tls": map[string]interface{}{"enabled": true},
	}}
	raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
	if err != nil {
		t.Fatal(err)
	}
	if ports, ok := firstProxy(t, raw)["ports"]; ok {
		t.Fatalf("empty port list produced ports = %#v", ports)
	}
}

// util repeats the two obfs type names instead of importing sing-box for them.
// This is where a rename upstream would show.
func TestHysteria2ObfsTypesMatchSingBox(t *testing.T) {
	if util.Hysteria2ObfsSalamander != C.Hysteria2ObfsTypeSalamander {
		t.Errorf("salamander = %q, sing-box has %q", util.Hysteria2ObfsSalamander, C.Hysteria2ObfsTypeSalamander)
	}
	if util.Hysteria2ObfsGecko != C.Hysteria2ObfsTypeGecko {
		t.Errorf("gecko = %q, sing-box has %q", util.Hysteria2ObfsGecko, C.Hysteria2ObfsTypeGecko)
	}
}

// With no config the client looks ECH up in DNS only under an explicit
// query_server_name; a config that does not convert leaves ech-opts out whole.
func TestClashEchOpts(t *testing.T) {
	configPem, keyPem, err := tls.ECHKeygenDefault("public.example.com")
	if err != nil {
		t.Fatalf("ECHKeygenDefault: %v", err)
	}
	lines := func(s string) []interface{} {
		var out []interface{}
		for _, l := range strings.Split(s, "\n") {
			out = append(out, l)
		}
		return out
	}
	cases := []struct {
		name string
		ech  map[string]interface{}
		want map[string]interface{} // nil = no ech-opts
	}{
		{"config", map[string]interface{}{"enabled": true, "config": lines(configPem), "query_server_name": "q.example.com"},
			map[string]interface{}{"enable": true, "config": util.ECHConfigBase64(lines(configPem))}},
		{"query name only", map[string]interface{}{"enabled": true, "query_server_name": "q.example.com"},
			map[string]interface{}{"enable": true, "query-server-name": "q.example.com"}},
		// Neither: ECH is left to the server's tolerance of plain TLS rather
		// than a DNS lookup that a key_path or config_path row cannot answer.
		{"neither", map[string]interface{}{"enabled": true}, nil},
		{"config_path only", map[string]interface{}{"enabled": true, "config_path": "/etc/ech.pem"}, nil},
		{"key pasted as config", map[string]interface{}{"enabled": true, "config": lines(keyPem)}, nil},
		{"off", map[string]interface{}{"enabled": false, "config": lines(configPem)}, nil},
	}
	for _, tc := range cases {
		outbounds := []map[string]interface{}{{
			"type": "trojan", "tag": "tr", "server": "e.com", "server_port": float64(443), "password": "pw",
			"tls": map[string]interface{}{"enabled": true, "server_name": "e.com", "ech": tc.ech},
		}}
		raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
		if err != nil {
			t.Fatalf("%s: ConvertToClashMeta: %v", tc.name, err)
		}
		got, _ := firstProxy(t, raw)["ech-opts"].(map[string]interface{})
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: ech-opts = %#v, want %#v", tc.name, got, tc.want)
		}
	}
}

func TestClashVlessEncryption(t *testing.T) {
	const enc = "mlkem768x25519plus.native.0rtt.AAAA"
	outbounds := []map[string]interface{}{{
		"type": "vless", "tag": "v", "server": "e.com", "server_port": float64(443),
		"uuid": "00000000-0000-4000-8000-000000000001", "encryption": enc,
	}}
	raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
	if err != nil {
		t.Fatalf("ConvertToClashMeta: %v", err)
	}
	if got := firstProxy(t, raw)["encryption"]; got != enc {
		t.Errorf("encryption = %v, want %q", got, enc)
	}
}

// Clash reads the Host through the same helper as links and the JSON
// subscription: the transport's own, else the SNI under TLS, never an empty one.
func TestClashWsHostFollowsSharedRule(t *testing.T) {
	tlsOn := map[string]interface{}{"enabled": true, "server_name": "cdn.example.com"}
	for _, tc := range []struct {
		name      string
		transport map[string]interface{}
		tls       map[string]interface{}
		want      interface{}
	}{
		{"own header", map[string]interface{}{"type": "ws", "headers": map[string]interface{}{"Host": "own.example.com"}}, tlsOn, "own.example.com"},
		{"header list", map[string]interface{}{"type": "ws", "headers": map[string]interface{}{"Host": []interface{}{"list.example.com"}}}, tlsOn, "list.example.com"},
		{"empty header", map[string]interface{}{"type": "ws", "headers": map[string]interface{}{"Host": ""}}, tlsOn, "cdn.example.com"},
		{"httpupgrade host", map[string]interface{}{"type": "httpupgrade", "host": "hu.example.com"}, tlsOn, "hu.example.com"},
		{"sni fallback", map[string]interface{}{"type": "ws"}, tlsOn, "cdn.example.com"},
		{"no tls", map[string]interface{}{"type": "ws"}, nil, nil},
	} {
		ob := map[string]interface{}{
			"type": "vless", "tag": "v", "server": "1.2.3.4", "server_port": float64(443),
			"uuid": "00000000-0000-4000-8000-000000000001", "transport": tc.transport,
		}
		if tc.tls != nil {
			ob["tls"] = tc.tls
		}
		outbounds := []map[string]interface{}{ob}
		raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		wsOpts, _ := firstProxy(t, raw)["ws-opts"].(map[string]interface{})
		headers, _ := wsOpts["headers"].(map[string]interface{})
		if got := headers["Host"]; got != tc.want {
			t.Errorf("%s: Host = %#v, want %#v", tc.name, got, tc.want)
		}
	}
}

// An external vless Reality link's support-x25519mlkem768 reaches the Clash
// proxy's reality-opts (#346); a link without it keeps the output it had.
func TestClashExternalRealityMLKEM(t *testing.T) {
	setupSubDB(t)
	const base = "vless://00000000-0000-4000-8000-000000000001@192.0.2.1:443?security=reality&pbk=pk&sid=a1&sni=example.com&fp=chrome&flow=xtls-rprx-vision"
	for _, tc := range []struct {
		name, query string
		want        interface{} // nil = the key must be absent
	}{
		{"absent", "", nil},
		{"true", "&support-x25519mlkem768=true", true},
		{"false", "&support-x25519mlkem768=false", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal([]Link{{Type: "external", Uri: base + tc.query + "#reality"}})
			if err != nil {
				t.Fatal(err)
			}
			links := json.RawMessage(raw)
			outbounds, _ := (&LinkService{}).GetExternalOutboundsForClash(&links)
			if len(outbounds) != 1 {
				t.Fatalf("got %d outbounds, want 1", len(outbounds))
			}
			yamlOut, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
			if err != nil {
				t.Fatalf("ConvertToClashMeta: %v", err)
			}
			opts, ok := firstProxy(t, yamlOut)["reality-opts"].(map[string]interface{})
			if !ok {
				t.Fatal("reality-opts missing")
			}
			if opts["public-key"] != "pk" || opts["short-id"] != "a1" {
				t.Errorf("reality-opts lost its keys: %v", opts)
			}
			got, present := opts["support-x25519mlkem768"]
			if tc.want == nil {
				if present {
					t.Errorf("support-x25519mlkem768 = %v, want it absent", got)
				}
			} else if got != tc.want {
				t.Errorf("support-x25519mlkem768 = %v, want %v", got, tc.want)
			}
		})
	}
}

// This panel's own Reality inbounds are served to mihomo with the ML-KEM key
// share kept (#346): their server is the embedded sing-box, which handles it.
// An external link (a replica's included) keeps saying for itself, and the
// sing-box JSON subscription never carries the field, which sing-box refuses.
// seedRealityTls stores a Tls record serving Reality with the given client
// public key: the record util.OwnRealityPublicKey reads "this panel's own
// key" from, for the Clash export and the share links alike.
func seedRealityTls(t *testing.T, key string) uint {
	t.Helper()
	row := model.Tls{
		Name:   "reality-" + key,
		Server: json.RawMessage(`{"enabled":true,"server_name":"www.cloudflare.com","reality":{"enabled":true,"private_key":"x","short_id":["a1"]}}`),
		Client: json.RawMessage(`{"reality":{"public_key":"` + key + `"}}`),
	}
	if err := database.GetDB().Create(&row).Error; err != nil {
		t.Fatalf("seed tls: %v", err)
	}
	return row.Id
}

func TestClashLocalRealityMLKEM(t *testing.T) {
	setupSubDB(t)
	db := database.GetDB()

	outJson := func(server string, reality bool) json.RawMessage {
		tls := `{"enabled":true,"server_name":"www.cloudflare.com"}`
		if reality {
			tls = `{"enabled":true,"reality":{"enabled":true,"public_key":"pk","short_id":"a1"},"server_name":"www.cloudflare.com"}`
		}
		return json.RawMessage(`{"type":"vless","tag":"` + server + `","server":"` + server + `","server_port":443,"tls":` + tls + `}`)
	}
	var ids []uint
	for _, in := range []struct {
		server  string
		reality bool
	}{{"reality.example.com", true}, {"tls.example.com", false}} {
		row := &model.Inbound{
			Type: "vless", Tag: in.server, Addrs: json.RawMessage(`[]`),
			OutJson: outJson(in.server, in.reality), Options: json.RawMessage(`{}`),
		}
		if in.reality {
			row.TlsId = seedRealityTls(t, "pk")
		}
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("seed inbound: %v", err)
		}
		ids = append(ids, row.Id)
	}
	inbounds, _ := json.Marshal(ids)
	links, _ := json.Marshal([]Link{{Type: "external", Remark: "ext", Uri: replicaLink}})
	if err := db.Create(&model.Client{
		Enable: true, Name: "submlkem", Config: json.RawMessage(clientVlessConfig),
		Inbounds: json.RawMessage(inbounds), Links: json.RawMessage(links),
	}).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}

	raw, _, err := (&ClashService{}).GetClash("submlkem")
	if err != nil {
		t.Fatalf("GetClash: %v", err)
	}
	var cfg map[string]interface{}
	if err := yaml.Unmarshal([]byte(*raw), &cfg); err != nil {
		t.Fatalf("unmarshal clash config: %v", err)
	}
	seen := map[string]bool{}
	for _, item := range cfg["proxies"].([]interface{}) {
		proxy := item.(map[string]interface{})
		server, _ := proxy["server"].(string)
		seen[server] = true
		opts, hasReality := proxy["reality-opts"].(map[string]interface{})
		got, present := opts["support-x25519mlkem768"]
		switch server {
		case "reality.example.com":
			if !hasReality || got != true {
				t.Errorf("local reality proxy: reality-opts = %v, want support-x25519mlkem768: true", opts)
			}
		case "tls.example.com":
			if hasReality {
				t.Errorf("local tls proxy grew reality-opts: %v", opts)
			}
		case "jp.example.com":
			if present {
				t.Errorf("external link without the parameter got support-x25519mlkem768 = %v", got)
			}
		}
	}
	for _, server := range []string{"reality.example.com", "tls.example.com", "jp.example.com"} {
		if !seen[server] {
			t.Errorf("no proxy for %s:\n%s", server, *raw)
		}
	}

	jsonRaw, _, err := (&JsonService{}).GetJson("submlkem", "json")
	if err != nil {
		t.Fatalf("GetJson: %v", err)
	}
	if strings.Contains(*jsonRaw, util.RealityMLKEMKey) {
		t.Errorf("%s reached the sing-box JSON subscription:\n%s", util.RealityMLKEMKey, *jsonRaw)
	}
}

// A subscription address that overrides the reality block with another
// server's key is some other REALITY server, not the embedded sing-box, so it
// keeps mihomo's default (#346). One that keeps the inbound's key -- no
// override, or only a different short_id -- is still this panel's server.
func TestClashLocalRealityMLKEMAddressOverride(t *testing.T) {
	setupSubDB(t)
	db := database.GetDB()

	row := &model.Inbound{
		Type: "vless", Tag: "reality-in", TlsId: seedRealityTls(t, "own"),
		OutJson: json.RawMessage(`{"type":"vless","tag":"reality-in","server":"base.example.com","server_port":443,` +
			`"tls":{"enabled":true,"reality":{"enabled":true,"public_key":"own","short_id":"a1"},"server_name":"www.cloudflare.com"}}`),
		Addrs: json.RawMessage(`[` +
			`{"server":"plain.example.com","server_port":443,"remark":"-plain"},` +
			`{"server":"relay.example.com","server_port":443,"remark":"-relay","tls":{"enabled":true,"reality":{"enabled":true,"public_key":"relay","short_id":"b2"}}},` +
			`{"server":"sid.example.com","server_port":443,"remark":"-sid","tls":{"enabled":true,"reality":{"enabled":true,"public_key":"own","short_id":"c3"}}}` + `,` +
			// What the address form saves after only a short_id was typed.
			`{"server":"blank.example.com","server_port":443,"remark":"-blank","tls":{"enabled":true,"reality":{"enabled":true,"public_key":"","short_id":"d4"}}}` +
			`]`),
		Options: json.RawMessage(`{}`),
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("seed inbound: %v", err)
	}
	if err := db.Create(&model.Client{
		Enable: true, Name: "submlkemaddr", Config: json.RawMessage(clientVlessConfig),
		Inbounds: json.RawMessage(fmt.Sprintf(`[%d]`, row.Id)), Links: json.RawMessage(`[]`),
	}).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}

	raw, _, err := (&ClashService{}).GetClash("submlkemaddr")
	if err != nil {
		t.Fatalf("GetClash: %v", err)
	}
	var cfg map[string]interface{}
	if err := yaml.Unmarshal([]byte(*raw), &cfg); err != nil {
		t.Fatalf("unmarshal clash config: %v", err)
	}
	want := map[string]interface{}{"plain.example.com": true, "relay.example.com": nil, "sid.example.com": true, "blank.example.com": true}
	seen := 0
	for _, item := range cfg["proxies"].([]interface{}) {
		proxy := item.(map[string]interface{})
		server, _ := proxy["server"].(string)
		w, known := want[server]
		if !known {
			continue
		}
		seen++
		opts, _ := proxy["reality-opts"].(map[string]interface{})
		if server == "blank.example.com" && (opts["public-key"] != "own" || opts["short-id"] != "d4") {
			t.Errorf("an address that set only its short_id lost the inbound's key: %v", opts)
		}
		got, present := opts["support-x25519mlkem768"]
		if w == nil && present {
			t.Errorf("%s (another server's key): support-x25519mlkem768 = %v, want it absent", server, got)
		}
		if w != nil && got != w {
			t.Errorf("%s: reality-opts = %v, want support-x25519mlkem768: %v", server, opts, w)
		}
	}
	if seen != len(want) {
		t.Fatalf("got %d of %d address proxies:\n%s", seen, len(want), *raw)
	}
}

// With subRealityMLKEM off, a local Reality inbound goes back to mihomo's own
// default -- no support-x25519mlkem768 -- while an external link that asks for
// it still says so.
func TestClashLocalRealityMLKEMSettingOff(t *testing.T) {
	setupSubDB(t)
	db := database.GetDB()
	if err := db.Create(&model.Setting{Key: "subRealityMLKEM", Value: "false"}).Error; err != nil {
		t.Fatalf("seed setting: %v", err)
	}
	row := &model.Inbound{
		Type: "vless", Tag: "reality-in", TlsId: seedRealityTls(t, "own"), Addrs: json.RawMessage(`[]`), Options: json.RawMessage(`{}`),
		OutJson: json.RawMessage(`{"type":"vless","tag":"reality-in","server":"local.example.com","server_port":443,` +
			`"tls":{"enabled":true,"reality":{"enabled":true,"public_key":"own","short_id":"a1"},"server_name":"www.cloudflare.com"}}`),
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("seed inbound: %v", err)
	}
	links, _ := json.Marshal([]Link{{Type: "external", Remark: "ext", Uri: strings.Replace(replicaLink, "#", "&support-x25519mlkem768=true#", 1)}})
	if err := db.Create(&model.Client{
		Enable: true, Name: "submlkemoff", Config: json.RawMessage(clientVlessConfig),
		Inbounds: json.RawMessage(fmt.Sprintf(`[%d]`, row.Id)), Links: json.RawMessage(links),
	}).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}

	raw, _, err := (&ClashService{}).GetClash("submlkemoff")
	if err != nil {
		t.Fatalf("GetClash: %v", err)
	}
	var cfg map[string]interface{}
	if err := yaml.Unmarshal([]byte(*raw), &cfg); err != nil {
		t.Fatalf("unmarshal clash config: %v", err)
	}
	seen := 0
	for _, item := range cfg["proxies"].([]interface{}) {
		proxy := item.(map[string]interface{})
		opts, _ := proxy["reality-opts"].(map[string]interface{})
		got, present := opts["support-x25519mlkem768"]
		switch proxy["server"] {
		case "local.example.com":
			seen++
			if present {
				t.Errorf("setting off, local proxy still has support-x25519mlkem768 = %v", got)
			}
		case "jp.example.com":
			seen++
			if got != true {
				t.Errorf("external link's own parameter lost with the setting off: %v", opts)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("got %d of 2 proxies:\n%s", seen, *raw)
	}
}

// A node replica is built from the same rows as a local inbound since #336,
// but its Reality server is the node's, of a version not known here: its Clash
// proxy keeps mihomo's default (#346).
func TestClashNodeReplicaRealityNotMarked(t *testing.T) {
	setupSubDB(t)
	seedNodeReplicaClient(t, "subreplicamlkem")

	raw, _, err := (&ClashService{}).GetClash("subreplicamlkem")
	if err != nil {
		t.Fatalf("GetClash: %v", err)
	}
	var cfg map[string]interface{}
	if err := yaml.Unmarshal([]byte(*raw), &cfg); err != nil {
		t.Fatalf("unmarshal clash config: %v", err)
	}
	seen := false
	for _, item := range cfg["proxies"].([]interface{}) {
		proxy := item.(map[string]interface{})
		if proxy["server"] != "jp.example.com" {
			continue
		}
		seen = true
		opts, _ := proxy["reality-opts"].(map[string]interface{})
		if opts["public-key"] != "pk" {
			t.Errorf("replica proxy lost its reality-opts: %v", opts)
		}
		if got, present := opts["support-x25519mlkem768"]; present {
			t.Errorf("replica proxy got support-x25519mlkem768 = %v", got)
		}
	}
	if !seen {
		t.Fatalf("no replica proxy:\n%s", *raw)
	}
}

// A node replica that shares this panel's Reality keypair -- a cloned config,
// common in a cluster -- is still the node's server: since #336 it sits in the
// same list as the local inbounds, so the decision is made per entry, by where
// it came from, not by key (#346). A local rider dialing through the replica
// handshakes with its own, local server, and is marked.
func TestClashRealityMLKEMReplicaSharingTheKey(t *testing.T) {
	setupSubDB(t)
	db := database.GetDB()
	node := model.Node{Name: "jp2", Enable: true}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	replica := &model.Inbound{
		Type: "vless", Tag: "vless-node", NodeId: &node.Id,
		Addrs: json.RawMessage(`[]`), OutJson: json.RawMessage(replicaOutJson), Options: json.RawMessage(`{}`),
	}
	pkTls := seedRealityTls(t, "pk")
	local := &model.Inbound{
		Type: "vless", Tag: "vless-local", TlsId: pkTls, Addrs: json.RawMessage(`[]`), Options: json.RawMessage(`{}`),
		// The replica's key ("pk") on purpose.
		OutJson: json.RawMessage(`{"type":"vless","tag":"vless-local","server":"local.example.com","server_port":443,` +
			`"tls":{"enabled":true,"reality":{"enabled":true,"public_key":"pk","short_id":"a1"},"server_name":"www.cloudflare.com"}}`),
	}
	rider := &model.Inbound{
		Type: "vless", Tag: "vless-rider", TlsId: pkTls, Addrs: json.RawMessage(`[]`), Options: json.RawMessage(`{}`),
		OutJson: json.RawMessage(`{"type":"vless","tag":"vless-rider","server":"rider.example.com","server_port":443,"detour":"vless-node",` +
			`"tls":{"enabled":true,"reality":{"enabled":true,"public_key":"pk","short_id":"a1"},"server_name":"www.cloudflare.com"}}`),
	}
	for _, in := range []*model.Inbound{replica, local, rider} {
		if err := db.Create(in).Error; err != nil {
			t.Fatalf("seed inbound: %v", err)
		}
	}
	if err := db.Create(&model.Client{
		Enable: true, Name: "subsamekey", Config: json.RawMessage(clientVlessConfig),
		Inbounds: json.RawMessage(fmt.Sprintf(`[%d,%d,%d]`, replica.Id, local.Id, rider.Id)), Links: json.RawMessage(`[]`),
	}).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}

	raw, _, err := (&ClashService{}).GetClash("subsamekey")
	if err != nil {
		t.Fatalf("GetClash: %v", err)
	}
	var cfg map[string]interface{}
	if err := yaml.Unmarshal([]byte(*raw), &cfg); err != nil {
		t.Fatalf("unmarshal clash config: %v", err)
	}
	want := map[string]bool{"jp.example.com": false, "local.example.com": true}
	marked := map[string]bool{}
	riders := 0
	for _, item := range cfg["proxies"].([]interface{}) {
		proxy := item.(map[string]interface{})
		opts, _ := proxy["reality-opts"].(map[string]interface{})
		on := opts["support-x25519mlkem768"] == true
		// The rider's copy dials the replica's address through dialer-proxy
		// and keeps its own TLS; tell it apart by the proxy it rides.
		if _, rides := proxy["dialer-proxy"]; rides {
			riders++
			if !on {
				t.Errorf("local rider not marked: %v", proxy)
			}
			continue
		}
		server, _ := proxy["server"].(string)
		marked[server] = on
	}
	for server, w := range want {
		if got, ok := marked[server]; !ok || got != w {
			t.Errorf("%s: marked = %v (present %v), want %v\n%s", server, got, ok, w, *raw)
		}
	}
	if riders == 0 {
		t.Errorf("no rider proxy:\n%s", *raw)
	}
}

// A replica riding a local Reality inbound dials through it but handshakes
// with the node's own server: the mark follows the rider's origin, not the
// target's, so the rider stays unmarked while the local target is marked
// (#346).
func TestClashRealityMLKEMReplicaRidesLocal(t *testing.T) {
	setupSubDB(t)
	db := database.GetDB()
	node := model.Node{Name: "jp2", Enable: true}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	local := &model.Inbound{
		Type: "vless", Tag: "vless-local", TlsId: seedRealityTls(t, "pk"), Addrs: json.RawMessage(`[]`), Options: json.RawMessage(`{}`),
		OutJson: json.RawMessage(`{"type":"vless","tag":"vless-local","server":"local.example.com","server_port":443,` +
			`"tls":{"enabled":true,"reality":{"enabled":true,"public_key":"pk","short_id":"a1"},"server_name":"www.cloudflare.com"}}`),
	}
	riderOut := strings.Replace(replicaOutJson, `"transport":{}`, `"transport":{},"detour":"vless-local"`, 1)
	replica := &model.Inbound{
		Type: "vless", Tag: "vless-node", NodeId: &node.Id,
		Addrs: json.RawMessage(`[]`), OutJson: json.RawMessage(riderOut), Options: json.RawMessage(`{}`),
	}
	for _, in := range []*model.Inbound{local, replica} {
		if err := db.Create(in).Error; err != nil {
			t.Fatalf("seed inbound: %v", err)
		}
	}
	if err := db.Create(&model.Client{
		Enable: true, Name: "subriderlocal", Config: json.RawMessage(clientVlessConfig),
		Inbounds: json.RawMessage(fmt.Sprintf(`[%d,%d]`, local.Id, replica.Id)), Links: json.RawMessage(`[]`),
	}).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}

	raw, _, err := (&ClashService{}).GetClash("subriderlocal")
	if err != nil {
		t.Fatalf("GetClash: %v", err)
	}
	var cfg map[string]interface{}
	if err := yaml.Unmarshal([]byte(*raw), &cfg); err != nil {
		t.Fatalf("unmarshal clash config: %v", err)
	}
	var sawTarget, sawRider bool
	for _, item := range cfg["proxies"].([]interface{}) {
		proxy := item.(map[string]interface{})
		opts, _ := proxy["reality-opts"].(map[string]interface{})
		on := opts["support-x25519mlkem768"] == true
		if _, rides := proxy["dialer-proxy"]; rides {
			sawRider = true
			if on {
				t.Errorf("replica rider marked through its local target: %v", proxy)
			}
			continue
		}
		if proxy["server"] == "local.example.com" {
			sawTarget = true
			if !on {
				t.Errorf("local target not marked: %v", proxy)
			}
		}
	}
	if !sawTarget || !sawRider {
		t.Fatalf("want the local target and the replica rider, got:\n%s", *raw)
	}
}

// The Clash export and the share links take "this panel's own key" from the
// same place, the inbound's Tls record. An out_json that still names the key
// from before a rotation is not taken for it: that proxy would hand mihomo a
// key the server no longer has.
func TestClashRealityMLKEMStaleOutJsonKey(t *testing.T) {
	setupSubDB(t)
	db := database.GetDB()
	row := &model.Inbound{
		Type: "vless", Tag: "rotated", TlsId: seedRealityTls(t, "new"), Addrs: json.RawMessage(`[]`), Options: json.RawMessage(`{}`),
		OutJson: json.RawMessage(`{"type":"vless","tag":"rotated","server":"local.example.com","server_port":443,` +
			`"tls":{"enabled":true,"reality":{"enabled":true,"public_key":"old","short_id":"a1"},"server_name":"www.cloudflare.com"}}`),
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("seed inbound: %v", err)
	}
	if err := db.Create(&model.Client{
		Enable: true, Name: "substale", Config: json.RawMessage(clientVlessConfig),
		Inbounds: json.RawMessage(fmt.Sprintf(`[%d]`, row.Id)), Links: json.RawMessage(`[]`),
	}).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}
	raw, _, err := (&ClashService{}).GetClash("substale")
	if err != nil {
		t.Fatalf("GetClash: %v", err)
	}
	opts, _ := firstProxy(t, *raw)["reality-opts"].(map[string]interface{})
	if got, present := opts["support-x25519mlkem768"]; present {
		t.Errorf("a proxy carrying a key the Tls record no longer names was marked: %v (%v)", got, opts)
	}
}

// Mihomo evaluates dns.nameserver-policy entries in declaration order.
// Round-tripping subClashExt through map[string]interface{} and yaml.Marshal
// sorted every YAML mapping alphabetically, putting "rule-set:fakeipfilter_!cn"
// ahead of "rule-set:fakeipfilter_cn" ('!' < 'c') and moving
// "rule-set:local_domains" after both ('l' > 'f').
func TestClashPreservesNameserverPolicyOrder(t *testing.T) {
	setupSubDB(t)

	const template = `mode: rule
dns:
  enable: true
  nameserver-policy:
    "use-application-dns.net": "rcode://name_error"
    "rule-set:local_domains":
      - "https://dns.alidns.com/dns-query"
    "rule-set:fakeipfilter_cn":
      - "https://dns.alidns.com/dns-query"
    "rule-set:fakeipfilter_!cn":
      - "https://8.8.8.8/dns-query#Proxy"
    "+.cn":
      - "https://dns.alidns.com/dns-query"
proxies:
  - {name: static-node, type: socks5, server: 192.0.2.9, port: 1080}
proxy-groups:
  - name: Custom
    type: select
    proxies: [missing-node, generated-node, static-node]
rules:
  - DOMAIN-SUFFIX,gone.example,missing-node
  - DOMAIN-SUFFIX,keep.example,Custom
  - MATCH,Proxy
sub-rules:
  zeta:
    - DOMAIN,gone.example,missing-node
    - MATCH,Custom
  alpha:
    - MATCH,DIRECT
`

	outbounds := []map[string]interface{}{{
		"type": "trojan", "tag": "generated-node",
		"server": "192.0.2.1", "server_port": float64(443), "password": "secret",
	}}
	raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, template)
	if err != nil {
		t.Fatalf("ConvertToClashMeta: %v", err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal rendered YAML into yaml.Node: %v\n%s", err, raw)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		t.Fatalf("rendered YAML root is not a mapping:\n%s", raw)
	}
	root := doc.Content[0]

	mappingKeys := func(n *yaml.Node) []string {
		if n == nil || n.Kind != yaml.MappingNode {
			return nil
		}
		keys := make([]string, 0, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			keys = append(keys, n.Content[i].Value)
		}
		return keys
	}

	findYAMLMappingValue := func(mapping *yaml.Node, key string) *yaml.Node {
		t.Helper()
		for i := 0; i < len(mapping.Content); i += 2 {
			if mapping.Content[i].Value == key {
				return mapping.Content[i+1]
			}
		}
		t.Fatalf("missing key %s", key)
		return nil
	}
	dnsNode := findYAMLMappingValue(root, "dns")
	policyNode := findYAMLMappingValue(dnsNode, "nameserver-policy")
	gotPolicyKeys := mappingKeys(policyNode)
	wantPolicyKeys := []string{
		"use-application-dns.net",
		"rule-set:local_domains",
		"rule-set:fakeipfilter_cn",
		"rule-set:fakeipfilter_!cn",
		"+.cn",
	}
	if !reflect.DeepEqual(gotPolicyKeys, wantPolicyKeys) {
		t.Errorf("dns.nameserver-policy key order = %v, want %v\nrendered:\n%s", gotPolicyKeys, wantPolicyKeys, raw)
	}

	gotSubRuleKeys := mappingKeys(findYAMLMappingValue(root, "sub-rules"))
	wantSubRuleKeys := []string{"zeta", "alpha"}
	if !reflect.DeepEqual(gotSubRuleKeys, wantSubRuleKeys) {
		t.Errorf("sub-rules key order = %v, want %v\nrendered:\n%s", gotSubRuleKeys, wantSubRuleKeys, raw)
	}

	// Verify proxies, proxy-groups, rules, and sub-rules were still properly merged and pruned.
	var cfg struct {
		Proxies []struct {
			Name string `yaml:"name"`
		} `yaml:"proxies"`
		Groups []struct {
			Name    string   `yaml:"name"`
			Proxies []string `yaml:"proxies"`
		} `yaml:"proxy-groups"`
		Rules    []string            `yaml:"rules"`
		SubRules map[string][]string `yaml:"sub-rules"`
	}
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("unmarshal rendered YAML: %v", err)
	}

	gotProxies := make([]string, 0, len(cfg.Proxies))
	for _, p := range cfg.Proxies {
		gotProxies = append(gotProxies, p.Name)
	}
	if !reflect.DeepEqual(gotProxies, []string{"static-node", "generated-node"}) {
		t.Errorf("proxies = %v, want [static-node generated-node]", gotProxies)
	}

	var customGroup []string
	for _, g := range cfg.Groups {
		if g.Name == "Custom" {
			customGroup = g.Proxies
		}
	}
	if !reflect.DeepEqual(customGroup, []string{"generated-node", "static-node"}) {
		t.Errorf("Custom group proxies = %v, want [generated-node static-node]", customGroup)
	}

	wantRules := []string{"DOMAIN-SUFFIX,keep.example,Custom", "MATCH,Proxy"}
	if !reflect.DeepEqual(cfg.Rules, wantRules) {
		t.Errorf("rules = %v, want %v", cfg.Rules, wantRules)
	}
	if !reflect.DeepEqual(cfg.SubRules["zeta"], []string{"MATCH,Custom"}) {
		t.Errorf("sub-rules.zeta = %v, want [MATCH,Custom]", cfg.SubRules["zeta"])
	}
	if !reflect.DeepEqual(cfg.SubRules["alpha"], []string{"MATCH,DIRECT"}) {
		t.Errorf("sub-rules.alpha = %v, want [MATCH,DIRECT]", cfg.SubRules["alpha"])
	}
}

func TestClashTemplateAliasAcrossRewrittenKeys(t *testing.T) {
	setupSubDB(t)
	const template = `# internal note
mode: rule
rules: &common
  - DOMAIN,missing.example,missing
  - MATCH,DIRECT
sub-rules:
  first: *common
  second: *common
proxies:
  - name: static
    type: socks5
    server: &addr 192.0.2.9
    port: 1080
hosts:
  static.example: *addr
`
	raw, err := (&ClashService{}).ConvertToClashMeta(&[]map[string]interface{}{}, template)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "internal note") {
		t.Error("template comments reached the subscriber")
	}
	var cfg struct {
		Hosts    map[string]string
		SubRules map[string][]string `yaml:"sub-rules"`
	}
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("rendered template has a dangling alias: %v", err)
	}
	if cfg.Hosts["static.example"] != "192.0.2.9" || !reflect.DeepEqual(cfg.SubRules["first"], []string{"MATCH,DIRECT"}) || !reflect.DeepEqual(cfg.SubRules["first"], cfg.SubRules["second"]) {
		t.Fatalf("unexpected alias expansion: %+v", cfg)
	}
}
