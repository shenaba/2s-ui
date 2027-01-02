package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/shenaba/2s-ui/core/usersession"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/jsonsql"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/util"
	"github.com/shenaba/2s-ui/util/common"

	"gorm.io/gorm"
)

type InboundService struct {
	ClientService
	// Set only on a private copy used when checking a proposed configuration.
	sampleUsers bool
}

func (s *InboundService) Get(ids string) (*[]map[string]interface{}, error) {
	if ids == "" {
		return s.GetAll()
	}
	return s.getById(ids)
}

func (s *InboundService) getById(ids string) (*[]map[string]interface{}, error) {
	var inbound []model.Inbound
	var result []map[string]interface{}
	db := database.GetDB()
	err := db.Model(model.Inbound{}).Preload("Tls").Where("id in ?", strings.Split(ids, ",")).Find(&inbound).Error
	if err != nil {
		return nil, err
	}
	for _, inb := range inbound {
		if inb.NodeId == nil && inb.TlsId > 0 && inb.Tls != nil {
			inb.OutJson = util.WithTLSLinkPin(inb.OutJson, inb.Tls)
		}
		inbData, err := inb.MarshalFull()
		if err != nil {
			return nil, err
		}
		result = append(result, *inbData)
	}
	return &result, nil
}

func (s *InboundService) GetAll() (*[]map[string]interface{}, error) {
	db := database.GetDB()
	inbounds := []model.Inbound{}
	err := db.Model(model.Inbound{}).Scan(&inbounds).Error
	if err != nil {
		return nil, err
	}
	var data []map[string]interface{}
	for _, inbound := range inbounds {
		var restFields map[string]json.RawMessage
		inbData := map[string]interface{}{
			"id":          inbound.Id,
			"type":        inbound.Type,
			"tag":         inbound.Tag,
			"enable":      inbound.Enable,
			"volume":      inbound.Volume,
			"nextReset":   inbound.NextReset,
			"tls_id":      inbound.TlsId,
			"tls_enabled": inboundListTLSEnabled(inbound),
			// A master adopting from this panel keys its replicas on it.
			"panel_uid": inbound.PanelUid,
		}
		if inbound.NodeId != nil {
			inbData["node_id"] = *inbound.NodeId
		}
		if inbound.Options != nil {
			if err := json.Unmarshal(inbound.Options, &restFields); err != nil {
				return nil, err
			}
			inbData["listen"] = restFields["listen"]
			inbData["listen_port"] = restFields["listen_port"]
		}
		// The list's "users" key is present exactly when the inbound takes
		// users: a master adopting from this panel reads it that way
		// (nodeInboundTakesUsers). Group changes use this same decision.
		accepts, version := inboundAssignment(inbound.Type, restFields)
		if inbound.Type == "shadowtls" {
			// Only v3 has a client config, so only v3 is offered to ride (#255).
			inbData["version"] = version
		}
		if accepts {
			users := []string{}
			err = db.Raw("SELECT clients.name FROM clients, "+jsonsql.Each("clients.inbounds")+" AS je WHERE je.value = ?", inbound.Id).Scan(&users).Error
			if err != nil {
				return nil, err
			}
			inbData["users"] = users
		}

		data = append(data, inbData)
	}
	return &data, nil
}

// inboundListTLSEnabled reports whether the list card should show TLS as on.
// Local inbounds reference a TLS template directly; replicas drop that local
// foreign key at adoption, so their node-side TLS state comes from the client
// snapshot in out_json.
func inboundListTLSEnabled(inbound model.Inbound) bool {
	if inbound.TlsId > 0 {
		return true
	}
	if inbound.NodeId == nil {
		return false
	}
	var out map[string]interface{}
	if json.Unmarshal(inbound.OutJson, &out) != nil {
		return false
	}
	tls, _ := out["tls"].(map[string]interface{})
	return util.AsBool(tls["enabled"])
}

