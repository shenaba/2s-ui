package sub

import (
	"reflect"
	"regexp"
	"strings"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service"
	"github.com/shenaba/2s-ui/util"

	"gopkg.in/yaml.v3"
)

type ClashService struct {
	service.SettingService
	JsonService
	LinkService
}

const basicClashConfig = `mixed-port: 7890
allow-lan: false
mode: rule
log-level: info
external-controller: 127.0.0.1:9090
tun:
  enable: true
  stack: system
  auto-route: true
  auto-detect-interface: true
  dns-hijack:
    - any:53
dns:
  enable: true
  ipv6: false
  enhanced-mode: fake-ip
  fake-ip-range: 198.18.0.1/16
  default-nameserver:
    - 8.8.8.8
    - 1.1.1.1
  nameserver:
    - https://doh.pub/dns-query
    - https://1.0.0.1/dns-query
  fallback:
    - tcp://9.9.9.9:53
  fake-ip-filter:
    - "*.lan"
    - localhost
    - "*.local"
rules:
  - GEOIP,Private,DIRECT
  - MATCH,Proxy
`

const ProxyGroups = `- name: Proxy
  type: select
  proxies: []
- name: Auto
  type: url-test
  proxies: []
  url: http://www.gstatic.com/generate_204
  interval: 300
  tolerance: 50
`

func (s *ClashService) GetClash(subId string) (*string, []string, error) {

	client, inDatas, err := s.getData(subId)
	if err != nil {
		return nil, nil, err
	}

	// External links, joining below, say for themselves (#346).
	opts := outboundOpts{realityMLKEM: s.SettingService.SubRealityMLKEM(database.GetDB()), clashCertificatePin: true}
	outbounds, outTags, links, err := s.getOutboundsWith(client.Config, inDatas, nodeRemark(&s.SettingService, client), opts)
	if err != nil {
		return nil, nil, err
	}

	extOutbounds, extTags := s.LinkService.GetExternalOutboundsForClash(&client.Links)
	*outbounds = append(*outbounds, extOutbounds...)
	*outTags = append(*outTags, extTags...)
	uniqueOutboundTags(*outbounds, *outTags)
	resolveDetours(*outbounds, links)

	basicConfig, err := s.getClashConfig()
	if err != nil || len(basicConfig) == 0 {
		basicConfig = basicClashConfig
	}

	resultStr, err := s.ConvertToClashMeta(outbounds, basicConfig)
	if err != nil {
		return nil, nil, err
	}

	updateInterval, _ := s.SettingService.GetSubUpdates()
	headers := util.GetHeaders(client, updateInterval)

	return &resultStr, headers, nil
}

func (s *ClashService) getClashConfig() (string, error) {
	subClashExt, err := s.SettingService.GetSubClashExt()
	if err != nil {
		return "", err
	}

	return subClashExt, nil
}

