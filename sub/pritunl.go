package sub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"unicode"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service/openvpn"
	"github.com/shenaba/2s-ui/util"

	"github.com/gin-gonic/gin"
)

// Pritunl subscription endpoints.
//
// Format lives in the PATH, never in a query: Pritunl's importUri() reads
// URL.pathname and drops everything after '?', so /sub/?format=... shapes are
// invisible to it (spec §7.1). The keys of the returned JSON map MUST end in
// .ovpn — the client filters profiles by extension and silently skips
// anything else (spec §7.3).

// openvpnInbounds returns every openvpn inbound that lives on THIS panel.
// (Multi-node aggregation appends the online nodes' replicas here; the shape
// of the loop below does not change.)
func (s *SubHandler) openvpnInbounds() ([]model.Inbound, error) {
	var inbounds []model.Inbound
	err := database.GetDB().
		Model(model.Inbound{}).
		Where("type = ? AND node_id IS NULL AND enable = ?", "openvpn", true).
		Find(&inbounds).Error
	return inbounds, err
}

// profileHost decides the address a subscriber dials. An explicit subURI
// setting wins (it is what the panel shows the operator, so the two must
// never disagree); otherwise the host the subscription URL itself came in on.
//
// A request host that cannot be dialled is never returned: fetching a
// subscription from the machine itself (loopback, an SSH tunnel, the panel's
// own curl) used to hand out profiles whose `remote` was 127.0.0.1. When
// neither the sub URI nor the request host is usable, the panel domain is the
// last spelling that is public by construction; "" means "no usable address at
// all", and the caller then skips the profile instead of emitting a broken one.
func (s *SubHandler) profileHost(requestHost string) string {
	bare := util.BareHost(requestHost)
	if subURI, err := s.SettingService.GetFinalSubURI(bare); err == nil {
		if u, err := url.Parse(subURI); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
			if host := u.Hostname(); usableProfileHost(host) {
				return host
			}
		}
	}
	if usableProfileHost(bare) {
		return bare
	}
	if webDomain, err := s.SettingService.GetWebDomain(); err == nil {
		if host := util.BareHost(webDomain); usableProfileHost(host) {
			return host
		}
	}
	logger.Warning("sub/pritunl: request came from ", bare, ", which cannot be advertised to clients "+
		"(set the sub URI or the panel domain in settings)")
	return ""
}

// inboundHost takes the first usable advertised address, then falls back
// to the host selected for the subscription.
func inboundHost(inb *model.Inbound, fallback string) string {
	var book []map[string]any
	if err := json.Unmarshal(inb.Addrs, &book); err == nil {
		for _, addr := range book {
			server, _ := addr["server"].(string)
			if host := util.BareHost(server); usableProfileHost(host) {
				return host
			}
		}
	}
	return fallback
}

// mirrors collects the backup endpoints for one node: every other openvpn
// inbound carrying the SAME non-empty description is a mirror (typically the
// same machine listening twice — udp + tcp — so one card survives networks
// that filter one transport). Host is shared: a mirror only ever differs in
// port and protocol.
func mirrors(inbounds []model.Inbound, tag, description, host string) []openvpn.Remote {
	label := strings.TrimSpace(description)
	if label == "" {
		return nil
	}
	var out []openvpn.Remote
	for _, inb := range inbounds {
		if inb.Tag == tag {
			continue
		}
		opts, err := openvpn.ParseOptions(inb.Options)
		if err != nil || strings.TrimSpace(opts.Description) != label {
			continue
		}
		if address := inboundHost(&inb, host); address != "" {
			out = append(out, openvpn.Remote{Tag: inb.Tag, Host: address, Port: opts.ListenPort, Proto: opts.Proto})
		}
	}
	return out
}

// transportTitle names the card when one description covers several
// transports. Pritunl keeps one card per (organization, server, user) triple
// and only ever dials the FIRST remote line of a profile, so a "mirror" set
// shows up as N separate cards with the same title — indistinguishable in the
// list. Appending the transport ("成都 电信 500M · TCP 443") is the only way
// the operator can pick the one their network actually passes.
//
// A single node keeps the plain description: the title is the operator's note.
func transportTitle(opts openvpn.Options, inbounds []model.Inbound) string {
	label := strings.TrimSpace(opts.Description)
	if label == "" {
		return ""
	}
	for _, inb := range inbounds {
		other, err := openvpn.ParseOptions(inb.Options)
		if err != nil || strings.TrimSpace(other.Description) != label {
			continue
		}
		if other.ListenPort != opts.ListenPort || other.Proto != opts.Proto {
			return fmt.Sprintf("%s · %s %d", label, strings.ToUpper(opts.Proto), opts.ListenPort)
		}
	}
	return ""
}

// pritunl answers GET /sub/pritunl/:subid with
//
//	{"<node>.ovpn": "<profile text>", ...}   (Content-Type: application/json)
//
// one profile per openvpn inbound; the same client certificate works on
// every node, which is what makes one import carry all nodes (spec §0, §5.6).
func (s *SubHandler) pritunl(c *gin.Context) {
	subId := c.Param("subid")
	client, err := s.SubService.getClientBySubId(subId)
	if err != nil {
		logger.Error(err)
		c.String(400, "Error!")
		return
	}

	host := s.profileHost(c.Request.Host)
	profiles, err := s.allOpenvpnProfiles(c.Request.Context(), subId, client, host)
	if err != nil {
		logger.Error(err)
		c.String(400, "Error!")
		return
	}

	if len(profiles) == 0 {
		c.String(400, "Error!")
		return
	}
	c.Header("Content-Type", "application/json")
	_ = json.NewEncoder(c.Writer).Encode(profiles)
}