func (s *InboundService) FromIds(ids []uint) ([]*model.Inbound, error) {
	db := database.GetDB()
	inbounds := []*model.Inbound{}
	err := db.Model(model.Inbound{}).Where("id in ?", ids).Scan(&inbounds).Error
	if err != nil {
		return nil, err
	}
	return inbounds, nil
}

// Save writes an inbound change and applies it to the running core. What it
// returns besides the error is what is left to do to the core once the
// transaction has committed, or nil.
//
// Taking an inbound out of the core -- a delete, or switching it off -- is that
// part. It used to happen inside the transaction, ahead of the writes, so any
// later failure (a client row whose links do not parse, the changes row) rolled
// the row back with the listener already gone and its connections closed: the
// panel showed the inbound as it was while nothing listened until the next
// restart. A removal cannot be refused the way a start can, so nothing needs
// judging first; it just has to wait for the commit. Adding stays inside:
// a listener that cannot start has to fail the save.
func (s *InboundService) Save(tx *gorm.DB, act string, data json.RawMessage, initUserIds string, hostname string) (func(), error) {
	var afterCommit func()
	if err := s.save(tx, act, data, initUserIds, hostname, &afterCommit); err != nil {
		return nil, err
	}
	return afterCommit, nil
}

// removeFromCore takes the inbound running as tag out of the core, and what
// it accepted with it: closing a listener leaves its connections open.
func removeFromCore(tag string) func() {
	return func() {
		if !corePtr.IsRunning() {
			return
		}
		if err := corePtr.RemoveInbound(tag); err != nil && err != os.ErrInvalid {
			logger.Warning("inbound ", tag, ": could not take it out of the core after the save: ", err)
		}
		if tracker := liveConnTracker(); tracker != nil {
			tracker.CloseConnByInbound(tag)
		}
	}
}

