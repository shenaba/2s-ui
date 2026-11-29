package util

import "testing"

// A naive link's insecure= and alpn= name what sing-box's naive outbound
// refuses to be built with, so an import that honoured them made an outbound
// that could not start. The SNI is still read.
func TestNaiveLinkImportDropsUnsupportedTls(t *testing.T) {
	out, _, err := GetOutbound("naive+https://u:p@example.com:443?peer=sni.example.com&insecure=1&alpn=h2,http/1.1#n", 0)
	if err != nil {
		t.Fatal(err)
	}
	tls, _ := (*out)["tls"].(map[string]interface{})
	if tls["server_name"] != "sni.example.com" {
		t.Errorf("server_name = %v, want the peer", tls["server_name"])
	}
	for _, refused := range []string{"insecure", "alpn"} {
		if _, ok := tls[refused]; ok {
			t.Errorf("tls.%s was imported onto a naive outbound: %v", refused, tls)
		}
	}
}