func (s *ClashService) ConvertToClashMeta(outbounds *[]map[string]interface{}, basicConfig string) (string, error) {
	var proxies []interface{}
	proxyTags := make([]string, 0)
	// Proxy name -> the proxy it dials through, for detours mihomo spells as
	// dialer-proxy. Applied once every proxy is known: the target may come
	// later in the list, or not become a proxy at all.
	dialerVia := map[string]string{}
	// One read for all three: they are needed on every subscription fetch and
	// were three separate SELECTs on the settings table.
	noDefGrp, sprtAll, defaultUdp, _ := s.SettingService.GetSubClashFlags()
	byTag := make(map[string]map[string]interface{}, len(*outbounds))
	for _, obMap := range *outbounds {
		if tag, ok := obMap["tag"].(string); ok {
			byTag[tag] = obMap
		}
	}
	for _, obMap := range *outbounds {

		t, _ := obMap["type"].(string)
		if t == "selector" || t == "urltest" || t == "direct" {
			continue
		}
		// Clash has no hysteria realm, and without it there is no address to
		// reach the server at.
		if _, viaRealm := obMap["realm"]; viaRealm {
			continue
		}

		proxy := make(map[string]interface{})
		proxy["name"] = obMap["tag"]
		proxy["type"] = t

		// Bare form only: yaml.Marshal quotes an IPv6 literal by itself, while a
		// bracketed one round-trips as the literal string "[::1]" and reaches
		// mihomo as a domain name (#1220).
		server, _ := obMap["server"].(string)
		proxy["server"] = util.NormalizeHost(server)

		proxy["port"] = obMap["server_port"]

		switch t {
		case "vmess", "vless", "tuic":
			proxy["uuid"] = obMap["uuid"]
			if t == "vmess" {
				// Through the shared reader: vmess() stores alter_id as a Go
				// int, so a .(float64) here answered 0 for every external link
				// and mihomo -- which, unlike sing-box, still speaks
				// non-AEAD vmess -- could not connect to an alterId node.
				if alterId, ok := util.AsInt64(obMap["alter_id"]); ok {
					proxy["alterId"] = int(alterId)
				} else {
					proxy["alterId"] = 0
				}
				proxy["cipher"] = "auto"
			}
			if t == "vless" {
				if flow, ok := obMap["flow"].(string); ok {
					proxy["flow"] = flow
				}
				// Only an external link carries this (util.GetOutboundForClash).
				if encryption, ok := obMap["encryption"].(string); ok && encryption != "" {
					proxy["encryption"] = encryption
				}
			}
			if t == "tuic" {
				proxy["password"] = obMap["password"]
				if congestion_control, ok := obMap["congestion_control"].(string); ok {
					proxy["congestion-controller"] = congestion_control
				}
			}
		case "trojan":
			proxy["password"] = obMap["password"]
		case "socks", "http":
			if t == "socks" {
				proxy["type"] = "socks5"
			}
			proxy["username"] = obMap["username"]
			proxy["password"] = obMap["password"]
		case "hysteria", "hysteria2":
			// hy() runs the bandwidths through strconv.Atoi, so an external
			// link carries them as Go ints and the .(float64) these replace
			// dropped both -- mihomo needs them to size its send window, and a
			// hysteria proxy without them falls back to its own default.
			// The value is still passed through rather than the parsed one, so
			// a stored row keeps whatever it holds.
			if _, ok := util.AsInt64(obMap["up_mbps"]); ok {
				proxy["up"] = obMap["up_mbps"]
			}
			if _, ok := util.AsInt64(obMap["down_mbps"]); ok {
				proxy["down"] = obMap["down_mbps"]
			}
			if t == "hysteria" {
				proxy["auth-str"] = obMap["auth_str"]
				if obfs, ok := obMap["obfs"].(string); ok {
					proxy["obfs"] = obfs
				}
			} else {
				proxy["password"] = obMap["password"]
				// mihomo spells it bbr-profile and takes the same three names.
				if profile, ok := obMap["bbr_profile"].(string); ok && profile != "" {
					proxy["bbr-profile"] = profile
				}
				if obfs, ok := obMap["obfs"].(map[string]interface{}); ok {
					proxy["obfs"] = obfs["type"]
					proxy["obfs-password"] = obfs["password"]
					// Gecko's padding range, under mihomo's names for it. An
					// unset or zero size is left out rather than written as 0.
					if obfs["type"] == util.Hysteria2ObfsGecko {
						for option, key := range map[string]string{
							"min_packet_size": "obfs-min-packet-size",
							"max_packet_size": "obfs-max-packet-size",
						} {
							if size, ok := util.AsInt64(obfs[option]); ok && size > 0 {
								proxy[key] = size
							}
						}
					}
				}
			}

			// The same renderer the "mport" link param goes through: mihomo's
			// `ports` and the link both want a dash where sing-box stores a
			// colon, and two copies of that rule drifted apart once already.
			if ports := util.PortHoppingRanges(obMap["server_ports"]); ports != "" {
				proxy["ports"] = ports
			}
		case "mieru":
			// mihomo's mieru proxy: no TLS, and the transport has to be the
			// listener's own. The traffic pattern changes the bytes on the
			// wire, so a client without the server's would not connect.
			proxy["username"] = obMap["username"]
			proxy["password"] = obMap["password"]
			proxy["transport"] = util.MieruTransport(obMap["transport"])
			if pattern, _ := obMap["traffic_pattern"].(string); pattern != "" {
				proxy["traffic-pattern"] = pattern
			}
			if level, _ := obMap["multiplexing"].(string); level != "" {
				proxy["multiplexing"] = level
			}
		case "anytls":
			// sni and skip-cert-verify come from the TLS block below, like
			// every other protocol's. This branch used to copy them itself,
			// unconditionally: no insecure set wrote `skip-cert-verify: null`,
			// and a disabled TLS block still left both on the proxy (#1291).
			proxy["password"] = obMap["password"]
		case "shadowsocks":
			proxy["type"] = "ss"
			proxy["cipher"] = obMap["method"]
			proxy["password"] = obMap["password"]
			// The plain-UDP default is decided below with every other protocol;
			// this branch used to answer for itself whenever the listener was
			// not TCP-only, which made subClashUdp mean nothing here.
			//
			// UDP over TCP is the exception and turns udp on by itself: it is
			// not a default anyone can opt out of later, it is the operator
			// having already said this client carries UDP, and mihomo reads
			// udp-over-tcp only when udp is set. It is also the one form that
			// works on a TCP-only listener -- carrying UDP inside the TCP
			// stream is the whole point -- so the network check below must not
			// gate it.
			if util.UDPOverTCPEnabled(obMap["udp_over_tcp"]) {
				proxy["udp"] = true
				proxy["udp-over-tcp"] = true
			}
		default:
			continue
		}

		// mihomo has no ShadowTLS proxy of its own, only the shadowsocks
		// plugin, so a shadowsocks outbound riding one becomes that single
		// proxy aimed at the ShadowTLS listener. Anything else riding one has
		// no form here at all and is left out rather than served as a proxy
		// that dials its own port directly. A detour to any other outbound is
		// mihomo's dialer-proxy, settled below.
		overShadowTls := false
		if detour, _ := obMap["detour"].(string); detour != "" {
			if target := byTag[detour]; target != nil && target["type"] == "shadowtls" {
				if t != "shadowsocks" {
					continue
				}
				shadowTlsPlugin(proxy, target)
				overShadowTls = true
			} else if target != nil {
				dialerVia[obMap["tag"].(string)] = detour
			}
		}

		// Mihomo keeps UDP off unless the proxy opts in, and subClashUdp is the
		// single switch that decides it -- shadowsocks included, which is why
		// the case above no longer answers for itself. A default, not an
		// override: an outbound restricted to TCP keeps its answer, since
		// getOutbounds copies a TCP-only shadowsocks listener's network onto
		// it even when the operator never opened the client-config tab.
		//
		// Not through ShadowTLS, which carries TCP alone: mihomo would send the
		// plain UDP straight to the ShadowTLS port. UDP over TCP is the way
		// through, and the shadowsocks case has already turned that on.
		network, _ := obMap["network"].(string)
		if defaultUdp && network != "tcp" && !overShadowTls {
			switch proxy["type"] {
			case "vmess", "vless":
				proxy["udp"] = true
				// The panel lets the operator pick the packet encoding per
				// inbound and the sing-box subscription serves it verbatim;
				// hardcoding xudp here would make the two subscriptions
				// disagree about the same inbound. Absent means "none" in the
				// form, and mihomo needs an encoding to carry UDP at all, so
				// only that case falls back to xudp.
				if pe, ok := obMap["packet_encoding"].(string); ok && pe != "" {
					proxy["packet-encoding"] = pe
				} else {
					proxy["packet-encoding"] = "xudp"
				}
			case "trojan", "ss", "socks5", "anytls", "mieru":
				// anytls carries UDP too, and mihomo keeps it TCP-only
				// unless the proxy opts in; leaving it out made the switch
				// look as if it reached only some of the proxies (#1291).
				proxy["udp"] = true
			}
		}

		// TLS params
		//
		// A missing enabled key means off, the same reading the link builders
		// use. It used to mean on here (only an explicit false turned TLS off),
		// so one hand-written or imported row produced a Clash proxy with the
		// full TLS block and a share link with none at all.
		tls, isTls := obMap["tls"].(map[string]interface{})
		if isTls {
			isTls = util.AsBool(tls["enabled"])
		}
		if isTls {
			// A literal true, not the value read back: an absent key wrote
			// `tls: null` into the YAML, and mihomo wants a bool there.
			proxy["tls"] = true

			switch t {
			case "hysteria", "hysteria2", "tuic":
				proxy["alpn"] = []string{"h3"}
			default:
				// Through the same reader the link builders use, rather than
				// passing the raw []interface{} on: mihomo decodes alpn into a
				// []string, so one non-string entry poisons the whole proxy.
				if alpn := util.AsStringList(tls["alpn"]); len(alpn) > 0 {
					proxy["alpn"] = alpn
				}
			}

			// Add reality if exists
			// Comma-ok on enabled as well: a config written by hand, or one
			// carried over from an older schema, can leave the key absent, and
			// the bare assertion took the whole subscription endpoint down.
			if reality, ok := tls["reality"].(map[string]interface{}); ok && util.AsBool(reality["enabled"]) {
				reality_opts := make(map[string]interface{})
				if pbk, ok := reality["public_key"].(string); ok {
					reality_opts["public-key"] = pbk
				}
				if sid, ok := reality["short_id"].(string); ok {
					reality_opts["short-id"] = sid
				}
				// Set by markRealityMLKEM for this panel's own inbounds, and
				// by util.GetOutboundForClash from an external link.
				if mlkem, ok := reality[util.RealityMLKEMKey].(bool); ok {
					reality_opts["support-x25519mlkem768"] = mlkem
				}
				proxy["reality-opts"] = reality_opts
			}
			if fp := clashFingerprint(tls); fp != "" {
				proxy["client-fingerprint"] = fp
			}
			if sni := util.TlsServerName(tls); sni != "" {
				if t == "vless" || t == "vmess" {
					proxy["servername"] = sni
				} else {
					proxy["sni"] = sni
				}
			}
			fingerprint := util.NormalizeCertificateFingerprint(util.AsString(tls[util.ClashCertificateFingerprintKey]))
			if fingerprint == "" {
				fingerprint = util.CertSha256Hex(util.CertPEMFromTLS(tls))
			}
			if fingerprint != "" {
				proxy["fingerprint"] = fingerprint
			}
			// Never turn a public-key pin that Clash cannot express into
			// unrestricted acceptance of any certificate.
			if util.AsBool(tls["insecure"]) && (fingerprint != "" || len(util.AsStringList(tls["certificate_public_key_sha256"])) == 0) {
				proxy["skip-cert-verify"] = true
			}
			// ech outbounds
			if ech, ok := tls["ech"].(map[string]interface{}); ok && util.AsBool(ech["enabled"]) {
				if util.HasECHConfig(ech["config"]) {
					// A config that does not convert is left out whole rather
					// than sent as ECH with a lookup the operator never asked
					// for; ECHConfigBase64 has logged why.
					if config := util.ECHConfigBase64(ech["config"]); config != "" {
						proxy["ech-opts"] = map[string]interface{}{
							"enable": true,
							"config": config,
						}
					}
				} else if name, _ := ech["query_server_name"].(string); strings.TrimSpace(name) != "" {
					// No config, but a name to look it up under: the client
					// asks that domain's DNS (the HTTPS record) for it.
					//
					// Only then. With neither, ech-opts used to be left out and
					// the node connected without ECH, which the server still
					// accepts; a lookup under the server's own name instead
					// stops every row whose config lives in a key_path file, or
					// in a client-side config_path Clash cannot read, the moment
					// there is no HTTPS record to find.
					proxy["ech-opts"] = map[string]interface{}{
						"enable":            true,
						"query-server-name": strings.TrimSpace(name),
					}
				}
			}
		}

		// Transport if exist
		if transport, ok := obMap["transport"].(map[string]interface{}); ok {
			tt, _ := transport["type"].(string)
			switch tt {
			case "http":
				httpOpts := make(map[string]interface{})
				if path, ok := transport["path"].([]interface{}); ok && len(path) > 0 {
					httpOpts["path"] = path[0]
				} else if path, ok := transport["path"].(string); ok {
					httpOpts["path"] = path
				}
				// Through the shared reader as well: getTransport splits the
				// host query param, so an external link carries []string here
				// and the bare .([]interface{}) dropped the Host outright --
				// a listener that routes on it then refuses the request. The
				// path on the line above is a plain string from the same
				// decoder, which is why only the host was lost.
				if hosts := util.AsStringList(transport["host"]); len(hosts) > 0 {
					httpOpts["host"] = hosts[0]
				}
				if isTls {
					proxy["network"] = "h2"
					proxy["h2-opts"] = httpOpts
				} else {
					proxy["network"] = "http"
					// Only the keys that are actually set. Reading them back
					// unconditionally emitted `path: [null]` and `host: null`
					// for a transport that carries neither, and mihomo decodes
					// both as strings. The empty-array case reaches here now
					// that the bounds check above stops it panicking.
					httpProxyOpts := make(map[string]interface{}, 2)
					if path, ok := httpOpts["path"]; ok {
						httpProxyOpts["path"] = []interface{}{path}
					}
					if host, ok := httpOpts["host"]; ok {
						httpProxyOpts["host"] = host
					}
					proxy["http-opts"] = httpProxyOpts
				}
			case "ws", "httpupgrade":
				proxy["network"] = "ws"
				wsOpts := make(map[string]interface{})
				if path, ok := transport["path"].(string); ok {
					wsOpts["path"] = path
				}
				// Every header is carried: a server may require any of them
				// (upstream #1370). mihomo takes one value per header, so a
				// list gives its first, as a sing-box client sends. Host is
				// written once, spelled one way, and as the rule links and the
				// JSON subscription follow -- the transport's own, else the SNI
				// -- so a "host" kept alongside cannot make it two (#1368).
				wsHeaders := map[string]interface{}{}
				if headers, ok := transport["headers"].(map[string]interface{}); ok {
					for name, value := range headers {
						if util.IsHostHeader(name) {
							continue
						}
						if values := util.AsStringList(value); len(values) > 0 {
							wsHeaders[name] = values[0]
						}
					}
				}
				host := util.TransportHost(transport)
				if host == "" {
					host = util.DefaultTransportHost(transport, tls)
				}
				if host != "" {
					wsHeaders["Host"] = host
				}
				if len(wsHeaders) > 0 {
					wsOpts["headers"] = wsHeaders
				}
				// mihomo needs both keys before it will use early data: the
				// header name alone leaves max-early-data at 0, which disables it.
				if maxED, ok := transport["max_early_data"].(float64); ok && maxED > 0 {
					wsOpts["max-early-data"] = int(maxED)
				}
				if ed, ok := transport["early_data_header_name"].(string); ok {
					wsOpts["early-data-header-name"] = ed
				}
				if tt == "httpupgrade" {
					wsOpts["v2ray-http-upgrade"] = true
				}
				proxy["ws-opts"] = wsOpts
			case "xhttp":
				// Only external links carry this (util.GetOutboundForClash):
				// sing-box has no XHTTP transport of its own.
				proxy["network"] = "xhttp"
				proxy["xhttp-opts"] = xhttpOptsFromTransport(transport)
			case "grpc":
				proxy["network"] = "grpc"
				grpcOpts := make(map[string]interface{})
				if service_name, ok := transport["service_name"].(string); ok {
					grpcOpts["grpc-service-name"] = service_name
				}
				proxy["grpc-opts"] = grpcOpts
			}
		}

		// Multiplex
		if mux, ok := obMap["multiplex"].(map[string]interface{}); ok {
			if enabled, ok := mux["enabled"].(bool); ok && enabled {
				smux := make(map[string]interface{})
				smux["enabled"] = true
				if protocol, ok := mux["protocol"].(string); ok {
					smux["protocol"] = protocol
				}
				if _, ok := mux["max_connections"].(float64); ok {
					smux["max-connections"] = mux["max_connections"]
				}
				if _, ok := mux["min_streams"].(float64); ok {
					smux["min-streams"] = mux["min_streams"]
				}
				if _, ok := mux["max_streams"].(float64); ok {
					smux["max-streams"] = mux["max_streams"]
				}
				if _, ok := mux["padding"].(bool); ok {
					smux["padding"] = mux["padding"]
				}
				if brutal, ok := mux["brutal"].(map[string]interface{}); ok {
					if enabled, ok := brutal["enabled"].(bool); ok && enabled {
						brutalOpts := make(map[string]interface{})
						brutalOpts["enabled"] = true
						if _, ok := brutal["up_mbps"].(float64); ok {
							brutalOpts["up"] = brutal["up_mbps"]
						}
						if _, ok := brutal["down_mbps"].(float64); ok {
							brutalOpts["down"] = brutal["down_mbps"]
						}
						smux["brutal-opts"] = brutalOpts
					}
				}
				proxy["smux"] = smux
			}
		}

		proxies = append(proxies, proxy)
		proxyTags = append(proxyTags, obMap["tag"].(string))
	}
	proxies, proxyTags = applyDialerProxies(proxies, proxyTags, dialerVia)

	// Parse the extension template as a yaml.Node so untouched mappings
	// (such as dns.nameserver-policy, where Mihomo matches entries in order)
	// keep their original key order instead of being sorted alphabetically
	// through a map[string]interface{} round-trip.
	var doc yaml.Node
	var output map[string]interface{}
	if err := yaml.Unmarshal([]byte(basicConfig), &doc); err != nil {
		logger.Warning("sub: the Clash extension config is not valid YAML: ", err)
	} else if doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 && doc.Content[0].Kind == yaml.MappingNode {
		if err := doc.Decode(&output); err != nil {
			logger.Warning("sub: the Clash extension config is not valid YAML: ", err)
			output = nil
		}
	}
	if output == nil {
		// Valid YAML that is not a mapping -- a bare scalar, a list, or a
		// document holding only comments -- decodes to a nil map, and so does
		// one that failed to decode at all. The merge below writes into it,
		// which took every Clash subscription down with a 500.
		//
		// The shipped defaults rather than an empty profile: they carry the
		// dns and rules blocks, and mihomo has nothing to route with without
		// them. The operator's own config is what is unusable here, not ours.
		logger.Warning("sub: the Clash extension config is not a YAML mapping, using the defaults")
		doc = yaml.Node{}
		if err := yaml.Unmarshal([]byte(basicClashConfig), &doc); err != nil {
			return "", err
		}
		if err := doc.Decode(&output); err != nil {
			return "", err
		}
	}

	if p, ok := output["proxies"].([]interface{}); ok {
		output["proxies"] = append(p, proxies...)
	} else {
		output["proxies"] = proxies
	}

	origRules, hasOrigRules := output["rules"].([]interface{})
	var origSubRules map[string][]interface{}
	if subRules, ok := output["sub-rules"].(map[string]interface{}); ok {
		origSubRules = make(map[string][]interface{}, len(subRules))
		for name, body := range subRules {
			if rules, ok := body.([]interface{}); ok {
				origSubRules[name] = rules
			}
		}
	}

	if err := buildProxyGroups(output, proxyTags, noDefGrp, sprtAll); err != nil {
		return "", err
	}

	root := doc.Content[0]
	if err := setYAMLMappingKey(root, "proxies", output["proxies"]); err != nil {
		return "", err
	}
	if pg, ok := output["proxy-groups"]; ok {
		if err := setYAMLMappingKey(root, "proxy-groups", pg); err != nil {
			return "", err
		}
	}
	if hasOrigRules {
		if newRules, ok := output["rules"].([]interface{}); ok && !reflect.DeepEqual(origRules, newRules) {
			if err := setYAMLMappingKey(root, "rules", newRules); err != nil {
				return "", err
			}
		}
	}
	if subRules, ok := output["sub-rules"].(map[string]interface{}); ok && len(origSubRules) > 0 {
		subRulesNode := findYAMLMappingValue(root, "sub-rules")
		for name, orig := range origSubRules {
			if updated, ok := subRules[name].([]interface{}); ok && !reflect.DeepEqual(orig, updated) {
				if subRulesNode != nil && subRulesNode.Kind == yaml.MappingNode {
					if err := setYAMLMappingKey(subRulesNode, name, updated); err != nil {
						return "", err
					}
				} else {
					if err := setYAMLMappingKey(root, "sub-rules", subRules); err != nil {
						return "", err
					}
					break
				}
			}
		}
	}

	result, err := yaml.Marshal(&doc)
	if err != nil {
		return "", err
	}
	return string(result), nil
}