func (s *InboundService) save(tx *gorm.DB, act string, data json.RawMessage, initUserIds string, hostname string, afterCommit *func()) error {
	var err error

	switch act {
	case "new", "edit":
		var inbound model.Inbound
		err = inbound.UnmarshalJSON(data)
		if err != nil {
			return err
		}
		if act == "new" {
			inbound.Id = 0
			// A fresh identity from BeforeCreate. A clone posts the source
			// inbound's, and two rows sharing one would be one inbound to a
			// master that adopted either.
			inbound.PanelUid = ""
			ids, err := parseClientIds(initUserIds)
			if err != nil {
				return err
			}
			inbound.RequireClients = inbound.RequireClients || len(ids) != 0
		}
		// Node replicas are read-only on this panel (edit them on their node;
		// reconciliation refreshes the copy). Rejecting here also prevents an
		// edit without node_id from silently flipping a replica into a local
		// inbound, which would feed a foreign port to the local core.
		if inbound.NodeId != nil {
			return common.NewError("inbound belongs to a node: manage it on the node panel")
		}
		if inbound.TlsId > 0 {
			err = tx.Model(model.Tls{}).Where("id = ?", inbound.TlsId).Find(&inbound.Tls).Error
			if err != nil {
				return err
			}
		}
		var oldTag string
		var old model.Inbound
		// Whether the core holds the stored inbound: a disabled one is not in
		// it, so there is nothing to rename, replace or remove.
		oldRunning := false
		if act == "edit" {
			err = tx.Model(model.Inbound{}).Select("tag", "type", "out_json", "node_id", "enable", "volume", "up", "down", "panel_uid",
				"disabled_by_limit", "link_host", "auto_reset", "reset_days", "reset_day_of_month", "next_reset", "require_clients").
				Where("id = ?", inbound.Id).First(&old).Error
			if err != nil {
				return err
			}
			// The identity is the row's, never the caller's.
			inbound.PanelUid = old.PanelUid
			inbound.RequireClients = inbound.RequireClients || old.RequireClients
			if inbound.PanelUid == "" {
				if inbound.PanelUid, err = model.NewPanelUid(); err != nil {
					return err
				}
			}
			if old.NodeId != nil {
				return common.NewError("inbound belongs to a node: manage it on the node panel")
			}
			oldTag = old.Tag
			oldRunning = old.Enable && old.Type != "openvpn"
			// An edit that does not say keeps what is stored. Read as "on" --
			// the default a new inbound gets -- a caller that predates the
			// switch, or a form that rebuilt the object, would turn a
			// disabled inbound back on.
			if !inbound.EnableSet {
				inbound.Enable = old.Enable
			}
			err = keepInboundCap(&inbound, &old)
			if err != nil {
				return err
			}
		}
		if err := alignInboundReset(&inbound, &old, time.Now().Unix()); err != nil {
			return err
		}
		inbound.LinkHost = old.LinkHost
		if !util.LinkHostUsable(hostname) {
			hostname = linkHostFor(&old, hostname)
		}
		if util.LinkHostUsable(hostname) && (!inbound.DisabledByLimit || inbound.LinkHost == "") {
			inbound.LinkHost = hostname
		}
		err = tagFreeAcross(tx, model.Inbound{}, "inbound", inbound.Tag, inbound.Id)
		if err != nil {
			return err
		}

		// Node replicas only ever touch the DB: never the local core (their
		// ports live on the node) and never FillOutJson (their OutJson is the
		// node-side link snapshot, host = the node).
		//
		// FillOutJson first: it needs nothing from the core, and it can fail
		// (an out_json that is not an object), which after the core had been
		// changed left it on a config the save then rolled back.
		if inbound.NodeId == nil {
			err = checkProxyProtocol(&inbound)
			if err != nil {
				return err
			}
			err = util.FillOutJson(&inbound, hostname)
			if err != nil {
				return err
			}
			ridersKnowItAs := inbound.Tag
			if act == "edit" {
				ridersKnowItAs = oldTag
			}
			err = checkClientDetour(tx, &inbound, ridersKnowItAs)
			if err != nil {
				return err
			}
			err = checkListenDetour(tx, &inbound, ridersKnowItAs)
			if err != nil {
				return err
			}
			// Its riders follow a rename. Only rows, so it goes before the
			// core is touched: failing after it would leave the core renamed
			// under a save that rolled back. After checkClientDetour, which
			// still has to find them by the old tag.
			if act == "edit" && oldTag != "" && oldTag != inbound.Tag {
				err = renameClientDetours(tx, inbound.Id, oldTag, inbound.Tag)
				if err != nil {
					return err
				}
			}
		}

		applyNow := inbound.NodeId == nil && inbound.Type != "openvpn" && corePtr.IsRunning() && inbound.Enable
		var inboundConfig []byte
		if applyNow {
			inboundConfig, err = s.runtimeInboundConfig(tx, &inbound, initUserIds)
			if err != nil {
				return err
			}
		}
		// The counters are the stats flush's alone (see model.Inbound).
		err = tx.Omit("up", "down").Save(&inbound).Error
		if err != nil {
			return err
		}
		switch act {
		case "new":
			err = s.ClientService.UpdateClientsOnInboundAdd(tx, initUserIds, inbound.Id, hostname)
		case "edit":
			err = s.ClientService.UpdateLinksByInboundChange(tx, &[]model.Inbound{inbound}, hostname, oldTag)
		}
		if err != nil {
			return err
		}
		if applyNow {
			// Empty credential-dependent listeners stay configured but off
			// the wire. Removing after commit lets a refused edit keep its
			// previously authorized listener and database row in agreement.
			if inboundConfig == nil {
				if oldRunning {
					*afterCommit = removeFromCore(oldTag)
				}
			} else {
				// Replaced in place, or renamed in place: either way one that
				// fails to start brings the old inbound back (core/managers.go).
				if oldRunning && oldTag != inbound.Tag {
					err = corePtr.RenameInbound(oldTag, inboundConfig)
				} else {
					err = corePtr.AddInbound(inboundConfig)
				}
				if err != nil {
					return err
				}
			}
		}
		// Switched off: out of the core under the tag it ran as, once the
		// save has committed (see Save).
		if oldRunning && (!inbound.Enable || inbound.Type == "openvpn") {
			*afterCommit = removeFromCore(oldTag)
		}

		if old.Type == "openvpn" && (!inbound.Enable || inbound.Type != "openvpn" || oldTag != inbound.Tag) {
			*afterCommit = func() { removeOpenVPN(oldTag) }
		}
		if isOurOpenVPN(inbound.NodeId, inbound.Type) && inbound.Enable {
			if err := applyOpenVPN(inbound.Tag, inbound.Options); err != nil {
				return err
			}
		}

	case "del":
		var tag string
		err = json.Unmarshal(data, &tag)
		if err != nil {
			return err
		}
		var old model.Inbound
		err = tx.Model(model.Inbound{}).Select("id", "node_id", "type").Where("tag = ?", tag).Scan(&old).Error
		if err != nil {
			return err
		}
		if old.NodeId == nil {
			riders, err := clientDetourRiders(tx, old.Id, tag)
			if err != nil {
				return err
			}
			if len(riders) > 0 {
				return common.NewErrorf("inbound %s is the detour of the client config of %s: remove that detour first",
					tag, strings.Join(riders, ", "))
			}
		}
		// Deleting a replica (de-adopt) is DB-only; the inbound keeps running
		// on its node and reconciliation strips the pushed users afterwards.
		// A local one leaves the core once the delete has committed.
		if isOurOpenVPN(old.NodeId, old.Type) {
			*afterCommit = func() { removeOpenVPN(tag) }
		} else if old.NodeId == nil {
			*afterCommit = removeFromCore(tag)
		}
		id := old.Id
		err = s.ClientService.UpdateClientsOnInboundDelete(tx, id, tag)
		if err != nil {
			return err
		}
		err = tx.Where("tag = ?", tag).Delete(model.Inbound{}).Error
		if err != nil {
			return err
		}
	case "resetTraffic":
		return s.resetTraffic(tx, data, hostname, afterCommit)
	default:
		return common.NewErrorf("unknown action: %s", act)
	}
	return nil
}

