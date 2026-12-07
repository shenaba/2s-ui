package util

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/shenaba/2s-ui/util/common"
)

func GetOutbound(uri string, i int) (*map[string]interface{}, string, error) {
	return getOutbound(uri, i, false)
}

// Server imports reject options that would silently change the connection.
// Subscription exports retain their existing compatibility behavior.
func GetServerOutbound(uri string, i int) (*map[string]interface{}, string, error) {
	return getOutbound(uri, i, true)
}

func getOutbound(uri string, i int, strict bool) (*map[string]interface{}, string, error) {
	uri = strings.TrimSpace(uri)
	scheme, rest, _ := strings.Cut(uri, "://")
	scheme = strings.ToLower(scheme)
	if scheme == "vmess" {
		out, tag, err := vmess(vmessPayload(uri), i, strict)
		return finishLink(out, tag, err, strict)
	}
	if scheme == "http2" {
		payload := vmessPayload(uri)
		if decoded, err := decodeAnyBase64(payload); err == nil {
			uri = "http2://" + base64.RawURLEncoding.EncodeToString(decoded) + rest[len(payload):]
		}
	}
	if scheme == "hy" || scheme == "hysteria" || scheme == "hy2" || scheme == "hysteria2" {
		// Hysteria allows comma-separated port ranges in the URI authority.
		end := strings.IndexAny(rest, "/?#")
		if end < 0 {
			end = len(rest)
		}
		authority := rest[:end]
		at := strings.LastIndex(authority, "@") + 1
		if host, ports, err := net.SplitHostPort(authority[at:]); err == nil && strings.ContainsAny(ports, ",-:") {
			ranges := serverPortsFromMport(ports)
			if len(ranges) == 0 || (strict && len(ranges) != len(strings.Split(ports, ","))) {
				return nil, "", common.NewError("invalid port range")
			}
			first, _, _ := strings.Cut(ranges[0], ":")
			u, err := url.Parse(scheme + "://" + authority[:at] + net.JoinHostPort(host, first) + rest[end:])
			if err != nil {
				return nil, "", common.NewError("invalid link format")
			}
			q := u.Query()
			if strict && q.Has("mport") {
				return nil, "", common.NewError("conflicting port ranges")
			}
			q.Set("mport", ports)
			u.RawQuery = q.Encode()
			uri = u.String()
		}
	}
	u, err := url.Parse(uri)
	if isShadowsocksLink(uri) && (err != nil || u.User == nil) {
		if rebuilt, ok := rebuildShadowsocksLink(uri); ok {
			u, err = rebuilt, nil
		}
	}
	if err != nil {
		return nil, "", common.NewError("invalid link format")
	}
	if strict {
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return nil, "", common.NewError("invalid link query")
		}
		switch u.Scheme {
		case "vless", "trojan":
			switch strings.ToLower(q.Get("type")) {
			case "", "tcp", "raw", "ws", "http", "h2", "grpc", "quic", "httpupgrade":
			default:
				return nil, "", common.NewError("unsupported sing-box transport")
			}
			if tp := strings.ToLower(q.Get("type")); tp == "" || tp == "tcp" || tp == "raw" {
				if header := q.Get("headerType"); header != "" && header != "none" {
					return nil, "", common.NewError("unsupported raw TCP header")
				}
			}
			if enc := q.Get("encryption"); u.Scheme == "vless" && enc != "" && enc != "none" {
				return nil, "", common.NewError("unsupported VLESS encryption")
			}
			if u.Scheme == "trojan" && !q.Has("security") {
				q.Set("security", "tls")
				u.RawQuery = q.Encode()
			}
		case "ss", "shadowsocks":
			if tp := q.Get("type"); tp != "" && tp != "tcp" && tp != "ws" && tp != "quic" && q.Get("plugin") == "" {
				return nil, "", common.NewError("unsupported Shadowsocks transport")
			}
		case "hy2", "hysteria2":
			obfs, password := q.Get("obfs"), q.Get("obfs-password")
			if (obfs != "" || password != "") && ((obfs != Hysteria2ObfsSalamander && obfs != Hysteria2ObfsGecko) || password == "") {
				return nil, "", common.NewError("invalid Hysteria2 obfuscation")
			}
		case "naive+https", "naive+quic", "http2":
			if q.Get("security") != "" && q.Get("security") != "tls" {
				return nil, "", common.NewError("Naive requires TLS")
			}
			if linkBool(q.Get("insecure")) || linkBool(q.Get("allowInsecure")) {
				return nil, "", common.NewError("Naive does not support disabling certificate verification")
			}
		}
		if security := q.Get("security"); security != "" && security != "tls" && security != "none" && security != "reality" {
			return nil, "", common.NewError("unsupported TLS mode")
		}

		if ports := q.Get("mport"); ports != "" && (scheme == "hy" || scheme == "hy2" || strings.HasPrefix(scheme, "hysteria")) {
			ranges := serverPortsFromMport(ports)
			if len(ranges) != len(strings.Split(ports, ",")) {
				return nil, "", common.NewError("invalid port range")
			}
			for _, part := range ranges {
				start, end, _ := strings.Cut(part, ":")
				a, _ := strconv.Atoi(start)
				b, _ := strconv.Atoi(end)
				if a < 1 || a > b {
					return nil, "", common.NewError("invalid port range")
				}
			}
		}
	}
	var parse func(*url.URL, int) (*map[string]interface{}, string, error)
	switch u.Scheme {
	case "vless":
		parse = vless
	case "trojan":
		parse = trojan
	case "hy", "hysteria":
		parse = hy
	case "hy2", "hysteria2":
		parse = hy2
	case "anytls":
		parse = anytls
	case "tuic":
		parse = tuic
	case "ss", "shadowsocks":
		parse = ss
	case "naive+https", "naive+quic", "http2":
		parse = parseNaiveLink
	case "socks", "socks5":
		parse = socksProxy
	case "http", "https":
		parse = httpProxy
	default:
		return nil, "", common.NewError("Unsupported link format")
	}
	out, tag, err := parse(u, i)
	if err == nil && strict {
		q := u.Query()
		if q.Get("pinSHA256") != "" || q.Get("pcs") != "" {
			tls, _ := (*out)["tls"].(map[string]interface{})
			if tls["certificate_public_key_sha256"] == nil || !AsBool(tls["enabled"]) {
				return nil, "", common.NewError("unsupported certificate pin")
			}
		}
	}
	return finishLink(out, tag, err, strict)
}