func findYAMLMappingValue(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Kind == yaml.ScalarNode && mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func setYAMLMappingKey(mapping *yaml.Node, key string, value interface{}) error {
	var valNode yaml.Node
	if err := valNode.Encode(value); err != nil {
		return err
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Kind == yaml.ScalarNode && mapping.Content[i].Value == key {
			mapping.Content[i+1] = &valNode
			return nil
		}
	}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&valNode,
	)
	return nil
}

// applyDialerProxies gives each proxy in via its dialer-proxy. One whose target
// did not become a proxy -- a type mihomo has no form for, or a proxy dropped
// here -- is dropped as well, rather than served dialling its own server
// directly, the way the JSON subscription would never send it. Dropping one can
// strand another riding it, so it repeats until nothing more goes.
//
// proxies and names are parallel, as ConvertToClashMeta builds them.
func applyDialerProxies(proxies []interface{}, names []string, via map[string]string) ([]interface{}, []string) {
	if len(via) == 0 {
		return proxies, names
	}
	for {
		have := make(map[string]bool, len(names))
		for _, name := range names {
			have[name] = true
		}
		keptProxies := make([]interface{}, 0, len(proxies))
		keptNames := make([]string, 0, len(names))
		for i, name := range names {
			if target, ok := via[name]; ok && !have[target] {
				continue
			}
			keptProxies = append(keptProxies, proxies[i])
			keptNames = append(keptNames, name)
		}
		dropped := len(keptNames) != len(names)
		proxies, names = keptProxies, keptNames
		if !dropped {
			break
		}
	}
	for i, name := range names {
		if target, ok := via[name]; ok {
			if proxy, ok := proxies[i].(map[string]interface{}); ok {
				proxy["dialer-proxy"] = target
			}
		}
	}
	return proxies, names
}