func (s *InboundService) UpdateOutJsons(tx *gorm.DB, inboundIds []uint, hostname string) error {
	var inbounds []model.Inbound
	// A replica's OutJson is the node-side link snapshot (host = the node);
	// rewriting it with this panel's hostname would point subscriptions here.
	err := tx.Model(model.Inbound{}).Preload("Tls").Where("id in ?", inboundIds).Where("node_id IS NULL").Find(&inbounds).Error
	if err != nil {
		return err
	}
	for _, inbound := range inbounds {
		err = util.FillOutJson(&inbound, hostname)
		if err != nil {
			return err
		}
		err = tx.Model(model.Inbound{}).Where("tag = ?", inbound.Tag).Update("out_json", inbound.OutJson).Error
		if err != nil {
			return err
		}
	}

	return nil
}

func (s *InboundService) GetAllConfig(db *gorm.DB) ([]json.RawMessage, error) {
	var inboundsJson []json.RawMessage
	var inbounds []*model.Inbound
	// node_id IS NULL: replicas of remote inbounds must never reach the local
	// core — their ports live on other machines and binding them here would
	// wedge the core in its 15s restart loop. A disabled inbound stays out too.
	err := db.Model(model.Inbound{}).Preload("Tls").Where("node_id IS NULL AND enable = ? AND type <> ?", true, "openvpn").Find(&inbounds).Error
	if err != nil {
		return nil, err
	}
	for _, inbound := range inbounds {
		inboundJSON, err := s.runtimeInboundConfig(db, inbound, "")
		if err != nil {
			return nil, err
		}
		if inboundJSON != nil {
			inboundsJson = append(inboundsJson, inboundJSON)
		}
	}
	return inboundsJson, nil
}