func finishLink(out *map[string]interface{}, tag string, err error, strict bool) (*map[string]interface{}, string, error) {
	if err != nil || !strict {
		return out, tag, err
	}
	// Empty optional sections were UI placeholders, not actual core options.
	// Keep the legacy client-export parser unchanged.
	for _, key := range []string{"transport", "tls"} {
		if section, ok := (*out)[key].(map[string]interface{}); ok && len(section) == 0 {
			delete(*out, key)
		}
	}
	typ := AsString((*out)["type"])
	switch typ {
	case "vless", "vmess", "tuic":
		if AsString((*out)["uuid"]) == "" {
			return nil, "", common.NewError("missing UUID")
		}
	case "trojan", "hysteria2", "anytls":
		if AsString((*out)["password"]) == "" {
			return nil, "", common.NewError("missing password")
		}
	}
	switch typ {
	case "naive", "hysteria", "hysteria2", "anytls", "tuic":
		tls, _ := (*out)["tls"].(map[string]interface{})
		if !AsBool(tls["enabled"]) {
			return nil, "", common.NewError("TLS is required by this protocol")
		}
	}
	if tag == "" {
		tag = typ + "-" + AsString((*out)["server"])
		(*out)["tag"] = tag
	}
	return out, tag, nil
}

func linkEndpoint(u *url.URL, defaultPort int) (string, int, error) {
	port := defaultPort
	if p := u.Port(); p != "" {
		port, _ = strconv.Atoi(p)
	}
	if u.Hostname() == "" || port < 1 || port > 65535 || strings.HasSuffix(u.Host, ":") {
		return "", 0, common.NewError("invalid server or port")
	}
	return u.Hostname(), port, nil
}

func linkTag(tag string, i int) string {
	if i > 0 {
		return fmt.Sprintf("%d.%s", i, tag)
	}
	return tag
}

func linkPassword(u *url.URL) string {
	password := u.User.Username()
	if suffix, ok := u.User.Password(); ok {
		password += ":" + suffix
	}
	return password
}

func linkBool(value interface{}) bool {
	return value == true || value == "1" || value == "true" || value == float64(1)
}

// socksProxy and httpProxy read back the links socksLink and httpLink write.
//
// GetOutbound answered "Unsupported link format" for both, and the callers
// drop a link they cannot parse without a word -- so a node replica of a
// socks, http or mixed inbound was served in the plain-link subscription and
// silently missing from the JSON and Clash ones. Those are three of the twelve
// types in InboundTypeWithLink.
//
// Both insist on an explicit port. http:// and https:// are also what an
// ordinary web address looks like, and a text subscription body is fed to
// GetOutbound a line at a time -- so without a rule that tells the two apart,
// every URL in one would become a proxy. A proxy link always carries a port
// (there is no well-known one to fall back on) and never a path.
func proxyEndpoint(u *url.URL) (string, int, error) {
	if u.Path != "" && u.Path != "/" {
		return "", 0, common.NewError("Unsupported link format")
	}
	return linkEndpoint(u, 0)
}

