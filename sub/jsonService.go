package sub

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service"
	"github.com/shenaba/2s-ui/util"
)

const defaultJson = `
{
  "inbounds": [
    {
      "type": "tun",
      "address": [
				"172.19.0.1/30",
				"fdfe:dcba:9876::1/126"
			],
      "mtu": 9000,
      "auto_route": true,
      "strict_route": false,
      "endpoint_independent_nat": false,
      "stack": "system",
      "platform": {
        "http_proxy": {
          "enabled": true,
          "server": "127.0.0.1",
          "server_port": 2080
        }
      }
    },
    {
      "type": "mixed",
      "listen": "127.0.0.1",
      "listen_port": 2080,
      "users": []
    }
  ]
}
`

type JsonService struct {
	service.SettingService
	LinkService
}

func (j *JsonService) GetJson(subId string, format string) (*string, []string, error) {
	var jsonConfig map[string]interface{}

	client, inDatas, err := j.getData(subId)
	if err != nil {
		return nil, nil, err
	}

	outbounds, outTags, links, err := j.getOutbounds(client.Config, inDatas, nodeRemark(&j.SettingService, client))
	if err != nil {
		return nil, nil, err
	}

	extOutbounds, extTags := j.LinkService.GetExternalOutbounds(&client.Links)
	*outbounds = append(*outbounds, extOutbounds...)
	*outTags = append(*outTags, extTags...)

	// External sing-box-style subscriptions can also name a protocol that
	// only Mihomo supports; filter both sources before resolving route names.
	*outbounds, *outTags, links = dropSingBoxUnsupported(*outbounds, *outTags, links)

	// Last, over everything: a stored out_json may predate the filter in
	// naiveOut, and a per-address TLS override is a free-form map that can
	// put alpn or utls straight back. One naive outbound sing-box cannot
	// build fails the whole subscription.
	for _, out := range *outbounds {
		util.StripNaiveTls(out)
	}

	template, err := j.template()
	if err != nil {
		return nil, nil, err
	}
	noDefGrp, _ := j.SettingService.GetSubJsonNoDefGrp()
	parsed, err := service.ParseSubOutboundsWithOptions(template, noDefGrp)
	if err != nil {
		return nil, nil, err
	}
	uniqueOutboundTags(*outbounds, *outTags, parsed.ReservedTags...)
	resolveDetours(*outbounds, links)

	members := groupMembers(*outTags, links)
	j.addDefaultOutbounds(outbounds, &members, parsed.InjectBlock, noDefGrp)
	// Before addOthers: addHTTPClients looks route.final up among the
	// outbounds, and a template's final may well be one of these groups.
	*outbounds = appendOutboundGroups(*outbounds, parsed.Groups, members)

	err = json.Unmarshal([]byte(defaultJson), &jsonConfig)
	if err != nil {
		return nil, nil, err
	}

	jsonConfig["outbounds"] = outbounds

	// Add other objects from settings.
	//
	// The error is not optional: addOthers returns before it writes `route` on
	// every failure path, so ignoring it served a config with no route section
	// at all -- no rules, no final -- and the subscriber had no way to tell
	// their operator's routing had silently gone missing. Failing the fetch
	// says so instead, and the operator finds out from the first client that
	// cannot refresh rather than never.
	if err = j.addOthers(&jsonConfig, *outbounds, template, parsed.Groups, members, noDefGrp); err != nil {
		return nil, nil, err
	}
	// After addOthers: the inbounds and the rules are final only now.
	excludePkgs, err := j.SettingService.GetExcludePkgsForSub()
	if err != nil {
		return nil, nil, err
	}
	mergeExcludePkgs(jsonConfig, excludePkgs)

	result, _ := json.MarshalIndent(jsonConfig, "", "  ")
	resultStr := string(result)

	updateInterval, _ := j.SettingService.GetSubUpdates()
	headers := util.GetHeaders(client, updateInterval)

	return &resultStr, headers, nil
}

func (j *JsonService) getData(subId string) (*model.Client, []*model.Inbound, error) {
	db := database.GetDB()
	client := &model.Client{}
	err := db.Model(model.Client{}).Where("enable = true and name = ?", subId).First(client).Error
	if err != nil {
		return nil, nil, err
	}
	var clientInbounds []uint
	err = json.Unmarshal(client.Inbounds, &clientInbounds)
	if err != nil {
		return nil, nil, err
	}
	var inbounds []*model.Inbound
	// Every assigned, enabled inbound supplies its stored client configuration.
	// Remote rows never enter the local core; subscription generation is shared.
	err = db.Model(model.Inbound{}).Preload("Tls").Where("id in ? and enable = ?", clientInbounds, true).Find(&inbounds).Error
	if err != nil {
		return nil, nil, err
	}

	// SQL IN filters by membership only. Both subscription formats need the
	// client's order, particularly when a Clash fallback group expands "all".
	byID := make(map[uint]*model.Inbound, len(inbounds))
	for _, inbound := range inbounds {
		byID[inbound.Id] = inbound
	}
	ordered := inbounds[:0]
	for _, id := range clientInbounds {
		if inbound, ok := byID[id]; ok {
			ordered = append(ordered, inbound)
			delete(byID, id) // A repeated assignment still emits a single inbound.
		}
	}
	return client, ordered, nil
}