// shadowTlsPlugin points a shadowsocks proxy at the ShadowTLS outbound it rides
// in the sing-box shape, as mihomo's shadow-tls plugin. The connection goes to
// the ShadowTLS listener, so its address replaces the shadowsocks one, and the
// plugin's host is the SNI the handshake has to carry.
func shadowTlsPlugin(proxy map[string]interface{}, target map[string]interface{}) {
	server, _ := target["server"].(string)
	proxy["server"] = util.NormalizeHost(server)
	proxy["port"] = target["server_port"]
	proxy["plugin"] = "shadow-tls"

	opts := map[string]interface{}{"host": server}
	if password, ok := target["password"].(string); ok && password != "" {
		opts["password"] = password
	}
	if version, ok := util.AsInt64(target["version"]); ok {
		opts["version"] = int(version)
	}
	if tls, ok := target["tls"].(map[string]interface{}); ok {
		if sni := util.TlsServerName(tls); sni != "" {
			opts["host"] = sni
		}
		if fp := clashFingerprint(tls); fp != "" {
			proxy["client-fingerprint"] = fp
		}
	}
	proxy["plugin-opts"] = opts
}

// clashFingerprint is the client-fingerprint mihomo wants for a sing-box TLS
// block: the uTLS fingerprint when uTLS is on, "" otherwise. enabled is read
// the way the TLS block's own enabled is, through AsBool. An empty fingerprint
// is "" as well, rather than a `client-fingerprint: ""` mihomo has to make
// sense of.
func clashFingerprint(tls map[string]interface{}) string {
	utls, ok := tls["utls"].(map[string]interface{})
	if !ok || !util.AsBool(utls["enabled"]) {
		return ""
	}
	fp, _ := utls["fingerprint"].(string)
	return fp
}

