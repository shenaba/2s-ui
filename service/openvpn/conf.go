package openvpn

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Options is the `options` JSON carried by an inbound row of type "openvpn".
// Mirrors the frontend form (frontend/src/components/forms/in/Openvpn.vue).
type Options struct {
	Listen     string `json:"listen"`
	ListenPort int    `json:"listen_port"`
	Proto      string `json:"proto"` // "udp" or "tcp"
	Dev        string `json:"dev"`   // "tun" (only tun is supported)
	Cipher     string `json:"cipher"`
	Auth       string `json:"auth"`
	Pool       string `json:"pool"`        // e.g. 10.8.0.0/24
	MaxClients int    `json:"max_clients"` // 0 = unlimited

	// Description is the operator's note for this node. It never reaches
	// server.conf; it is published inside the .ovpn profile as the
	// "Organization" the Pritunl client shows (see writeProfileMeta).
	Description string `json:"description"`

	// FullTunnel nil = on (the common case: the point of the VPN is to carry
	// ALL traffic). Set false only for split-tunnel nodes that should reach
	// nothing but the server's own network.
	FullTunnel *bool  `json:"full_tunnel,omitempty"`
	DNS        string `json:"dns"` // comma-separated; empty = DefaultDNS

	// BlockOutsideDNS pushes the Windows-only "block-outside-dns" +
	// "register-dns" pair. Off by default because macOS/iOS/Linux clients
	// treat those options as fatal errors in PUSH-OPTIONS. Enable it only
	// for nodes whose clients are Windows.
	BlockOutsideDNS bool `json:"block_outside_dns,omitempty"`

	// TunMTU is the tunnel interface MTU. 0 = DefaultTunMTU.
	//
	// It is NOT cosmetic. Phones-as-hotspots and campus NATs hand out a path
	// MTU around 1230; a 1500-byte inner packet becomes ~1556 on the wire and
	// is dropped silently. The tunnel then reports "connected", the handshake
	// succeeds (small packets), and every real request dies — which is exactly
	// the "connected but Google never loads / ping0 still shows my ISP"
	// failure. mssfix alone only fixes TCP; QUIC, ICMP and plain UDP payloads
	// keep the 1500 assumption. Lowering tun-mtu on BOTH ends is the only
	// thing that makes the whole tunnel fit.
	TunMTU int `json:"tun_mtu,omitempty"`

	// Label is a display-only override for the profile's card title. It is
	// never stored: the subscription handler sets it when one description
	// covers several transports, so the client shows
	// "成都 电信 500M · TCP 443" instead of N identically titled cards.
	// The Organization field keeps the plain description.
	Label string `json:"-"`
}

// DefaultTunMTU is chosen to fit a ~1230-byte path: 1150 + ~56 bytes of
// OpenVPN/UDP/IP overhead ≈ 1206, safely under it, while still leaving room
// for a 1100-byte MSS.
const DefaultTunMTU = 1150

// DefaultDNS is pushed to clients when Options.DNS is empty. These are
// queried THROUGH the tunnel, so the client's local resolver (and its
// poisoning) is bypassed.
const DefaultDNS = "8.8.8.8,1.1.1.1"

// FullTunnelEnabled reports whether redirect-gateway should be pushed.
func (o Options) FullTunnelEnabled() bool {
	return o.FullTunnel == nil || *o.FullTunnel
}

