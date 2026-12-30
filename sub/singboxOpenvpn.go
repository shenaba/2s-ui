package sub

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service/openvpn"
	"github.com/shenaba/2s-ui/util"

	"github.com/gin-gonic/gin"
)

// The phone side.
//
// There is no Pritunl client on Android — Pritunl's own documentation says so
// ("An official Pritunl client is not available on mobile devices"), and the
// JSON map served at /sub/pritunl/:subid is a private format of the desktop
// Electron app (its Importer.ts). So a phone cannot be given "one link, every
// node" through Pritunl at all.
//
// sing-box 1.14 added an openvpn-client endpoint, and sing-box for Android
// (SFA) holds a *remote profile*: a URL it re-downloads on an interval. Serving
// the same openvpn inbounds as a sing-box config is therefore the only way a
// phone gets the desktop client's deal — with node-level failover on top,
// since a selector can sit in front of several endpoints.
//
// Verified against sing-box 1.14.3 with a real profile from this panel:
// tls_crypt control wrap, name-prefix pinning, tun-mtu and both remote lines
// all survive the translation (tunnel came up, exit IP was the node's).

// ovpnNode is one .ovpn profile reduced to what the sing-box endpoint needs.
type ovpnNode struct {
	tag         string
	remotes     []ovpnRemote
	ca          string
	cert        string
	key         string
	tlsCrypt    string
	tlsGroups   string
	tunMTU      int
	mssFix      int
	namePin     string
	namePinType string
	dataCiphers []string
	auth        string
}

type ovpnRemote struct {
	host  string
	port  int
	proto string
}

// inlineBlock pulls the body of "<name>...\</name>". The profiles this panel
// emits carry the CA, the client pair and the tls-crypt key inline, so these
// four blocks are the whole trust material — a missing one means the profile
// came from somewhere else and must not be guessed at.
func inlineBlock(text, name string) string {
	open, closing := "<"+name+">", "</"+name+">"
	i := strings.Index(text, open)
	if i < 0 {
		return ""
	}
	i += len(open)
	j := strings.Index(text[i:], closing)
	if j < 0 {
		return ""
	}
	return strings.TrimSpace(text[i : i+j])
}

var whitespace = regexp.MustCompile(`\s+`)

// parseOvpn reads one profile. Only the directives the endpoint maps onto are
// kept; anything else in the file is either a client-side policy sing-box has
// its own field for or is irrelevant to the tunnel.
func parseOvpn(name, text string) (*ovpnNode, error) {
	n := &ovpnNode{
		tag:      "ovpn-" + name,
		ca:       inlineBlock(text, "ca"),
		cert:     inlineBlock(text, "cert"),
		key:      inlineBlock(text, "key"),
		tlsCrypt: inlineBlock(text, "tls-crypt"),
		tunMTU:   openvpn.DefaultTunMTU,
	}
	if n.ca == "" || n.cert == "" || n.key == "" {
		return nil, fmt.Errorf("inline ca/cert/key missing")
	}

	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		// The "{...}" metadata block and every inline PEM body start with '#'
		// or '<' as well; skipping both keeps the field loop to real directives.
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "<") ||
			strings.HasPrefix(line, "-----") {
			continue
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "remote":
			if len(f) < 3 {
				continue
			}
			port, err := strconv.Atoi(f[2])
			if err != nil {
				continue
			}
			proto := "udp"
			if len(f) >= 4 {
				proto = f[3]
			}
			// A client profile never says "tcp-server"; guard anyway, since a
			// hand-edited node profile could.
			if proto == "tcp-server" {
				proto = "tcp"
			}
			n.remotes = append(n.remotes, ovpnRemote{host: f[1], port: port, proto: proto})
		case "tun-mtu":
			if v, err := strconv.Atoi(arg(f)); err == nil && v > 0 {
				n.tunMTU = v
			}
		case "mssfix":
			if v, err := strconv.Atoi(arg(f)); err == nil && v > 0 {
				n.mssFix = v
			}
		case "tls-groups":
			n.tlsGroups = arg(f)
		case "verify-x509-name":
			if len(f) >= 3 {
				n.namePin, n.namePinType = f[1], f[2]
			}
		case "data-ciphers":
			for _, c := range strings.Split(arg(f), ":") {
				if c = strings.TrimSpace(c); c != "" {
					n.dataCiphers = append(n.dataCiphers, c)
				}
			}
		case "auth":
			n.auth = arg(f)
		}
	}

	if len(n.remotes) == 0 {
		return nil, fmt.Errorf("no remote line")
	}
	if n.mssFix == 0 {
		n.mssFix = n.tunMTU - 50
		if n.mssFix < 576 {
			n.mssFix = 576
		}
	}
	return n, nil
}