// detourLink is an outbound that dials through another one of the same
// subscription. Both ends are held as the maps themselves rather than by tag:
// uniqueOutboundTags may still rename either of them, so the detour is only
// written, by resolveDetours, once every name is final.
type detourLink struct {
	from, to map[string]interface{}
}

// subEntry is one inbound's client config on its way into the outbound list.
type subEntry struct {
	// The inbound tag, which is what a detour in out_json names: the operator
	// picks it in the client tab, where the subscription's own tags -- remark
	// and address suffixes included -- are not known yet.
	inTag    string
	outbound map[string]interface{}
	protocol string
	addrs    []map[string]interface{}
	copies   []subCopy
	// The Reality public key this panel's own inbound hands its clients, ""
	// for a node replica or an inbound without Reality
	// (util.OwnRealityPublicKey).
	realityKey          string
	clashCertificatePin bool
}

// outboundOpts is what one export asks of getOutbounds beyond the sing-box
// shape both share.
type outboundOpts struct {
	// realityMLKEM marks this panel's own Reality outbounds for mihomo's
	// support-x25519mlkem768 (markRealityMLKEM). Clash only: sing-box
	// refuses the field.
	realityMLKEM        bool
	clashCertificatePin bool
}

// subCopy is what one address of an entry becomes: one outbound, or two for
// mixed.
type subCopy struct {
	remark string // the address's remark, "" for the inbound's own address
	outs   []map[string]interface{}
}

func (j *JsonService) getOutbounds(clientConfig json.RawMessage, inbounds []*model.Inbound, clientRemark string) (*[]map[string]interface{}, *[]string, []detourLink, error) {
	return j.getOutboundsWith(clientConfig, inbounds, clientRemark, outboundOpts{})
}