// DNSServers splits Options.DNS; defaults apply when unset.
func (o Options) DNSServers() []string {
	raw := strings.TrimSpace(o.DNS)
	if raw == "" {
		raw = DefaultDNS
	}
	var out []string
	for _, s := range strings.Split(raw, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Tags become both a directory and an unquoted token in server.conf.
func validTag(tag string) bool {
	return validName(tag) && strings.IndexFunc(tag, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_.", r)
	}) == -1
}

// ParseOptions decodes and sanity-checks one inbound's options JSON. Defaults
// are applied here rather than in the form, so a row written by hand (or by a
// node sync) still renders a usable server.conf.
func ParseOptions(raw json.RawMessage) (Options, error) {
	opts := Options{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &opts); err != nil {
			return opts, fmt.Errorf("openvpn options: %w", err)
		}
	}
	if opts.Listen == "" {
		opts.Listen = "0.0.0.0"
	}
	if opts.ListenPort == 0 {
		opts.ListenPort = 1194
	}
	if opts.Proto == "" {
		opts.Proto = "udp"
	}
	opts.Proto = strings.ToLower(opts.Proto)
	if opts.Proto != "udp" && opts.Proto != "tcp" {
		return opts, fmt.Errorf("openvpn proto must be udp or tcp, got %q", opts.Proto)
	}
	if opts.Dev == "" {
		opts.Dev = "tun"
	}
	if opts.Dev != "tun" {
		return opts, fmt.Errorf("openvpn dev must be tun, got %q", opts.Dev)
	}
	if opts.Cipher == "" {
		opts.Cipher = "AES-256-GCM"
	}
	if opts.Auth == "" {
		opts.Auth = "SHA256"
	}
	if opts.Pool == "" {
		opts.Pool = "10.8.0.0/24"
	}
	prefix, err := netip.ParsePrefix(opts.Pool)
	if err != nil || !prefix.Addr().Is4() || prefix.Bits() > 29 {
		return opts, fmt.Errorf("openvpn pool must be an IPv4 CIDR with at least 8 addresses")
	}
	if opts.ListenPort < 1 || opts.ListenPort > 65535 || opts.MaxClients < 0 {
		return opts, fmt.Errorf("invalid openvpn port or client limit")
	}
	for _, arg := range []string{opts.Listen, opts.Auth, opts.Cipher} {
		if strings.ContainsAny(arg, "\\\"'\x00") || strings.IndexFunc(arg, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return opts, fmt.Errorf("invalid openvpn listen, auth or cipher")
		}
	}
	for _, dns := range opts.DNSServers() {
		if net.ParseIP(dns) == nil {
			return opts, fmt.Errorf("invalid openvpn DNS address")
		}
	}
	if opts.TunMTU == 0 {
		opts.TunMTU = DefaultTunMTU
	}
	if opts.TunMTU < 576 || opts.TunMTU > 1500 {
		return opts, fmt.Errorf("openvpn tun_mtu %d is out of range (576-1500)", opts.TunMTU)
	}
	return opts, nil
}

// mssfixFor is the TCP MSS clamp that pairs with a tun MTU. It has to stay
// below tun-mtu: OpenVPN treats mssfix > tun-mtu as a configuration error.
func mssfixFor(tunMTU int) int {
	if tunMTU <= 576+50 {
		return 576
	}
	return tunMTU - 50
}

// TunMTUOrDefault covers Options assembled by hand — tests, old rows read on
// a path that skipped ParseOptions — where the field is still zero.
func (o Options) TunMTUOrDefault() int {
	if o.TunMTU <= 0 {
		return DefaultTunMTU
	}
	return o.TunMTU
}

// MgmtPort derives the per-inbound management TCP port. It has to be unique
// per process on the host, and stable across restarts so the panel (and later
// the multi-node sync) can find it again: FNV-1a of the tag over a 250-port
// window starting at 7505. A collision is theoretically possible; with the
// handful of inbounds a panel runs, practically not.
func MgmtPort(tag string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(tag))
	return 7505 + int(h.Sum32()%250)
}

// runDir is where one inbound's generated runtime material lives, relative to
// the panel data directory (spec §4.2).
func runDir(tag string) string {
	return filepath.Join(certPaths(), "run", tag)
}

func binPath() (string, error) {
	// os.Executable resolves symlinks; the hook path in server.conf must be
	// the real binary so openvpn can exec it after a service restart swaps
	// the file underneath.
	return os.Executable()
}

