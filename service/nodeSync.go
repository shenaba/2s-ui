package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/util"
	"github.com/shenaba/2s-ui/util/common"

	"gorm.io/gorm"
)

// NodeSyncService owns everything that writes TO a node: adopting its inbounds
// as read-only replicas, and pushing/reconciling the master's clients onto it.
// Reconcile is the single write channel — first push, offline catch-up, drift
// repair and the manual button all funnel through it.
type NodeSyncService struct {
	NodeService
}

const (
	// clusterGroup marks clients this master pushed to a node. Reconciliation
	// is scoped to this group so it never touches a node's own local users and
	// needs no tombstones for deletes.
	clusterGroup = "@cluster"

	nodePushTimeout  = 15 * time.Second // node hot-restarts inbounds on save
	reconcileBackoff = 30 * time.Second
)

// per-node single-flight + backoff so overlapping triggers (heartbeat, fanout,
// manual button) don't stampede the same node.
var (
	reconcileMu   sync.Mutex
	reconcileBusy = map[uint]bool{}
	reconcileLast = map[uint]time.Time{}
	// dirtyGen increments on every dirty-mark, BEFORE the DB write. A finished
	// reconcile clears the dirty flag only if the generation it claimed is
	// still current, so an edit landing mid-run keeps its flag and the next
	// heartbeat reruns the (by then cheap) diff instead of losing the edit.
	dirtyGen uint64
)

// ---------- remote calls ----------