func (j *JsonService) getOutboundsWith(clientConfig json.RawMessage, inbounds []*model.Inbound, clientRemark string, opts outboundOpts) (*[]map[string]interface{}, *[]string, []detourLink, error) {
	var configs map[string]interface{}
	var entries []*subEntry

	err := json.Unmarshal(clientConfig, &configs)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, inData := range inbounds {
		if len(inData.OutJson) < 5 {
			continue
		}
		var outbound map[string]interface{}
		err = json.Unmarshal(inData.OutJson, &outbound)
		if err != nil {
			return nil, nil, nil, err
		}
		// A client half with no protocol: FillOutJson empties a ShadowTLS v1/v2
		// one down to its tls block, there being no client config the panel
		// can generate for those. Served anyway it is an outbound with no type,
		// and sing-box refuses the whole subscription over it.
		if protocol, _ := outbound["type"].(string); protocol == "" {
			continue
		}
		// Stored out_json may predate the server-only-field filter (#51), and
		// the SNI being trimmed with a blank one dropped.
		if outTlsBase, ok := outbound["tls"].(map[string]interface{}); ok {
			util.StripServerTlsFields(outTlsBase)
			util.NormalizeTlsServerName(outTlsBase)
			if opts.clashCertificatePin {
				restoreClashCertificateFingerprint(outTlsBase, inData.Tls)
			} else {
				// A leaf pin kept in the snapshot for links and Clash is not a
				// sing-box field; its SPKI pin stays in certificate_public_key_sha256.
				delete(outTlsBase, util.ClashCertificateFingerprintKey)
			}
		}
		// Stored out_json may also predate dropping uTLS from QUIC protocols,
		// which a sing-box client refuses outright on them.
		util.StripQuicOutboundTls(outbound)
		// Stored out_json may predate the IPv6 normalisation in FillOutJson and
		// still hold a bracketed literal, which sing-box would resolve as a
		// domain name (#1220). It is only rewritten when the inbound is saved.
		if server, ok := outbound["server"].(string); ok {
			outbound["server"] = util.NormalizeHost(server)
		}
		protocol, _ := outbound["type"].(string)

		// Shadowsocks
		if protocol == "shadowsocks" {
			var userPass []string
			var inbOptions map[string]interface{}
			err = json.Unmarshal(inData.Options, &inbOptions)
			if err != nil {
				return nil, nil, nil, err
			}
			method, _ := inbOptions["method"].(string)
			if strings.HasPrefix(method, "2022") {
				inbPass, _ := inbOptions["password"].(string)
				userPass = append(userPass, inbPass)
			}
			// Read in one guarded step. The chained form this replaces looked
			// harmless but was not: the inner assertion sat in single-value
			// context, so a client config missing the method's key -- after an
			// inbound was switched from aes-128-gcm to 2022-blake3-*, say --
			// panicked and took the whole subscription request down with it.
			// The comma-ok in `pass, _ :=` only ever covered the outer .(string).
			var pass string
			if cfg, ok := configs[util.ShadowsocksClientConfigKey(method)].(map[string]interface{}); ok {
				pass, _ = cfg["password"].(string)
			}
			userPass = append(userPass, pass)
			outbound["password"] = strings.Join(userPass, ":")

			// A shadowsocks listener restricted to one network can only carry
			// that network, and "network" is an outbound option too -- so the
			// restriction belongs in the client config rather than being left
			// for the client to discover by timing out. It also feeds the Clash
			// converter's udp decision, which has no other way to learn what
			// the inbound actually listens on. An explicit out_json value is
			// the operator's own override and wins.
			if _, set := outbound["network"]; !set {
				if network, ok := inbOptions["network"].(string); ok && network != "" {
					outbound["network"] = network
				}
			}
		} else { // Other protocols
			config, _ := configs[protocol].(map[string]interface{})
			if protocol == "mixed" {
				socks, _ := configs["socks"].(map[string]interface{})
				http, _ := configs["http"].(map[string]interface{})
				config = util.MixedProxyCredentials(config, socks, http)
			}
			for key, value := range config {
				if key == "name" || key == "alterId" {
					continue
				}
				if key == "flow" {
					// A replica has no local TLS foreign key. Its client-side TLS
					// snapshot is the authority for Vision eligibility.
					if inData.TlsId == 0 {
						tls, _ := outbound["tls"].(map[string]interface{})
						if inData.NodeId == nil || !util.AsBool(tls["enabled"]) {
							continue
						}
					}
					if tr, ok := outbound["transport"].(map[string]interface{}); ok {
						if transportType, _ := tr["type"].(string); transportType != "" {
							continue
						}
					}
				}
				outbound[key] = value
			}
			// mieru logs in as a named user: the client's name is the
			// username, which the generic copy above skips with every other
			// "name" key.
			if protocol == "mieru" {
				if name, _ := config["name"].(string); name != "" {
					outbound["username"] = name
				}
			}
		}

		// Stored out_json may predate the SNI shadowTlsOut now writes, and it
		// is only rewritten when the inbound is saved.
		if protocol == "shadowtls" {
			if outTls, ok := outbound["tls"].(map[string]interface{}); ok {
				if sni, _ := outTls["server_name"].(string); sni == "" {
					var inbOptions map[string]interface{}
					if json.Unmarshal(inData.Options, &inbOptions) == nil {
						if name := util.ShadowTlsServerName(inbOptions); name != "" {
							outTls["server_name"] = name
						}
					}
				}
			}
		}

		var addrs []map[string]interface{}
		if inData.NodeId == nil || len(inData.Addrs) > 0 {
			if err := json.Unmarshal(inData.Addrs, &addrs); err != nil {
				return nil, nil, nil, err
			}
		}
		// Preserve the existing replica address fallback before the shared
		// address expansion. Never substitute the master's hostname.
		if inData.NodeId != nil {
			valid := addrs[:0]
			for _, addr := range addrs {
				if addr == nil {
					continue
				}
				for _, key := range []string{"server", "server_port"} {
					if _, ok := addr[key]; !ok {
						addr[key] = outbound[key]
					}
				}
				valid = append(valid, addr)
			}
			addrs = valid
		}
		tag, _ := outbound["tag"].(string)
		entries = append(entries, &subEntry{inTag: tag, outbound: outbound, protocol: protocol, addrs: addrs,
			clashCertificatePin: opts.clashCertificatePin,
			realityKey:          util.OwnRealityPublicKey(inData)})
	}

	// Which entry each one dials through. A detour naming one of the client's
	// own inbounds is the form the client tab writes: that inbound tag means
	// nothing in the client's config, so it is rewritten from the link by
	// resolveDetours. Any other detour is left as stored -- it may name an
	// outbound the subscription carries under exactly that tag, an external
	// link's say -- and resolveDetours drops it if it names nothing.
	byTag := make(map[string]*subEntry, len(entries))
	for _, e := range entries {
		if e.inTag != "" {
			byTag[e.inTag] = e
		}
	}
	via := make(map[*subEntry]*subEntry, len(entries))
	for _, e := range entries {
		detour, _ := e.outbound["detour"].(string)
		if target := byTag[detour]; target != nil && target != e {
			via[e] = target
		}
	}
	// One hop between entries: the target's copies are what the rider's are
	// built from, so a target riding another entry would need its own built
	// first. A target whose detour names no entry still counts as a plain one.
	//
	// A refused rider loses the detour outright. Left as stored it would be
	// kept whenever the inbound tag happened to match a final one -- no client
	// remark, no addresses -- and dropped otherwise, so the same rows would
	// chain for one client and not for the next.
	targets := make([]*subEntry, len(entries))
	for i, e := range entries {
		target := via[e]
		if target == nil {
			continue
		}
		if via[target] == nil {
			targets[i] = target
		}
		delete(e.outbound, "detour")
	}

	for i, e := range entries {
		if targets[i] == nil {
			e.copies = addrCopies(e, clientRemark)
		}
	}
	var links []detourLink
	for i, e := range entries {
		target := targets[i]
		if target == nil {
			continue
		}
		// One copy per copy of the target, each riding that address. The
		// entry's own addresses are not used: whatever it dials through
		// decides where the connection goes, so its own server and port are
		// never dialled at all.
		for _, tc := range target.copies {
			newOut := cloneOutbound(e.outbound)
			// The rider skips addrCopies, where every other entry gets this;
			// without it a ws rider sends its own server as the Host.
			applyDefaultHost(newOut)
			newOut["tag"] = util.JoinRemark(clientRemark, e.inTag+tc.remark)
			c := subCopy{remark: tc.remark, outs: splitMixed(e.protocol, newOut)}
			for _, out := range c.outs {
				links = append(links, detourLink{from: out, to: tc.outs[0]})
			}
			e.copies = append(e.copies, c)
		}
	}

	if opts.realityMLKEM {
		markRealityMLKEM(entries)
	}

	var outbounds []map[string]interface{}
	var outTags []string
	for _, e := range entries {
		for _, c := range e.copies {
			for _, out := range c.outs {
				tag, _ := out["tag"].(string)
				outbounds = append(outbounds, out)
				outTags = append(outTags, tag)
			}
		}
	}
	return &outbounds, &outTags, links, nil
}