// runtimeInboundConfig returns nil for an inbound that must not listen until
// a usable client is assigned. Keep the row and its enabled setting so a
// later client save can resume it. Never use a fake credential or the
// protocol's independent fallback credential in place of an empty user list.
func (s *InboundService) runtimeInboundConfig(db *gorm.DB, inbound *model.Inbound, initClientIDs string) ([]byte, error) {
	raw, err := inbound.MarshalJSON()
	if err != nil {
		return nil, err
	}
	if inbound.Id != 0 {
		raw, err = s.addUsers(db, raw, inbound.Id, inbound.Type)
	} else {
		raw, err = s.initUsers(db, raw, initClientIDs, inbound.Type)
		raw = dropUnsupportedProxyProtocol(raw, inbound.Type)
	}
	if err != nil {
		return nil, err
	}
	if inbound.Type != "naive" && !inbound.RequireClients {
		return raw, nil
	}
	// Only protocols that accept a legacy empty user list (or Naive, which
	// cannot start with one) need the guard. Capable protocols with reject-all
	// user tables can keep their listeners and detour tags.
	var cfg struct {
		Users        []json.RawMessage `json:"users"`
		Destinations []json.RawMessage `json:"destinations"`
		Managed      bool              `json:"managed"`
		Method       string            `json:"method"`
	}
	switch inbound.Type {
	case "mixed", "socks", "http", "snell", "naive", "shadowsocks":
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, err
		}
	default:
		return raw, nil
	}
	if inbound.Type == "shadowsocks" && (cfg.Managed || cfg.Method == "none" || len(cfg.Destinations) != 0) {
		// Managed SSM, explicit none and relay destinations are not supplied
		// with per-client credentials by the panel.
		return raw, nil
	}
	if len(cfg.Users) == 0 {
		return nil, nil
	}
	return raw, nil
}

func stopUnservedInbound(tag string) error {
	if err := corePtr.RemoveInbound(tag); err != nil && err != os.ErrInvalid {
		return err
	}
	if tracker := liveConnTracker(); tracker != nil {
		tracker.CloseConnByInbound(tag)
	}
	return nil
}

// inboundTypesWithUsers are the listeners whose config carries a per-client
// credential. Every one of them needs a matching entry in NewClientConfig and
// in randomConfigs (frontend/src/types/clients.ts): a client whose config has
// no block for the protocol is dropped by fetchUsers and cannot connect, with
// nothing reporting it. TestNewClientConfigCoversInboundTypesWithUsers pins the
// Go half of that -- the list used to live inline here, where nothing could
// check it against anything, and snell drifted out of NewClientConfig that way.
var inboundTypesWithUsers = []string{
	"mixed", "socks", "http", "shadowsocks", "snell", "vmess", "trojan",
	"naive", "hysteria", "shadowtls", "tuic", "hysteria2", "vless", "anytls",
	"mieru",
}

func (s *InboundService) hasUser(inboundType string) bool {
	for _, withUsers := range inboundTypesWithUsers {
		if inboundType == withUsers {
			return true
		}
	}
	return false
}

// Keep the group editor and the list of assignable inbounds in sync.
func inboundAssignment(protocol string, options map[string]json.RawMessage) (bool, uint) {
	var version uint
	var managed bool
	switch protocol {
	case "openvpn":
		// The admission hook checks panel assignments. There is no
		// sing-box user table for the external listener.
		return true, 0
	case "shadowtls":
		json.Unmarshal(options["version"], &version)
	case "shadowsocks":
		json.Unmarshal(options["managed"], &managed)
	}
	return takesUsers(protocol, int(version), managed), version
}

// takesUsers is the one rule for whether an inbound carries a
// per-client user list, so whether clients can be bound to it at all: a type
// with users, shadowtls only from v3 (the only version with a client config,
// #255), and no managed shadowsocks (its users live outside the panel). The
// inbounds list (GetAll) decides by it, and so, through that list, does a
// master adopting from this panel; the SPA's counterpart is the inbound
// drawer's hasUser.
func takesUsers(inboundType string, shadowtlsVersion int, ssManaged bool) bool {
	if !(&InboundService{}).hasUser(inboundType) {
		return false
	}
	switch inboundType {
	case "shadowtls":
		return shadowtlsVersion >= 3
	case "shadowsocks":
		return !ssManaged
	}
	return true
}

