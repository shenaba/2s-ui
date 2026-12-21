package service

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"unicode"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
)

type OpenVPNProfile struct {
	Text    string   `json:"text"`
	Missing []string `json:"missing,omitempty"`
}

type openVPNLines []string

func (s *openVPNLines) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		var line string
		if err := json.Unmarshal(raw, &line); err != nil {
			return err
		}
		*s = strings.Split(line, "\n")
		return nil
	}
	var lines []string
	if err := json.Unmarshal(raw, &lines); err != nil {
		return err
	}
	*s = lines
	return nil
}

type openVPNUser struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type openVPNProfileSource struct {
	Mode           string        `json:"mode"`
	Network        string        `json:"network"`
	ListenPort     uint16        `json:"listen_port"`
	MTU            uint32        `json:"mtu"`
	Auth           string        `json:"auth"`
	Cipher         string        `json:"cipher"`
	Ciphers        openVPNLines  `json:"data_ciphers"`
	FallbackCipher string        `json:"data_ciphers_fallback"`
	Address        openVPNLines  `json:"address"`
	Users          []openVPNUser `json:"users"`
	TLS            *struct {
		Certificate             openVPNLines `json:"certificate"`
		VerifyClientCertificate string       `json:"verify_client_certificate"`
		ControlWrap             *struct {
			Type      string       `json:"type"`
			Key       openVPNLines `json:"key"`
			Direction string       `json:"direction"`
		} `json:"control_wrap"`
	} `json:"tls"`
}

type openVPNExportOptions struct {
	Server          string `json:"server"`
	Port            uint16 `json:"openvpn_export_port"`
	DNS             string `json:"dns"`
	RedirectGateway bool   `json:"redirect_gateway"`
	Fingerprint     string `json:"openvpn_server_fingerprint"`
}

func (o *EndpointService) GetOpenVPNProfile(endpointID uint, username, fallbackHost string) (OpenVPNProfile, error) {
	var ep model.Endpoint
	if err := database.GetDB().Preload("Tls").Where("id = ? AND type = ?", endpointID, "openvpn-server").First(&ep).Error; err != nil {
		return OpenVPNProfile{}, errors.New("OpenVPN server endpoint not found")
	}
	return buildOpenVPNProfile(ep, username, fallbackHost)
}

var vpnOptionWord = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var vpnHostnameLabel = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func openVPNHost(raw string) string {
	raw = strings.TrimSpace(raw)
	addr, err := netip.ParseAddr(strings.TrimPrefix(strings.TrimSuffix(raw, "]"), "["))
	if err == nil {
		if addr.Zone() != "" || addr.IsUnspecified() {
			return ""
		}
		return addr.String()
	}
	if len(raw) == 0 || len(raw) > 253 {
		return ""
	}
	for _, label := range strings.Split(strings.TrimSuffix(raw, "."), ".") {
		if !vpnHostnameLabel.MatchString(label) {
			return ""
		}
	}
	return raw
}

func openVPNCredential(s string) bool {
	return s != "" && len(s) <= 1024 && strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == '<' || r == '>'
	}) == -1
}

func openVPNFingerprint(s string) string {
	b, err := hex.DecodeString(strings.ReplaceAll(strings.TrimSpace(s), ":", ""))
	if err != nil || len(b) != 32 {
		return ""
	}
	pairs := make([]string, len(b))
	for i, v := range b {
		pairs[i] = fmt.Sprintf("%02X", v)
	}
	return strings.Join(pairs, ":")
}

// Only fixed OpenVPN static-key markers and hex bytes can enter the profile.
// Drop comments and re-encode lines rather than copying arbitrary option text.
func openVPNSharedKey(lines openVPNLines) string {
	const start, end = "-----BEGIN OpenVPN Static key V1-----", "-----END OpenVPN Static key V1-----"
	var collected []string
	for _, line := range strings.Split(strings.Join(lines, "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			collected = append(collected, line)
		}
	}
	if len(collected) < 3 || collected[0] != start || collected[len(collected)-1] != end {
		return ""
	}
	data, err := hex.DecodeString(strings.Join(collected[1:len(collected)-1], ""))
	if err != nil || len(data) != 256 {
		return ""
	}
	out := []string{start}
	for i := 0; i < len(data); i += 16 {
		out = append(out, hex.EncodeToString(data[i:i+16]))
	}
	return strings.Join(append(out, end), "\n")
}

