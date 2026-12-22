package util

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/util/common"
	"golang.org/x/sync/singleflight"
)

// maxExternalSubBytes bounds one external subscription body.
const maxExternalSubBytes = 8 << 20

// MaxExternalSubNodes bounds entries from one untrusted external source.
const MaxExternalSubNodes = 2000

// One client for the process, not one per call: a custom Transport holds its
// idle connections forever (zero IdleConnTimeout) and is never collected, so
// building one per call leaked a socket for every external link in every
// subscription fetch (issue #176). Sharing it also lets repeat fetches of the
// same upstream reuse a connection.
//
// It verifies the certificate: the response is turned into the outbound
// configurations this panel serves to its own subscribers, so whoever can
// intercept the fetch chooses the servers every one of those clients connects
// to -- and the panel would report success the whole time. This drops support
// for a source with a self-signed certificate, or one reached by bare IP.
// There is no setting to turn that off, deliberately: a source worth trusting
// with that is worth a real certificate, and a toggle would be found by
// exactly the operators who should not use it.
var externalSubClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: checkExternalSubRedirect,
	Transport: &http.Transport{
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext:            dialExternalSub,
		MaxResponseHeaderBytes: 64 << 10,
		MaxIdleConns:           32,
		MaxConnsPerHost:        8,
		IdleConnTimeout:        90 * time.Second,
	},
}

var subscriptionFetches singleflight.Group

func GetExternalLink(source string) string {
	// Share only simultaneous reads of the same full URL, never cache tokens.
	body, _, _ := subscriptionFetches.Do(source, func() (any, error) {
		return fetchExternalSub(externalSubClient, source), nil
	})
	return body.(string)
}

func fetchExternalSub(client *http.Client, source string) string {
	u, err := url.Parse(source)
	if err != nil {
		logger.Warning("sub: invalid external subscription URL")
		return ""
	}
	if allowedLANSubscription(u) {
		client = lanSubscriptionClient(u)
	} else if err := validateExternalSubURL(u); err != nil {
		logger.Warning("sub: ", err)
		return ""
	}
	response, err := client.Get(source)
	if err != nil {
		// The error may contain the source URL and its subscription token.
		logger.Warning("sub: external subscription HTTP request failed")
		return ""
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		logger.Warning("sub: external subscription returned HTTP status ", response.StatusCode)
		return ""
	}

	// The body is an operator-configured URL's answer, which is not this
	// panel's to size: an unbounded ReadAll lets a redirect to a large file --
	// or a source that simply never stops -- take the process's memory with it,
	// on a fetch that runs on every subscription request. Eight mebibytes is
	// far past any real subscription; what does not fit is treated as a source
	// that cannot be read, since a truncated one would be served as if it were
	// the whole list.
	body, err := io.ReadAll(io.LimitReader(response.Body, maxExternalSubBytes+1))
	if err != nil {
		logger.Warning("sub: failed to read external subscription response body")
		return ""
	}
	if len(body) > maxExternalSubBytes {
		logger.Warning("sub: external subscription is larger than ",
			maxExternalSubBytes, " bytes, ignoring it")
		return ""
	}

	return DecodeExternalSubBody(string(body))
}

// DecodeExternalSubBody decodes textual subscription bodies from providers.
func DecodeExternalSubBody(body string) string {
	// Any base64 form: providers serve unpadded and URL-safe bodies as well,
	// and standard-only decoding handed those on as one line of base64, from
	// which no link could be read (#1281). Trimmed first, since the decoders
	// skip line breaks but not other whitespace; a body that is not base64 is
	// returned as it came.
	if decoded, err := decodeAnyBase64(strings.TrimSpace(body)); err == nil {
		return string(decoded)
	}
	return body
}

func GetExternalSub(source string) ([]map[string]interface{}, error) {
	return parseExternalSub(GetExternalLink(source), GetOutbound)
}

// GetExternalSubForClash reads a text subscription's links with
// GetOutboundForClash, so its XHTTP nodes reach the Clash export intact.
func GetExternalSubForClash(source string) ([]map[string]interface{}, error) {
	return parseExternalSub(GetExternalLink(source), GetOutboundForClash)
}

// ParseExternalSubBody converts a plaintext, JSON, or base64 subscription body
// without making a network request. For Clash, use its extended link parser.
func ParseExternalSubBody(body string, clash bool) ([]map[string]interface{}, error) {
	if len(body) > maxExternalSubBytes {
		return nil, common.NewErrorf("external subscription exceeds %d bytes", maxExternalSubBytes)
	}
	parseLink := GetOutbound
	if clash {
		parseLink = GetOutboundForClash
	}
	return parseExternalSub(DecodeExternalSubBody(body), parseLink)
}