// markRealityMLKEM turns on mihomo's support-x25519mlkem768 (#346) on every
// outbound built from this panel's own Reality inbounds: their addresses'
// copies and the riders' copies alike. mihomo strips its X25519MLKEM768 key
// share by default, for old Reality servers that mishandle it; the server
// here is the embedded sing-box, whose Reality server (metacubex/utls
// RealityServer) takes the client's auth key from the X25519 half of that
// share and follows the handshake target into X25519MLKEM768.
// scripts/check-protocol-copies.sh pins both files this rests on.
//
// Decided per entry, by where it came from, not by key across the whole
// list: since #336 a replica is built from the same rows, but its Reality
// server is the node's, of a version not known here, and a node may well share
// this panel's keypair. A replica entry has no realityKey and is never marked.
// Within an entry, only a copy that still carries the key the inbound's Tls
// record names is: a subscription address may override the reality block with
// another server's key -- a relay that is some other, possibly older, REALITY
// server -- and a copy built from an out_json that predates a key rotation
// would hand mihomo a key the server no longer has.
//
// Known limit: a copy that keeps the inbound's key is taken for this panel's
// server even when its address names another machine running the same
// keypair. Nothing here can tell the two apart; an operator who points an
// address at such a machine turns subRealityMLKEM off.
func markRealityMLKEM(entries []*subEntry) {
	for _, e := range entries {
		if e.realityKey == "" {
			continue
		}
		for _, c := range e.copies {
			for _, out := range c.outs {
				tls, _ := out["tls"].(map[string]interface{})
				reality, _ := tls["reality"].(map[string]interface{})
				if reality == nil || !util.AsBool(reality["enabled"]) {
					continue
				}
				if key, _ := reality["public_key"].(string); key == e.realityKey {
					reality[util.RealityMLKEMKey] = true
				}
			}
		}
	}
}

// sing-box's stored client configuration pins the public key and intentionally
// omits the certificate. For Clash use the full leaf-certificate fingerprint
// only if the current server certificate corresponds to the configured pin.
func restoreClashCertificateFingerprint(tls map[string]interface{}, row *model.Tls) {
	pins := util.AsStringList(tls["certificate_public_key_sha256"])
	if row == nil || len(pins) == 0 {
		return
	}
	var server map[string]interface{}
	if json.Unmarshal(row.Server, &server) != nil {
		return
	}
	cert := util.CertPEMFromTLS(server)
	if pin := util.CertPublicKeySha256(cert); pin != "" {
		for _, accepted := range pins {
			if pin == accepted {
				tls[util.ClashCertificateFingerprintKey] = util.CertSha256Hex(cert)
				return
			}
		}
	}
}