func buildProxyGroups(output map[string]interface{}, proxyTags []string, noDefGrp bool, sprtAll bool) error {
	customGroups := proxyGroupList(output["proxy-groups"])
	var defaultGroups []map[string]interface{}

	if !noDefGrp {
		if err := yaml.Unmarshal([]byte(ProxyGroups), &defaultGroups); err != nil {
			return err
		}
		defaultGroups[1]["proxies"] = proxyTags
		defaultGroups[0]["proxies"] = append([]string{defaultGroups[1]["name"].(string)}, proxyTags...)
		// Don't inject a duplicate "Auto" if the user already defines one.
		if hasGroupNamed(customGroups, "Auto") {
			defaultGroups = defaultGroups[:1]
			defaultGroups[0]["proxies"] = proxyTags
		}
		// No routes at all — e.g. the client only references node replicas and
		// reconciliation has not written their links yet. A url-test group with
		// an empty proxies list fails mihomo's config parse outright, taking
		// the whole subscription with it (the Clash twin of the empty urltest
		// the JSON path degrades around). Drop Auto and point Proxy at the
		// built-in DIRECT so the profile still imports.
		if len(proxyTags) == 0 {
			defaultGroups = defaultGroups[:1]
			defaultGroups[0]["proxies"] = []string{"DIRECT"}
		}
	}
	// noDefGrp leaves defaultGroups nil, so this is the custom groups alone.
	proxyGroups := mergeProxyGroups(defaultGroups, customGroups)

	known := clashKnownNames(output["proxies"], proxyGroups)
	if len(proxyGroups) > 0 || !noDefGrp {
		resolveProxyGroupTags(proxyGroups, proxyTags, sprtAll, known)
		output["proxy-groups"] = proxyGroups
	}
	pruneUnavailableClashRules(output, known)
	return nil
}

