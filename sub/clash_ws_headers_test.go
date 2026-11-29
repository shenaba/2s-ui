package sub

import (
	"reflect"
	"testing"
)

func clashWsHeaders(t *testing.T, transport, tls map[string]interface{}) map[string]interface{} {
	t.Helper()
	setupSubDB(t) // ConvertToClashMeta reads the Clash flags from settings
	ob := map[string]interface{}{
		"type": "vless", "tag": "v", "server": "1.2.3.4", "server_port": float64(443),
		"uuid": "00000000-0000-4000-8000-000000000001", "transport": transport,
	}
	if tls != nil {
		ob["tls"] = tls
	}
	outbounds := []map[string]interface{}{ob}
	raw, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
	if err != nil {
		t.Fatal(err)
	}
	wsOpts, _ := firstProxy(t, raw)["ws-opts"].(map[string]interface{})
	headers, _ := wsOpts["headers"].(map[string]interface{})
	return headers
}

// A server may require any of its ws headers, and Clash used to carry the Host
// alone (upstream #1370). mihomo takes one value per header: a list gives its
// first, as a sing-box client sends.
func TestClashWsKeepsEveryHeader(t *testing.T) {
	got := clashWsHeaders(t, map[string]interface{}{"type": "ws", "headers": map[string]interface{}{
		"Host":         "own.example.com",
		"X-Auth":       "token",
		"User-Agent":   []interface{}{"ua-1", "ua-2"},
		"X-Empty-List": []interface{}{},
	}}, nil)
	want := map[string]interface{}{"Host": "own.example.com", "X-Auth": "token", "User-Agent": "ua-1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("headers = %#v, want %#v", got, want)
	}
}

// A header named "host" is the Host -- header names are case-insensitive, and
// sing-box sends it as one. It is written once as "Host", and counts as the
// transport's own, so the SNI fallback does not add a second (upstream #1368).
func TestClashWsLowercaseHostIsTheHost(t *testing.T) {
	tlsOn := map[string]interface{}{"enabled": true, "server_name": "cdn.example.com"}
	got := clashWsHeaders(t, map[string]interface{}{"type": "ws", "headers": map[string]interface{}{
		"host": "own.example.com", "X-Auth": "token",
	}}, tlsOn)
	want := map[string]interface{}{"Host": "own.example.com", "X-Auth": "token"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("headers = %#v, want %#v", got, want)
	}
	// Other headers alone still get the SNI as the Host.
	got = clashWsHeaders(t, map[string]interface{}{"type": "ws", "headers": map[string]interface{}{"X-Auth": "token"}}, tlsOn)
	if got["Host"] != "cdn.example.com" || got["X-Auth"] != "token" {
		t.Errorf("headers = %#v, want the SNI as Host next to X-Auth", got)
	}
}