// addrCopies turns an entry into its outbounds: one per address, or the
// inbound's own when it has none.
func addrCopies(e *subEntry, clientRemark string) []subCopy {
	outbound, tag := e.outbound, e.inTag
	// A realm client finds the server through the realm, so the inbound's
	// addresses have nothing to override.
	_, viaRealm := outbound["realm"]
	if len(e.addrs) == 0 || viaRealm {
		applyDefaultHost(outbound)
		outbound["tag"] = util.JoinRemark(clientRemark, tag)
		return []subCopy{{outs: splitMixed(e.protocol, outbound)}}
	}
	copies := make([]subCopy, 0, len(e.addrs))
	for _, addr := range e.addrs {
		newOut := cloneOutbound(outbound)
		server, _ := addr["server"].(string)
		newOut["server"] = util.NormalizeHost(server)
		port, _ := addr["server_port"].(float64)
		newOut["server_port"] = int(port)

		// Override TLS
		if addrTls, ok := addr["tls"].(map[string]interface{}); ok {
			outTls, _ := newOut["tls"].(map[string]interface{})
			// The same merge the share links use (util.MergeAddrTls): an
			// address that only changes its short_id keeps the inbound's key.
			outTls = util.MergeAddrTls(outTls, addrTls)
			if e.clashCertificatePin {
				if _, changesPin := addrTls["certificate_public_key_sha256"]; changesPin {
					// Never use the inbound's leaf fingerprint to represent a
					// different address's public-key pin.
					if _, includesFingerprint := addrTls[util.ClashCertificateFingerprintKey]; !includesFingerprint {
						delete(outTls, util.ClashCertificateFingerprintKey)
					}
					if _, includesCertificate := addrTls["certificate"]; !includesCertificate {
						delete(outTls, "certificate")
					}
				}
				if _, includesCertificate := addrTls["certificate"]; includesCertificate {
					if _, includesFingerprint := addrTls[util.ClashCertificateFingerprintKey]; !includesFingerprint {
						delete(outTls, util.ClashCertificateFingerprintKey)
					}
				}
			}
			// Per-address overrides are free-form maps — filter them too (#51).
			util.StripServerTlsFields(outTls)
			newOut["tls"] = outTls
		}
		// After the override: an address's own server_name is its Host.
		applyDefaultHost(newOut)

		remark, _ := addr["remark"].(string)
		// Multiple addresses share one inbound tag, so the name only
		// needs disambiguating when the addresses don't already carry
		// distinct remarks. Numbering every one of them renamed nodes
		// that had no conflict to begin with (upstream #1249); the
		// uniqueOutboundTags pass below is what handles a real
		// collision, across every source that feeds this list.
		newOut["tag"] = util.JoinRemark(clientRemark, tag+remark)
		copies = append(copies, subCopy{remark: remark, outs: splitMixed(e.protocol, newOut)})
	}
	return copies
}

// singBoxUnsupported are inbound types the panel serves that upstream sing-box
// has no outbound for. mieru exists only in enfein/mbox, and a sing-box client
// refuses a whole config over one outbound type it does not know -- so a
// subscriber of any mieru inbound would lose every other node too. The Clash
// subscription and the share links still carry them.
var singBoxUnsupported = map[string]bool{"mieru": true}

// dropSingBoxUnsupported removes those outbounds, together with every detour
// link touching one and every copy riding one: a rider stripped of its detour
// would dial its own address, which is not where its operator sent it.
//
// A carrier goes too once the last outbound riding it has. It was in the list
// to be dialled through and kept out of the groups by the link that is now
// gone (groupMembers), so leaving it would offer the subscriber a bare
// ShadowTLS node, which is no proxy at all. One that nothing ever rode is not
// touched: that is the operator's own choice, and it has no link to lose.
func dropSingBoxUnsupported(outbounds []map[string]interface{}, tags []string, links []detourLink) ([]map[string]interface{}, []string, []detourLink) {
	gone := map[uintptr]bool{}
	for _, out := range outbounds {
		if t, _ := out["type"].(string); singBoxUnsupported[t] {
			gone[reflect.ValueOf(out).Pointer()] = true
		}
	}
	if len(gone) == 0 {
		return outbounds, tags, links
	}
	for _, l := range links {
		if gone[reflect.ValueOf(l.to).Pointer()] {
			gone[reflect.ValueOf(l.from).Pointer()] = true
		}
	}
	riders := map[uintptr]int{}
	for _, l := range links {
		if !gone[reflect.ValueOf(l.from).Pointer()] {
			riders[reflect.ValueOf(l.to).Pointer()]++
		}
	}
	for _, l := range links {
		if to := reflect.ValueOf(l.to).Pointer(); riders[to] == 0 {
			gone[to] = true
		}
	}
	keptOut := outbounds[:0]
	keptTags := tags[:0]
	for i, out := range outbounds {
		if gone[reflect.ValueOf(out).Pointer()] {
			continue
		}
		keptOut = append(keptOut, out)
		keptTags = append(keptTags, tags[i])
	}
	var keptLinks []detourLink
	for _, l := range links {
		if gone[reflect.ValueOf(l.from).Pointer()] || gone[reflect.ValueOf(l.to).Pointer()] {
			continue
		}
		keptLinks = append(keptLinks, l)
	}
	return keptOut, keptTags, keptLinks
}

// cloneOutbound copies an outbound one level deep, plus its TLS map, so one
// copy's override can't leak into the next -- a shallow copy would share it.
// applyDefaultHost gives a ws or httpupgrade outbound with no Host of its own
// the one its share link carries, the TLS server_name (util.DefaultTransportHost).
func applyDefaultHost(out map[string]interface{}) {
	tls, _ := out["tls"].(map[string]interface{})
	transport, _ := out["transport"].(map[string]interface{})
	if host := util.DefaultTransportHost(transport, tls); host != "" {
		out["transport"] = util.SetTransportHost(transport, host)
	}
}

func cloneOutbound(outbound map[string]interface{}) map[string]interface{} {
	newOut := make(map[string]interface{}, len(outbound))
	for key, value := range outbound {
		newOut[key] = value
	}
	if baseTls, ok := outbound["tls"].(map[string]interface{}); ok {
		tlsCopy := make(map[string]interface{}, len(baseTls))
		for k, v := range baseTls {
			tlsCopy[k] = v
		}
		newOut["tls"] = tlsCopy
	}
	return newOut
}