func clashKnownNames(proxies interface{}, groups []map[string]interface{}) map[string]bool {
	known := make(map[string]bool)
	for _, entries := range [][]map[string]interface{}{proxyGroupList(proxies), groups} {
		for _, entry := range entries {
			if name, ok := entry["name"].(string); ok && name != "" {
				known[name] = true
			}
		}
	}
	return known
}

func knownClashName(name string, names map[string]bool) bool {
	if names[name] {
		return true
	}
	switch strings.ToUpper(name) {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL":
		return true
	default:
		return false
	}
}

func clashGroupHasProvider(group map[string]interface{}) bool {
	return len(proxyNames(group["use"])) > 0 || util.AsBool(group["include-all"]) ||
		util.AsBool(group["include-all-proxies"]) || util.AsBool(group["include-all-providers"])
}

func pruneUnavailableClashRules(config map[string]interface{}, names map[string]bool) {
	filter := func(rules []interface{}) []interface{} {
		kept := make([]interface{}, 0, len(rules))
		for _, item := range rules {
			if rule, ok := item.(string); ok {
				// A catch-all cannot just disappear. Keep its position and
				// fail closed if the target is missing for this subscriber.
				kind, target, _ := strings.Cut(rule, ",")
				if strings.EqualFold(strings.TrimSpace(kind), "MATCH") {
					if !knownClashName(strings.TrimSpace(target), names) {
						item = "MATCH,REJECT"
					}
				} else if name := clashRuleTarget(rule); name != "" && !knownClashName(name, names) {
					continue
				}
			}
			kept = append(kept, item)
		}
		return kept
	}
	if rules, ok := config["rules"].([]interface{}); ok {
		config["rules"] = filter(rules)
	}
	if subRules, ok := config["sub-rules"].(map[string]interface{}); ok {
		for name, body := range subRules {
			if rules, ok := body.([]interface{}); ok {
				subRules[name] = filter(rules)
			}
		}
	}
}