// fetchUsers collects the per-client config for one inbound type. condition is
// a WHERE fragment and args are its placeholders -- callers must not build
// values into the fragment, since one of them comes from a request.
//
// inboundType is still interpolated, and safely: it is one of the literals in
// hasUser or one of the two ShadowsocksClientConfigKey returns, never anything
// from a request. It has to be, since it names a JSON path rather than a value.
func (s *InboundService) fetchUsers(db *gorm.DB, inboundType string, condition string, inbound map[string]interface{}, args ...any) ([]json.RawMessage, error) {
	if inboundType == "shadowtls" {
		version, _ := inbound["version"].(float64)
		if int(version) < 3 {
			return nil, nil
		}
	}
	if inboundType == "shadowsocks" {
		method, _ := inbound["method"].(string)
		inboundType = util.ShadowsocksClientConfigKey(method)
	}

	var users []string

	// IS NOT NULL is load-bearing, not tidiness: json_extract returns NULL for a
	// client whose config predates the protocol, and Scan into []string fails
	// the whole query on it ("converting NULL to string is unsupported") rather
	// than skipping the row. Every existing client is one of those the moment a
	// protocol is added to hasUser, so without this the first inbound of a new
	// type silently comes up with no users at all.
	column := jsonsql.Extract("clients.config", "$."+inboundType)
	if inboundType == "mixed" {
		// Older clients may have only SOCKS/HTTP credentials. Read the complete
		// config so this uses the same shared account as subscription exports.
		column = "clients.config"
	}
	limit := ""
	// One account is enough to construct the listener for a routing check.
	// Mixed can skip rows without usable credentials, so sample after decoding.
	if s.sampleUsers && inboundType != "mixed" {
		limit = " LIMIT 1"
	}
	err := db.Raw(
		fmt.Sprintf(`SELECT %[1]s FROM clients
		WHERE enable = true AND (expiry <= 0 OR expiry >= ?) AND %[2]s AND %[1]s IS NOT NULL`,
			column, condition)+limit, append([]any{time.Now().Unix()}, args...)...).Scan(&users).Error
	if err != nil {
		return nil, err
	}
	stripVision := false
	if inboundType == "vless" {
		// flow only applies to raw TCP+TLS: an empty transport type is still
		// TCP, so keep the flow there (upstream #1156).
		transportType := ""
		if tr, ok := inbound["transport"].(map[string]interface{}); ok {
			transportType, _ = tr["type"].(string)
		}
		stripVision = inbound["tls"] == nil || transportType != ""
	}

	var usersJson []json.RawMessage
	for _, user := range users {
		// The query already drops a missing key; this catches a config that
		// stores the key as an empty string. An empty RawMessage is not valid
		// JSON and would fail the whole inbound's marshal.
		if user == "" {
			continue
		}
		if inboundType == "mixed" {
			var config map[string]map[string]interface{}
			if json.Unmarshal([]byte(user), &config) != nil {
				continue
			}
			credentials := util.MixedProxyCredentials(config["mixed"], config["socks"], config["http"])
			if credentials == nil {
				continue
			}
			raw, err := json.Marshal(credentials)
			if err != nil {
				return nil, err
			}
			user = string(raw)
		}
		if stripVision {
			user = strings.ReplaceAll(user, "xtls-rprx-vision", "")
		}
		usersJson = append(usersJson, json.RawMessage(user))
		if s.sampleUsers {
			break
		}
	}
	return usersJson, nil
}

// addUsers is an inbound's config as the core takes it: its users added, and
// a PROXY protocol request its type cannot honour dropped. Every path that
// hands an inbound to the core comes through here.
func (s *InboundService) addUsers(db *gorm.DB, inboundJson []byte, inboundId uint, inboundType string) ([]byte, error) {
	withUsers, err := s.addInboundUsers(db, inboundJson, inboundId, inboundType)
	if err != nil {
		return nil, err
	}
	return dropUnsupportedProxyProtocol(withUsers, inboundType), nil
}