// resolveDetours writes each link's detour as the tag its target ended up
// with, then drops every detour that cannot stand: one naming no outbound in
// the list -- a target the client is not on, an inbound renamed away -- or
// closing a loop. sing-box refuses a whole config over either, so the route
// dials directly instead. It runs after uniqueOutboundTags, which may have
// renamed either end of a link.
func resolveDetours(outbounds []map[string]interface{}, links []detourLink) {
	for _, link := range links {
		link.from["detour"] = link.to["tag"]
	}
	byTag := make(map[string]map[string]interface{}, len(outbounds))
	for _, out := range outbounds {
		if tag, ok := out["tag"].(string); ok {
			byTag[tag] = out
		}
	}
	for _, out := range outbounds {
		detour, ok := out["detour"].(string)
		if !ok {
			continue
		}
		if byTag[detour] == nil {
			delete(out, "detour")
			continue
		}
		// Follow the chain. Coming back to this outbound means its detour
		// closes a loop; a loop it only leads into is broken when one of that
		// loop's own outbounds comes up.
		self, _ := out["tag"].(string)
		seen := map[string]bool{}
		for at := byTag[detour]; at != nil; {
			tag, _ := at["tag"].(string)
			if tag == self {
				delete(out, "detour")
				break
			}
			if seen[tag] {
				break
			}
			seen[tag] = true
			next, _ := at["detour"].(string)
			at = byTag[next]
		}
	}
}

// groupMembers is the tags the proxy/auto groups offer. A ShadowTLS outbound
// something dials through is left out: on its own it is no proxy at all -- it
// drops the destination and carries no UDP -- so offering it as a node only
// gives the subscriber one that cannot connect.
func groupMembers(tags []string, links []detourLink) []string {
	hidden := make(map[string]bool)
	for _, link := range links {
		if link.to["type"] == "shadowtls" {
			tag, _ := link.to["tag"].(string)
			hidden[tag] = true
		}
	}
	if len(hidden) == 0 {
		return tags
	}
	members := make([]string, 0, len(tags))
	for _, tag := range tags {
		if !hidden[tag] {
			members = append(members, tag)
		}
	}
	return members
}

// uniqueOutboundTags renames duplicate tags in place, across every source that
// feeds the outbound list. A collision has to degrade to a renamed route: both
// sing-box and mihomo reject the *whole* config on a duplicate tag, so leaving
// one in place costs the user the entire subscription, not one route.
//
// reserved holds names the caller injects after this runs — a route colliding
// with one of those is just as fatal as two routes colliding with each other.
//
// Must run before the tags are used to build the selector/urltest groups, or
// those groups reference names no outbound carries.
func uniqueOutboundTags(outbounds []map[string]interface{}, tags []string, reserved ...string) {
	seen := make(map[string]struct{}, len(tags)+len(reserved))
	for _, tag := range reserved {
		seen[tag] = struct{}{}
	}
	for i, base := range tags {
		tag := base
		// Loop rather than a per-base counter: the generated "tag-2" may itself
		// collide with a tag that was already there.
		for n := 2; ; n++ {
			if _, dup := seen[tag]; !dup {
				break
			}
			tag = fmt.Sprintf("%s-%d", base, n)
		}
		seen[tag] = struct{}{}
		tags[i] = tag
		if i < len(outbounds) {
			outbounds[i]["tag"] = tag
		}
	}
}

func (j *JsonService) addDefaultOutbounds(outbounds *[]map[string]interface{}, outTags *[]string, injectBlock bool, noDefGrp bool) {
	direct := map[string]interface{}{
		"type": "direct",
		"tag":  "direct",
	}
	var defaults []map[string]interface{}
	if !noDefGrp {
		proxy := map[string]interface{}{
			"type": "selector",
			"tag":  "proxy",
		}

		// No routes at all — e.g. every assigned inbound is disabled. urltest would
		// have nothing to probe. Ship a selector over direct so the profile imports.
		defaults = append(defaults, proxy)
		if len(*outTags) == 0 {
			proxy["outbounds"] = []string{"direct"}
		} else {
			proxy["outbounds"] = append([]string{"auto", "direct"}, *outTags...)
			defaults = append(defaults, map[string]interface{}{
				"tag":       "auto",
				"type":      "urltest",
				"outbounds": *outTags,
				"url":       "http://www.gstatic.com/generate_204",
				"interval":  "10m",
				"tolerance": 50,
			})
		}
	}
	defaults = append(defaults, direct)
	if injectBlock {
		defaults = append(defaults, map[string]interface{}{
			"type": "block",
			"tag":  service.SubBlockOutboundTag,
		})
	}
	*outbounds = append(defaults, *outbounds...)
}

// template is the operator's subJsonExt, parsed; nil when there is none.
func (j *JsonService) template() (map[string]interface{}, error) {
	raw, err := j.SettingService.GetSubJsonExt()
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	var template map[string]interface{}
	if err = json.Unmarshal([]byte(raw), &template); err != nil {
		return nil, err
	}
	return template, nil
}

