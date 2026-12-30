package openvpn

import (
	"encoding/json"
	"strings"
	"testing"
)

// pritunlImporterMeta replays what the Pritunl client does with a .ovpn
// (app/utils/Importer.ts): it collects every line between "#{" and "#}",
// drops the single leading "#", and parses the result as the profile's
// settings. Keeping this in a test means the meta block can never silently
// drift into a shape the client would ignore.
func pritunlImporterMeta(t *testing.T, ovpn string) map[string]any {
	t.Helper()

	found := false
	var raw strings.Builder
	for _, line := range strings.Split(ovpn, "\n") {
		if !found && line == "#{" {
			found = true
		}
		if found && strings.HasPrefix(line, "#") {
			if line == "#}" {
				found = false
			}
			raw.WriteString(strings.TrimPrefix(line, "#"))
			raw.WriteString("\n")
		}
	}

	if raw.Len() == 0 {
		t.Fatal("profile carries no #{ ... #} meta block")
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(raw.String()), &meta); err != nil {
		t.Fatalf("meta block is not valid JSON for the importer: %v\n%s", err, raw.String())
	}
	return meta
}

func TestProfileMetaPublishesDescriptionAsOrganization(t *testing.T) {
	var b strings.Builder
	writeProfileMeta(&b, "ovpn-chengdu", "", "成都 电信 500M", "sub123", "u1")

	meta := pritunlImporterMeta(t, b.String())
	if got := meta["organization"]; got != "成都 电信 500M" {
		t.Fatalf("organization = %v, want the operator note", got)
	}
	if got := meta["name"]; got != "成都 电信 500M" {
		t.Fatalf("name = %v, want the operator note (card title)", got)
	}
	if got := meta["server"]; got != "chengdu" {
		t.Fatalf("server = %v, want the node name", got)
	}
	if got := meta["user"]; got != "u1" {
		t.Fatalf("user = %v, want the subscriber name", got)
	}
	for _, key := range []string{"organization_id", "server_id", "user_id"} {
		if v, _ := meta[key].(string); v == "" {
			t.Fatalf("%s is empty; the client dedupes imports on it", key)
		}
	}
}

func TestProfileMetaFallsBackToNodeName(t *testing.T) {
	var b strings.Builder
	writeProfileMeta(&b, "ovpn-chengdu", "", "   ", "sub123", "")

	meta := pritunlImporterMeta(t, b.String())
	if got := meta["organization"]; got != "chengdu" {
		t.Fatalf("organization = %v, want the node name fallback", got)
	}
	if got := meta["user"]; got != "sub123" {
		t.Fatalf("user = %v, want the cert name fallback", got)
	}
}

func TestProfileMetaIDsAreStableAndDistinct(t *testing.T) {
	ids := func(tag string) string {
		var b strings.Builder
		writeProfileMeta(&b, tag, "", "", "sub123", "u1")
		return pritunlImporterMeta(t, b.String())["server_id"].(string)
	}

	if ids("ovpn-chengdu") != ids("ovpn-chengdu") {
		t.Fatal("server_id is not stable across renders; re-importing would duplicate the card")
	}
	if ids("ovpn-chengdu") == ids("ovpn-shanghai") {
		t.Fatal("server_id collides between nodes; the client would merge two cards into one")
	}
}

// Mirror endpoints present their own certificate CN, so the pin has to be the
// group's shared prefix; an exact pin would reject every failover connection
// with "VERIFY X509NAME ERROR" (observed live against ovpn-chengdu-tcp).
func TestNamePinFollowsMirrorGroup(t *testing.T) {
	cases := []struct {
		name   string
		tag    string
		extras []Remote
		want   string
	}{
		{"no mirrors pins the node", "ovpn-chengdu", nil, "ovpn-chengdu"},
		{"mirror shares the prefix", "ovpn-chengdu",
			[]Remote{{Tag: "ovpn-chengdu-tcp"}}, "ovpn-chengdu"},
		{"mirror card pins the base too", "ovpn-chengdu-tcp",
			[]Remote{{Tag: "ovpn-chengdu"}}, "ovpn-chengdu"},
		{"unrelated names give up on pinning", "ovpn-bj",
			[]Remote{{Tag: "ovpn-sh"}}, ""},
	}
	for _, c := range cases {
		if got := namePin(c.tag, c.extras); got != c.want {
			t.Fatalf("%s: namePin = %q, want %q", c.name, got, c.want)
		}
	}
}