func (s *InboundService) addInboundUsers(db *gorm.DB, inboundJson []byte, inboundId uint, inboundType string) ([]byte, error) {
	if !s.hasUser(inboundType) {
		return inboundJson, nil
	}

	var inbound map[string]interface{}
	err := json.Unmarshal(inboundJson, &inbound)
	if err != nil {
		return nil, err
	}

	condition := "? IN (SELECT je.value FROM " + jsonsql.Each("clients.inbounds") + " AS je)"
	inbound["users"], err = s.fetchUsers(db, inboundType, condition, inbound, inboundId)
	if err != nil {
		return nil, err
	}

	return json.Marshal(inbound)
}

// parseClientIds turns the comma-separated `initUsers` request field into ids
// the query can be given as placeholders.
//
// It used to be split on commas and joined straight back -- a round trip that
// changed nothing -- and the result was formatted into the WHERE clause, so the
// field reached SQLite verbatim. An empty field is normal and means "no users
// yet"; anything else that is not a number is a caller that has gone wrong, and
// is reported rather than dropped.
func parseClientIds(raw string) ([]uint, error) {
	var ids []uint
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseUint(part, 10, 32)
		if err != nil {
			return nil, common.NewErrorf("invalid client id %q", part)
		}
		ids = append(ids, uint(id))
	}
	return ids, nil
}

func (s *InboundService) initUsers(db *gorm.DB, inboundJson []byte, clientIds string, inboundType string) ([]byte, error) {
	ClientIds, err := parseClientIds(clientIds)
	if err != nil {
		return nil, err
	}
	if len(ClientIds) == 0 {
		return inboundJson, nil
	}

	if !s.hasUser(inboundType) {
		return inboundJson, nil
	}

	var inbound map[string]interface{}
	if err = json.Unmarshal(inboundJson, &inbound); err != nil {
		return nil, err
	}

	// The same clients AddInboundsToClients binds, or the core would serve a
	// @cluster client whose row never gets the inbound.
	inbound["users"], err = s.fetchUsers(db, inboundType, "id IN ? AND "+bindableClientsWhere, inbound, ClientIds, clusterGroup)
	if err != nil {
		return nil, err
	}

	return json.Marshal(inbound)
}

func (s *InboundService) enabledClientNames(tx *gorm.DB, inboundId uint) (map[string]struct{}, error) {
	var names []string
	err := tx.Raw(
		"SELECT clients.name FROM clients, "+jsonsql.Each("clients.inbounds")+" AS je WHERE je.value = ? AND clients.enable = true",
		inboundId).Scan(&names).Error
	if err != nil {
		return nil, err
	}
	keep := make(map[string]struct{}, len(names))
	for _, name := range names {
		keep[name] = struct{}{}
	}
	return keep, nil
}