// proxyCredentials copies the userinfo proxyUserinfo wrote. Both fields are
// omitted when there is no userinfo at all: sing-box reads their presence as
// "authenticate", and an empty username and password is not the same request
// as none.
func proxyCredentials(out map[string]interface{}, u *url.URL) {
	if u.User == nil {
		return
	}
	out["username"] = u.User.Username()
	password, _ := u.User.Password()
	out["password"] = password
}

func socksProxy(u *url.URL, i int) (*map[string]interface{}, string, error) {
	host, port, err := proxyEndpoint(u)
	if err != nil {
		return nil, "", err
	}
	tag := linkTag(u.Fragment, i)
	socks := map[string]interface{}{
		"type":        "socks",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		// socksLink writes a SOCKS5 userinfo, and 4/4a carry no password at
		// all. sing-box defaults to 5 too, but writing it keeps the outbound
		// readable on its own.
		"version": "5",
	}
	proxyCredentials(socks, u)
	return &socks, tag, nil
}

func httpProxy(u *url.URL, i int) (*map[string]interface{}, string, error) {
	host, port, err := proxyEndpoint(u)
	if err != nil {
		return nil, "", err
	}
	tag := linkTag(u.Fragment, i)
	http := map[string]interface{}{
		"type":        "http",
		"tag":         tag,
		"server":      host,
		"server_port": port,
	}
	if u.Scheme == "https" {
		// httpLink picks its scheme from each address's own tls.enabled, so
		// the scheme is the only thing in the link that says the listener
		// speaks TLS. server_name is left to sing-box, which defaults it to
		// the server address -- which is what the link carries.
		q := u.Query()
		http["tls"] = getTls("tls", &q)
	}
	proxyCredentials(http, u)
	return &http, tag, nil
}

// vmessPayload is everything after "vmess://", not u.Host: the standard
// alphabet has '/', which url.Parse takes for the start of a path, so a payload
// carrying one was cut short and failed to decode. A non-ASCII remark is enough
// to put one there, and the links this panel generates are standard base64 --
// so a node replica's vmess link could vanish from the JSON and Clash
// subscriptions. No base64 alphabet has '?' or '#', so a query or a remark some
// clients append still ends the payload, as it did before.
func vmessPayload(uri string) string {
	_, payload, _ := strings.Cut(uri, "://")
	if end := strings.IndexAny(payload, "?#"); end != -1 {
		payload = payload[:end]
	}
	return payload
}

func vmess(data string, i int, strict bool) (*map[string]interface{}, string, error) {
	dataByte, err := B64StrToByte(data)
	if err != nil {
		return nil, "", err
	}
	var dataJson map[string]interface{}
	err = json.Unmarshal(dataByte, &dataJson)
	if err != nil {
		return nil, "", err
	}
	// VMess encodes its URI fields as JSON. Translate their names once and
	// use the same TLS and transport readers as VLESS and Trojan.
	q := url.Values{}
	for _, key := range []string{"host", "path", "sni", "alpn", "fp", "ech", "pcs", "pinSHA256"} {
		if value := AsString(dataJson[key]); value != "" {
			q.Set(key, value)
		}
	}
	q.Set("headerType", AsString(dataJson["type"]))
	q.Set("serviceName", AsString(dataJson["path"]))
	network := strings.ToLower(AsString(dataJson["net"]))
	if strict && (network == "" || network == "tcp") && q.Get("headerType") != "" && q.Get("headerType") != "none" {
		return nil, "", common.NewError("unsupported raw TCP header")
	}
	transport := getTransport(network, &q)
	if len(transport) == 0 && network != "" && network != "tcp" {
		return nil, "", common.NewError("Invalid vmess")
	}
	tls := map[string]interface{}{}
	if AsString(dataJson["tls"]) == "tls" {
		if linkBool(dataJson["allowInsecure"]) || linkBool(dataJson["insecure"]) {
			q.Set("insecure", "1")
		}
		tls = getTls("tls", &q)
	}
	if strict && (q.Get("pcs") != "" || q.Get("pinSHA256") != "") && tls["certificate_public_key_sha256"] == nil {
		return nil, "", common.NewError("unsupported certificate pin")
	}
	tag := linkTag(AsString(dataJson["ps"]), i)
	alter_id, aidErr := strconv.Atoi(fmt.Sprint(dataJson["aid"]))
	if strict && dataJson["aid"] != nil && (aidErr != nil || alter_id < 0 || alter_id > 65535) {
		return nil, "", common.NewError("invalid VMess alter_id")
	}
	security := AsString(dataJson["scy"])
	if security == "" {
		security = "auto"
	}
	// A vmess link carries the port as a *string* by convention -- vmessLink
	// writes fmt.Sprintf("%.0f", port) and so does every other generator -- and
	// this used to hand that string on as server_port. sing-box declares the
	// field uint16 and refuses a JSON string, which fails the **whole** config
	// rather than this one outbound: a single vmess node replica took the
	// entire sing-box subscription down for every client referencing it. The
	// Clash side survived only because mihomo decodes weakly typed.
	//
	// Both shapes are read: some clients write the port as a number instead.
	// Every other protocol here reaches server_port through strconv.Atoi, so
	// this was the only one left carrying the wrong type.
	vmess_port, err := strconv.Atoi(fmt.Sprint(dataJson["port"]))
	if err != nil || vmess_port < 1 || vmess_port > 65535 || AsString(dataJson["add"]) == "" {
		return nil, "", common.NewError("invalid VMess server or port")
	}
	vmess := map[string]interface{}{
		"type":        "vmess",
		"tag":         tag,
		"server":      NormalizeHost(AsString(dataJson["add"])),
		"server_port": vmess_port,
		"uuid":        dataJson["id"],
		"security":    security,
		"alter_id":    alter_id,
		"tls":         tls,
		"transport":   transport,
	}
	return &vmess, tag, err
}