// With no built-in selector, prefer a custom group, then a selectable
// route. Raw outbounds can also include transport-only ShadowTLS detours.
func firstSubGroupOrRoute(groups []service.SubOutboundGroup, members []string) string {
	for _, group := range groups {
		switch group.Config["type"] {
		case "selector", "urltest":
			return group.Tag
		}
	}
	if len(members) > 0 {
		return members[0]
	}
	return "direct"
}

func (j *JsonService) addOthers(jsonConfig *map[string]interface{}, outbounds []map[string]interface{}, othersJson map[string]interface{}, groups []service.SubOutboundGroup, members []string, noDefGrp bool) error {
	known := make(map[string]bool, len(outbounds))
	for _, outbound := range outbounds {
		if tag, ok := outbound["tag"].(string); ok && tag != "" {
			known[tag] = true
		}
	}
	finalTag := "proxy"
	if noDefGrp {
		finalTag = firstSubGroupOrRoute(groups, members)
	}
	if final, ok := othersJson["final"].(string); ok && known[final] {
		finalTag = final
	}
	// Global mode must still use the built-in proxy even if ordinary
	// unmatched traffic goes direct or is blocked.
	globalTag := "proxy"
	if noDefGrp {
		globalTag = finalTag
	}

	// Default routing rules, used only when the template doesn't define its own.
	// Template rules keep their order and behavior except for routes whose
	// target is absent from this client's final set of outbounds.
	defaultRules := []interface{}{
		map[string]interface{}{
			"action": "sniff",
		},
		map[string]interface{}{
			"clash_mode": "Direct",
			"action":     "route",
			"outbound":   "direct",
		},
		map[string]interface{}{
			"clash_mode": "Global",
			"action":     "route",
			"outbound":   globalTag,
		},
	}
	route := map[string]interface{}{
		"auto_detect_interface": true,
		"final":                 finalTag,
		"rules":                 defaultRules,
	}

	if othersJson == nil {
		(*jsonConfig)["route"] = route
		return nil
	}
	if _, ok := othersJson["log"]; ok {
		(*jsonConfig)["log"] = othersJson["log"]
	}
	if _, ok := othersJson["dns"]; ok {
		(*jsonConfig)["dns"] = othersJson["dns"]
	}
	if _, ok := othersJson["ntp"]; ok {
		(*jsonConfig)["ntp"] = othersJson["ntp"]
	}
	if _, ok := othersJson["certificate"]; ok {
		(*jsonConfig)["certificate"] = othersJson["certificate"]
	}
	if _, ok := othersJson["inbounds"]; ok {
		(*jsonConfig)["inbounds"] = othersJson["inbounds"]
	}
	if _, ok := othersJson["services"]; ok {
		(*jsonConfig)["services"] = othersJson["services"]
	}
	if _, ok := othersJson["experimental"]; ok {
		(*jsonConfig)["experimental"] = othersJson["experimental"]
	}
	if _, ok := othersJson["rule_set"]; ok {
		route["rule_set"] = othersJson["rule_set"]
	}
	j.addHTTPClients(jsonConfig, route, othersJson, outbounds)
	if settingRules, ok := othersJson["rules"].([]interface{}); ok {
		filtered := make([]interface{}, 0, len(settingRules))
		for _, item := range settingRules {
			if rule, ok := item.(map[string]interface{}); ok {
				if target, ok := rule["outbound"].(string); ok && target != "" && !known[target] {
					continue
				}
			}
			filtered = append(filtered, item)
		}
		route["rules"] = filtered
	}
	if resolver := domainResolver(othersJson); resolver != nil {
		route["default_domain_resolver"] = resolver
	}
	if v, ok := othersJson["override_android_vpn"]; ok {
		route["override_android_vpn"] = v
	}
	(*jsonConfig)["route"] = route

	return nil
}

// domainResolver is route.default_domain_resolver for the template: its own,
// as a tag or as an object with options such as strategy, or else the
// fallback below; nil for none.
//
// A stored one sing-box would refuse -- an object the old code ignored, a
// server the dns section no longer has -- can predate the check at save, so it
// is skipped with a warning rather than failing every fetch: the fallback is
// what a subscription with no resolver gets.
func domainResolver(othersJson map[string]interface{}) interface{} {
	resolver, err := service.ParseSubDomainResolver(othersJson)
	if err != nil {
		logger.Warning("sub: ignoring the template's default_domain_resolver: ", err)
	} else if resolver != nil {
		return resolver
	}
	// With more than one DNS server and no resolver named for dial fields,
	// sing-box has to guess which one resolves outbound server domains and
	// reports the guess as deprecated. The template's final server is the
	// one it would have to fall back to anyway.
	if fallback := fallbackDomainResolver(othersJson); fallback != "" {
		return fallback
	}
	return nil
}