// nodePost sends an x-www-form-urlencoded apiv2 request (apiv2 save reads
// c.Request.FormValue, not a JSON body) and unwraps the {success,msg,obj} envelope.
func (s *NodeSyncService) nodePost(n *model.Node, client *http.Client, action string, form url.Values) (json.RawMessage, error) {
	u := nodeApiURL(n, action)
	req, err := http.NewRequest("POST", u, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Token", n.Token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, httpStatusError(resp.StatusCode)
	}
	var msg struct {
		Success bool            `json:"success"`
		Msg     string          `json:"msg"`
		Obj     json.RawMessage `json:"obj"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, nodeMaxResponseSize)).Decode(&msg); err != nil {
		return nil, common.NewError("unexpected response from node")
	}
	if !msg.Success {
		if msg.Msg == "" {
			msg.Msg = "node rejected the request"
		}
		return nil, common.NewError(msg.Msg)
	}
	return msg.Obj, nil
}

// pushClient runs one clients save (new|edit|del) against a node.
// The form carries no "sync" field, so the receiving panel does not immediately
// fan the change out to its own nodes — there is nothing to fan out (see
// ApiService.Save for why a pushed client can never enter an outgoing set), and
// paying for a reconcile sweep per pushed client would be pure waste.
func (s *NodeSyncService) pushClient(n *model.Node, client *http.Client, act string, payload interface{}) (json.RawMessage, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("object", "clients")
	form.Set("action", act)
	form.Set("data", string(data))
	return s.nodePost(n, client, "save", form)
}

// ---------- inbound adoption ----------

type remoteInbound struct {
	Id      uint   `json:"id"`
	Type    string `json:"type"`
	Tag     string `json:"tag"`
	Adopted bool   `json:"adopted"`
	// TakesUsers is whether clients can be bound to it once adopted
	// (nodeInboundTakesUsers) -- the same answer AdoptInbounds acts on.
	TakesUsers bool `json:"takesUsers"`
	// replica marks a row that is itself the node's copy of an inbound on a
	// third panel. It cannot be adopted, but a replica adopted from one before
	// that rule must still find it, or it would read as gone.
	replica bool
	// uid is the node row's PanelUid: the identity a remote ID is checked
	// against, since the ID itself can be handed out again.
	uid string
}

// nodeInventory indexes one successful read of a node's inbounds list.
type nodeInventory struct {
	byID  map[uint]remoteInbound
	byTag map[string]remoteInbound
}

func newNodeInventory(rows []remoteInbound) nodeInventory {
	inv := nodeInventory{byID: make(map[uint]remoteInbound, len(rows)), byTag: make(map[string]remoteInbound, len(rows))}
	for _, ib := range rows {
		inv.byID[ib.Id] = ib
		inv.byTag[ib.Tag] = ib
	}
	return inv
}

// matchReplicas decides which node inbound each of this node's replicas
// stands for; refreshReplicas, expectedClients and the import list all use it.
//
// A bound replica follows its remote ID only while the inbound there is the
// same one. An ID is only stable within one node database: a node rebuilt
// from scratch, or restored from a backup, hands the same ID to an unrelated
// inbound, and following it would move every client of the replica onto it.
// The node's PanelUid is what says "the same one": it is never handed out
// again. A replica bound before the node reported it is checked once against
// type (a rename) or tag (a type edit), and refreshReplicas records the
// identity it was matched to; from then on only the identity counts.
//
// A replica adopted before remote IDs existed is bound once, by its exact tag,
// to an inbound no other replica claims -- the identity it had until now.
// Without that, every replica adopted before the upgrade would stay unbound
// for good: adopting it again is refused on its tag. Nothing else is guessed:
// a bound replica whose inbound is gone stays unmatched and untouched.
func matchReplicas(replicas []model.Inbound, inv nodeInventory) map[uint]remoteInbound {
	matched := make(map[uint]remoteInbound, len(replicas))
	claimed := make(map[uint]bool, len(replicas))
	for _, r := range replicas {
		if r.RemoteId == nil {
			continue
		}
		ib, ok := inv.byID[*r.RemoteId]
		if !ok || claimed[ib.Id] {
			continue
		}
		if r.RemoteUid != "" {
			if ib.uid != r.RemoteUid {
				continue
			}
		} else if ib.Type != r.Type && ib.Tag != r.Tag {
			continue
		}
		matched[r.Id], claimed[ib.Id] = ib, true
	}
	for _, r := range replicas {
		if r.RemoteId != nil {
			continue
		}
		ib, ok := inv.byTag[r.Tag]
		if !ok || claimed[ib.Id] || ib.replica {
			continue
		}
		matched[r.Id], claimed[ib.Id] = ib, true
	}
	return matched
}

// replicaRejected reports whether a bound replica went unmatched although its
// remote ID is still on the node: the inbound there now has another type and
// another tag, so matchReplicas would not follow the ID. Unlike a replica whose
// inbound is gone, its clients still have that inbound on the node.
func replicaRejected(r model.Inbound, matched map[uint]remoteInbound, inv nodeInventory) (remoteInbound, bool) {
	if r.RemoteId == nil {
		return remoteInbound{}, false
	}
	if _, ok := matched[r.Id]; ok {
		return remoteInbound{}, false
	}
	ib, ok := inv.byID[*r.RemoteId]
	return ib, ok
}

// nodeInboundTakesUsers decides, from one entry of a node's inbounds list,
// whether clients adopted onto it can be bound. The import modal shows the
// clients picker on it and AdoptInbounds binds by it, so the two cannot
// disagree.
//
// Two halves, each the side that knows. The node's list carries a "users" key
// exactly when its own rule holds (takesUsers): only it sees a shadowtls's
// version or a shadowsocks's managed flag, and a node too old to know a type
// lists no users for it. And this panel must know the type too: the client
// config it pushes has no block for a protocol it has never heard of, so a
// newer node's type would bind clients the node then serves none of.
func nodeInboundTakesUsers(inboundType string, users json.RawMessage) bool {
	listed := len(users) > 0 && string(users) != "null"
	return listed && (inboundType == "openvpn" || (&InboundService{}).hasUser(inboundType))
}

// nodePushClient builds a short-lived HTTP client honouring the node's TLS mode,
// with the longer push timeout.
//
// Every caller must defer closeIdle: the client is short-lived but its
// Transport's idle pool is not, and letting it fall out of scope leaks one
// ESTABLISHED socket per call (issue #176 — see nodeIdleConnTimeout). Go
// through closeIdle rather than the client's own method; it says why.
func nodePushClient(n *model.Node) *http.Client {
	c := buildNodeHTTPClient(n)
	c.Timeout = nodePushTimeout
	return c
}

// readNodeInbounds is the common inventory used by import, the picker and reconciliation.
func (s *NodeSyncService) readNodeInbounds(node *model.Node, client *http.Client) ([]remoteInbound, error) {
	obj, err := s.nodeGet(node, client, "inbounds", nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Inbounds json.RawMessage `json:"inbounds"`
	}
	var rows []struct {
		Id       uint            `json:"id"`
		Type     string          `json:"type"`
		Tag      string          `json:"tag"`
		Users    json.RawMessage `json:"users"`
		NodeId   *uint           `json:"node_id"`
		PanelUid string          `json:"panel_uid"`
	}
	// A successful empty inventory may be null on older panels, but not absent.
	if err := json.Unmarshal(obj, &payload); err != nil || json.Unmarshal(payload.Inbounds, &rows) != nil {
		return nil, common.NewError("unexpected inbounds payload from node")
	}
	out := make([]remoteInbound, 0, len(rows))
	ids, tags := map[uint]bool{}, map[string]bool{}
	for _, ib := range rows {
		if ib.Id == 0 || ib.Tag == "" || ids[ib.Id] || tags[ib.Tag] {
			return nil, common.NewError("invalid or duplicate inbound identity in node inventory")
		}
		// Without it a remote ID cannot be told from an unrelated inbound
		// that got the same ID later; the node is older than this panel.
		if ib.PanelUid == "" {
			return nil, common.NewError("the node does not report inbound identities: upgrade it to this version to sync its inbounds")
		}
		ids[ib.Id], tags[ib.Tag] = true, true
		out = append(out, remoteInbound{Id: ib.Id, Type: ib.Type, Tag: ib.Tag,
			TakesUsers: nodeInboundTakesUsers(ib.Type, ib.Users), replica: ib.NodeId != nil, uid: ib.PanelUid})
	}
	return out, nil
}

// FetchNodeInbounds lists a node's inbounds, flagging adoption only by remote ID.
func (s *NodeSyncService) FetchNodeInbounds(nodeId uint) ([]remoteInbound, error) {
	node, err := s.getNodeById(nodeId)
	if err != nil {
		return nil, err
	}
	client := nodePushClient(node)
	defer closeIdle(client)
	all, err := s.readNodeInbounds(node, client)
	if err != nil {
		return nil, err
	}
	// The node's own replicas are not offered: they cannot be adopted.
	out := make([]remoteInbound, 0, len(all))
	for _, ib := range all {
		if !ib.replica {
			out = append(out, ib)
		}
	}
	var replicas []model.Inbound
	if err := database.GetDB().Select("id", "tag", "type", "remote_id", "remote_uid").Where("node_id = ?", nodeId).Find(&replicas).Error; err != nil {
		return nil, err
	}
	// The same identity rule as reconcile, so a replica adopted before remote
	// IDs existed shows as adopted rather than offered a second time.
	adoptedIDs := map[uint]bool{}
	for _, ib := range matchReplicas(replicas, newNodeInventory(all)) {
		adoptedIDs[ib.Id] = true
	}
	for i := range out {
		ib := &out[i]
		ib.Adopted = adoptedIDs[ib.Id]
	}
	return out, nil
}

// AdoptInbounds pulls the full panel-shape inbound for each selected remote ID and
// stores it as a local replica row (node_id set). tag collisions fail loudly —
// tags are unique on this panel; the remote ID is the reconciliation key.
//
// initUsers is the same comma-separated client id list `api/save` takes for a
// new local inbound, and goes through the same AddInboundsToClients: the
// clients it names are bound to every adopted replica that carries users
// (issue #287). The none/all/group/client choice is resolved to ids by the
// SPA's shared Users picker, exactly as for a local inbound.
func (s *NodeSyncService) AdoptInbounds(nodeId uint, inboundIDs []uint, initUsers string, actor string) error {
	clientIds, err := parseClientIds(initUsers)
	if err != nil {
		return err
	}
	if len(inboundIDs) == 0 {
		return nil
	}
	node, err := s.getNodeById(nodeId)
	if err != nil {
		return err
	}
	client := nodePushClient(node)
	defer closeIdle(client)

	wanted := make(map[uint]bool, len(inboundIDs))
	for _, id := range inboundIDs {
		if id == 0 {
			return common.NewError("invalid inbound ID")
		}
		wanted[id] = true
	}

	// The list supplies user eligibility and excludes third-panel replicas.
	// The full read then supplies the configuration for those same remote IDs.
	list, err := s.readNodeInbounds(node, client)
	if err != nil {
		return err
	}
	var ids []string
	takes := map[uint]bool{}
	for _, ib := range list {
		if wanted[ib.Id] {
			if ib.replica {
				return common.NewErrorf("inbound %q is the node's copy of another panel's inbound and cannot be adopted", ib.Tag)
			}
			ids = append(ids, strconv.FormatUint(uint64(ib.Id), 10))
			takes[ib.Id] = ib.TakesUsers
		}
	}
	if len(ids) == 0 {
		return common.NewError("no matching inbounds found on the node")
	}

	fullObj, err := s.nodeGet(node, client, "inbounds", url.Values{"id": {strings.Join(ids, ",")}})
	if err != nil {
		return err
	}
	var payload struct {
		Inbounds []json.RawMessage `json:"inbounds"`
	}
	if err := json.Unmarshal(fullObj, &payload); err != nil {
		return common.NewError("unexpected inbounds payload from node")
	}

	db := database.GetDB()
	err = db.Transaction(func(tx *gorm.DB) error {
		dt := time.Now().Unix()
		adopted := 0
		var assignable []uint
		for _, raw := range payload.Inbounds {
			replica, err := buildReplicaInbound(raw, nodeId)
			if err != nil {
				return err
			}
			if replica.RemoteId == nil {
				return common.NewError("node inbound has no ID")
			}
			remoteID := *replica.RemoteId
			canBind, selected := takes[remoteID]
			if !selected {
				return common.NewError("unexpected or duplicate inbound ID during import; refresh the list")
			}
			// The local tag must be unique; remote identity is the stored ID.
			var count int64
			if err := tx.Model(model.Inbound{}).Where("tag = ?", replica.Tag).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return common.NewErrorf("tag %q already exists here — rename it on the node first", replica.Tag)
			}
			if err := tx.Create(replica).Error; err != nil {
				return err
			}
			if canBind {
				assignable = append(assignable, replica.Id)
			}
			delete(takes, remoteID)
			adopted++
		}
		if adopted != len(ids) {
			return common.NewError("node returned an incomplete inbound selection; nothing was imported")
		}
		obj := map[string]interface{}{"nodeId": nodeId, "inboundIds": inboundIDs}
		if len(clientIds) > 0 {
			// Clients were asked for, so binding nobody is a failure, not an
			// import-only success: the caller would otherwise believe access
			// was granted. The modal never asks in either case (it offers the
			// picker on the same nodeInboundTakesUsers, and only bindable
			// clients), so this is a direct API caller or a stale tab.
			if len(assignable) == 0 {
				return common.NewError("none of the selected inbounds takes users: import them without clients")
			}
			bound, err := (&ClientService{}).AddInboundsToClients(tx, clientIds, assignable, "")
			if err != nil {
				return err
			}
			if len(bound) == 0 {
				return common.NewError("none of the selected clients can be bound (deleted, or managed by another master)")
			}
			// The ids actually bound, not the ones asked for.
			obj["initUsers"] = bound
		}
		if err := writeChanges(tx, model.Changes{
			DateTime: dt, Actor: actor, Key: "inbounds", Action: "adopt",
			Obj: json.RawMessage(mustJSON(obj)),
		}); err != nil {
			return err
		}
		// Mark for sync inside the tx: if the caller's immediate push is
		// skipped (busy) or fails, the heartbeat converges the node anyway.
		bumpDirtyGen()
		if err := tx.Model(model.Node{}).Where("id = ?", nodeId).Update("dirty", true).Error; err != nil {
			return err
		}
		return nil
	})
	if err == nil {
		// Marked and notified only now, and for the same reason: gorm commits
		// after the closure returns, so marking inside it would let a reader
		// racing that commit cache an inbound list without the new replica
		// rows -- under the post-change key, so it would stand for the whole
		// TTL and swallow the push this call makes.
		SetLastUpdate(time.Now().Unix())
	}
	return err
}

// buildReplicaInbound uses the same decoder as a local inbound. Only the
// identity, server-local TLS reference and local accounting belong to the node.
func buildReplicaInbound(raw json.RawMessage, nodeId uint) (*model.Inbound, error) {
	var inb model.Inbound
	if err := json.Unmarshal(raw, &inb); err != nil {
		return nil, err
	}
	if inb.Type == "" || inb.Tag == "" {
		return nil, common.NewError("node inbound has no type or tag")
	}
	if inb.NodeId != nil {
		return nil, common.NewError("cannot adopt another node's replica")
	}
	if inb.Id != 0 {
		remoteID := inb.Id
		inb.RemoteId = &remoteID
	}
	// The node's identity becomes the replica's RemoteUid; the replica row
	// gets one of its own from BeforeCreate.
	inb.RemoteUid, inb.PanelUid = inb.PanelUid, ""
	inb.Id, inb.TlsId = 0, 0
	inb.Tls = nil
	inb.NodeId = &nodeId
	inb.Volume, inb.Up, inb.Down = 0, 0, 0
	inb.VolumeSet = false
	inb.AutoReset, inb.ResetSet = false, false
	inb.ResetDays, inb.ResetDayOfMonth, inb.NextReset = 0, 0, 0
	// Keep the old nullable snapshot representation for existing rows.
	if string(inb.Addrs) == "null" {
		inb.Addrs = nil
	}
	if string(inb.OutJson) == "null" {
		inb.OutJson = nil
	}
	if len(inb.OutJson) > 0 {
		var out map[string]interface{}
		if err := json.Unmarshal(inb.OutJson, &out); err != nil {
			return nil, err
		}
	}
	if len(inb.Addrs) > 0 {
		var addrs []map[string]interface{}
		if err := json.Unmarshal(inb.Addrs, &addrs); err != nil {
			return nil, err
		}
	}
	return &inb, nil
}

// ---------- reconciliation ----------

type nodeClientState struct {
	MasterId *uint           `json:"masterId"`
	Id       uint            `json:"id"`
	Name     string          `json:"name"`
	Enable   bool            `json:"enable"`
	Config   json.RawMessage `json:"config"`
	Inbounds json.RawMessage `json:"inbounds"`
	Expiry   int64           `json:"expiry"`
	Group    string          `json:"group"`
	Up       *int64          `json:"up"`
	Down     *int64          `json:"down"`
	// Pointer so "the node is too old to have the column" stays distinct from
	// "the node really has no limit": read as 0, a limited client would differ
	// on every round forever, re-pushed each time into an unpruned changes row.
	LimitIp         *int    `json:"limitIp"`
	Volume          *int64  `json:"volume"`
	Desc            *string `json:"desc"`
	Remark          *string `json:"remark"`
	AutoReset       *bool   `json:"autoReset"`
	DelayStart      *bool   `json:"delayStart"`
	ResetDays       *int    `json:"resetDays"`
	ResetDayOfMonth *int    `json:"resetDayOfMonth"`
	NextReset       *int64  `json:"nextReset"`
	TrafficResetAt  *int64  `json:"trafficResetAt"`
}

// Reconcile makes a node's @cluster clients match the master's expectation:
// clients that reference any of this node's replica inbounds. Together with
// ReconcileNow it is the ONLY path that writes clients to a node.
//
// This is the background entry: single-flight per node plus a 30s backoff so
// heartbeat/fanout triggers don't stampede. A skip returns nil — the dirty
// flag stays set and the next heartbeat retries.
func (s *NodeSyncService) Reconcile(nodeId uint) error {
	gen, ok := s.claimReconcile(nodeId, false)
	if !ok {
		return nil
	}
	defer s.releaseReconcile(nodeId)
	return s.runReconcile(nodeId, gen)
}

// ReconcileNow is the interactive entry (manual sync button, post-adoption
// push): it skips the backoff — the user asked, so sync — and reports a busy
// overlap as an error instead of silently doing nothing, so the UI never
// toasts success for a no-op.
func (s *NodeSyncService) ReconcileNow(nodeId uint) error {
	gen, ok := s.claimReconcile(nodeId, true)
	if !ok {
		return common.NewError("a sync for this node is already running — try again shortly")
	}
	defer s.releaseReconcile(nodeId)
	return s.runReconcile(nodeId, gen)
}

func (s *NodeSyncService) runReconcile(nodeId uint, startGen uint64) (syncErr error) {
	node, err := s.getNodeById(nodeId)
	if err != nil {
		return err
	}
	// Background callers pre-filter on enable=true in SQL; only the manual
	// button / post-adoption push can land here disabled — tell them.
	if !node.Enable {
		return common.NewError("node is disabled — enable it before syncing")
	}
	defer func() {
		if syncErr == nil {
			return
		}
		res := database.GetDB().Model(model.Node{}).Where("id = ? AND dirty = ?", nodeId, false).Update("dirty", true)
		if res.Error != nil {
			syncErr = errors.Join(syncErr, res.Error)
		}
		if res.RowsAffected > 0 {
			SetLastUpdate(time.Now().Unix())
		}
	}()
	client := nodePushClient(node)
	defer closeIdle(client)

	rows, err := s.readNodeInbounds(node, client)
	if err != nil {
		return err
	}
	inv := newNodeInventory(rows)

	if _, err := s.refreshReplicas(node, client, inv); err != nil {
		return err
	}

	expected, retained, err := s.expectedClients(nodeId, inv)
	if err != nil {
		return err
	}
	actual, legacy, err := s.actualClusterClients(node, client, true)
	if err != nil {
		return err
	}

	// One-time upgrade of existing managed rows, with no guesses or deletion.
	// Once bound, names have no role in selecting a client for edit or delete.
	legacyMatches, unresolved := matchLegacyClients(expected, actual, legacy)
	// Delete only managed IDs that are no longer desired. A missing inbound
	// or unreadable master assignment is retained, never treated as deletion.
	var pushErr error
	for id, cur := range actual {
		if _, ok := expected[id]; !ok && !retained[id] {
			if _, err := s.pushClient(node, client, "del", cur.Id); err != nil {
				logger.Warning("reconcile: push del ", cur.Name, " to node ", node.Name, ": ", err)
				pushErr = errors.Join(pushErr, err)
			}
		}
	}
	// Update existing identities before creating any new ones. The old name
	// can then be reused by a different master ID without a local collision.
	for id, want := range expected {
		cur, exists := actual[id]
		if !exists {
			cur, exists = legacyMatches[id]
		}
		if !exists {
			continue
		}
		keepCompletedReset(want, cur)
		if clientDiffers(want, cur) {
			want["id"] = cur.Id
			if _, err := s.pushClient(node, client, "edit", want); err != nil {
				logger.Warning("reconcile: push edit ", cur.Name, " to node ", node.Name, ": ", err)
				pushErr = errors.Join(pushErr, err)
			}
		}
	}
	// Create only IDs not already present (including a one-time legacy match).
	for id, want := range expected {
		if _, exists := actual[id]; exists {
			continue
		}
		if _, exists := legacyMatches[id]; exists {
			continue
		}
		name, _ := want["name"].(string)
		if unresolved {
			pushErr = errors.Join(pushErr, common.NewError("unbound legacy clients: cannot safely create "+name))
			continue
		}
		if _, err := s.pushClient(node, client, "new", want); err != nil {
			logger.Warning("reconcile: push new ", name, " to node ", node.Name, ": ", err)
			pushErr = errors.Join(pushErr, err)
		}
	}
	if pushErr != nil {
		return pushErr
	}

	now := time.Now().Unix()
	db := database.GetDB()
	// An edit that landed while this run was reading state bumped the
	// generation: leave dirty set (the heartbeat reruns the diff) instead of
	// wiping a mark whose change we never pushed.
	if !s.dirtyUnchangedSince(startGen) {
		return db.Model(model.Node{}).Where("id = ?", nodeId).Update("last_sync", now).Error
	}
	res := db.Model(model.Node{}).Where("id = ? AND dirty = ?", nodeId, true).
		Updates(map[string]interface{}{"dirty": false, "last_sync": now})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		// The nodes list hides behind the lu gate; without this bump a cleared
		// badge lingers in every open UI until some unrelated change.
		SetLastUpdate(now)
		return nil
	}
	return db.Model(model.Node{}).Where("id = ?", nodeId).Update("last_sync", now).Error
}

// expectedClients builds the desired @cluster client set for a node: every
// master client that references at least one of the node's replica inbounds,
// shaped as a node-local client: the master-owned settings copied except the
// quota (volume 0, judged here), Group=@cluster, inbound IDs translated and links
// generated locally. Counters stay server-local.
func (s *NodeSyncService) expectedClients(nodeId uint, inv nodeInventory) (map[uint]map[string]interface{}, map[uint]bool, error) {
	db := database.GetDB()

	// Master inbound ID -> remote inbound ID, for this node
	var replicas []model.Inbound
	if err := db.Model(model.Inbound{}).Where("node_id = ?", nodeId).Find(&replicas).Error; err != nil {
		return nil, nil, err
	}
	// Use the same ID-only mapping as refreshReplicas.
	matched := matchReplicas(replicas, inv)
	owned := make(map[uint]model.Inbound, len(replicas))
	for _, r := range replicas {
		owned[r.Id] = r
	}

	var clients []model.Client
	if err := db.Model(model.Client{}).Find(&clients).Error; err != nil {
		return nil, nil, err
	}

	expected := map[uint]map[string]interface{}{}
	retained := map[uint]bool{}
	for i := range clients {
		c := &clients[i]
		var ids []uint
		if err := json.Unmarshal(c.Inbounds, &ids); err != nil {
			// One unreadable row must not hold back every other client's push.
			logger.Warning("reconcile: client ", c.Name, " has unreadable inbound assignments: ", err)
			retained[c.Id] = true
			continue
		}
		var nodeLocalIds []uint
		unmatched, unbound := false, false
		for _, id := range ids {
			if ib, ok := matched[id]; ok {
				nodeLocalIds = append(nodeLocalIds, ib.Id)
			} else if replica, ok := owned[id]; ok {
				// Rejected, not gone: the inbound is still on the node, and so
				// is this client's access to it. Retaining the client would
				// keep that access past anything decided here -- a quota spent,
				// an expiry, a switch-off. The client is pushed without it, or
				// removed from the node when nothing else is left.
				if _, rejected := replicaRejected(replica, matched, inv); rejected {
					continue
				}
				unmatched = true
				unbound = unbound || replica.RemoteId == nil
			}
		}
		// An old row with no recorded remote ID has no safe mapping. Do not
		// replace that client's node assignments with a partial guess.
		if unbound || (unmatched && len(nodeLocalIds) == 0) {
			retained[c.Id] = true
			continue
		}
		if len(nodeLocalIds) == 0 {
			continue
		}
		inboundsJSON, _ := json.Marshal(nodeLocalIds)
		expected[c.Id] = map[string]interface{}{
			"masterId": c.Id,
			"name":     c.Name,
			"enable":   c.Enable,
			"config":   c.Config,
			"inbounds": json.RawMessage(inboundsJSON),
			// The quota is judged here, on the cluster-wide total, and
			// enforced by pushing enable=false. A node holding it as well
			// would judge it against its own counters, switch the client off
			// on its own, and fight this panel's push of enable=true.
			"volume":          0,
			"expiry":          c.Expiry,
			"group":           clusterGroup,
			"desc":            c.Desc,
			"remark":          c.Remark,
			"limitIp":         c.LimitIp,
			"autoReset":       c.AutoReset,
			"delayStart":      c.DelayStart,
			"resetDays":       c.ResetDays,
			"resetDayOfMonth": c.ResetDayOfMonth,
			"nextReset":       c.NextReset,
			"trafficResetAt":  c.TrafficResetAt,
		}
	}
	return expected, retained, nil
}

func (s *NodeSyncService) actualClusterClients(node *model.Node, client *http.Client, full bool) (map[uint]nodeClientState, map[string][]nodeClientState, error) {
	// Only reconciliation needs the credential-bearing config column.
	var query url.Values
	if full {
		query = url.Values{"full": {"1"}}
	}
	obj, err := s.nodeGet(node, client, "clients", query)
	if err != nil {
		return nil, nil, err
	}
	var payload struct {
		Clients json.RawMessage `json:"clients"`
	}
	var clients []nodeClientState
	if err := json.Unmarshal(obj, &payload); err != nil || bytes.Equal(bytes.TrimSpace(payload.Clients), []byte("null")) || json.Unmarshal(payload.Clients, &clients) != nil {
		return nil, nil, common.NewError("unexpected clients payload from node")
	}
	out := map[uint]nodeClientState{}
	var legacy map[string][]nodeClientState
	if full {
		legacy = make(map[string][]nodeClientState)
	}
	for _, c := range clients {
		if c.Group != clusterGroup {
			continue
		}
		if full && c.Id == 0 {
			return nil, nil, common.NewError("managed node client has no local ID")
		}
		if c.MasterId == nil {
			return nil, nil, common.NewError("node must support master client IDs before synchronization")
		}
		if *c.MasterId == 0 {
			if full {
				legacy[c.Name] = append(legacy[c.Name], c)
			}
			continue
		}
		if _, exists := out[*c.MasterId]; exists {
			return nil, nil, common.NewError("duplicate master client ID on node")
		}
		out[*c.MasterId] = c
	}
	return out, legacy, nil
}

// Existing unbound rows can be attached once by an unambiguous exact name.
// A renamed/deleted legacy row with no ID cannot be identified safely: do not
// guess, recreate or delete it. Normal synchronization never calls a name match
// for a bound row.
func matchLegacyClients(expected map[uint]map[string]interface{}, actual map[uint]nodeClientState, legacy map[string][]nodeClientState) (map[uint]nodeClientState, bool) {
	matches := map[uint]nodeClientState{}
	nameCounts := map[string]int{}
	boundNames := map[string]bool{}
	for _, cur := range actual {
		boundNames[cur.Name] = true
	}
	for _, want := range expected {
		name, _ := want["name"].(string)
		nameCounts[name]++
	}
	for id, want := range expected {
		if _, exists := actual[id]; exists {
			continue
		}
		name, _ := want["name"].(string)
		rows := legacy[name]
		if !boundNames[name] && nameCounts[name] == 1 && len(rows) == 1 && rows[0].Id != 0 {
			matches[id] = rows[0]
			delete(legacy, name)
		}
	}
	return matches, len(legacy) != 0
}

// A node can execute the same scheduled reset before the master's cron tick.
// Do not send an already-completed boundary back while the master catches up.
func keepCompletedReset(want map[string]interface{}, cur nodeClientState) {
	boundary, _ := util.AsInt64(want["nextReset"])
	days, _ := util.AsInt64(want["resetDays"])
	monthDay, _ := util.AsInt64(want["resetDayOfMonth"])
	if boundary <= 0 || !util.AsBool(want["autoReset"]) || util.AsBool(want["delayStart"]) ||
		cur.AutoReset == nil || !*cur.AutoReset || cur.DelayStart == nil || *cur.DelayStart ||
		cur.ResetDays == nil || int64(*cur.ResetDays) != days ||
		cur.ResetDayOfMonth == nil || int64(*cur.ResetDayOfMonth) != monthDay ||
		cur.NextReset == nil || *cur.NextReset <= boundary ||
		cur.TrafficResetAt == nil || *cur.TrafficResetAt < boundary*1000 {
		return
	}
	if boundary <= time.Now().Unix() {
		want["nextReset"] = *cur.NextReset
	}
}

// clientDiffers compares the master's desired client against the node's current
// one on the fields we own. Config is compared structurally to avoid whitespace noise.
func clientDiffers(want map[string]interface{}, cur nodeClientState) bool {
	if id, ok := want["masterId"].(uint); ok && (cur.MasterId == nil || *cur.MasterId != id) {
		return true
	}
	if name, ok := want["name"].(string); ok && name != cur.Name {
		return true
	}
	if util.AsBool(want["enable"]) != cur.Enable {
		return true
	}
	if expiry, _ := util.AsInt64(want["expiry"]); expiry != cur.Expiry {
		return true
	}
	// MasterId-capable peers return the full config projection. Missing config
	// on either side is equivalent to JSON null, not an exemption from sync.
	if wantConfig, ok := want["config"].(json.RawMessage); ok {
		currentConfig := cur.Config
		if len(bytes.TrimSpace(wantConfig)) == 0 {
			wantConfig = json.RawMessage("null")
		}
		if len(bytes.TrimSpace(currentConfig)) == 0 {
			currentConfig = json.RawMessage("null")
		}
		if !jsonEqual(wantConfig, currentConfig) {
			return true
		}
	}
	if !jsonEqual(want["inbounds"], cur.Inbounds) {
		return true
	}
	// Same "absent means cannot compare" stance as config above: a node too old
	// to report the column omits it, and treating that as 0 would re-push every
	// limited client on every round.
	limitIp, _ := util.AsInt64(want["limitIp"])
	if cur.LimitIp != nil && int(limitIp) != *cur.LimitIp {
		return true
	}
	if v, ok := util.AsInt64(want["volume"]); ok && cur.Volume != nil && v != *cur.Volume {
		return true
	}
	if v, ok := want["desc"].(string); ok && cur.Desc != nil && v != *cur.Desc {
		return true
	}
	if v, ok := want["remark"].(string); ok && cur.Remark != nil && v != *cur.Remark {
		return true
	}
	if v, ok := want["autoReset"].(bool); ok && cur.AutoReset != nil && v != *cur.AutoReset {
		return true
	}
	if v, ok := want["delayStart"].(bool); ok && cur.DelayStart != nil && v != *cur.DelayStart {
		return true
	}
	if v, ok := util.AsInt64(want["resetDays"]); ok && cur.ResetDays != nil && v != int64(*cur.ResetDays) {
		return true
	}
	if v, ok := util.AsInt64(want["resetDayOfMonth"]); ok && cur.ResetDayOfMonth != nil && v != int64(*cur.ResetDayOfMonth) {
		return true
	}
	if v, ok := util.AsInt64(want["nextReset"]); ok && cur.NextReset != nil && v != *cur.NextReset {
		return true
	}
	// A later reset on the node is not a reason to rewind or reset it again.
	if v, ok := util.AsInt64(want["trafficResetAt"]); ok && cur.TrafficResetAt != nil && v > *cur.TrafficResetAt {
		return true
	}
	return false
}

// refreshReplicas copies the node's settings onto every replica matchReplicas
// matched, binding a legacy replica to its remote ID on the way. A replica it
// did not match keeps its row, enable state, assignments and links.
// Individual invalid snapshots do not prevent other valid updates.
func (s *NodeSyncService) refreshReplicas(node *model.Node, client *http.Client, inv nodeInventory) (bool, error) {
	touched := false
	db := database.GetDB()
	var replicas []model.Inbound
	if err := db.Model(model.Inbound{}).Where("node_id = ?", node.Id).Find(&replicas).Error; err != nil {
		return false, err
	}
	defer func() {
		if touched {
			SetLastUpdate(time.Now().Unix())
		}
	}()
	matched := matchReplicas(replicas, inv)
	byRemote := make(map[uint]*model.Inbound, len(matched))
	ids := make([]string, 0, len(matched))
	for i := range replicas {
		r := &replicas[i]
		ib, ok := matched[r.Id]
		if !ok {
			if now, rejected := replicaRejected(*r, matched, inv); rejected {
				logger.Warning("reconcile: node ", node.Name, ": replica ", r.Tag, " (", r.Type, ", inbound ", *r.RemoteId,
					") is now a different inbound there, ", now.Tag, " (", now.Type, "); not followed, and its clients are"+
						" taken off it on the node. Delete the replica and adopt the inbound again if it is the same one")
			}
			continue
		}
		byRemote[ib.Id] = r
		ids = append(ids, strconv.FormatUint(uint64(ib.Id), 10))
	}
	if len(ids) == 0 {
		return touched, nil
	}
	obj, err := s.nodeGet(node, client, "inbounds", url.Values{"id": {strings.Join(ids, ",")}})
	if err != nil {
		return touched, err
	}
	var payload struct {
		Inbounds []json.RawMessage `json:"inbounds"`
	}
	if err := json.Unmarshal(obj, &payload); err != nil {
		return touched, common.NewError("unexpected inbounds payload from node")
	}
	seen := make(map[uint]bool, len(byRemote))
	for _, raw := range payload.Inbounds {
		fresh, err := buildReplicaInbound(raw, node.Id)
		if err != nil {
			logger.Warning("reconcile: node ", node.Name, ": unreadable inbound snapshot: ", err)
			continue
		}
		if fresh.RemoteId == nil {
			logger.Warning("reconcile: node ", node.Name, ": snapshot of ", fresh.Tag, " has no id")
			continue
		}
		remoteID := *fresh.RemoteId
		cur := byRemote[remoteID]
		if cur == nil || seen[remoteID] {
			continue
		}
		seen[remoteID] = true
		// The list and this fetch are two requests: an inbound renamed or
		// retyped between them is picked up on the next round, not guessed at.
		if want := matched[cur.Id]; want.Tag != fresh.Tag || want.Type != fresh.Type || want.uid != fresh.RemoteUid {
			logger.Warning("reconcile: node ", node.Name, ": inbound ", remoteID, " changed during the refresh; left for the next round")
			continue
		}
		if cur.RemoteId != nil && *cur.RemoteId == remoteID && cur.RemoteUid == fresh.RemoteUid && cur.Tag == fresh.Tag && fresh.Type == cur.Type && fresh.Enable == cur.Enable &&
			bytes.Equal(fresh.Options, cur.Options) && bytes.Equal(fresh.OutJson, cur.OutJson) && bytes.Equal(fresh.Addrs, cur.Addrs) {
			continue
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			// Preserve the local row ID and all assignments. A tag collision
			// rolls back this snapshot rather than overwriting another inbound.
			// A legacy replica is bound to its remote ID by this write.
			q := tx.Model(model.Inbound{}).Where("id = ? AND node_id = ?", cur.Id, node.Id)
			if cur.RemoteId == nil {
				q = q.Where("remote_id IS NULL")
			} else {
				q = q.Where("remote_id = ?", *cur.RemoteId)
			}
			res := q.Updates(map[string]interface{}{
				"remote_id": remoteID, "remote_uid": fresh.RemoteUid, "tag": fresh.Tag, "type": fresh.Type, "enable": fresh.Enable,
				"options": fresh.Options, "out_json": fresh.OutJson, "addrs": fresh.Addrs,
			})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return common.NewErrorf("replica %q changed during refresh", cur.Tag)
			}
			if cur.Tag != fresh.Tag {
				// Reuse the ordinary rename path for local client detour references.
				if err := renameClientDetours(tx, cur.Id, cur.Tag, fresh.Tag); err != nil {
					return err
				}
			}
			fresh.Id = cur.Id
			if err := (&ClientService{}).UpdateLinksByInboundChange(tx, &[]model.Inbound{*fresh}, "", cur.Tag); err != nil {
				return err
			}
			return writeChanges(tx, model.Changes{
				DateTime: time.Now().Unix(), Actor: "NodeSync", Key: "inbounds", Action: "edit",
				Obj: json.RawMessage(mustJSON(map[string]interface{}{"tag": fresh.Tag, "node": node.Name})),
			})
		}); err != nil {
			logger.Warning("reconcile: node ", node.Name, ": refresh replica ", cur.Tag, " as ", fresh.Tag, ": ", err)
			continue
		}
		touched = true
	}
	return touched, nil
}

// ---------- dirty tracking / triggers ----------

func (s *NodeSyncService) MarkAllDirty() {
	bumpDirtyGen()
	// dirty = false predicate: this runs on the request path of every fanout
	// save, so skip rewriting rows that are already flagged.
	if err := database.GetDB().Model(model.Node{}).Where("enable = ? AND dirty = ?", true, false).Update("dirty", true).Error; err != nil {
		logger.Warning("nodes: mark all dirty: ", err)
	}
}

// Poll publishes node health and schedules pending reconciliations. Remote
// writes still go through Reconcile and its per-node single-flight/backoff.
func (s *NodeSyncService) Poll() {
	s.RefreshAll()
	HubPushNodesStatus()
	s.ReconcileDirtyOnline()
}

// ReconcileDirtyOnline is the fast catch-up path. A slow push must not delay
// the next health probe, so pending nodes run independently of the probe.
func (s *NodeSyncService) ReconcileDirtyOnline() {
	s.reconcileOnline(true)
}

// ReconcileAllOnline also checks clean nodes for direct node-side edits.
func (s *NodeSyncService) ReconcileAllOnline() {
	s.reconcileOnline(false)
}

func (s *NodeSyncService) reconcileOnline(dirtyOnly bool) {
	var nodes []model.Node
	q := database.GetDB().Model(model.Node{}).Select("id").Where("enable = ?", true)
	if dirtyOnly {
		q = q.Where("dirty = ?", true)
	}
	if err := q.Find(&nodes).Error; err != nil {
		logger.Warning("nodes: list for reconcile: ", err)
		return
	}
	statuses := s.GetStatuses()
	for _, node := range nodes {
		if st, ok := statuses[node.Id]; !ok || st.State != "online" {
			continue
		}
		if dirtyOnly {
			go s.reconcileBackground(node.Id)
		} else {
			s.reconcileBackground(node.Id)
		}
	}
}

func (s *NodeSyncService) reconcileBackground(id uint) {
	if err := s.Reconcile(id); err != nil {
		logger.Warning("nodes: background reconcile failed: ", err)
	}
}

// ---------- traffic collection ----------

// CollectTraffic folds each online node's per-client counter movement since
// the last collection into the master's totals.
func (s *NodeSyncService) CollectTraffic() {
	var nodes []model.Node
	if err := database.GetDB().Model(model.Node{}).Where("enable = ?", true).Find(&nodes).Error; err != nil {
		return
	}
	statuses := s.GetStatuses()
	for i := range nodes {
		node := &nodes[i]
		st, ok := statuses[node.Id]
		if !ok || st.State != "online" {
			continue
		}
		if err := s.collectNodeTraffic(node); err != nil {
			logger.Warning("nodes: collect traffic from ", node.Name, ": ", err)
		}
	}
}

func (s *NodeSyncService) collectNodeTraffic(node *model.Node) error {
	client := nodePushClient(node)
	defer closeIdle(client)
	current, _, err := s.actualClusterClients(node, client, false)
	if err != nil {
		return err
	}
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		return foldNodeTraffic(tx, node.Id, current)
	})
}

// foldNodeTraffic adds what each managed client moved on the node since the
// last collection to that client's up/down here, and stores the node's
// counters as the next baseline.
//
// The master's totals only ever grow between the master's own resets. A
// counter that went down on the node -- the node reset it, the client was
// deleted there and restored at zero, the node was rebuilt -- is taken as a
// node-side reset: its new value is the movement since. Replacing the totals
// with the node's counters instead would follow them down, and every one of
// those events would hand a spent quota back.
//
// A baseline that cannot be read is not guessed at: the current counters
// become the baseline and this round adds nothing. Counting them in full
// would add everything the node ever carried for each client, which may span
// many master resets.
func foldNodeTraffic(tx *gorm.DB, nodeID uint, current map[uint]nodeClientState) error {
	var node model.Node
	if err := tx.Select("id", "enable", "baselines").Where("id = ?", nodeID).Limit(1).Find(&node).Error; err != nil {
		return err
	}
	if node.Id == 0 || !node.Enable {
		// Deleted or switched off while the request was in flight.
		return nil
	}
	baseline, err := readTrafficSnapshot(node.Baselines)
	seedOnly := err != nil
	if seedOnly {
		logger.Warning("nodes: traffic baseline of node ", nodeID, " is unreadable (", err, "); restarting it from the current counters")
		baseline = map[uint]model.NodeTrafficCounter{}
	}
	// A client missing from this read keeps its baseline: were it dropped, the
	// client's next appearance would count its whole counter again. Only a
	// client deleted here leaves it (clearTrafficSnapshots).
	next := make(map[uint]model.NodeTrafficCounter, len(baseline)+len(current))
	for id, prev := range baseline {
		next[id] = prev
	}
	ids := make([]uint, 0, len(current))
	for id, cur := range current {
		if cur.Up == nil || cur.Down == nil || *cur.Up < 0 || *cur.Down < 0 {
			continue
		}
		next[id] = model.NodeTrafficCounter{Up: *cur.Up, Down: *cur.Down}
		ids = append(ids, id)
	}
	if !seedOnly && len(ids) > 0 {
		// Only clients this panel still has; a stale master id adds nothing.
		var owned []uint
		if err := tx.Model(model.Client{}).Where("id IN ?", ids).Pluck("id", &owned).Error; err != nil {
			return err
		}
		for _, id := range owned {
			prev, seen := baseline[id]
			up := counterDelta(prev.Up, next[id].Up, seen)
			down := counterDelta(prev.Down, next[id].Down, seen)
			if up == 0 && down == 0 {
				continue
			}
			if err := tx.Model(model.Client{}).Where("id = ?", id).UpdateColumns(map[string]interface{}{
				"up":   gorm.Expr("up + ?", up),
				"down": gorm.Expr("down + ?", down),
			}).Error; err != nil {
				return err
			}
		}
	}
	if !seedOnly && sameCounters(baseline, next) {
		return nil
	}
	return writeTrafficSnapshot(tx, nodeID, next)
}

// counterDelta is what a node counter moved since the baseline. A counter
// seen for the first time counts in full: a client starts at zero on the node
// when it is pushed there.
func counterDelta(prev, cur int64, seen bool) int64 {
	if !seen || cur < prev {
		return cur
	}
	return cur - prev
}

func sameCounters(a, b map[uint]model.NodeTrafficCounter) bool {
	if len(a) != len(b) {
		return false
	}
	for id, v := range a {
		if w, ok := b[id]; !ok || w != v {
			return false
		}
	}
	return true
}

func readTrafficSnapshot(raw json.RawMessage) (map[uint]model.NodeTrafficCounter, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return map[uint]model.NodeTrafficCounter{}, nil
	}
	var snapshot model.NodeTrafficSnapshots
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, err
	}
	if snapshot.ByID == nil {
		return nil, common.NewError("unmigrated node traffic cache")
	}
	return snapshot.ByID, nil
}

func writeTrafficSnapshot(tx *gorm.DB, id uint, snapshot map[uint]model.NodeTrafficCounter) error {
	raw, err := json.Marshal(model.NodeTrafficSnapshots{ByID: snapshot})
	if err != nil {
		return err
	}
	return tx.Model(model.Node{}).Where("id = ?", id).UpdateColumn("baselines", raw).Error
}

// clearTrafficSnapshots drops deleted clients from every node's baseline. A
// reset must not call it: the baseline is what keeps the node's counter from
// being counted again after the master's totals went back to zero.
func clearTrafficSnapshots(tx *gorm.DB, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	var nodes []model.Node
	if err := tx.Select("id", "baselines").Find(&nodes).Error; err != nil {
		return err
	}
	for _, n := range nodes {
		snapshot, err := readTrafficSnapshot(n.Baselines)
		if err != nil {
			continue
		}
		changed := false
		for _, id := range ids {
			if _, ok := snapshot[id]; ok {
				delete(snapshot, id)
				changed = true
			}
		}
		if changed {
			if err := writeTrafficSnapshot(tx, n.Id, snapshot); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---------- helpers ----------

func (s *NodeSyncService) getNodeById(id uint) (*model.Node, error) {
	var node model.Node
	if err := database.GetDB().Model(model.Node{}).Where("id = ?", id).First(&node).Error; err != nil {
		return nil, err
	}
	return &node, nil
}

// claimReconcile takes the per-node single-flight slot and snapshots the dirty
// generation the run reconciles against. force (interactive callers) skips the
// backoff but never the busy check.
func (s *NodeSyncService) claimReconcile(nodeId uint, force bool) (uint64, bool) {
	reconcileMu.Lock()
	defer reconcileMu.Unlock()
	if reconcileBusy[nodeId] {
		return 0, false
	}
	if !force {
		if last, ok := reconcileLast[nodeId]; ok && time.Since(last) < reconcileBackoff {
			return 0, false
		}
	}
	reconcileBusy[nodeId] = true
	return dirtyGen, true
}

// bumpDirtyGen must run BEFORE the corresponding dirty=true DB write: a
// reconcile that claimed earlier then sees a newer generation and refuses to
// clear a flag whose change it never read.
func bumpDirtyGen() {
	reconcileMu.Lock()
	dirtyGen++
	reconcileMu.Unlock()
}

func (s *NodeSyncService) dirtyUnchangedSince(gen uint64) bool {
	reconcileMu.Lock()
	defer reconcileMu.Unlock()
	return dirtyGen == gen
}

func (s *NodeSyncService) releaseReconcile(nodeId uint) {
	reconcileMu.Lock()
	defer reconcileMu.Unlock()
	reconcileBusy[nodeId] = false
	reconcileLast[nodeId] = time.Now()
}

// jsonEqual compares two JSON values structurally (ignoring key order / whitespace).
func jsonEqual(a interface{}, b json.RawMessage) bool {
	var ar json.RawMessage
	switch v := a.(type) {
	case json.RawMessage:
		ar = v
	case []byte:
		ar = v
	default:
		m, err := json.Marshal(a)
		if err != nil {
			return false
		}
		ar = m
	}
	var av, bv interface{}
	if err := json.Unmarshal(ar, &av); err != nil {
		return false
	}
	if err := json.Unmarshal(b, &bv); err != nil {
		return false
	}
	// encoding/json already sorts map keys, including nested maps.
	am, _ := json.Marshal(av)
	bm, _ := json.Marshal(bv)
	return bytes.Equal(am, bm)
}

func mustJSON(v interface{}) []byte {
	b, _ := json.Marshal(v)
	return b
}