func vless(u *url.URL, i int) (*map[string]interface{}, string, error) {
	query, _ := url.ParseQuery(u.RawQuery)
	security := query.Get("security")
	defaultPort := 80
	if security == "tls" || security == "reality" {
		defaultPort = 443
	}
	host, port, err := linkEndpoint(u, defaultPort)
	if err != nil {
		return nil, "", err
	}
	tp_type := query.Get("type")
	tag := linkTag(u.Fragment, i)
	vless := map[string]interface{}{
		"type":        "vless",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"uuid":        u.User.Username(),
		"flow":        query.Get("flow"),
		"tls":         getTls(security, &query),
		"transport":   getTransport(tp_type, &query),
	}
	value := query.Get("packet_encoding")
	if value == "" {
		value = query.Get("packetEncoding")
	}
	if value != "" {
		vless["packet_encoding"] = value
	}
	return &vless, tag, nil
}

func trojan(u *url.URL, i int) (*map[string]interface{}, string, error) {
	query, _ := url.ParseQuery(u.RawQuery)
	security := query.Get("security")
	defaultPort := 80
	if security == "tls" || security == "reality" {
		defaultPort = 443
	}
	host, port, err := linkEndpoint(u, defaultPort)
	if err != nil {
		return nil, "", err
	}
	tp_type := query.Get("type")
	tag := linkTag(u.Fragment, i)
	trojan := map[string]interface{}{
		"type":        "trojan",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"password":    linkPassword(u),
		"tls":         getTls(security, &query),
		"transport":   getTransport(tp_type, &query),
	}
	return &trojan, tag, nil
}

func hy(u *url.URL, i int) (*map[string]interface{}, string, error) {
	query, _ := url.ParseQuery(u.RawQuery)
	host, port, err := linkEndpoint(u, 443)
	if err != nil {
		return nil, "", err
	}

	security := query.Get("security")
	if len(security) == 0 {
		security = "tls"
	}

	tag := linkTag(u.Fragment, i)
	hy := map[string]interface{}{
		"type":        "hysteria",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"obfs":        query.Get("obfsParam"),
		"auth_str":    query.Get("auth"),
		"tls":         getQuicTls(security, &query),
	}
	down, _ := strconv.Atoi(query.Get("downmbps"))
	up, _ := strconv.Atoi(query.Get("upmbps"))
	recv_window_conn, _ := strconv.Atoi(query.Get("recv_window_conn"))
	recv_window, _ := strconv.Atoi(query.Get("recv_window"))
	// Both bandwidths are mandatory for hysteria v1 and the URI makes them
	// optional, so a link can legally arrive without them -- and sing-quic
	// refuses such a client with "missing upload speed" at start-up, after the
	// document has already parsed. That failure is not survivable by the one
	// outbound: option.Options fails whole, so a single bandwidth-less external
	// link costs every client referencing it its entire sing-box subscription.
	//
	// Refused as a link instead. GetExternalOutbounds already skips a link it
	// cannot decode, so the bad one drops itself rather than the document, and
	// api/linkConvert tells the operator why at the moment they paste it --
	// which is the only place a useful message can still reach them.
	if down <= 0 || up <= 0 {
		return nil, "", common.NewError("hysteria link is missing upmbps/downmbps, which sing-box requires")
	}
	if obfs := query.Get("obfs"); obfs != "" && query.Get("obfsParam") == "" {
		hy["obfs"] = obfs
	}
	if ports := serverPortsFromMport(query.Get("mport")); len(ports) > 0 {
		hy["server_ports"] = ports
	}
	hy["down_mbps"] = down
	hy["up_mbps"] = up
	if recv_window_conn > 0 {
		hy["recv_window_conn"] = recv_window_conn
	}
	if recv_window > 0 {
		hy["recv_window"] = recv_window
	}
	return &hy, tag, nil
}