func arg(fields []string) string {
	if len(fields) < 2 {
		return ""
	}
	return whitespace.ReplaceAllString(strings.Join(fields[1:], " "), " ")
}

// endpoint renders the node as a sing-box openvpn-client endpoint. Every
// servers[] entry is tried in order, which is exactly what the profile's
// stacked remote lines mean to OpenVPN itself.
func (n *ovpnNode) endpoint() map[string]interface{} {
	servers := make([]map[string]interface{}, 0, len(n.remotes))
	for _, r := range n.remotes {
		servers = append(servers, map[string]interface{}{
			"server":      r.host,
			"server_port": r.port,
			"network":     r.proto,
		})
	}

	tls := map[string]interface{}{
		"certificate":            []string{n.ca},
		"client_certificate":     []string{n.cert},
		"client_key":             []string{n.key},
		"remote_certificate_tls": "server",
	}
	// name-prefix is what makes a mirror node (ovpn-chengdu-tcp) acceptable
	// under the same pin; omitting the type would silently demand an exact CN
	// match and reject every failover endpoint.
	if n.namePin != "" {
		tls["server_name"] = n.namePin
		tls["server_name_type"] = n.namePinType
	}
	// Restrict the key exchange the same way the profile does. Without it Go's
	// default preferences advertise X25519MLKEM768, inflating the ClientHello
	// to ~1200-1500 bytes — the exact failure a ~1230-byte carrier path
	// produces (UDP "connects" and then nothing).
	if n.tlsGroups != "" {
		tls["groups"] = n.tlsGroups
	}
	if n.tlsCrypt != "" {
		tls["control_wrap"] = map[string]interface{}{
			"type": "tls_crypt",
			"key":  []string{n.tlsCrypt},
		}
	}

	ep := map[string]interface{}{
		"type":             "openvpn-client",
		"tag":              n.tag,
		"servers":          servers,
		"network":          n.remotes[0].proto,
		"tls":              tls,
		"mtu":              n.tunMTU,
		"mss_fix":          n.mssFix,
		"ping_interval":    "10s",
		"ping_restart":     "60s",
		"redirect_gateway": true,
	}
	if len(n.dataCiphers) > 0 {
		ep["data_ciphers"] = n.dataCiphers
	}
	if n.auth != "" {
		ep["auth"] = n.auth
	}
	return ep
}

// proxyTag names the selector the route ends on. It is also the switch the
// subscriber flips in SFA's node list, so it has to be human-readable.
const proxyTag = "节点选择"

// tunMTUSlack is the tun device's own MTU. It has to match the tunnel, not the
// physical link: a 9000-byte tun lets the kernel negotiate a huge MSS, every
// packet then overruns the 1150-byte tunnel and the tunnel looks "up" while
// nothing loads — the very symptom that produced tun-mtu in the first place.
const tunMTUSlack = 1150

