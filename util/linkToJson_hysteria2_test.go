package util

import (
	"reflect"
	"testing"
)

// A gecko link's padding range is carried onto the outbound when sing-quic
// would accept it, and left out entirely when it would not: the client then
// pads to its core's default range and still connects, where a refused range
// would fail the subscriber's whole config.
func TestHysteria2LinkGeckoPacketSizes(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  map[string]interface{} // the obfs sizes expected, nil = none
	}{
		{"none", "", nil},
		{"both", "&obfs-min-packet-size=600&obfs-max-packet-size=1400",
			map[string]interface{}{"min_packet_size": 600, "max_packet_size": 1400}},
		{"min only, under the default max", "&obfs-min-packet-size=800",
			map[string]interface{}{"min_packet_size": 800}},
		{"max only, over the default min", "&obfs-max-packet-size=2048",
			map[string]interface{}{"max_packet_size": 2048}},
		{"zero is unset", "&obfs-min-packet-size=0&obfs-max-packet-size=0", nil},

		// What sing-quic refuses, after it fills in the defaults.
		{"min over the default max", "&obfs-min-packet-size=1500", nil},
		{"max under the default min", "&obfs-max-packet-size=100", nil},
		{"min over max", "&obfs-min-packet-size=900&obfs-max-packet-size=800", nil},
		{"max over the wire limit", "&obfs-max-packet-size=4096", nil},
		{"negative", "&obfs-min-packet-size=-1", nil},
		{"not a number", "&obfs-min-packet-size=big&obfs-max-packet-size=1400", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, _, err := GetOutbound("hy2://pw@192.0.2.1:443?obfs=gecko&obfs-password=fixture"+tt.query+"#n", 0)
			if err != nil {
				t.Fatal(err)
			}
			obfs, _ := (*out)["obfs"].(map[string]interface{})
			if obfs["type"] != "gecko" || obfs["password"] != "fixture" {
				t.Fatalf("obfs = %v, want gecko with its password", obfs)
			}
			got := map[string]interface{}{}
			for _, key := range []string{"min_packet_size", "max_packet_size"} {
				if v, ok := obfs[key]; ok {
					got[key] = v
				}
			}
			want := tt.want
			if want == nil {
				want = map[string]interface{}{}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("sizes = %v, want %v", got, want)
			}
		})
	}

	// Salamander has no padding range; sizes on its link are ignored.
	out, _, err := GetOutbound("hy2://pw@192.0.2.1:443?obfs=salamander&obfs-password=fixture&obfs-min-packet-size=600#n", 0)
	if err != nil {
		t.Fatal(err)
	}
	if obfs, _ := (*out)["obfs"].(map[string]interface{}); obfs["min_packet_size"] != nil {
		t.Errorf("salamander took a packet size: %v", obfs)
	}
}

// Only the profile names sing-box takes are carried: it refuses any other,
// and with it the whole config.
func TestHysteria2LinkBBRProfile(t *testing.T) {
	for query, want := range map[string]interface{}{
		"bbr-profile=standard":     "standard",
		"bbr-profile=conservative": "conservative",
		"bbr-profile=aggressive":   "aggressive",
		"bbr-profile=reckless":     nil,
		"bbr-profile=":             nil,
		"sni=example.com":          nil,
	} {
		t.Run(query, func(t *testing.T) {
			out, _, err := GetOutbound("hysteria2://pw@192.0.2.1:443?"+query+"#n", 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := (*out)["bbr_profile"]; got != want {
				t.Errorf("bbr_profile = %#v, want %#v", got, want)
			}
		})
	}
}