// boundInboundIds parses the client's inbound assignment list into a set. A
// client assigned to nothing is an empty set, not an error: every filter
// below then drops everything, which is the correct answer (an unassigned
// client must not receive profiles the admission hook would REJECT anyway).
func boundInboundIds(client *model.Client) map[uint]bool {
	out := map[uint]bool{}
	var ids []uint
	if len(client.Inbounds) > 0 {
		if err := json.Unmarshal(client.Inbounds, &ids); err != nil {
			logger.Warning("sub/pritunl: client ", client.Name, " inbounds: ", err)
			return out
		}
	}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// boundInbounds filters a panel's openvpn inbounds down to what a client may
// use: the inbounds it is assigned to, plus their description mirrors —
// openvpn inbounds sharing one non-empty description are a transport pair
// (udp + tcp of the same machine) and assignment to either side grants the
// other. The same rule hook.checkMembership applies at admission, so what
// the subscription hands out and what the openvpn process accepts can never
// disagree.
func boundInbounds(inbounds []model.Inbound, bound map[uint]bool) []model.Inbound {
	desc := map[uint]string{}
	granted := map[string]bool{}
	var picked []model.Inbound
	for _, inb := range inbounds {
		opts, err := openvpn.ParseOptions(inb.Options)
		if err != nil {
			continue
		}
		d := strings.TrimSpace(opts.Description)
		desc[inb.Id] = d
		if bound[inb.Id] {
			if d != "" {
				granted[d] = true
			}
			picked = append(picked, inb)
		}
	}
	for _, inb := range inbounds {
		if bound[inb.Id] {
			continue
		}
		if d := desc[inb.Id]; d != "" && granted[d] {
			picked = append(picked, inb)
		}
	}
	return picked
}

// allOpenvpnProfiles builds the full import payload: this panel's own openvpn
// inbounds (kept to the ones the client is assigned to) plus, for every
// enabled node carrying openvpn replicas, the node's own subscription (it is
// the only party that can sign its profiles) — again kept to the client's
// assignments. A node that is down or carries no assignment for this client
// degrades to a warning or a skip — the import still carries everything
// reachable.
func (s *SubHandler) allOpenvpnProfiles(ctx context.Context, subId string, client *model.Client, host string) (map[string]string, error) {
	bound := boundInboundIds(client)
	inbounds, err := s.openvpnInbounds()
	if err != nil {
		return nil, err
	}
	inbounds = boundInbounds(inbounds, bound)
	profiles := map[string]string{}
	for _, inb := range inbounds {
		opts, err := openvpn.ParseOptions(inb.Options)
		if err != nil {
			logger.Warning("sub/pritunl: skip ", inb.Tag, ": ", err)
			continue
		}
		opts.Label = transportTitle(opts, inbounds)
		// Per inbound: an address book entry beats the panel-level host, the
		// same precedence the sing-box/clash renderer gives it.
		inbHost := inboundHost(&inb, host)
		if inbHost == "" {
			logger.Warning("sub/pritunl: skip ", inb.Tag, ": no usable address to dial")
			continue
		}
		text, err := openvpn.ClientProfile(inb.Tag, inbHost, opts.ListenPort, opts.Proto, opts, subId, client.Name, mirrors(inbounds, inb.Tag, opts.Description, host)...)
		if err != nil {
			// One broken node must not take the whole import down.
			logger.Warning("sub/pritunl: skip ", inb.Tag, ": ", err)
			continue
		}
		name := openvpn.DisplayNodeName(inb.Tag)
		profiles[name+".ovpn"] = text
	}

	if err := mergeNodeProfiles(ctx, profiles, subId, bound); err != nil {
		logger.Warning("sub/pritunl: node lookup: ", err)
	}
	return profiles, nil
}

// ovpnFile answers GET /sub/ovpn/:subid/:node with a single .ovpn profile —
// the path Android's OpenVPN app is given, since its import dialog wants a
// file rather than a multi-profile JSON (spec §5.6).
func (s *SubHandler) ovpnFile(c *gin.Context) {
	subId := c.Param("subid")
	node := c.Param("node")
	client, err := s.SubService.getClientBySubId(subId)
	if err != nil {
		logger.Error(err)
		c.String(400, "Error!")
		return
	}

	host := s.profileHost(c.Request.Host)
	profiles, err := s.allOpenvpnProfiles(c.Request.Context(), subId, client, host)
	if err != nil {
		logger.Error(err)
		c.String(400, "Error!")
		return
	}

	for name, text := range profiles {
		if strings.TrimSuffix(name, ".ovpn") != node {
			continue
		}
		c.Header("Content-Type", "application/x-openvpn-profile")
		// Non-ASCII node names need the RFC 5987 form; the helpers below are
		// the same ones the plain subscription uses.
		c.Header("Content-Disposition",
			"attachment; filename=\""+asciiSafeFilename(node)+".ovpn\"; filename*=UTF-8''"+rfc5987Encode(node)+".ovpn")
		c.Data(http.StatusOK, "application/x-openvpn-profile", []byte(text))
		return
	}
	c.String(404, "Error!")
}

// usableProfileHost rejects loopback, unspecified, empty, or malformed hosts
// so generated .ovpn profiles never point clients at themselves.
func usableProfileHost(host string) bool {
	host = util.NormalizeHost(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" || strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return !strings.ContainsAny(host, ":/\\[]?#@%") && strings.IndexFunc(host, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) == -1
	}
	addr = addr.Unmap()
	return !addr.IsLoopback() && !addr.IsUnspecified()
}