// An edit that removes the final password user must not accidentally leave a
// TLS endpoint accepting clients without any authentication. Existing
// passwordless endpoints remain editable; a certificate-required server may
// intentionally have no password users. Static-key mode authenticates peers
// with its own shared key and is unaffected.
func allowOpenVPNPasswordUsersChange(candidate, previous model.Endpoint) error {
	unprotected := func(ep model.Endpoint) (bool, error) {
		if ep.Type != "openvpn-server" {
			return false, nil
		}
		raw, err := ep.MarshalJSON()
		if err != nil {
			return false, err
		}
		var state struct {
			Mode  string            `json:"mode"`
			Users []json.RawMessage `json:"users"`
			TLS   *struct {
				VerifyClientCertificate string `json:"verify_client_certificate"`
			} `json:"tls"`
		}
		if err := json.Unmarshal(raw, &state); err != nil {
			return false, err
		}
		return state.Mode != "static_key" && len(state.Users) == 0 && state.TLS != nil &&
			(state.TLS.VerifyClientCertificate == "none" || state.TLS.VerifyClientCertificate == "optional"), nil
	}
	next, err := unprotected(candidate)
	if err != nil || !next {
		return err
	}
	old, err := unprotected(previous)
	if err != nil {
		return err
	}
	if !old {
		return errors.New("keep an OpenVPN user or require client certificates on the TLS server")
	}
	return nil
}