// MATCH is handled separately, and SUB-RULE names a rule list.
// Ordinary rule targets are followed only by rule modifiers.
func clashRuleTarget(rule string) string {
	fields := strings.Split(rule, ",")
	if len(fields) < 3 {
		return ""
	}
	switch strings.ToUpper(strings.TrimSpace(fields[0])) {
	case "MATCH", "SUB-RULE":
		return ""
	}
	for index := len(fields) - 1; index >= 2; index-- {
		field := strings.TrimSpace(fields[index])
		switch strings.ToLower(field) {
		case "no-resolve", "src":
			continue
		default:
			return field
		}
	}
	return ""
}

func proxyGroupList(pg interface{}) []map[string]interface{} {
	switch list := pg.(type) {
	case []map[string]interface{}:
		return list
	case []interface{}:
		groups := make([]map[string]interface{}, 0, len(list))
		for _, item := range list {
			if group, ok := item.(map[string]interface{}); ok {
				groups = append(groups, group)
			}
		}
		return groups
	}
	return nil
}

func mergeProxyGroups(base, extra []map[string]interface{}) []map[string]interface{} {
	groups := make([]map[string]interface{}, 0, len(base)+len(extra))
	index := make(map[string]int)

	// Not append(base, extra...): that writes into base's backing array when it
	// has spare capacity, which base[:1] above deliberately leaves.
	all := make([]map[string]interface{}, 0, len(base)+len(extra))
	all = append(all, base...)
	all = append(all, extra...)

	for _, group := range all {
		if gname, ok := group["name"].(string); ok {
			if i, exists := index[gname]; exists {
				mergeProxyGroup(groups[i], group)
				continue
			}
			index[gname] = len(groups)
		}
		groups = append(groups, group)
	}
	return groups
}