// The hysteria2 obfs types, as sing-box's constant package spells them. This
// package stays clear of the sing-box module, so they are repeated here once
// for the link parser and the Clash export to share; a test in sub, which does
// import sing-box, holds them to the originals.
const (
	Hysteria2ObfsSalamander = "salamander"
	Hysteria2ObfsGecko      = "gecko"
)

func hy2(u *url.URL, i int) (*map[string]interface{}, string, error) {
	query, _ := url.ParseQuery(u.RawQuery)
	host, port, err := linkEndpoint(u, 443)
	if err != nil {
		return nil, "", err
	}

	security := query.Get("security")
	if len(security) == 0 {
		security = "tls"
	}

	tag := linkTag(u.Fragment, i)
	hy2 := map[string]interface{}{
		"type":        "hysteria2",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"password":    linkPassword(u),
		"tls":         getQuicTls(security, &query),
	}
	down, _ := strconv.Atoi(query.Get("downmbps"))
	up, _ := strconv.Atoi(query.Get("upmbps"))
	obfs := query.Get("obfs")
	mport := serverPortsFromMport(query.Get("mport"))
	if down > 0 {
		hy2["down_mbps"] = down
	}
	if up > 0 {
		hy2["up_mbps"] = up
	}
	// Both types sing-box knows. The URI scheme carries no packet sizes for
	// gecko, and none are needed: they only shape what this side sends, and a
	// client without them pads to its core's own default range.
	//
	// Only with a password, though. sing-box and mihomo both refuse an obfs
	// that has none, and a refused outbound takes the subscriber's whole
	// config with it, where an outbound with no obfs is one node that does
	// not connect.
	obfsPassword := query.Get("obfs-password")
	switch obfs {
	case Hysteria2ObfsSalamander, Hysteria2ObfsGecko:
		if obfsPassword != "" {
			hy2["obfs"] = map[string]interface{}{
				"type":     obfs,
				"password": obfsPassword,
			}
		}
	}
	if len(mport) > 0 {
		hy2["server_ports"] = mport
	}
	return &hy2, tag, nil
}

func anytls(u *url.URL, i int) (*map[string]interface{}, string, error) {
	query, _ := url.ParseQuery(u.RawQuery)
	host, port, err := linkEndpoint(u, 443)
	if err != nil {
		return nil, "", err
	}

	security := query.Get("security")
	if len(security) == 0 {
		security = "tls"
	}

	tag := linkTag(u.Fragment, i)
	anytls := map[string]interface{}{
		"type":        "anytls",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"password":    linkPassword(u),
		"tls":         getTls(security, &query),
	}
	return &anytls, tag, nil
}

func tuic(u *url.URL, i int) (*map[string]interface{}, string, error) {
	query, _ := url.ParseQuery(u.RawQuery)
	host, port, err := linkEndpoint(u, 443)
	if err != nil {
		return nil, "", err
	}

	security := query.Get("security")
	if len(security) == 0 {
		security = "tls"
	}

	tag := linkTag(u.Fragment, i)
	password, _ := u.User.Password()
	tuic := map[string]interface{}{
		"type":               "tuic",
		"tag":                tag,
		"server":             host,
		"server_port":        port,
		"uuid":               u.User.Username(),
		"password":           password,
		"congestion_control": query.Get("congestion_control"),
		"udp_relay_mode":     query.Get("udp_relay_mode"),
		"tls":                getQuicTls(security, &query),
	}
	for _, key := range []string{"udp_over_stream", "zero_rtt_handshake"} {
		if query.Has(key) {
			tuic[key] = linkBool(query.Get(key))
		} else if alias := strings.ReplaceAll(key, "_", "-"); query.Has(alias) {
			tuic[key] = linkBool(query.Get(alias))
		}
	}
	if value := query.Get("heartbeat"); value != "" {
		tuic["heartbeat"] = value
	}
	return &tuic, tag, nil
}

func isShadowsocksLink(uri string) bool {
	scheme, _, ok := strings.Cut(uri, "://")
	return ok && (strings.EqualFold(scheme, "ss") || strings.EqualFold(scheme, "shadowsocks"))
}