// fallbackDomainResolver returns the DNS server dial fields should resolve
// through when the template names none, or "" when the config has too few
// servers for the choice to matter.
func fallbackDomainResolver(othersJson map[string]interface{}) string {
	dns, ok := othersJson["dns"].(map[string]interface{})
	if !ok {
		return ""
	}
	servers, ok := dns["servers"].([]interface{})
	if !ok || len(servers) < 2 {
		return ""
	}
	if final, ok := dns["final"].(string); ok && final != "" {
		return final
	}
	// No final server either: the first one is what sing-box treats as default.
	if first, ok := servers[0].(map[string]interface{}); ok {
		tag, _ := first["tag"].(string)
		return tag
	}
	return ""
}

// defaultHTTPClientTag names the HTTP client the generated config declares for
// downloading remote rule-sets.
const defaultHTTPClientTag = "default"

// addHTTPClients carries the template's HTTP clients across and, when the
// config downloads remote rule-sets without naming a client for them, declares
// one, so sing-box 1.14 stops reporting the implicit fallback as deprecated.
//
// The declared client has to reproduce that fallback rather than replace it.
// sing-box builds its implicit client with DefaultOutbound set -- it dials
// through the default outbound -- and that field has no JSON name, so the only
// way to say it in a config is a detour naming route.final. A bare
// {"tag": "default"} leaves it unset and dials directly instead, which on a
// subscriber's device means the rule-sets stop being downloaded through the
// proxy: exactly the reachability the subscription exists to provide.
func (j *JsonService) addHTTPClients(jsonConfig *map[string]interface{}, route map[string]interface{}, othersJson map[string]interface{}, outbounds []map[string]interface{}) {
	if clients, ok := othersJson["http_clients"]; ok {
		(*jsonConfig)["http_clients"] = clients
	}
	if defaultClient, ok := othersJson["default_http_client"].(string); ok && defaultClient != "" {
		route["default_http_client"] = defaultClient
		return
	}
	// A template that brings its own clients decides for itself.
	if _, ok := (*jsonConfig)["http_clients"]; ok {
		return
	}
	if !needsDefaultHTTPClient(route) {
		return
	}
	finalTag, _ := route["final"].(string)
	if finalTag == "" {
		return
	}
	client := map[string]interface{}{"tag": defaultHTTPClientTag}
	// A detour to a plain direct outbound is what sing-box rejects, and it is
	// also what no detour already means, so it is left out.
	if finalOutbound, found := outboundByTag(outbounds, finalTag); found && !util.IsPlainDirectOutbound(finalOutbound) {
		client["detour"] = finalTag
	} else if !found {
		// route.final names an outbound this config does not carry; sing-box
		// refuses that on its own terms and a second broken reference to the
		// same tag would only obscure it.
		return
	}
	(*jsonConfig)["http_clients"] = []interface{}{client}
	route["default_http_client"] = defaultHTTPClientTag
}

// outboundByTag finds a generated outbound by tag.
//
// The list is passed down from GetJson rather than read back out of jsonConfig:
// it lands there as the pointer getOutbounds returned, and a type assertion on
// that would start silently finding nothing the day anyone stores it by value
// or round-trips the config through JSON. Threading the typed value through
// makes the compiler answer instead.
func outboundByTag(outbounds []map[string]interface{}, tag string) (map[string]interface{}, bool) {
	for _, outbound := range outbounds {
		if outboundTag, _ := outbound["tag"].(string); outboundTag == tag {
			return outbound, true
		}
	}
	return nil, false
}

// needsDefaultHTTPClient reports whether any remote rule-set would fall back to
// the implicit default HTTP client.
func needsDefaultHTTPClient(route map[string]interface{}) bool {
	ruleSets, ok := route["rule_set"].([]interface{})
	if !ok {
		return false
	}
	for _, entry := range ruleSets {
		ruleSet, isObject := entry.(map[string]interface{})
		if !isObject {
			continue
		}
		if ruleSetType, _ := ruleSet["type"].(string); ruleSetType != "remote" {
			continue
		}
		if _, hasClient := ruleSet["http_client"]; !hasClient {
			return true
		}
	}
	return false
}

// splitMixed is the outbounds one client config becomes: a mixed listener is
// served as separate socks and http routes, anything else as itself.
func splitMixed(protocol string, out map[string]interface{}) []map[string]interface{} {
	if protocol != "mixed" {
		return []map[string]interface{}{out}
	}
	socksOut := make(map[string]interface{}, 1)
	httpOut := make(map[string]interface{}, 1)
	for key, value := range out {
		socksOut[key] = value
		httpOut[key] = value
	}
	socksOut["type"] = "socks"
	httpOut["type"] = "http"
	socksOut["tag"] = fmt.Sprintf("%s-socks", out["tag"])
	httpOut["tag"] = fmt.Sprintf("%s-http", out["tag"])
	return []map[string]interface{}{socksOut, httpOut}
}

// nodeRemark supplies the client's remark prefix for outbound names when enabled.
// It does not depend on the name of a remote panel.
func nodeRemark(settings *service.SettingService, client *model.Client) string {
	if !settings.SubRemarkPrefix(database.GetDB()) {
		return ""
	}
	return client.Remark
}