// RenderServerConf produces the server.conf for one inbound. Paths are
// absolute and derived from the panel data directory, so the same code works
// on the master and on a node.
func RenderServerConf(tag string, opts Options) (string, error) {
	base := certPaths()
	run := runDir(tag)

	// OpenVPN spells its TCP server socket "tcp-server"; the option stores the
	// transport ("tcp") which is also what the client profile needs.
	proto := opts.Proto
	if proto == "tcp" {
		proto = "tcp-server"
	}

	// `server a.b.c.d mask` is the pool split into its two halves.
	base_, mask, err := poolParts(opts.Pool)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "port %d\n", opts.ListenPort)
	fmt.Fprintf(&b, "local %s\n", opts.Listen)
	fmt.Fprintf(&b, "proto %s\n", proto)
	fmt.Fprintf(&b, "dev %s\n", opts.Dev)
	b.WriteString("topology subnet\n")
	fmt.Fprintf(&b, "server %s %s\n", base_, mask)
	if opts.MaxClients > 0 {
		fmt.Fprintf(&b, "max-clients %d\n", opts.MaxClients)
	}
	fmt.Fprintf(&b, "ca %s\n", filepath.Join(base, "ca.crt"))
	fmt.Fprintf(&b, "cert %s\n", filepath.Join(base, "server", tag+".crt"))
	fmt.Fprintf(&b, "key %s\n", filepath.Join(base, "server", tag+".key"))
	// Wrap the control channel in --tls-crypt. Without it the very first
	// packet on the wire is an OpenVPN opcode followed by a plain TLS
	// ClientHello: any DPI box fingerprints that instantly. With it the
	// opcode and the whole handshake ride inside a keyed stream and the
	// first packet is indistinguishable from random bytes.
	tcPath, err := EnsureTLSCryptKey()
	if err != nil {
		return "", fmt.Errorf("tls-crypt key: %w", err)
	}
	fmt.Fprintf(&b, "tls-crypt %s\n", tcPath)
	b.WriteString("dh none\n")
	// Restrict the key-exchange groups to X25519.
	//
	// OpenVPN 2.7 negotiates X25519MLKEM768 by default, which makes the
	// ClientHello ~1200-1500 bytes. On the hotspot path (MTU ~1230) that
	// packet is dropped before the server ever sees it — the "UDP connects
	// for a second then dies" failure. Plain X25519 keeps the same handshake
	// in a few hundred bytes, which fits with room to spare.
	b.WriteString("tls-groups X25519\n")
	fmt.Fprintf(&b, "cipher %s\n", opts.Cipher)
	b.WriteString("data-ciphers " + opts.Cipher + "\n")
	fmt.Fprintf(&b, "auth %s\n", opts.Auth)
	b.WriteString("tls-version-min 1.2\n")
	b.WriteString("keepalive 10 60\n")
	// The tunnel interface MTU travels in PUSH_REPLY, so clients set their
	// utun to the same value — this is what stops encapsulated packets from
	// outgrowing a ~1230-byte carrier path (see DefaultTunMTU).
	fmt.Fprintf(&b, "tun-mtu %d\n", opts.TunMTUOrDefault())
	// Mirror of the client-side clamp: keeps the server→client direction
	// safe on low-MTU carrier networks as well.
	fmt.Fprintf(&b, "mssfix %d\n", mssfixFor(opts.TunMTUOrDefault()))
	b.WriteString("persist-key\n")
	b.WriteString("persist-tun\n")
	// Full tunnel by default. Without redirect-gateway the tunnel only carries
	// traffic to the pool itself — everything else keeps using the local
	// network, so "connected" but Google unreachable (and ping0 shows the
	// real ISP, not the exit node). DNS is pushed too: with the default
	// resolvers the lookup never enters the tunnel and split-horizon names
	// resolve to poisoned answers.
	if opts.FullTunnelEnabled() {
		b.WriteString("push \"redirect-gateway def1 autolocal\"\n")
		for _, dns := range opts.DNSServers() {
			fmt.Fprintf(&b, "push \"dhcp-option DNS %s\"\n", dns)
		}
		// Windows-only: keeps the pushed resolvers from losing to the
		// physical adapter's (DNS leak / poisoned answers). It must stay
		// OFF by default and opt-in per node: macOS/iOS/Linux clients answer
		// "Unrecognized option ... block-outside-dns" and abort the push —
		// "setenv opt" does not work inside PUSH-OPTIONS either (verified on
		// 2.7.5), so there is no portable way to push it unconditionally.
		if opts.BlockOutsideDNS {
			b.WriteString("push \"block-outside-dns\"\n")
			b.WriteString("push \"register-dns\"\n")
		}
	}
	fmt.Fprintf(&b, "status %s 10\n", filepath.Join(run, "status.log"))
	b.WriteString("status-version 3\n")
	fmt.Fprintf(&b, "management 127.0.0.1 %d\n", MgmtPort(tag))
	fmt.Fprintf(&b, "client-config-dir %s\n", filepath.Join(run, "ccd"))
	// client-connect/-disconnect each take exactly ONE argument (OpenVPN runs
	// the script directly, never a shell), so the tag rides in a per-inbound
	// wrapper script and the hook's own argv gets the rest.
	fmt.Fprintf(&b, "client-connect %s\n", filepath.Join(run, "connect.sh"))
	fmt.Fprintf(&b, "client-disconnect %s\n", filepath.Join(run, "disconnect.sh"))
	b.WriteString("script-security 2\n")
	b.WriteString("verb 3\n")
	fmt.Fprintf(&b, "log-append %s\n", filepath.Join(run, "openvpn.log"))

	// No `user nobody`: the connect hook opens the panel's SQLite database
	// (0700, root-owned) and writes into ccd/. Running openvpn unprivileged
	// would need a group-sharing dance across every deployment shape; this is
	// a deliberate, documented deviation from the spec template.

	return b.String(), nil
}