// rebuildShadowsocksLink rewrites the ss links url.Parse cannot find a
// userinfo in as a SIP002 link with a base64url userinfo, which it reads whole.
// Each of these was dropped from every subscription that parses links (#1281):
//
//   - the legacy form, ss://BASE64(method:password@host:port), which has no
//     userinfo to find -- providers still serve it;
//   - a userinfo in standard base64 with a '/' in it: url.Parse ends the
//     authority there, so the '@' lands in the path;
//   - a plain-text 2022 userinfo whose base64 key has a '/', which SIP002 says
//     to percent-encode and some generators do not.
//
// Only reached when the plain parse failed or found no userinfo, so a link that
// already parses is never touched.
func rebuildShadowsocksLink(uri string) (*url.URL, bool) {
	scheme, rest, _ := strings.Cut(uri, "://")
	rest, fragment, hasFragment := strings.Cut(rest, "#")

	var userInfo, hostAndRest string
	if at := strings.Index(rest, "@"); at != -1 {
		// A base64 userinfo has no '@', so the first one ends it.
		encoded := rest[:at]
		hostAndRest = rest[at+1:]
		if decoded, err := decodeAnyBase64(encoded); err == nil {
			userInfo = string(decoded)
		} else if plain, err := url.PathUnescape(encoded); err == nil {
			userInfo = plain
		} else {
			return nil, false
		}
	} else {
		// Legacy: the whole body is one blob, possibly followed by a plugin
		// query. A trailing '/' may be the separator before that query or the
		// blob's own last character, so both readings are tried.
		body, query, hasQuery := strings.Cut(rest, "?")
		decoded, err := decodeAnyBase64(body)
		if err != nil {
			if decoded, err = decodeAnyBase64(strings.TrimSuffix(body, "/")); err != nil {
				return nil, false
			}
		}
		// The last '@': a password may hold one, a host:port cannot.
		at := strings.LastIndex(string(decoded), "@")
		if at == -1 {
			return nil, false
		}
		userInfo, hostAndRest = string(decoded[:at]), string(decoded[at+1:])
		if hasQuery {
			hostAndRest += "/?" + query
		}
	}
	if method, _, ok := strings.Cut(userInfo, ":"); !ok || method == "" {
		return nil, false
	}

	rebuilt := scheme + "://" + base64.RawURLEncoding.EncodeToString([]byte(userInfo)) + "@" + hostAndRest
	if hasFragment {
		rebuilt += "#" + fragment
	}
	u, err := url.Parse(rebuilt)
	if err != nil || u.User == nil {
		return nil, false
	}
	return u, true
}

func ss(u *url.URL, i int) (*map[string]interface{}, string, error) {
	query, _ := url.ParseQuery(u.RawQuery)
	host, port, err := linkEndpoint(u, 443)
	if err != nil {
		return nil, "", err
	}
	method := u.User.Username()
	password, ok := u.User.Password()
	if !ok {
		// Any base64 form: SIP002 mandates base64url without padding, which is
		// what this panel now writes and what third-party links carry, while
		// links written before that are standard base64.
		decrypted := StrOrBase64AnyEncoded(method)
		decrypted_arr := strings.Split(decrypted, ":")
		if len(decrypted_arr) > 1 {
			method = decrypted_arr[0]
			password = strings.Join(decrypted_arr[1:], ":")
		} else {
			return nil, "", common.NewError("Unsupported shadowsocks")
		}
	}

	tag := linkTag(u.Fragment, i)
	ss := map[string]interface{}{
		"type":        "shadowsocks",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"method":      method,
		"password":    password,
	}

	v2ray_type := query.Get("type")
	if v2ray_type == "ws" || v2ray_type == "quic" {
		pl_arr := []string{}
		host_header := query.Get("host")
		if query.Get("security") == "tls" {
			pl_arr = append(pl_arr, "tls")
		}
		if v2ray_type == "quic" {
			pl_arr = append(pl_arr, "mode=quic")
		}
		if len(host_header) > 0 {
			pl_arr = append(pl_arr, "host="+host_header)
		}
		if path := query.Get("path"); path != "" {
			pl_arr = append(pl_arr, "path="+path)
		}
		ss["plugin"] = "v2ray-plugin"
		ss["plugin_opts"] = strings.Join(pl_arr, ";")
	}
	plugin := query.Get("plugin")
	if plugin != "" && plugin != "none" {
		pl_arr := strings.Split(plugin, ";")
		if len(pl_arr) > 0 {
			ss["plugin"] = pl_arr[0]
			ss["plugin_opts"] = strings.Join(pl_arr[1:], ";")
		}
	}
	return &ss, tag, nil
}