func buildOpenVPNProfile(ep model.Endpoint, name, fallback string) (OpenVPNProfile, error) {
	var out OpenVPNProfile
	if ep.Type != "openvpn-server" {
		return out, errors.New("not an OpenVPN server endpoint")
	}
	raw, err := ep.MarshalJSON() // Same attached TLS precedence as the running core.
	if err != nil {
		return out, errors.New("invalid OpenVPN endpoint settings")
	}
	var cfg openVPNProfileSource
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return out, errors.New("invalid OpenVPN endpoint settings")
	}
	if cfg.Mode != "" && cfg.Mode != "tls" {
		return out, errors.New("per-user export is only available in TLS mode")
	}
	if cfg.TLS == nil {
		return out, errors.New("configure the OpenVPN server TLS settings before exporting")
	}

	var user *openVPNUser
	for i := range cfg.Users {
		if cfg.Users[i].Username == name {
			if user != nil {
				return out, errors.New("multiple OpenVPN users have this username")
			}
			user = &cfg.Users[i]
		}
	}
	if user == nil {
		return out, errors.New("OpenVPN user not found")
	}
	if !openVPNCredential(user.Username) || !openVPNCredential(user.Password) {
		return out, errors.New("OpenVPN export requires a nonempty username and password without line breaks or inline-block markers")
	}

	var ext openVPNExportOptions
	if len(ep.Ext) > 0 && json.Unmarshal(ep.Ext, &ext) != nil {
		return out, errors.New("invalid OpenVPN export settings")
	}
	host := strings.TrimSpace(ext.Server)
	if host == "" {
		host = fallback
	}
	host = openVPNHost(host)
	port := cfg.ListenPort
	if ext.Port != 0 {
		port = ext.Port
	}
	if host == "" || port == 0 {
		return out, errors.New("set a valid OpenVPN export host and port")
	}
	proto := "udp"
	switch cfg.Network {
	case "udp", "":
	case "tcp":
		proto = "tcp-client"
	default:
		return out, errors.New("invalid OpenVPN server transport")
	}

	lines := []string{"client", "dev tun", "proto " + proto, fmt.Sprintf("remote %s %d", host, port), "resolv-retry infinite", "nobind", "persist-key", "persist-tun", "remote-cert-tls server", "auth-nocache", "verb 3"}
	for _, option := range []struct{ directive, value string }{
		{"auth", cfg.Auth},
		{"cipher", cfg.Cipher},
		{"data-ciphers-fallback", cfg.FallbackCipher},
	} {
		if option.value == "" {
			continue
		}
		if !vpnOptionWord.MatchString(option.value) {
			return out, errors.New("invalid OpenVPN cipher or auth value")
		}
		lines = append(lines, option.directive+" "+option.value)
	}
	var ciphers []string
	for _, group := range cfg.Ciphers {
		for _, cipher := range strings.Split(group, ":") {
			if !vpnOptionWord.MatchString(cipher) {
				return out, errors.New("invalid OpenVPN data ciphers")
			}
			ciphers = append(ciphers, cipher)
		}
	}
	if len(ciphers) != 0 {
		lines = append(lines, "data-ciphers "+strings.Join(ciphers, ":"))
	}
	if cfg.MTU != 0 {
		lines = append(lines, fmt.Sprintf("tun-mtu %d", cfg.MTU))
	}

	if ext.RedirectGateway {
		flags := "def1"
		for _, address := range cfg.Address {
			prefix, err := netip.ParsePrefix(address)
			if err == nil && prefix.Addr().Is6() && !prefix.Addr().Is4In6() {
				flags += " ipv6"
				break
			}
		}
		lines = append(lines, "redirect-gateway "+flags)
	}
	for _, value := range strings.Split(ext.DNS, ",") {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		addr, err := netip.ParseAddr(value)
		if err != nil || addr.Zone() != "" {
			return out, errors.New("OpenVPN export DNS needs IP addresses")
		}
		directive := "dhcp-option DNS "
		if addr.Is6() && !addr.Is4In6() {
			directive = "dhcp-option DNS6 "
		}
		lines = append(lines, directive+addr.Unmap().String())
	}

	fingerprint := openVPNFingerprint(util.CertSha256Hex(strings.Join(cfg.TLS.Certificate, "\n")))
	if fingerprint == "" && strings.TrimSpace(ext.Fingerprint) != "" {
		fingerprint = openVPNFingerprint(ext.Fingerprint)
		if fingerprint == "" {
			return out, errors.New("OpenVPN export needs a SHA-256 certificate fingerprint (64 hex digits)")
		}
	}
	if fingerprint == "" {
		lines = append(lines, "# Add the trusted server certificate fingerprint or CA before use.")
		out.Missing = append(out.Missing, "trust")
	} else {
		lines = append(lines, "peer-fingerprint "+fingerprint)
	}

	switch cfg.TLS.VerifyClientCertificate {
	case "optional", "none":
	case "", "require":
		lines = append(lines, "# Add the separate client certificate and private key before use.")
		out.Missing = append(out.Missing, "clientCertificate")
	default:
		return out, errors.New("invalid OpenVPN client certificate policy")
	}
	if wrap := cfg.TLS.ControlWrap; wrap != nil {
		switch wrap.Type {
		case "tls_crypt_v2":
			// The server's wrapping key is not a client key. Never export it.
			lines = append(lines, "# Add the user-specific <tls-crypt-v2> client key before use.")
			out.Missing = append(out.Missing, "clientKey")
		case "tls_auth", "tls_crypt":
			tag := strings.ReplaceAll(wrap.Type, "_", "-")
			key := openVPNSharedKey(wrap.Key)
			if key == "" {
				lines = append(lines, "# Add the shared <"+tag+"> key before use.")
				out.Missing = append(out.Missing, "sharedKey")
			} else {
				if wrap.Type == "tls_auth" {
					switch wrap.Direction {
					case "":
					case "server":
						lines = append(lines, "key-direction 1")
					case "client":
						lines = append(lines, "key-direction 0")
					default:
						return out, errors.New("invalid OpenVPN TLS authentication key direction")
					}
				}
				lines = append(lines, "<"+tag+">", key, "</"+tag+">")
			}
		case "":
		default:
			return out, errors.New("unsupported OpenVPN control channel protection")
		}
	}

	// Credentials go inside this block only. Never stringify the endpoint, its
	// server private key, file paths, or any other user's password to the profile.
	lines = append(lines, "<auth-user-pass>", user.Username, user.Password, "</auth-user-pass>")
	out.Text = strings.Join(lines, "\n") + "\n"
	return out, nil
}