// poolParts splits "10.8.0.0/24" into "10.8.0.0" and "255.255.255.0".
func poolParts(pool string) (string, string, error) {
	ip, ipnet, err := net.ParseCIDR(pool)
	if err != nil {
		return "", "", err
	}
	return ip.Mask(ipnet.Mask).String(), net.IP(ipnet.Mask).String(), nil
}

// writeConf atomically replaces server.conf when its content changed, and
// reports whether it did (the caller restarts a running process only then).
func writeConf(tag string, conf string) (bool, error) {
	path := filepath.Join(runDir(tag), "server.conf")
	old, err := os.ReadFile(path)
	if err == nil && string(old) == conf {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Join(runDir(tag), "ccd"), 0755); err != nil {
		return false, err
	}
	if err := os.WriteFile(path, []byte(conf), 0644); err != nil {
		return false, err
	}
	return true, nil
}

// writeHookScripts installs the per-inbound client-connect / client-disconnect
// wrappers. OpenVPN passes those directives a single script path and runs it
// directly (no shell), so the inbound tag cannot ride on the directive line —
// it is baked into the wrapper, which execs the hook binary with the panel's
// env plus whatever OpenVPN handed over ($1 = the env file, common_name &c.
// already exported).
func writeHookScripts(tag string) error {
	bin, err := binPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(runDir(tag), 0755); err != nil {
		return err
	}
	for _, action := range []string{"connect", "disconnect"} {
		script := fmt.Sprintf("#!/bin/sh\nexec '%s' openvpn-hook %s '%s' \"$@\"\n", strings.ReplaceAll(bin, "'", "'\\''"), action, tag)
		path := filepath.Join(runDir(tag), action+".sh")
		old, err := os.ReadFile(path)
		if err == nil && string(old) == script {
			continue
		}
		if err := os.WriteFile(path, []byte(script), 0755); err != nil {
			return err
		}
	}
	return nil
}