func parseNaiveLink(u *url.URL, i int) (*map[string]interface{}, string, error) {
	if u.Scheme == "http2" {
		decoded := StrOrBase64AnyEncoded(u.Hostname())
		at := strings.LastIndex(decoded, "@")
		if at < 0 {
			return nil, "", common.NewError("Invalid naive link (http2)")
		}
		username, password, ok := strings.Cut(decoded[:at], ":")
		if !ok {
			return nil, "", common.NewError("Invalid naive credentials")
		}
		u.Host, u.User = decoded[at+1:], url.UserPassword(username, password)
	}
	host, port, err := linkEndpoint(u, 443)
	if err != nil {
		return nil, "", err
	}
	username := u.User.Username()
	password, _ := u.User.Password()

	tag := linkTag(u.Fragment, i)
	if tag == "" {
		tag = fmt.Sprintf("naive-%d", i)
	}

	naive := map[string]interface{}{
		"type":        "naive",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"username":    username,
		"password":    password,
		"tls":         map[string]interface{}{"enabled": true},
	}

	query := u.Query()
	sni := query.Get("sni")
	if sni == "" {
		sni = query.Get("peer")
	}
	if sni != "" {
		naive["tls"].(map[string]interface{})["server_name"] = sni
	}
	if ech := echFromLink(query.Get("ech")); ech != nil {
		naive["tls"].(map[string]interface{})["ech"] = ech
	}
	if linkBool(query.Get("tfo")) {
		naive["tcp_fast_open"] = true
	}
	// insecure= and alpn= are not carried over: sing-box's naive outbound
	// refuses to be built with either (StripNaiveTls), so honouring them
	// produced an outbound that could not start, and in a JSON subscription
	// a config the client refused outright.
	if u.Scheme == "naive+quic" {
		naive["quic"] = true
	}

	return &naive, tag, nil
}

func setWSEarlyData(transport map[string]interface{}, path, ed, header string) {
	if base, query, ok := strings.Cut(path, "?"); ok {
		parts := strings.Split(query, "&")
		kept := parts[:0]
		for _, part := range parts {
			if key, value, ok := strings.Cut(part, "="); ok && key == "ed" {
				if n, err := strconv.Atoi(value); err == nil && n >= 0 && n <= 65535 {
					if ed == "" {
						ed = value
					}
					continue
				}
			}
			kept = append(kept, part)
		}
		path = base
		if len(kept) != 0 {
			path += "?" + strings.Join(kept, "&")
		}
	}
	transport["path"] = path
	if n, err := strconv.Atoi(ed); err == nil && n > 0 && n <= 65535 {
		transport["max_early_data"] = n
		if header == "" {
			header = "Sec-WebSocket-Protocol"
		}
		transport["early_data_header_name"] = header
	}
}

func getTransport(tp_type string, q *url.Values) map[string]interface{} {
	transport := map[string]interface{}{}
	tp_host := q.Get("host")
	tp_path := q.Get("path")
	switch strings.ToLower(tp_type) {
	case "tcp", "raw", "":
		if q.Get("headerType") == "http" {
			transport["type"] = "http"
			if len(tp_host) > 0 {
				transport["host"] = strings.Split(tp_host, ",")
			}
			transport["path"] = tp_path
		}
	case "http", "h2":
		transport["type"] = "http"
		if len(tp_host) > 0 {
			transport["host"] = strings.Split(tp_host, ",")
		}
		transport["path"] = tp_path
	case "ws":
		transport["type"] = "ws"
		setWSEarlyData(transport, tp_path, q.Get("ed"), q.Get("eh"))
		if len(tp_host) > 0 {
			transport["headers"] = map[string]interface{}{
				"Host": tp_host,
			}
		}
	case "quic":
		transport["type"] = "quic"
	case "grpc":
		transport["type"] = "grpc"
		transport["service_name"] = q.Get("serviceName")
	case "httpupgrade":
		transport["type"] = "httpupgrade"
		transport["path"] = tp_path
		transport["host"] = tp_host
	}
	return transport
}

// RealityMLKEMKey is the share-link parameter and mihomo reality-opts key for
// REALITY's X25519MLKEM768 key share. GetOutboundForClash (and, for local
// inbounds, the Clash export itself) stores it under the same name on the
// outbound's tls.reality, for ConvertToClashMeta to read back; WithRealityMLKEM
// writes it onto the panel's own vless share links.
const RealityMLKEMKey = "support-x25519mlkem768"

