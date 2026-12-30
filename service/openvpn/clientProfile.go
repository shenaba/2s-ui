package openvpn

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// DisplayNodeName is what subscribers see: the inbound tag with its "ovpn-"
// prefix off (spec §4.1 — the prefix is the naming convention, the name
// behind it is the node label). Tags without the prefix pass through.
func DisplayNodeName(tag string) string {
	return strings.TrimPrefix(tag, "ovpn-")
}

// panelOrgID is the organization id stamped into every profile this panel
// hands out. The Pritunl client only uses it to tell profiles apart: a
// re-import updates the card with the same (organization, server, user) id
// instead of creating a second one, so the value has to stay stable forever.
const panelOrgID = "2sui-panel"

// profileMeta is the JSON the Pritunl client's importer looks for inside the
// .ovpn (app/utils/Importer.ts: it collects the lines between "#{" and "#}",
// strips one leading "#", parses the rest, and uses it as the profile's
// settings). Everything the client displays comes from here: name is the card
// title, organization is the "Organization" field, server and user are the
// two identity fields next to it.
type profileMeta struct {
	Name           string `json:"name"`
	OrganizationID string `json:"organization_id"`
	Organization   string `json:"organization"`
	ServerID       string `json:"server_id"`
	Server         string `json:"server"`
	UserID         string `json:"user_id"`
	User           string `json:"user"`
}

// writeProfileMeta prepends the "#{ ... #}" block. description is the
// operator's note for the node; when it is empty the node name is shown
// instead, so a profile never renders an empty Organization. title, when
// non-empty, becomes the card title instead of description — the
// subscription uses it to tell two transports of the same node apart.
func writeProfileMeta(b *strings.Builder, tag, title, description, clientName, owner string) {
	label := strings.TrimSpace(description)
	if label == "" {
		label = DisplayNodeName(tag)
	}
	name := strings.TrimSpace(title)
	if name == "" {
		name = label
	}
	user := strings.TrimSpace(owner)
	if user == "" {
		user = clientName
	}

	raw, err := json.MarshalIndent(profileMeta{
		Name:           name,
		OrganizationID: panelOrgID,
		Organization:   label,
		ServerID:       shortID(tag),
		Server:         DisplayNodeName(tag),
		UserID:         shortID(clientName),
		User:           user,
	}, "", "\t")
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		b.WriteString("#" + line + "\n")
	}
}

// shortID derives the stable 24-hex ids the client expects for profiles. md5
// is fine here: the ids are local labels, never used for authentication.
func shortID(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])[:24]
}

// Remote is one connection endpoint inside a profile. A profile carries the
// node's own endpoint first, then any mirror endpoints (same description,
// different transport) so the client can fail over on its own — a phone
// hotspot with a low path MTU drops the UDP handshake's large post-quantum
// ClientHello (X25519MLKEM768), while the TCP mirror connects instantly.
type Remote struct {
	Tag   string
	Host  string
	Port  int
	Proto string
}

// namePin is the certificate-name pin shared by a node and its mirrors: the
// shortest tag that prefixes every tag in the group. Only real tags qualify,
// so two unrelated names never produce a permissive "ovpn-" pin; an empty
// result means no pin is written and the profile falls back to CA-only
// verification.
func namePin(tag string, extras []Remote) string {
	tags := []string{tag}
	for _, r := range extras {
		if r.Tag != "" {
			tags = append(tags, r.Tag)
		}
	}
	best := ""
	for _, cand := range tags {
		ok := true
		for _, t := range tags {
			if !strings.HasPrefix(t, cand) {
				ok = false
				break
			}
		}
		if ok && (best == "" || len(cand) < len(best)) {
			best = cand
		}
	}
	return best
}