func parseExternalSub(data string, parseLink func(string, int) (*map[string]interface{}, string, error)) ([]map[string]interface{}, error) {
	var result []map[string]interface{}
	data = strings.TrimSpace(data)
	if data == "" {
		return nil, common.NewError("no result")
	}
	if strings.HasPrefix(data, "{") {
		// Only decode the field we use, rather than materializing unrelated
		// DNS, routes, experimental options, or other provider config.
		var config struct {
			Outbounds json.RawMessage `json:"outbounds"`
		}
		if err := json.Unmarshal([]byte(data), &config); err != nil {
			return nil, common.NewError("invalid external subscription JSON")
		}
		dec := json.NewDecoder(bytes.NewReader(config.Outbounds))
		if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
			return nil, common.NewError("no outbounds in external subscription")
		}
		for count := 0; dec.More(); count++ {
			if count >= MaxExternalSubNodes {
				return nil, common.NewErrorf("external subscription exceeds %d entries", MaxExternalSubNodes)
			}
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return nil, common.NewError("invalid external subscription JSON")
			}
			var node map[string]interface{}
			if !shallowSubscriptionJSON(raw) {
				continue
			}
			if err := json.Unmarshal(raw, &node); err != nil || !acceptableExternalOutbound(node) {
				continue
			}
			result = append(result, node)
		}
	} else {
		links, err := externalSubLines(data)
		if err != nil {
			return nil, err
		}
		for _, link := range links {
			node, _, err := parseLink(link, 0)
			if err == nil && node != nil && acceptableExternalOutbound(*node) {
				result = append(result, *node)
			}
		}
	}
	if len(result) == 0 {
		return nil, common.NewError("no result")
	}
	return result, nil
}

// ExternalSubLinkURIs preserves raw proxy URIs for clients that understand
// fields not yet converted by the panel, without sending unrelated URI schemes.
func ExternalSubLinkURIs(data string) ([]string, error) {
	links, err := externalSubLines(data)
	if err != nil {
		return nil, err
	}
	var valid []string
	for _, link := range links {
		scheme, payload, ok := strings.Cut(link, "://")
		if !ok || payload == "" {
			continue
		}
		switch strings.ToLower(scheme) {
		case "ss", "shadowsocks", "ssr", "vmess", "vless", "trojan", "trojan-go",
			"hy", "hysteria", "hy2", "hysteria2", "tuic", "anytls",
			"naive+https", "naive+quic", "http2", "socks", "socks4", "socks4a", "socks5",
			"mieru", "mierus", "shadowtls", "snell", "ssh", "wireguard", "http", "https":
		default:
			continue
		}
		// A raw HTTP(S) link must describe a proxy, not a web/deep link.
		if strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https") {
			u, err := url.Parse(link)
			if err != nil {
				continue
			}
			if _, _, err := proxyEndpoint(u); err != nil {
				continue
			}
		}
		if rawURILocalOptions(payload) {
			continue
		}
		valid = append(valid, link)
	}
	return valid, nil
}

func rawURILocalOptions(payload string) bool {
	address, _, _ := strings.Cut(payload, "#")
	_, query, _ := strings.Cut(address, "?")
	q, err := url.ParseQuery(query)
	if err != nil {
		return true
	}
	for name := range q {
		name = strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(name))
		switch name {
		case "certificatepath", "certificateauthoritypath", "clientcertificatepath", "clientkeypath",
			"keypath", "privatekeypath", "protectpath", "configpath", "executablepath", "unixsocket",
			"networknamespace", "netns", "bindinterface", "routingmark":
			return true
		}
	}
	return false
}

// externalSubLines bounds attempted entries across all text output formats.
func externalSubLines(data string) ([]string, error) {
	var links []string
	for line := range strings.SplitSeq(data, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(links) >= MaxExternalSubNodes {
				return nil, common.NewErrorf("external subscription exceeds %d entries", MaxExternalSubNodes)
			}
			links = append(links, line)
		}
	}
	return links, nil
}

func acceptableExternalOutbound(node map[string]interface{}) bool {
	typ, _ := node["type"].(string)
	switch typ {
	case "socks", "http", "shadowsocks", "snell", "vmess", "trojan", "naive",
		"ssh", "shadowtls", "vless", "anytls", "hysteria", "tuic", "hysteria2", "mieru":
		// Import only remote proxy node types, not groups, local services,
		// endpoints that manage host interfaces, or process-backed outbounds.
	default:
		return false
	}
	// An imported node should not open local files, choose a host namespace
	// or force which local interface the panel/client dials through. Refuse
	// the node rather than changing its certificate trust settings.
	for key, raw := range node {
		// Config consumers can match JSON names case-insensitively.
		switch strings.ToLower(key) {
		case "type":
			if key != "type" {
				return false
			}
		case "network_namespace", "netns", "bind_interface", "routing_mark", "protect_path",
			"private_key_path", "executable_path", "config_path":
			return false
		case "tls":
			tls, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			for field := range tls {
				switch strings.ToLower(field) {
				case "certificate_path", "key_path", "client_certificate_path", "client_key_path",
					"certificate_authority_path", "certificate_provider", "acme":
					return false
				}
			}
		case "transport":
			transport, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			for field := range transport {
				if strings.EqualFold(field, "unix_socket") {
					return false
				}
			}
		}
	}
	return true
}

// RawMessage has already validated JSON syntax. Bound container depth
// before allocating nested maps and slices for an external node.
func shallowSubscriptionJSON(raw []byte) bool {
	depth := 0
	quoted := false
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if quoted && b == '\\' {
			i++
			continue
		}
		if b == '"' {
			quoted = !quoted
			continue
		}
		if quoted {
			continue
		}
		switch b {
		case '{', '[':
			depth++
			if depth > 32 {
				return false
			}
		case '}', ']':
			depth--
		}
	}
	return true
}