func (s *InboundService) UpdateInboundsUsers(tx *gorm.DB, ids []uint) error {
	if !corePtr.IsRunning() {
		return nil
	}
	var inbounds []*model.Inbound
	// Same filter as RestartInbounds: a client edit passes in the union of its
	// inbound ids, which may include node replicas. Those are not in the local
	// core, so the fallback below would AddInbound them here and bind the remote
	// node's port locally. A disabled inbound is not in the core either, and
	// the fallback would switch it back on.
	err := tx.Model(model.Inbound{}).Preload("Tls").Where("id in ?", ids).Where("node_id IS NULL AND enable = ? AND type <> ?", true, "openvpn").Find(&inbounds).Error
	if err != nil {
		return err
	}
	for _, inbound := range inbounds {
		inboundConfig, err := s.runtimeInboundConfig(tx, inbound, "")
		if err != nil {
			return err
		}
		if inboundConfig == nil {
			if err := stopUnservedInbound(inbound.Tag); err != nil {
				return err
			}
			continue
		}

		// Two different things arrive here as an error, and the restart below
		// answers both. A real failure leaves the inbound running with its old
		// user table, so a removed user would stay connected and keep
		// authenticating -- dropping every connection on the inbound is the
		// safe failure. ErrRestartRequired is the opposite: the table was
		// swapped fine, and the inbound is asking to be rebuilt because a user
		// we just removed holds a session it cannot close (a QUIC one; see
		// core/usersession). Only the first is something going wrong, so only
		// the first is logged as such.
		handled, err := corePtr.UpdateInboundUsers(inboundConfig)
		if err != nil {
			if errors.Is(err, usersession.ErrRestartRequired) {
				logger.Info("restarting inbound ", inbound.Tag, ": ", err)
			} else {
				logger.Warning("in-place user update failed for inbound ", inbound.Tag, ", restarting it: ", err)
			}
			handled = false
		}
		if handled {
			// Disconnect users no longer enabled on this inbound. A same-name
			// credential change was already handled by the protocol (Mieru) or
			// skipped the hot update and falls through to the rebuild path.
			keep, err := s.enabledClientNames(tx, inbound.Id)
			if err != nil {
				return err
			}
			closed := 0
			if tracker := liveConnTracker(); tracker != nil {
				closed = tracker.CloseConnByInboundUsers(inbound.Tag, keep)
			}
			logger.Debug("updated users of inbound ", inbound.Tag, " in place, closed ", closed, " stale connections")
			continue
		}

		// Fallback: full restart for protocols without in-place user updates.
		//
		// Removed first, unlike RestartInbounds: a replacement that fails is
		// restored from the old recipe -- the old user list, the user this
		// update removed or depleted included. Here failing closed (the
		// inbound down) is the safe side, as the comment above says.
		err = corePtr.RemoveInbound(inbound.Tag)
		if err != nil && err != os.ErrInvalid {
			return err
		}
		if tracker := liveConnTracker(); tracker != nil {
			tracker.CloseConnByInbound(inbound.Tag)
		}
		err = corePtr.AddInbound(inboundConfig)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *InboundService) RestartInbounds(tx *gorm.DB, ids []uint) error {
	if !corePtr.IsRunning() {
		return nil
	}
	var inbounds []*model.Inbound
	// Client edits pass in the union of their inbound ids, which may include
	// node replicas — those must not be hot-plugged into the local core. Nor
	// a disabled inbound: a TLS edit would otherwise switch it back on.
	err := tx.Model(model.Inbound{}).Preload("Tls").Where("id in ?", ids).Where("node_id IS NULL AND enable = ? AND type <> ?", true, "openvpn").Find(&inbounds).Error
	if err != nil {
		return err
	}
	for _, inbound := range inbounds {
		inboundConfig, err := s.runtimeInboundConfig(tx, inbound, "")
		if err != nil {
			return err
		}
		if inboundConfig == nil {
			if err := stopUnservedInbound(inbound.Tag); err != nil {
				return err
			}
			continue
		}
		// Replaced in place rather than removed first: a certificate that
		// does not load then leaves the old one running (core/managers.go).
		err = corePtr.AddInbound(inboundConfig)
		if err != nil {
			return err
		}
		// Then close what the old one accepted: closing a listener does not
		// close its connections, and a removed user's must go.
		if tracker := liveConnTracker(); tracker != nil {
			tracker.CloseConnByInbound(inbound.Tag)
		}
	}
	return nil
}

// keepInboundCap settles an edit's traffic cap against the stored row (#289).
//
// A volume the request did not carry keeps the stored one, as Enable does: a
// caller written before the cap would otherwise lift it with an unrelated
// edit. The counters are carried over only so that the check below, and
// anything reading the struct after the save, see them -- the save never
// writes them.
//
// Switching a spent inbound back on is refused: DepleteJob would take it out
// again within the minute, which reads as the switch not working. Resetting
// its traffic, or raising the cap in the same save, is what lets it back.
func keepInboundCap(inbound, old *model.Inbound) error {
	if !inbound.VolumeSet {
		inbound.Volume = old.Volume
	}
	inbound.Up, inbound.Down = old.Up, old.Down
	inbound.DisabledByLimit = old.DisabledByLimit && !inbound.Enable && inbound.Depleted()
	if inbound.Enable && !old.Enable && inbound.Depleted() {
		return common.NewErrorf("inbound %s has used up its traffic limit: reset its traffic or raise the limit first", inbound.Tag)
	}
	return nil
}