// ClientProfile renders one node's .ovpn profile with the CA, the client
// certificate and the client key inlined, so the Pritunl client and the
// Android OpenVPN app need nothing but the text itself (spec §5.6). tag is
// the inbound tag — it doubles as the server certificate's CN. owner is the
// subscriber's name, shown in the client's User field; clientName is what the
// certificate was issued to and stays the sub id. extras are mirror
// endpoints appended after the node's own remote line.
func ClientProfile(tag, host string, port int, proto string, opts Options, clientName, owner string, extras ...Remote) (string, error) {
	if err := EnsureClientCert(clientName); err != nil {
		return "", fmt.Errorf("client cert: %w", err)
	}
	ca, err := ReadCACert()
	if err != nil {
		return "", fmt.Errorf("CA: %w", err)
	}
	cert, key, err := ReadClientPEMs(clientName)
	if err != nil {
		return "", err
	}

	// Client side speaks plain "tcp"; the server conf's "tcp-server" is the
	// listening half of the same transport.
	if proto == "tcp-server" {
		proto = "tcp"
	}

	var b strings.Builder
	// Metadata first: the importer strips these lines, OpenVPN treats them as
	// comments, and the client gets its card title / Organization before it
	// ever parses the connection settings.
	writeProfileMeta(&b, tag, opts.Label, opts.Description, clientName, owner)
	b.WriteString("client\n")
	b.WriteString("dev " + opts.Dev + "\n")
	b.WriteString("proto " + proto + "\n")
	// The trailing protocol is not optional: the Pritunl desktop client
	// parses "remote <host> <port> <proto>" only, drops a bare two-field
	// line, then starts openvpn with --nobind and no --remote at all
	// ("Options error: --nobind doesn't make sense unless used with
	// --remote") — the tunnel never comes up. OpenVPN itself accepts both
	// forms, so always emit all three fields.
	fmt.Fprintf(&b, "remote %s %d %s\n", host, port, proto)
	// Mirror endpoints: OpenVPN (and the Pritunl client) try the remote lines
	// in order and move on to the next when one stops answering, so a profile
	// with a UDP first line and a TCP mirror survives networks that kill the
	// UDP handshake.
	for _, r := range extras {
		p := r.Proto
		if p == "tcp-server" {
			p = "tcp"
		}
		if r.Port == port && p == proto {
			continue
		}
		fmt.Fprintf(&b, "remote %s %d %s\n", r.Host, r.Port, p)
	}
	b.WriteString("nobind\n")
	b.WriteString("persist-key\n")
	b.WriteString("persist-tun\n")
	b.WriteString("remote-cert-tls server\n")
	// Pin the key exchange to X25519. The 2.7 default (X25519MLKEM768)
	// inflates the ClientHello to ~1200-1500 bytes, which a hotspot link
	// with a ~1230 MTU silently drops — the UDP handshake then never
	// completes. The server restricts the same group, so this is a
	// declaration of intent, not a downgrade the peer could reject.
	b.WriteString("tls-groups X25519\n")
	// Clamp the tunnel's TCP MSS and, more importantly, the tunnel MTU: on
	// carrier NAT / hotspots the path MTU can be ~1230, and anything sized
	// for 1500 never makes it — the tunnel is "up" while every request
	// stalls. mssfix only covers TCP, so tun-mtu has to travel too.
	mtu := opts.TunMTUOrDefault()
	fmt.Fprintf(&b, "tun-mtu %d\n", mtu)
	fmt.Fprintf(&b, "mssfix %d\n", mssfixFor(mtu))
	// Retry forever. The Pritunl client passes connect-retry-max 1, so one
	// failed round (60s UDP handshake on a network that drops it) makes
	// openvpn exit with "All connections have been connect-retry-max (1)
	// times unsuccessful" and the card sits on "connecting" until the user
	// taps it again. 0 means unlimited in OpenVPN.
	b.WriteString("connect-retry-max 0\n")
	// Pin the server's certificate to this node's tag: one CA signs every
	// node, so without this a MITM holding any node's cert would pass.
	// Mirror endpoints present their own CN (ovpn-chengdu-tcp), so the pin is
	// the longest common prefix of the group's tags and matched with
	// name-prefix — exact matching would reject every failover connection.
	// A group whose tags share no prefix (misnamed mirrors) falls back to
	// CA-only verification instead of breaking the tunnel outright.
	if pin := namePin(tag, extras); pin != "" {
		fmt.Fprintf(&b, "verify-x509-name %s name-prefix\n", pin)
	}
	b.WriteString("cipher " + opts.Cipher + "\n")
	b.WriteString("data-ciphers " + opts.Cipher + "\n")
	b.WriteString("auth " + opts.Auth + "\n")
	b.WriteString("verb 3\n")
	b.WriteString("<ca>\n" + trimPEM(ca) + "\n</ca>\n")
	b.WriteString("<cert>\n" + trimPEM(cert) + "\n</cert>\n")
	b.WriteString("<key>\n" + trimPEM(key) + "\n</key>\n")
	// The control-channel key travels inline, exactly like the CA and the
	// client pair: a profile has to be self-contained or the Pritunl client
	// imports it and then fails the handshake with "tls-crypt key missing".
	if _, err := EnsureTLSCryptKey(); err != nil {
		return "", fmt.Errorf("tls-crypt key: %w", err)
	}
	tc, err := ReadTLSCryptKey()
	if err != nil {
		return "", fmt.Errorf("tls-crypt key: %w", err)
	}
	b.WriteString("<tls-crypt>\n" + trimPEM(tc) + "\n</tls-crypt>\n")
	return b.String(), nil
}

// trimPEM strips leading/trailing blank lines so the inline blocks stay tidy
// whatever the file on disk looked like.
func trimPEM(pem string) string {
	return strings.TrimSpace(pem)
}