// buildSingbox renders every profile into one config: one endpoint per node,
// one selector in front of them, route final on the selector.
//
// preferHost is the address this subscription was fetched on, i.e. this panel
// itself. Its nodes are listed first so the selector's default lands on the
// machine that is certainly reachable — a node whose cloud firewall is still
// closed must not be what the subscriber sees first.
func buildSingbox(profiles map[string]string, preferHost string) (string, error) {
	names := make([]string, 0, len(profiles))
	for name := range profiles {
		names = append(names, strings.TrimSuffix(name, ".ovpn"))
	}
	sort.Strings(names)

	local := make([]*ovpnNode, 0, len(names))
	remote := make([]*ovpnNode, 0, len(names))
	for _, name := range names {
		text, ok := profiles[name+".ovpn"]
		if !ok {
			continue
		}
		n, err := parseOvpn(name, text)
		if err != nil {
			// One unreadable node must not cost the subscriber every other
			// one; the node's own operator sees the warning in the panel log.
			logger.Warning("sub/singbox: skip ", name, ": ", err)
			continue
		}
		if preferHost != "" && n.remotes[0].host == preferHost {
			local = append(local, n)
			continue
		}
		remote = append(remote, n)
	}

	endpoints := make([]interface{}, 0, len(local)+len(remote))
	tags := make([]string, 0, len(local)+len(remote))
	for _, group := range [][]*ovpnNode{local, remote} {
		for _, n := range group {
			endpoints = append(endpoints, n.endpoint())
			tags = append(tags, n.tag)
		}
	}
	if len(endpoints) == 0 {
		return "", fmt.Errorf("no usable openvpn profile")
	}

	config := map[string]interface{}{
		"log": map[string]interface{}{"level": "info", "timestamp": true},
		// DNS goes through the tunnel too. Leaving it unset would let sing-box
		// answer from the phone's own resolver, which both leaks the query and
		// hands back answers for the network the user is trying to escape.
		// The typed server form is mandatory: sing-box 1.14 removed the legacy
		// "address": "1.1.1.1" shape and refuses to start on it.
		"dns": map[string]interface{}{
			"servers": []interface{}{
				map[string]interface{}{
					"type":   "udp",
					"tag":    "dns-tunnel",
					"server": "1.1.1.1",
					"detour": proxyTag,
				},
			},
			"final":    "dns-tunnel",
			"strategy": "ipv4_only",
		},
		"inbounds": []interface{}{
			map[string]interface{}{
				"type":         "tun",
				"tag":          "tun-in",
				"address":      []string{"172.19.0.1/30"},
				"mtu":          tunMTUSlack,
				"auto_route":   true,
				"strict_route": false,
				"stack":        "system",
			},
		},
		"endpoints": endpoints,
		"outbounds": []interface{}{
			map[string]interface{}{
				"type":      "selector",
				"tag":       proxyTag,
				"outbounds": tags,
				"default":   tags[0],
			},
			map[string]interface{}{"type": "direct", "tag": "direct"},
		},
		"route": map[string]interface{}{
			"rules":                 []interface{}{map[string]interface{}{"action": "sniff"}},
			"final":                 proxyTag,
			"auto_detect_interface": true,
		},
	}

	out, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// resolveToIPv4 pins a hostname to an address before it reaches a remote line.
//
// This config sends DNS through the tunnel ("dns-tunnel" detours on the
// selector). A remote written as a hostname therefore cannot be dialled:
// resolving it needs DNS, DNS needs the tunnel, and the tunnel needs the
// remote — sing-box logs "lookup failed ... endpoint is not ready yet" and the
// profile never comes up. A literal address breaks the cycle.
//
// The 2096 subscription itself is still reached by hostname, so the operator
// keeps the freedom to re-point DNS; only the dialled address is frozen here.
func resolveToIPv4(host string) string {
	if host == "" {
		return host
	}
	trimmed := strings.Trim(host, "[]")
	if ip := net.ParseIP(trimmed); ip != nil {
		// Already a literal. IPv6 keeps its brackets for the remote line.
		if ip.To4() != nil {
			return trimmed
		}
		return "[" + trimmed + "]"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, trimmed)
	if err != nil {
		return host
	}
	for _, a := range addrs {
		if v4 := a.IP.To4(); v4 != nil {
			return v4.String()
		}
	}
	if len(addrs) > 0 {
		return "[" + addrs[0].IP.String() + "]"
	}
	return host
}

// singboxOpenvpn answers GET /sub/singbox/:subid with a full sing-box config:
// one openvpn endpoint per reachable node, a selector across them, and a route
// that sends everything through the selector.
//
// This is the URL a phone pastes into sing-box for Android as a *remote
// profile*. SFA re-downloads it on an interval, so adding a node on the panel
// reaches the phone without touching the phone — the behaviour the desktop
// client gets from /sub/pritunl/:subid.
func (s *SubHandler) singboxOpenvpn(c *gin.Context) {
	subId := c.Param("subid")
	client, err := s.SubService.getClientBySubId(subId)
	if err != nil {
		logger.Error(err)
		c.String(http.StatusBadRequest, "Error!")
		return
	}

	host := resolveToIPv4(s.profileHost(c.Request.Host))
	profiles, err := s.allOpenvpnProfiles(c.Request.Context(), subId, client, host)
	if err != nil {
		logger.Error(err)
		c.String(http.StatusBadRequest, "Error!")
		return
	}

	body, err := buildSingbox(profiles, host)
	if err != nil {
		logger.Error(err)
		c.String(http.StatusBadRequest, "Error!")
		return
	}

	// Same traffic counters the other subscription formats carry: SFA renders
	// them on the profile card, and without the header the subscriber cannot
	// tell a throttled account from a broken tunnel.
	updateInterval, _ := s.SettingService.GetSubUpdates()
	headers := util.GetHeaders(client, updateInterval)
	if len(headers) >= 3 {
		s.addProfileHeaders(c, headers)
	}

	c.Data(http.StatusOK, "application/json; charset=utf-8", []byte(body))
}