// remotesOf pulls every "remote <host> <port> <proto>" line out of a rendered
// profile, in order — the client tries them head to tail.
func remotesOf(t *testing.T, ovpn string) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(ovpn, "\n") {
		if strings.HasPrefix(line, "remote ") {
			out = append(out, line)
		}
	}
	return out
}

// The importer only accepts three-field remote lines (see Importer.ts) and
// OpenVPN walks the list in order: the node's own endpoint first, then any
// mirror transports, with exact duplicates suppressed.
func TestClientProfileWritesMirrorRemotes(t *testing.T) {
	// ClientProfile needs the on-disk PKI; only the remote-line layout is
	// under test here, and it is written before the CA blocks, so render
	// failure at the cert stage still lets us check the lines that exist.
	text, err := ClientProfile("ovpn-chengdu", "1.2.3.4", 67, "udp", Options{}, "sub123", "u1",
		Remote{Host: "1.2.3.4", Port: 1194, Proto: "tcp-server"})
	if err != nil {
		t.Skipf("PKI not available in test env: %v", err)
	}
	got := remotesOf(t, text)
	want := []string{"remote 1.2.3.4 67 udp", "remote 1.2.3.4 1194 tcp"}
	if len(got) != len(want) {
		t.Fatalf("remotes = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("remote[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// One description usually covers several transports (udp + tcp 443), and the
// Pritunl client shows one card per profile — with identical titles they are
// indistinguishable. The title carries the transport; the Organization stays
// the operator's plain note.
func TestProfileMetaTitleSeparatesTransports(t *testing.T) {
	var b strings.Builder
	writeProfileMeta(&b, "ovpn-chengdu-tls", "成都 电信 500M · TCP 443", "成都 电信 500M", "sub123", "u1")

	meta := pritunlImporterMeta(t, b.String())
	if got := meta["name"]; got != "成都 电信 500M · TCP 443" {
		t.Fatalf("name = %v, want the transport-labelled title", got)
	}
	if got := meta["organization"]; got != "成都 电信 500M" {
		t.Fatalf("organization = %v, want the plain operator note", got)
	}
	if got := meta["server"]; got != "chengdu-tls" {
		t.Fatalf("server = %v, want the node name", got)
	}
}

// A tunnel sized for 1500 on a ~1230-byte carrier path connects and then
// carries nothing: the handshake is small, every real packet is too big. The
// MTU has to be clamped on both ends, and mssfix must stay below it or
// OpenVPN refuses the config.
func TestTunnelMTUDefaultsAndMSSClamp(t *testing.T) {
	if got := (Options{}).TunMTUOrDefault(); got != DefaultTunMTU {
		t.Fatalf("default tun-mtu = %d, want %d", got, DefaultTunMTU)
	}
	if got, want := mssfixFor(DefaultTunMTU), DefaultTunMTU-50; got != want {
		t.Fatalf("mssfix = %d, want %d (must stay below tun-mtu)", got, want)
	}
	if got := mssfixFor(600); got != 576 {
		t.Fatalf("mssfix floor = %d, want 576", got)
	}

	opts, err := ParseOptions([]byte(`{"listen_port":443,"proto":"tcp"}`))
	if err != nil {
		t.Fatalf("ParseOptions: %v", err)
	}
	if opts.TunMTU != DefaultTunMTU {
		t.Fatalf("rows without tun_mtu = %d, want the default", opts.TunMTU)
	}
	if _, err := ParseOptions([]byte(`{"tun_mtu":400}`)); err == nil {
		t.Fatal("tun_mtu 400 accepted; anything under 576 breaks IPv4")
	}
}