func mergeProxyGroup(dst, src map[string]interface{}) {
	for key, value := range src {
		switch key {
		case "name":
			continue
		case "proxies":
			dst["proxies"] = appendProxyNames(proxyNames(dst["proxies"]), proxyNames(value))
		default:
			if _, exists := dst[key]; !exists {
				dst[key] = value
			}
		}
	}
}

func resolveProxyGroupTags(groups []map[string]interface{}, proxyTags []string, sprtAll bool, known map[string]bool) {
	for _, group := range groups {
		proxies := proxyNames(group["proxies"])
		if sprtAll {
			proxies = expandAllProxyTag(proxies, proxyTags)
		}
		if filter, _ := group["filter"].(string); filter != "" {
			proxies = appendProxyNames(proxies, filteredProxyTags(proxyTags, filter))
		}
		members := proxies[:0]
		for _, name := range proxies {
			if knownClashName(name, known) || (!sprtAll && strings.EqualFold(name, "all")) {
				members = append(members, name)
			}
		}
		if len(members) == 0 && !clashGroupHasProvider(group) {
			// Never fill a filtered group with nodes outside its filter.
			if filter, _ := group["filter"].(string); filter == "" {
				members = append([]string(nil), proxyTags...)
			}
			if len(members) == 0 {
				members = []string{"REJECT"}
			}
		}
		if len(members) > 0 {
			group["proxies"] = members
		} else {
			delete(group, "proxies")
		}
	}
}

func expandAllProxyTag(proxies []string, proxyTags []string) []string {
	result := make([]string, 0, len(proxies)+len(proxyTags))
	for _, proxy := range proxies {
		if strings.EqualFold(proxy, "all") {
			result = appendProxyNames(result, proxyTags)
		} else {
			result = appendProxyNames(result, []string{proxy})
		}
	}
	return result
}

func filteredProxyTags(proxyTags []string, filter string) []string {
	re, err := regexp.Compile(filter)
	if err != nil {
		logger.Warning("sub: invalid Clash proxy-group filter:", err)
		return nil
	}
	var result []string
	for _, tag := range proxyTags {
		if re.MatchString(tag) {
			result = append(result, tag)
		}
	}
	return result
}

func proxyNames(value interface{}) []string {
	switch list := value.(type) {
	case []string:
		return append([]string(nil), list...)
	case []interface{}:
		proxies := make([]string, 0, len(list))
		for _, item := range list {
			if name, ok := item.(string); ok {
				proxies = append(proxies, name)
			}
		}
		return proxies
	}
	return nil
}

func appendProxyNames(proxies []string, names []string) []string {
	seen := make(map[string]bool, len(proxies)+len(names))
	result := make([]string, 0, len(proxies)+len(names))
	for _, name := range append(proxies, names...) {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		result = append(result, name)
	}
	return result
}

func hasGroupNamed(groups []map[string]interface{}, name string) bool {
	for _, group := range groups {
		if gname, ok := group["name"].(string); ok && gname == name {
			return true
		}
	}
	return false
}