// GetOutboundForClash is GetOutbound for the Clash export, which can carry an
// Xray XHTTP transport that sing-box cannot. A vless link with type=xhttp (or
// its old name splithttp) keeps host/path/mode and the JSON "extra" blob on its
// transport for ConvertToClashMeta to map onto mihomo's xhttp-opts. Everything
// else, and every sing-box JSON caller, gets GetOutbound's result unchanged.
// sing-box has no XHTTP transport, and getTransport leaves one empty, so there
// such a link is still served as a plain-TCP vless -- a node that cannot
// connect, as it was before the Clash export learned this.
func GetOutboundForClash(uri string, i int) (*map[string]interface{}, string, error) {
	outbound, tag, err := GetOutbound(uri, i)
	if err != nil || outbound == nil {
		return outbound, tag, err
	}
	u, parseErr := url.Parse(uri)
	if parseErr != nil || u.Scheme != "vless" {
		return outbound, tag, err
	}
	q := u.Query()
	// Xray's VLESS Encryption (the mlkem768x25519plus... string). mihomo
	// speaks it, sing-box has no such field and rejects an outbound carrying
	// one, so like XHTTP it rides only this path. "none" is the default and
	// says nothing.
	if encryption := strings.TrimSpace(q.Get("encryption")); encryption != "" && encryption != "none" {
		(*outbound)["encryption"] = encryption
	}
	// REALITY's ML-KEM key share (#346), mihomo's support-x25519mlkem768.
	// sing-box's reality client has no such option and rejects unknown fields,
	// so it too rides only this path. Read the way mihomo's own link converter
	// reads it (MetaCubeX/mihomo#3199): strconv.ParseBool, an explicit false
	// kept, empty or unparsable left unset, and nothing without a public key.
	if value := q.Get(RealityMLKEMKey); value != "" {
		if enabled, parseErr := strconv.ParseBool(value); parseErr == nil {
			if tls, ok := (*outbound)["tls"].(map[string]interface{}); ok {
				if reality, ok := tls["reality"].(map[string]interface{}); ok {
					if pbk, _ := reality["public_key"].(string); pbk != "" {
						reality[RealityMLKEMKey] = enabled
					}
				}
			}
		}
	}
	tp := strings.ToLower(q.Get("type"))
	if tp != "xhttp" && tp != "splithttp" {
		return outbound, tag, err
	}
	transport := map[string]interface{}{"type": "xhttp"}
	// Presence, not value: an explicit empty host still overrides the one in
	// extra (xhttpOptsFromTransport).
	for _, key := range []string{"host", "path", "mode"} {
		if q.Has(key) {
			transport[key] = q.Get(key)
		}
	}
	if raw := q.Get("extra"); raw != "" && raw != "null" {
		var extra map[string]interface{}
		// UseNumber keeps byte counts like scMaxEachPostBytes exact, and the
		// second Decode refuses an extra with anything after the object.
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&extra) == nil && len(extra) > 0 {
			var trailing interface{}
			if decoder.Decode(&trailing) == io.EOF {
				transport["extra"] = extra
			}
		}
	}
	(*outbound)["transport"] = transport
	return outbound, tag, nil
}

// getQuicTls is getTls for hysteria, hysteria2 and tuic links, which can carry
// an fp that their protocol cannot honour (StripQuicTls).
func getQuicTls(security string, q *url.Values) map[string]interface{} {
	tls := getTls(security, q)
	delete(tls, "utls")
	return tls
}

func getTls(security string, q *url.Values) map[string]interface{} {
	tls := map[string]interface{}{}
	tls_fp := q.Get("fp")
	tls_sni := q.Get("sni")
	tls_allow_insecure := q.Get("allowInsecure")
	tls_insecure := q.Get("insecure")
	tls_alpn := q.Get("alpn")
	tls_ech := q.Get("ech")
	disable_sni := q.Get("disable_sni")
	switch security {
	case "tls":
		tls["enabled"] = true
	case "reality":
		tls["enabled"] = true
		tls["reality"] = map[string]interface{}{
			"enabled":    true,
			"public_key": q.Get("pbk"),
			"short_id":   q.Get("sid"),
		}
	}
	if tls_sni == "" {
		tls_sni = q.Get("peer")
	}
	if len(tls_sni) > 0 {
		tls["server_name"] = tls_sni
	}
	pin := q.Get("pinSHA256")
	if pin == "" {
		pin = q.Get("pcs")
	}
	if raw, err := decodeAnyBase64(pin); err == nil && len(raw) == 32 {
		tls["certificate_public_key_sha256"] = []string{base64.StdEncoding.EncodeToString(raw)}
	}
	if len(tls_alpn) > 0 {
		tls["alpn"] = strings.Split(tls_alpn, ",")
	}
	if tls_insecure == "1" || tls_insecure == "true" || tls_allow_insecure == "1" || tls_allow_insecure == "true" {
		tls["insecure"] = true
	}
	if len(tls_fp) > 0 {
		tls["utls"] = map[string]interface{}{
			"enabled":     true,
			"fingerprint": tls_fp,
		}
	}
	if ech := echFromLink(tls_ech); ech != nil {
		tls["ech"] = ech
	}
	if disable_sni == "1" || disable_sni == "true" {
		tls["disable_sni"] = true
	}
	return tls
}
