package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	// The monthly reset day is counted in the panel's timezone setting, which
	// has to resolve on hosts without a zoneinfo database -- Windows above all.
	_ "time/tzdata"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/jsonsql"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service/notify"
	"github.com/shenaba/2s-ui/util"
	"github.com/shenaba/2s-ui/util/common"

	"gorm.io/gorm"
)

type ClientService struct{}

func (s *ClientService) Get(id string) (*[]model.Client, error) {
	if id == "" {
		return s.GetAll()
	}
	return s.getById(id)
}

// getById returns the whole row on purpose — do NOT narrow it to
// clientListColumns. The drawer edits from this shape, and the counters it
// omits have no omitempty, so a projection here would send zeros the client
// would then echo back as an intentional-looking value.
func (s *ClientService) getById(id string) (*[]model.Client, error) {
	db := database.GetDB()
	var client []model.Client
	err := db.Model(model.Client{}).Where("id in ?", strings.Split(id, ",")).Scan(&client).Error
	if err != nil {
		return nil, err
	}

	return &client, nil
}

func (s *ClientService) GetAll() (*[]model.Client, error) {
	db := database.GetDB()
	clients := []model.Client{}
	err := db.Model(model.Client{}).
		Select(clientListColumns).
		Scan(&clients).Error
	if err != nil {
		return nil, err
	}
	return &clients, nil
}

// clientListColumns deliberately omits config and links: both are large and
// config carries every protocol's credentials. This projection feeds the client
// list, the websocket full payload and every save response, so anything added
// here is paid on all three. Consumers needing the full row fetch it by id.
//
// The three reset columns are there for the list to show when the next reset
// lands. They are read-only on this shape: the bulk edit submits these rows,
// and findInboundsChanges restores every reset column from the stored row.
const clientListColumns = "`id`, `enable`, `name`, `desc`, `group`, `remark`, `inbounds`, `up`, `down`, `volume`, `expiry`, `created_at`, `online_at`, `limit_ip`, `auto_reset`, `delay_start`, `next_reset`, `traffic_reset_at`, `master_id`"

// GetAllWithConfig adds config for the cluster reconcile diff only: clientDiffers
// compares it, and an absent key reads as "always different", which would re-push
// every client every round. Reached solely by the node-facing apiv2 clients read.
func (s *ClientService) GetAllWithConfig() (*[]model.Client, error) {
	db := database.GetDB()
	clients := []model.Client{}
	err := db.Model(model.Client{}).
		Select(clientListColumns + ", `config`, `reset_days`, `reset_day_of_month`").
		Scan(&clients).Error
	if err != nil {
		return nil, err
	}
	return &clients, nil
}

// ClientWrite reports what a client save actually did: the rows it wrote (or
// deleted) and the inbounds whose live user table has to be refreshed. Both are
// []uint and mean different things, so they travel named rather than as two
// bare return values a call site could quietly swap.
type ClientWrite struct {
	Ids        []uint
	InboundIds []uint
}

func (s *ClientService) Save(tx *gorm.DB, act string, data json.RawMessage, hostname string) (*ClientWrite, error) {
	var err error
	var inboundIds []uint
	var savedIds []uint

	switch act {
	case "new", "edit":
		var client model.Client
		// An edit is decoded over the stored row, so it replaces only the fields
		// the request carries and every other one keeps its stored value. Whole
		// rows used to replace everything, and each writer that sends less --
		// a minimal integration, the master's cluster push (which names its
		// keys), the drawer (which sends only what the operator changed) -- had
		// a field it omitted zeroed, or needed a restore added for that field.
		// Fields the background jobs change while a form is open (traffic,
		// next reset, delay start after the first connection) are exactly the
		// ones a stale whole row writes back.
		//
		// stored is the row as it was, for the decisions that compare old and
		// new. Scalars only: decoding into a json.RawMessage reuses its backing
		// array, so sharing one with the decoded client would rewrite it too.
		var stored *model.Client
		if act == "edit" {
			var ref struct {
				Id uint `json:"id"`
			}
			if err = json.Unmarshal(data, &ref); err != nil {
				return nil, err
			}
			if err = tx.Model(model.Client{}).Where("id = ?", ref.Id).First(&client).Error; err != nil {
				return nil, err
			}
			stored = &model.Client{
				Name: client.Name, MasterId: client.MasterId, CreatedAt: client.CreatedAt, OnlineAt: client.OnlineAt,
				DelayStart: client.DelayStart, AutoReset: client.AutoReset, ResetDays: client.ResetDays,
				ResetDayOfMonth: client.ResetDayOfMonth, NextReset: client.NextReset,
				TrafficResetAt: client.TrafficResetAt,
				Up:             client.Up, Down: client.Down, TotalUp: client.TotalUp, TotalDown: client.TotalDown,
			}
		}
		if err = json.Unmarshal(data, &client); err != nil {
			return nil, err
		}
		// Before the rename check below, and not exempted for a cluster push:
		// a nameless client breaks the inbound's user table wherever it came
		// from, and the master never pushes one.
		if err = normalizeClientName(&client); err != nil {
			return nil, err
		}
		fields := payloadFields(data)
		if fields["enable"] {
			// An explicit decision from the operator (or the owning master) is
			// authoritative, including choosing off on an already-depleted row.
			client.DisabledByQuota = false
		}
		// An established upstream identity is immutable. The local primary key
		// always belongs to this panel, including when a master sends a new client.
		if stored != nil && stored.MasterId != 0 && client.MasterId != stored.MasterId {
			return nil, common.NewError("master client ID cannot be changed")
		}
		if client.MasterId != 0 {
			if client.Group != clusterGroup {
				return nil, common.NewError("master client ID requires a managed client")
			}
			if stored == nil || stored.MasterId == 0 {
				var count int64
				q := tx.Model(model.Client{}).Where("master_id = ?", client.MasterId)
				if stored != nil {
					q = q.Where("id <> ?", client.Id)
				}
				if err = q.Count(&count).Error; err != nil {
					return nil, err
				}
				if count != 0 {
					return nil, common.NewError("master client ID already exists")
				}
			}
			if act == "new" {
				client.Id = 0
			}
		}
		normalizeResetSchedule(&client, fields, stored)
		if stored != nil {
			if client.Group == clusterGroup && fields["trafficResetAt"] {
				// Ordinary client sync carries settings, never another server's bytes.
				// A newer reset event clears this client's local counters exactly once.
				if client.TrafficResetAt > stored.TrafficResetAt {
					client.TotalUp = stored.TotalUp + stored.Up
					client.TotalDown = stored.TotalDown + stored.Down
					client.Up, client.Down = 0, 0
				} else {
					client.TrafficResetAt = stored.TrafficResetAt
				}
			} else {
				client.TrafficResetAt = stored.TrafficResetAt
				// The existing drawer explicitly sends both zero counters on reset,
				// even when the displayed counters are already zero.
				if fields["up"] && fields["down"] && client.Up == 0 && client.Down == 0 {
					client.TrafficResetAt = max(time.Now().UnixMilli(), stored.TrafficResetAt+1)
				}
			}
		}
		if err = validateResetSchedule(client.ResetDays, client.ResetDayOfMonth); err != nil {
			return nil, err
		}
		if act == "new" {
			defaultClientJSONFields(&client)
		}
		if act == "edit" {
			// Only a name actually changing is validated, so a duplicate that
			// predates this check stays editable on its other fields — same
			// stance as the node-name bracket rule.
			if stored.Name != client.Name || (stored.MasterId == 0 && client.MasterId != 0) {
				if err = s.ensureNameAvailable(tx, client.Name, client.Id); err != nil {
					return nil, err
				}
			}
		} else {
			// Names remain unique locally because the core reports traffic by name.
			if err = s.ensureNameAvailable(tx, client.Name, 0); err != nil {
				return nil, err
			}
		}
		if err = setConfigIdentity(&client); err != nil {
			return nil, err
		}
		err = s.updateLinksWithFixedInbounds(tx, []*model.Client{&client}, hostname)
		if err != nil {
			return nil, err
		}
		if act == "edit" {
			// Find changed inbounds
			inboundIds, err = s.findInboundsChanges(tx, &client, false)
			if err != nil {
				return nil, err
			}
			// The server's own, whatever the request says. The counters and
			// tgId need nothing here: omitted they keep the stored value, and
			// sent they are the change -- the drawer's per-client reset works
			// by sending zeroed counters.
			client.CreatedAt, client.OnlineAt = stored.CreatedAt, stored.OnlineAt
		} else {
			client.CreatedAt = time.Now().Unix()
			err = json.Unmarshal(client.Inbounds, &inboundIds)
			if err != nil {
				return nil, err
			}
		}
		// An explicitly synchronized future boundary belongs to the master.
		// Do not recompute it using the node's timezone or time of receipt.
		if !(client.Group == clusterGroup && fields["nextReset"] && client.AutoReset && !client.DelayStart && client.NextReset > 0) {
			alignNextReset(&client, stored, time.Now().Unix(), panelLocation())
		}
		err = tx.Save(&client).Error
		if err != nil {
			return nil, err
		}
		// After the write: on a create the id is assigned by the insert.
		savedIds = []uint{client.Id}
	case "addbulk":
		var clients []*model.Client
		err = json.Unmarshal(data, &clients)
		if err != nil {
			return nil, err
		}
		now := time.Now().Unix()
		// Name check for the whole batch in one query rather than per client —
		// this path imports hundreds at a time. `seen` covers duplicates within
		// the batch, which the table cannot show: none of them are committed yet.
		names := make([]string, 0, len(clients))
		seen := make(map[string]bool, len(clients))
		for _, client := range clients {
			if client.MasterId != 0 {
				return nil, common.NewError("master client ID is assigned by sync, not bulk import")
			}
			if err = normalizeClientName(client); err != nil {
				return nil, err
			}
			// A create has no stored row, so there is nothing for omitted
			// fields to fall back on and no key set to pass.
			normalizeResetSchedule(client, nil, nil)
			if err = validateResetSchedule(client.ResetDays, client.ResetDayOfMonth); err != nil {
				return nil, err
			}
			defaultClientJSONFields(client)
			if seen[client.Name] {
				return nil, common.NewErrorf("duplicate client name in this batch: %q", client.Name)
			}
			seen[client.Name] = true
			names = append(names, client.Name)
		}
		var taken []string
		if err = tx.Model(model.Client{}).Where("name in ?", names).
			Pluck("name", &taken).Error; err != nil {
			return nil, err
		}
		if len(taken) > 0 {
			return nil, common.NewErrorf("client name %q already exists", taken[0])
		}
		loc := panelLocation()
		for _, client := range clients {
			if err = setConfigIdentity(client); err != nil {
				return nil, err
			}
			client.CreatedAt = now
			alignNextReset(client, nil, now, loc)
			var ids []uint
			if err = json.Unmarshal(client.Inbounds, &ids); err != nil {
				return nil, err
			}
			inboundIds = common.UnionUintArray(inboundIds, ids)
		}
		err = s.updateLinksWithFixedInbounds(tx, clients, hostname)
		if err != nil {
			return nil, err
		}
		err = model.SaveAll(tx, clients)
		if err != nil {
			return nil, err
		}
		savedIds = clientIds(clients)
	case "groupinbounds":
		write, err := s.saveGroupInbounds(tx, data, hostname)
		if err != nil {
			return nil, err
		}
		// Like single edits, group changes must reach markClientInbounds
		// even when the last assignment has just been removed.
		savedIds, inboundIds = write.Ids, write.InboundIds
	case "editbulk":
		// New drawers include their starting expiry. Old clients send the
		// list projection alone, where a zero may predate first use.
		var edits []struct {
			model.Client
			ExpiryBase *int64 `json:"expiryBase"`
		}
		if err = json.Unmarshal(data, &edits); err != nil {
			return nil, err
		}
		clients := make([]*model.Client, len(edits))
		for i := range edits {
			clients[i] = &edits[i].Client
		}
		// Renames are validated as a batch — one query for the stored names,
		// then a conflict check only for the ones actually changing. The SPA
		// never renames through this path (it submits the list projection
		// unchanged), so the common case costs a single extra query.
		ids := make([]uint, 0, len(clients))
		for _, client := range clients {
			if client.Id != 0 {
				ids = append(ids, client.Id)
			}
		}
		oldNameById := make(map[uint]string, len(ids))
		if len(ids) > 0 {
			var stored []struct {
				Id   uint
				Name string
			}
			if err = tx.Model(model.Client{}).Select("id", "name").
				Where("id in ?", ids).Scan(&stored).Error; err != nil {
				return nil, err
			}
			for _, row := range stored {
				oldNameById[row.Id] = row.Name
			}
		}
		renamedTo := make(map[string]bool)
		for _, client := range clients {
			// Trim first: an untrimmed copy of the stored name would otherwise
			// read as a rename and be checked against the table for nothing.
			if err = normalizeClientName(client); err != nil {
				return nil, err
			}
			if oldNameById[client.Id] == client.Name {
				continue
			}
			// Two rows renamed to the same new name would both pass the DB
			// check — neither is committed yet.
			if renamedTo[client.Name] {
				return nil, common.NewErrorf("duplicate client name in this batch: %q", client.Name)
			}
			renamedTo[client.Name] = true
			if err = s.ensureNameAvailable(tx, client.Name, client.Id); err != nil {
				return nil, err
			}
		}
		for i, client := range clients {
			changedInboundIds, err := s.findInboundsChanges(tx, client, true, edits[i].ExpiryBase)
			if err != nil {
				return nil, err
			}
			if err = setConfigIdentity(client); err != nil {
				return nil, err
			}
			if err = s.preserveServerManagedFields(tx, client); err != nil {
				return nil, err
			}
			if len(changedInboundIds) > 0 {
				inboundIds = common.UnionUintArray(inboundIds, changedInboundIds)
			}
		}
		if len(inboundIds) > 0 {
			err = s.updateLinksWithFixedInbounds(tx, clients, hostname)
			if err != nil {
				return nil, err
			}
		}
		err = model.SaveAll(tx, clients)
		if err != nil {
			return nil, err
		}
		savedIds = clientIds(clients)
	case "resetpolicy":
		// The reset schedule for a selection of clients, in one statement.
		//
		// Deliberately not folded into editbulk: that path submits the client
		// list projection, which cannot carry the schedule itself, so
		// findInboundsChanges restores all of them from the stored row -- the
		// fields this action exists to change are exactly the ones editbulk
		// cannot. It also writes one row at a time and regenerates links, which
		// a schedule change has no reason to touch.
		var policy struct {
			Ids             []uint `json:"ids"`
			AutoReset       bool   `json:"autoReset"`
			ResetDays       int    `json:"resetDays"`
			ResetDayOfMonth int    `json:"resetDayOfMonth"`
		}
		if err = json.Unmarshal(data, &policy); err != nil {
			return nil, err
		}
		if len(policy.Ids) == 0 {
			err = common.NewError("no clients selected")
			return nil, err
		}
		if err = validateResetSchedule(policy.ResetDays, policy.ResetDayOfMonth); err != nil {
			return nil, err
		}
		// Refused rather than stored, unlike a single client save.
		//
		// ResetClients deliberately leaves a periodless row alone so a
		// misconfiguration stays visible instead of being quietly repaired, and
		// the per-client save keeps writing whatever it is handed for the same
		// reason. This action has no such history to honour: its only purpose is
		// to set a schedule, and storing one that ResetClients will skip means
		// answering a bulk request with a success toast and changing nothing.
		if policy.AutoReset && policy.ResetDays == 0 && policy.ResetDayOfMonth == 0 {
			err = common.NewError("auto reset needs a period: set reset days or a day of the month")
			return nil, err
		}
		// Same invariants as a single save: without auto reset there is no
		// period, and no delayed start (cleared below with the other columns).
		if !policy.AutoReset {
			policy.ResetDays, policy.ResetDayOfMonth = 0, 0
		}
		// One boundary for the whole selection: same schedule, same instant.
		now := time.Now().Unix()
		next := int64(0)
		if policy.AutoReset && (policy.ResetDays > 0 || policy.ResetDayOfMonth > 0) {
			next = nextResetAt(policy.ResetDays, policy.ResetDayOfMonth, now, panelLocation())
		}
		// A delayed start has no boundary until its first bytes arrive, and
		// ResetClients only scans rows with delay_start = false -- so writing
		// one there would put a date in the drawer that nothing ever acts on.
		nextReset := gorm.Expr("CASE WHEN delay_start THEN 0 ELSE ? END", next)
		if policy.AutoReset {
			// A row already on exactly this schedule keeps its boundary. The
			// selection is often "everyone" -- to switch auto reset on for the
			// clients without it -- and re-anchoring the rest to now would move
			// a client due in two days a whole period out, disabling it for that
			// long once its quota runs out. The comparison reads the row as it
			// was before this UPDATE, which is what SQL evaluates SET against.
			// Monthly boundaries would come out the same anyway; N-day ones are
			// the ones this protects.
			nextReset = gorm.Expr(`CASE
				WHEN delay_start THEN 0
				WHEN auto_reset AND reset_days = ? AND reset_day_of_month = ? AND next_reset > ? THEN next_reset
				ELSE ? END`, policy.ResetDays, policy.ResetDayOfMonth, now, next)
		}
		cols := map[string]interface{}{
			"auto_reset":         policy.AutoReset,
			"reset_days":         policy.ResetDays,
			"reset_day_of_month": policy.ResetDayOfMonth,
			"next_reset":         nextReset,
		}
		if !policy.AutoReset {
			cols["delay_start"] = false
		}
		res := tx.Model(model.Client{}).Where("id IN ?", policy.Ids).UpdateColumns(cols)
		if res.Error != nil {
			err = res.Error
			return nil, err
		}
		// Zero rows means every id was wrong -- answering "saved" to that is how
		// an integrator keeps a broken call. Not compared against len(Ids): a
		// repeated id would match once and make an exact check fail on a request
		// that did exactly what was asked.
		if res.RowsAffected == 0 {
			err = common.NewError("no matching clients")
			return nil, err
		}
		// No InboundIds: a schedule change moves no user in or out of an
		// inbound's table, so there is nothing for the core to reload.
		savedIds = policy.Ids
	case "delbulk":
		var ids []uint
		err = json.Unmarshal(data, &ids)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			var client model.Client
			err = tx.Where("id = ?", id).First(&client).Error
			if err != nil {
				return nil, err
			}
			var clientInbounds []uint
			err = json.Unmarshal(client.Inbounds, &clientInbounds)
			if err != nil {
				return nil, err
			}
			inboundIds = common.UnionUintArray(inboundIds, clientInbounds)
		}
		if err = clearTrafficSnapshots(tx, ids); err != nil {
			return nil, err
		}
		err = tx.Where("id in ?", ids).Delete(model.Client{}).Error
		if err != nil {
			return nil, err
		}
		savedIds = ids
	case "del":
		var id uint
		err = json.Unmarshal(data, &id)
		if err != nil {
			return nil, err
		}
		var client model.Client
		err = tx.Where("id = ?", id).First(&client).Error
		if err != nil {
			return nil, err
		}
		err = json.Unmarshal(client.Inbounds, &inboundIds)
		if err != nil {
			return nil, err
		}
		if err = clearTrafficSnapshots(tx, []uint{client.Id}); err != nil {
			return nil, err
		}
		err = tx.Where("id = ?", id).Delete(model.Client{}).Error
		if err != nil {
			return nil, err
		}
		savedIds = []uint{id}
	default:
		return nil, common.NewErrorf("unknown action: %s", act)
	}

	if err := markClientInbounds(tx, inboundIds); err != nil {
		return nil, err
	}
	return &ClientWrite{Ids: savedIds, InboundIds: inboundIds}, nil
}

// Once a local listener had a client assignment, preserve that fact after
// detach and delete. Those actions provide the old IDs even when the last row
// was deleted. The core must not turn that listener into a public proxy.
func markClientInbounds(tx *gorm.DB, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	return tx.Model(model.Inbound{}).
		Where("id IN ? AND node_id IS NULL AND require_clients = false", ids).
		UpdateColumn("require_clients", true).Error
}

func clientIds(clients []*model.Client) []uint {
	ids := make([]uint, 0, len(clients))
	for _, client := range clients {
		ids = append(ids, client.Id)
	}
	return ids
}

// normalizeClientName trims the name in place and rejects an empty one.
//
// The name stopped being merely a label when core/protocol switched its user
// tables from list positions to names (upstream #1231): it is now the key the
// running inbound identifies a session by. An empty one makes every nameless
// client on an inbound the same user -- trojan's UpdateUsers rejects the
// repeated identity outright and fails the whole update, vmess silently keeps
// only the last, vless mis-attributes flow. Untrimmed is the same problem one
// step removed: "alice" and "alice " are two keys here but one name to the
// operator reading the traffic table.
//
// Trimming also has to happen before ensureNameAvailable, or a padded copy of
// an existing name walks straight past the duplicate check.
func normalizeClientName(client *model.Client) error {
	client.Name = strings.TrimSpace(client.Name)
	if client.Name == "" {
		return common.NewError("client name must not be empty")
	}
	return nil
}

// defaultClientJSONFields fills the json.RawMessage columns a create may omit.
//
// Both are unmarshalled unconditionally on the create path -- Links by
// updateLinksWithFixedInbounds, Inbounds right after it -- and json.Unmarshal on
// a nil RawMessage fails with "unexpected end of JSON input", an error naming
// neither the field nor the request. The panel never hits it because its own
// forms always send both; an API caller creating a client has nothing to put in
// links and no reason to guess it is mandatory.
//
// Create only: an edit is decoded over the stored row, so absent fields there
// keep their stored value. An explicit empty array is a different thing and
// still means what it says -- it is two bytes, so it never reaches this.
func defaultClientJSONFields(client *model.Client) {
	if len(client.Links) == 0 {
		client.Links = json.RawMessage("[]")
	}
	if len(client.Inbounds) == 0 {
		client.Inbounds = json.RawMessage("[]")
	}
}

// ensureNameAvailable keeps local core names unique; cluster identity is MasterId.
// excludeId skips the row being edited; pass 0 for a create.
func (s *ClientService) ensureNameAvailable(tx *gorm.DB, name string, excludeId uint) error {
	q := tx.Model(model.Client{}).Where("name = ?", name)
	if excludeId != 0 {
		q = q.Where("id <> ?", excludeId)
	}
	var count int64
	if err := q.Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return common.NewErrorf("client name %q already exists", name)
	}
	return nil
}

// preserveServerManagedFields restores the columns the server owns from the
// stored row, for the bulk edit. That path submits the client list projection:
// its counters are a copy from whenever the list was loaded, and it has no
// totals or Telegram binding at all, so none of these may come from the
// request -- the zeroes would wipe the traffic history and unbind whoever was
// watching their own usage through the bot.
func (s *ClientService) preserveServerManagedFields(tx *gorm.DB, client *model.Client) error {
	var existing model.Client
	err := tx.Model(model.Client{}).Select("created_at", "online_at", "up", "down", "total_up", "total_down", "tg_id", "traffic_reset_at", "master_id", "group", "enable", "disabled_by_quota").
		Where("id = ?", client.Id).First(&existing).Error
	if err != nil {
		// ErrRecordNotFound included, deliberately: failing open here would write
		// the projection's counters over the stored ones, and an edit whose row
		// vanished has nothing to preserve onto anyway. findInboundsChanges loads
		// the row first, so in practice this only fires on a concurrent delete.
		return err
	}
	client.CreatedAt, client.OnlineAt = existing.CreatedAt, existing.OnlineAt
	client.Up, client.Down = existing.Up, existing.Down
	client.TotalUp, client.TotalDown = existing.TotalUp, existing.TotalDown
	client.TgId = existing.TgId
	client.TrafficResetAt = existing.TrafficResetAt
	client.MasterId = existing.MasterId
	// Bulk edit carries whole list rows, not explicit per-field intent.
	client.DisabledByQuota = existing.DisabledByQuota && existing.Enable == client.Enable
	if existing.MasterId != 0 {
		client.Group = existing.Group
	}
	return nil
}

// payloadFields reports which keys the request object actually carried.
func payloadFields(data json.RawMessage) map[string]bool {
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) != nil {
		return nil
	}
	fields := make(map[string]bool, len(raw))
	for k := range raw {
		fields[k] = true
	}
	return fields
}

func (s *ClientService) updateLinksWithFixedInbounds(tx *gorm.DB, clients []*model.Client, hostname string) error {
	remarkPrefix := (&SettingService{}).SubRemarkPrefix(tx)
	realityMLKEM := (&SettingService{}).SubRealityMLKEM(tx)
	clientInboundIds := make([][]uint, len(clients))
	var allIds []uint
	for i, client := range clients {
		var ids []uint
		if err := json.Unmarshal(client.Inbounds, &ids); err != nil {
			return err
		}
		clientInboundIds[i] = ids
		allIds = common.UnionUintArray(allIds, ids)
	}

	// Generate links for every assigned inbound, regardless of its owner.
	var inbounds []model.Inbound
	if len(allIds) > 0 {
		err := tx.Model(model.Inbound{}).Preload("Tls").Where("id in ? and type in ?", allIds, util.InboundTypeWithLink).Find(&inbounds).Error
		if err != nil {
			return err
		}
	}
	inboundById := make(map[uint]*model.Inbound, len(inbounds))
	for i := range inbounds {
		inboundById[inbounds[i].Id] = &inbounds[i]
	}

	for index, client := range clients {
		var clientLinks []map[string]string
		if err := json.Unmarshal(client.Links, &clientLinks); err != nil {
			return err
		}

		newClientLinks := []map[string]string{}
		for _, id := range clientInboundIds[index] {
			inbound, ok := inboundById[id]
			if !ok {
				continue
			}
			newLinks := inboundLinks(client.Config, inbound, clientLinks, "", hostname, linkRemark(remarkPrefix, client.Remark), realityMLKEM)
			for _, newLink := range newLinks {
				newClientLinks = append(newClientLinks, map[string]string{
					"remark": inbound.Tag,
					"type":   "local",
					"uri":    newLink,
				})
			}
		}

		for _, clientLink := range clientLinks {
			if clientLink["type"] != "local" {
				newClientLinks = append(newClientLinks, clientLink)
			}
		}

		links, err := json.MarshalIndent(newClientLinks, "", "  ")
		if err != nil {
			return err
		}
		clients[index].Links = links
	}
	return nil
}

// UpdateClientsOnInboundAdd binds the clients named in the comma-separated
// `initUsers` request field to a freshly created inbound.
func (s *ClientService) UpdateClientsOnInboundAdd(tx *gorm.DB, initIds string, inboundId uint, hostname string) error {
	clientIds, err := parseClientIds(initIds)
	if err != nil {
		return err
	}
	_, err = s.AddInboundsToClients(tx, clientIds, []uint{inboundId}, hostname)
	return err
}

// bindableClientsWhere narrows a client query (one placeholder: clusterGroup)
// to the clients this panel may bind to inbounds by its own choice. A @cluster
// client was pushed here by a master this panel is a node of, and that
// master's reconcile compares and rewrites its inbounds: an id bound here would
// be stripped again, its access flipping on and off with every round. Both
// binding paths -- a new local inbound (initUsers, including the core user
// list it builds) and node adoption -- go through it.
const bindableClientsWhere = "COALESCE(`group`, '') <> ?"

// AddInboundsToClients appends inboundIds to each client's inbound list and
// gives it the links they produce. It is the one write path for "these new
// inbounds belong to these clients", whether the inbounds were created here or
// adopted from a node (issue #287).
//
// Links are generated from the same inbound snapshots as subscriptions.
func (s *ClientService) AddInboundsToClients(tx *gorm.DB, clientIds []uint, inboundIds []uint, hostname string) ([]uint, error) {
	if len(clientIds) == 0 || len(inboundIds) == 0 {
		return nil, nil
	}
	remarkPrefix := (&SettingService{}).SubRemarkPrefix(tx)
	realityMLKEM := (&SettingService{}).SubRealityMLKEM(tx)
	// Only what the links are built from and the two columns written back:
	// node adoption can name every client, and a whole-row Save per client
	// would also rewrite columns (traffic, enable) nothing here changed.
	var clients []model.Client
	err := tx.Model(model.Client{}).Select("id", "config", "inbounds", "links", "remark").
		Where("id in ? AND "+bindableClientsWhere, clientIds, clusterGroup).Find(&clients).Error
	if err != nil {
		return nil, err
	}
	var inbounds []model.Inbound
	err = tx.Model(model.Inbound{}).Preload("Tls").Where("id in ?", inboundIds).Find(&inbounds).Error
	if err != nil {
		return nil, err
	}
	var bound []uint
	// Local inbounds whose links this call regenerates, by tag: a stale link
	// under one of these remarks is replaced rather than kept beside the new.
	localTags := map[string]bool{}
	for i := range inbounds {
		localTags[inbounds[i].Tag] = true
	}
	for _, client := range clients {
		// Add inbounds
		var clientInbounds []uint
		json.Unmarshal(client.Inbounds, &clientInbounds)
		held := make(map[uint]bool, len(clientInbounds))
		for _, id := range clientInbounds {
			held[id] = true
		}
		added := false
		for i := range inbounds {
			if !held[inbounds[i].Id] {
				clientInbounds = append(clientInbounds, inbounds[i].Id)
				held[inbounds[i].Id] = true
				added = true
			}
		}
		if !added {
			continue
		}
		client.Inbounds, err = json.MarshalIndent(clientInbounds, "", "  ")
		if err != nil {
			return nil, err
		}
		// Add links
		var clientLinks []map[string]string
		newClientLinks := []map[string]string{}
		json.Unmarshal(client.Links, &clientLinks)
		for i := range inbounds {
			inbound := &inbounds[i]
			newLinks := inboundLinks(client.Config, inbound, clientLinks, "", hostname, linkRemark(remarkPrefix, client.Remark), realityMLKEM)
			for _, newLink := range newLinks {
				newClientLinks = append(newClientLinks, map[string]string{
					"remark": inbound.Tag,
					"type":   "local",
					"uri":    newLink,
				})
			}
		}
		for _, clientLink := range clientLinks {
			if clientLink["type"] != "local" || !localTags[clientLink["remark"]] {
				newClientLinks = append(newClientLinks, clientLink)
			}
		}

		client.Links, err = json.MarshalIndent(newClientLinks, "", "  ")
		if err != nil {
			return nil, err
		}
		err = tx.Model(&client).Select("inbounds", "links").Updates(&client).Error
		if err != nil {
			return nil, err
		}
		bound = append(bound, client.Id)
	}
	if len(bound) != 0 {
		if err := markClientInbounds(tx, inboundIds); err != nil {
			return nil, err
		}
	}
	return bound, nil
}

func (s *ClientService) UpdateClientsOnInboundDelete(tx *gorm.DB, id uint, tag string) error {
	var clientIds []uint
	err := tx.Raw("SELECT clients.id FROM clients, "+jsonsql.Each("clients.inbounds")+" AS je WHERE je.value = ?", id).Scan(&clientIds).Error
	if err != nil {
		return err
	}
	if len(clientIds) == 0 {
		return nil
	}
	var clients []model.Client
	err = tx.Model(model.Client{}).Where("id IN ?", clientIds).Find(&clients).Error
	if err != nil {
		return err
	}
	for _, client := range clients {
		// Delete inbounds
		// Both start non-nil: a nil slice marshals to `null`, and a client whose
		// only inbound is deleted would be stored with `"inbounds": null`, which
		// the edit drawer cannot render (issue #264).
		var clientInbounds []uint
		newClientInbounds := []uint{}
		json.Unmarshal(client.Inbounds, &clientInbounds)
		for _, clientInbound := range clientInbounds {
			if clientInbound != id {
				newClientInbounds = append(newClientInbounds, clientInbound)
			}
		}
		client.Inbounds, err = json.MarshalIndent(newClientInbounds, "", "  ")
		if err != nil {
			return err
		}
		// Remove only the generated links for this inbound.
		var clientLinks []map[string]string
		newClientLinks := []map[string]string{}
		json.Unmarshal(client.Links, &clientLinks)
		for _, clientLink := range clientLinks {
			remark := clientLink["remark"]
			if clientLink["type"] == "local" && remark == tag {
				continue
			}
			newClientLinks = append(newClientLinks, clientLink)
		}
		client.Links, err = json.MarshalIndent(newClientLinks, "", "  ")
		if err != nil {
			return err
		}
		err = tx.Model(&client).Select("inbounds", "links").Updates(&client).Error
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *ClientService) UpdateLinksByInboundChange(tx *gorm.DB, inbounds *[]model.Inbound, hostname string, oldTag string) error {
	remarkPrefix := (&SettingService{}).SubRemarkPrefix(tx)
	realityMLKEM := (&SettingService{}).SubRealityMLKEM(tx)
	var err error
	for _, inbound := range *inbounds {
		var clientIds []uint
		err = tx.Raw("SELECT clients.id FROM clients, "+jsonsql.Each("clients.inbounds")+" AS je WHERE je.value = ?", inbound.Id).Scan(&clientIds).Error
		if err != nil {
			return err
		}
		if len(clientIds) == 0 {
			continue
		}
		var clients []model.Client
		err = tx.Model(model.Client{}).Where("id IN ?", clientIds).Find(&clients).Error
		if err != nil {
			return err
		}
		// Capture a real link before depletion removes it. The host that
		// created the inbound can differ from the one that added its users.
		rememberHost := inbound.DisabledByLimit && !inbound.Enable && !hasAddrs(inbound.Addrs)
		var linkHost string
		for _, client := range clients {
			var clientLinks []map[string]string
			newClientLinks := []map[string]string{}
			json.Unmarshal(client.Links, &clientLinks)
			newLinks := inboundLinks(client.Config, &inbound, clientLinks, oldTag, hostname, linkRemark(remarkPrefix, client.Remark), realityMLKEM)
			for _, newLink := range newLinks {
				newClientLinks = append(newClientLinks, map[string]string{
					"remark": inbound.Tag,
					"type":   "local",
					"uri":    newLink,
				})
			}
			for _, clientLink := range clientLinks {
				if clientLink["type"] != "local" || (clientLink["remark"] != inbound.Tag && clientLink["remark"] != oldTag) {
					newClientLinks = append(newClientLinks, clientLink)
				} else if rememberHost && linkHost == "" && clientLink["remark"] == inbound.Tag {
					linkHost = util.LinkHost(clientLink["uri"])
				}
			}

			client.Links, err = json.MarshalIndent(newClientLinks, "", "  ")
			if err != nil {
				return err
			}
			err = tx.Model(&client).Update("links", client.Links).Error
			if err != nil {
				return err
			}
		}
		if util.LinkHostUsable(linkHost) && linkHost != inbound.LinkHost {
			if err := tx.Model(&inbound).UpdateColumn("link_host", linkHost).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// DepleteClients disables clients over quota or past expiry and returns both
// the affected local inbound ids (to hot-restart) and the names whose enable
// state changed, so the caller can fan those out to nodes. That second list
// covers BOTH directions: the depletion disable below and the periodic reset's
// re-enable inside ResetClients — a round that only re-enables still has to
// reach the nodes, or they keep rejecting a paid-up user. With cluster totals
// folded into up/down, the quota check is already a whole-cluster judgement.
func (s *ClientService) DepleteClients() ([]uint, []string, error) {
	var err error
	var clients []model.Client
	var changes []model.Changes
	var enableChanged []string
	var inboundIds []uint

	dt := time.Now().Unix()
	db := database.GetDB()

	// Read before the transaction opens: a monthly reset boundary is a local
	// midnight, so ResetClients needs the panel's timezone.
	loc := panelLocation()

	// This job runs every minute whether or not there is anything to deplete or
	// reset, so notifying unconditionally is not free: the hub answers with a
	// full config push and the SPA swaps its whole config object for the new
	// one, throwing away whatever the operator had typed into the rules/DNS/
	// settings pages but not saved yet. Both write paths below report exactly
	// when they wrote something -- follow that condition instead of announcing
	// an idle round.
	// Collected inside the transaction, published after it commits: an alert
	// about a client that a rollback left enabled would simply be false.
	var depleted []model.Client
	var expiring []expiringClient

	// Set by whichever branch below actually wrote. Both used to call
	// MarkLastUpdate from inside the transaction, which is the one thing this
	// must not do: the mark is what invalidates the config cache, and a reader
	// racing the commit sees the pre-commit snapshot rather than blocking (WAL),
	// so it would cache the pre-change rows under the post-change key and serve
	// them for the whole TTL -- outliving the push that follows, which lands
	// on that same entry and is dropped by the SPA as not newer.
	var marked bool
	tx := db.Begin()
	if tx.Error != nil {
		return nil, nil, tx.Error
	}
	defer tx.Rollback()

	// Reset clients
	inboundIds, enableChanged, marked, err = s.ResetClients(tx, dt, loc)
	if err != nil {
		return nil, nil, err
	}

	// Deplete clients
	err = tx.Model(model.Client{}).Where("enable = true AND ((volume >0 AND up+down > volume) OR (expiry > 0 AND expiry < ?))", dt).Scan(&clients).Error
	if err != nil {
		return nil, nil, err
	}

	for _, client := range clients {
		logger.Debug("Client ", client.Name, " is going to be disabled")
		enableChanged = append(enableChanged, client.Name)
		depleted = append(depleted, client)
		var userInbounds []uint
		json.Unmarshal(client.Inbounds, &userInbounds)
		// Find changed inbounds
		inboundIds = common.UnionUintArray(inboundIds, userInbounds)
		changes = append(changes, model.Changes{
			DateTime: dt,
			Actor:    "DepleteJob",
			Key:      "clients",
			Action:   "disable",
			Obj:      changeObjName(client.Name),
		})
	}

	// Warning about a client that has already run out is an obituary -- by then
	// it is disconnected and the operator hears about it from the customer.
	// This is the half that is actually actionable, and it reads the same rows
	// one step earlier.
	expiring, err = s.findExpiringClients(tx, dt)
	if err != nil {
		return nil, nil, err
	}

	// Save changes
	if len(changes) > 0 {
		err = tx.Model(model.Client{}).Where("enable = true AND ((volume >0 AND up+down > volume) OR (expiry > 0 AND expiry < ?))", dt).
			UpdateColumns(map[string]any{
				"enable":            false,
				"disabled_by_quota": gorm.Expr("CASE WHEN expiry > 0 AND expiry < ? THEN false ELSE true END", dt),
			}).Error
		if err != nil {
			return nil, nil, err
		}
		err = writeChanges(tx, changes...)
		if err != nil {
			return nil, nil, err
		}
		marked = true
	}

	if err := tx.Commit().Error; err != nil {
		return nil, nil, fmt.Errorf("commit client quota changes: %w", err)
	}
	if marked {
		SetLastUpdate(dt)
	}
	if err := db.Exec("PRAGMA wal_checkpoint(FULL)").Error; err != nil {
		logger.Error("Error checkpointing WAL: ", err.Error())
	}
	publishClientEvents(depleted, expiring)
	return inboundIds, enableChanged, nil
}

// expiringClient is one client close to a limit, carrying whichever margin
// tripped. Only the relevant one is set.
type expiringClient struct {
	Name      string
	Desc      string
	DaysLeft  int
	BytesLeft int64
	// Telegram chat to warn directly, or 0 for a client with no binding.
	TgId int64
}

// findExpiringClients selects the clients approaching either limit, using the
// thresholds from the notification settings. Both at zero disables the warning
// entirely and skips the query.
func (s *ClientService) findExpiringClients(tx *gorm.DB, dt int64) ([]expiringClient, error) {
	var settingService SettingService
	th := settingService.GetNotifyThresholds()

	// Computed once and used twice -- in the query that selects the rows and in
	// the loop below that decides which margin to report -- so the two cannot
	// drift into disagreeing about which threshold actually tripped.
	expireBefore := dt + int64(th.ExpireDays)*86400

	var conds []string
	// Anything already over a limit belongs to the depletion pass above;
	// without these two guards a client that expired days ago but still has
	// traffic left would be reported as "expiring soon" every day forever.
	args := []any{dt}
	if th.ExpireDays > 0 {
		conds = append(conds, "(expiry > 0 AND expiry < ?)")
		args = append(args, expireBefore)
	}
	if th.VolumeBytes > 0 {
		conds = append(conds, "(volume > 0 AND up+down > volume - ?)")
		args = append(args, th.VolumeBytes)
	}
	if len(conds) == 0 {
		return nil, nil
	}

	where := "enable = true AND (expiry = 0 OR expiry > ?) AND (volume = 0 OR up+down < volume) AND (" +
		strings.Join(conds, " OR ") + ")"

	var rows []model.Client
	if err := tx.Model(model.Client{}).Where(where, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}

	out := make([]expiringClient, 0, len(rows))
	for _, c := range rows {
		e := expiringClient{Name: c.Name, Desc: c.Desc, TgId: c.TgId}
		left := c.Volume - c.Up - c.Down
		// Only the margin that actually selected the row is filled in, because
		// the renderer prefers DaysLeft when both are set. A client picked up
		// by the volume threshold can still have months left on its expiry, and
		// filling that in regardless reported "expires in 30 days" to a client
		// whose real problem was 4 GiB of traffic left -- naming the wrong
		// reason, on the customer's own Telegram rather than only the
		// operator's.
		if th.ExpireDays > 0 && c.Expiry > dt && c.Expiry < expireBefore {
			// Rounded up, so a client with six hours left reads "1 day" rather
			// than "0 days", which would look like a bug.
			e.DaysLeft = int((c.Expiry - dt + 86399) / 86400)
		}
		// left > 0 and left < VolumeBytes are the Go spellings of the two SQL
		// conditions above: "not over the limit yet" and "inside the warning
		// margin".
		if th.VolumeBytes > 0 && c.Volume > 0 && left > 0 && left < th.VolumeBytes {
			e.BytesLeft = left
		}
		out = append(out, e)
	}
	return out, nil
}

// publishClientEvents reports one depletion pass.
//
// Every event carries the Telegram bindings of the clients it is about, so the
// notifier can warn each of them as well as the operator. Whole rows come in
// rather than names because that binding is the one field a name cannot carry.
func publishClientEvents(depleted []model.Client, expiring []expiringClient) {
	if len(depleted) == 0 && len(expiring) == 0 {
		return
	}
	// Asked once for the pass rather than left to Publish, which reads the
	// settings per event. The expiry half is one event per client sitting near
	// a limit, every minute -- on a panel with these alerts off that was a
	// settings scan per client to decide nothing.
	var settingService SettingService
	if !settingService.NotifyWants(notify.ClientDepleted, notify.ClientExpiring) {
		return
	}

	for _, e := range clientEvents(depleted, expiring) {
		notify.Publish(e)
	}
}

// clientEvents builds the events for one depletion pass.
//
// The operator's half names each client by its label, description included
// (#261); Subject and Targets keep the bare name. Subject is the suppressor's
// key and the webhook's field, and Targets is what the client itself is told --
// the description is the operator's own note and must not reach the customer.
func clientEvents(depleted []model.Client, expiring []expiringClient) []notify.Event {
	var events []notify.Event
	if len(depleted) > 0 {
		// One event for the whole pass: disabling fifty clients at once is one
		// thing that happened, not fifty. A disabled client is not selected by
		// the next pass, so there is nothing to repeat.
		//
		// The clients themselves are still told individually -- "you have run
		// out" is not a batch statement -- which is what Targets carries.
		names := make([]string, 0, len(depleted))
		var targets []notify.ClientTarget
		for _, c := range depleted {
			names = append(names, notify.ClientLabel(c.Name, c.Desc))
			if c.TgId != 0 {
				targets = append(targets, notify.ClientTarget{Name: c.Name, TgId: c.TgId})
			}
		}
		events = append(events, notify.Event{
			Kind:    notify.ClientDepleted,
			Subject: "batch",
			Data:    &notify.ClientData{Names: names, Targets: targets},
		})
	}
	// Warnings stay per client, because the useful part of the message is how
	// much a *particular* client has left, which a combined list cannot say.
	// The suppressor keys its 24h cooldown on the name, so a client sitting
	// near its limit is reported once a day rather than once a minute -- and
	// the client's own copy inherits that same cooldown, since both are the
	// same event.
	for _, c := range expiring {
		data := &notify.ClientData{
			Label:    notify.ClientLabel(c.Name, c.Desc),
			DaysLeft: c.DaysLeft, BytesLeft: c.BytesLeft,
		}
		if c.TgId != 0 {
			data.Targets = []notify.ClientTarget{{
				Name: c.Name, TgId: c.TgId, DaysLeft: c.DaysLeft, BytesLeft: c.BytesLeft,
			}}
		}
		events = append(events, notify.Event{
			Kind:    notify.ClientExpiring,
			Subject: c.Name,
			Data:    data,
		})
	}
	return events
}

// ClientLabels turns client names into the notify.ClientLabel the operator's
// messages show, keeping the order. A name with no row is kept bare.
func ClientLabels(names []string) []string {
	descs, err := clientDescs(names)
	if err != nil {
		logger.Warning("read client descriptions: ", err)
	}
	labels := make([]string, 0, len(names))
	for _, name := range names {
		labels = append(labels, notify.ClientLabel(name, descs[name]))
	}
	return labels
}

// clientDescs maps each of names that has a client row to its description, so
// a caller can also tell which names are no longer clients.
func clientDescs(names []string) (map[string]string, error) {
	descs := make(map[string]string, len(names))
	if len(names) == 0 {
		return descs, nil
	}
	var rows []struct{ Name, Desc string }
	if err := database.GetDB().Model(model.Client{}).Where("name IN ?", names).
		Select("name", "desc").Scan(&rows).Error; err != nil {
		return descs, err
	}
	for _, r := range rows {
		descs[r.Name] = r.Desc
	}
	return descs, nil
}

// changeObjName encodes a client name for the changes log.
//
// Built by concatenation, a name holding a quote or a backslash produced
// invalid JSON in the Obj column -- and cmd/migration/1_1.go already exists to
// repair the previous generation of exactly this bug.
func changeObjName(name string) json.RawMessage {
	encoded, err := json.Marshal(name)
	if err != nil {
		// json.Marshal of a string cannot fail, but never write broken JSON.
		return json.RawMessage(`""`)
	}
	return json.RawMessage(encoded)
}

// daysInMonth returns the length of the given month. Day zero of the next month
// is the last day of this one, and Date normalises a 13th month into January of
// the next year, so December needs no special case.
func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// nextMonthlyReset returns the first local midnight on day-of-month `dom` that
// falls strictly after `from`, clamped to the last day of months too short to
// hold it.
//
// The clamp is applied fresh each time, against `dom` rather than against the
// previous result: clamping 31 to February's 28th and then anchoring on that
// would make every later boundary the 28th. Recomputed this way, a client on the
// 31st resets on Feb 28 and then again on Mar 31.
func nextMonthlyReset(from time.Time, dom int) time.Time {
	year, month := from.Year(), from.Month()
	// Twelve would do; the extra turn is for a `dom` beyond every month's
	// length, which cannot happen through the API but would loop forever.
	for i := 0; i < 13; i++ {
		day := dom
		if last := daysInMonth(year, month); day > last {
			day = last
		}
		t := time.Date(year, month, day, 0, 0, 0, 0, from.Location())
		if t.After(from) {
			return t
		}
		month++
		if month > time.December {
			month = time.January
			year++
		}
	}
	return from
}

// Clients and inbounds use the same two reset cycles.
func nextResetAt(days, dayOfMonth int, dt int64, loc *time.Location) int64 {
	if dayOfMonth > 0 {
		return nextMonthlyReset(time.Unix(dt, 0).In(loc), dayOfMonth).Unix()
	}
	return dt + int64(days)*86400
}

// normalizeResetSchedule brings an incoming client into the shape ResetClients
// expects. Called on every write path that takes a whole client from outside --
// new, edit, addbulk -- before validation, so validation judges what will
// actually be stored. stored is the schedule the row had before an edit, nil on
// a create.
//
// Auto reset owns the whole schedule, and a client without it has none: no
// period and no delayed start. Delay start only holds the reset clock until the
// first connection. It used to carry a plan length as well -- "expire N days
// after first use", kept in reset_days on a delay-start client without auto
// reset -- and that feature is gone, so on such a client both are cleared and
// the row says what it does. A request in main's plan-length shape is stored as
// a client with no time limit. main cleared the period whenever auto reset was
// switched off in the drawer; this is the same rule, applied to every caller.
//
// An edit that changes the N-day period without sending nextReset moves the
// stored boundary by the difference, which is how the panel has always let an
// operator lengthen or shorten the current period without restarting it. It is
// done here, from the stored boundary, and not by the caller: the drawer used to
// shift the copy it read when it opened, so once the job had moved the boundary
// on while the drawer stayed open, it sent the old boundary plus the difference
// and the client reset again that much later -- a day, for 30 -> 31. N-day mode
// on both sides only: a day of the month has no period to shift, and a switch of
// mode or of auto reset gets a fresh boundary from alignNextReset.
func normalizeResetSchedule(c *model.Client, has map[string]bool, stored *model.Client) {
	if stored != nil && !has["nextReset"] &&
		c.AutoReset && stored.AutoReset &&
		c.ResetDayOfMonth == 0 && stored.ResetDayOfMonth == 0 &&
		c.ResetDays > 0 && stored.ResetDays > 0 && stored.NextReset > 0 {
		c.NextReset = stored.NextReset + int64(c.ResetDays-stored.ResetDays)*86400
	}
	if !c.AutoReset {
		c.DelayStart = false
		c.ResetDays, c.ResetDayOfMonth = 0, 0
	}
}

// maxScheduleDays bounds the reset period. It is not a policy -- a cap below what
// rows already hold would turn every later edit of such a client into an error
// -- it protects the arithmetic on either side. In Go, dt + days*86400 is int64
// and wraps negative somewhere above 1e14 days, landing NextReset in the past --
// and ResetClients scans for `next_reset < now`, so such a client would be reset
// every minute and never reach its quota. In the panel, NextReset becomes a
// JavaScript Date, which ends 1e8 days after the epoch; ten million days from
// any plausible now stays well inside both.
const maxScheduleDays = 10_000_000

// validateResetSchedule rejects a schedule the panel cannot represent: a day of
// the month outside 0-31, or a period outside 0..maxScheduleDays days.
//
// A day out of range is not dangerous in itself -- nextMonthlyReset clamps per
// month, so 200 silently means "month end" and nothing loops -- but the drawer's
// input carries max=31 and would show the stored number unchanged, so the panel
// and the row disagree about what was configured. The bulk action checks with
// this too, so the two write paths agree about a legal day.
//
// Deliberately narrower than the bulk action's checks: a period of zero with
// auto reset on stays writable here, because ResetClients leaves such a row
// alone on purpose and older rows already carry that combination.
func validateResetSchedule(days, dayOfMonth int) error {
	if dayOfMonth < 0 || dayOfMonth > 31 {
		return common.NewErrorf("reset day of month out of range: %d", dayOfMonth)
	}
	if days < 0 || days > maxScheduleDays {
		return common.NewErrorf("reset days out of range: %d", days)
	}
	return nil
}

// panelLoc caches what panelLocation resolved, keyed by the setting it came
// from. DepleteJob asks every minute, a lookup reads the zoneinfo database each
// time, and a name that does not resolve would otherwise be reported once a
// minute rather than once.
var panelLoc struct {
	sync.Mutex
	name string
	loc  *time.Location
}

// panelLocation is the timezone the monthly reset day is counted in: the panel's
// timezone setting, which the hint under the day-of-month field points to.
//
// It does not go through GetTimeLocation, which on Windows ignores the setting
// for the machine's zone -- the hint would send an operator to a setting that
// changes nothing. The zoneinfo database that made that necessary is embedded
// (time/tzdata), so the setting resolves on every platform. A name that does not
// resolve falls back to the panel's default zone, as GetTimeLocation does, and a
// setting that cannot be read to the machine's zone; neither is a reason to fail
// the write it is part of.
//
// The nil check is not defensive padding: the setting is read through the global
// handle, which unit tests driving this service with their own gorm.DB never
// set, and gorm dereferences a nil *DB rather than returning an error -- so
// without it a save in such a test panics instead of failing.
func panelLocation() *time.Location {
	if database.GetDB() == nil {
		return time.Local
	}
	var settingService SettingService
	name, err := settingService.getString("timeLocation")
	if err != nil {
		logger.Warning("cannot read the timezone setting, monthly resets use the machine's zone: ", err)
		return time.Local
	}
	panelLoc.Lock()
	defer panelLoc.Unlock()
	if panelLoc.loc != nil && panelLoc.name == name {
		return panelLoc.loc
	}
	loc := resolvePanelLocation(name)
	panelLoc.name, panelLoc.loc = name, loc
	return loc
}

func resolvePanelLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		fallback := defaultValueMap["timeLocation"]
		logger.Warningf("timezone %q does not exist, monthly resets use %s", name, fallback)
		if loc, err = time.LoadLocation(fallback); err != nil {
			loc = time.Local
		}
	}
	return loc
}

// Re-anchor only boundaries generated by the previous monthly schedule.
// A manually chosen NextReset is an explicit override for this period, and an
// already-due boundary must still fire rather than being postponed by a zone
// change. The settings write and these updates share one transaction.
func rebaseMonthlyResets(tx *gorm.DB, oldZone, newZone string, now int64) error {
	oldLoc, newLoc := resolvePanelLocation(oldZone), resolvePanelLocation(newZone)
	if err := rebaseResetRows(tx.Model(model.Client{}).Where("delay_start = ?", false), oldLoc, newLoc, now); err != nil {
		return err
	}
	return rebaseResetRows(tx.Model(model.Inbound{}).Where("node_id IS NULL"), oldLoc, newLoc, now)
}

func rebaseResetRows(rows *gorm.DB, oldLoc, newLoc *time.Location, now int64) error {
	// Use the same base filters for the scan and each individual update.
	rows = rows.Session(&gorm.Session{})
	var schedules []struct {
		Id              uint
		ResetDayOfMonth int
		NextReset       int64
	}
	if err := rows.
		Select("id", "reset_day_of_month", "next_reset").
		Where("auto_reset = ? AND reset_day_of_month > 0 AND next_reset > ?", true, now).
		Scan(&schedules).Error; err != nil {
		return err
	}
	for _, schedule := range schedules {
		oldBoundary := nextMonthlyReset(time.Unix(now, 0).In(oldLoc), schedule.ResetDayOfMonth).Unix()
		if schedule.NextReset != oldBoundary {
			continue
		}
		// Map the old boundary's calendar month to the new zone. Asking for
		// the next boundary from now could skip this month when its new-zone
		// midnight has passed, or reset twice after the old-zone boundary ran.
		oldDate := time.Unix(oldBoundary, 0).In(oldLoc)
		day := min(schedule.ResetDayOfMonth, daysInMonth(oldDate.Year(), oldDate.Month()))
		newBoundary := time.Date(oldDate.Year(), oldDate.Month(), day, 0, 0, 0, 0, newLoc).Unix()
		if newBoundary <= now {
			newBoundary = now - 1 // let the next reset tick finish this period
		}
		if newBoundary != oldBoundary {
			if err := rows.Where("id = ?", schedule.Id).
				UpdateColumn("next_reset", newBoundary).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// alignNextReset decides NextReset for a client about to be stored: keep the one
// submitted, or compute one from the schedule. stored is the schedule the row
// had before an edit, nil on a create.
//
// It computes when there is no usable boundary: a new client, a NextReset of 0,
// a day of the month that changed (the old boundary belongs to the old day), or
// auto reset just switched on without a future date to start from. Anything
// else is kept as it arrives -- a date the operator typed, the stored boundary
// shifted for a changed ResetDays (normalizeResetSchedule does that, which is
// why this must not recompute on a changed period), or a date in the past,
// which is how "reset now" is asked for.
//
// Zero has to mean "compute", not "keep": with auto reset on, the periodic
// branch in ResetClients matches `next_reset < now` on its next tick, so a
// stored 0 clears the client's usage within a minute. The drawer's date field
// has a clear button that writes exactly that.
//
// Zeroing rather than leaving the old boundary when auto reset is off is not
// cosmetic either: a stale PAST boundary would clear a client's counters on
// the first tick after auto reset is switched back on, months later.
func alignNextReset(client, stored *model.Client, dt int64, loc *time.Location) {
	if !client.AutoReset || client.DelayStart {
		// A delayed start has no boundary yet by design: ResetClients sets the
		// first one when the client's first bytes arrive.
		client.NextReset = 0
		return
	}
	if client.ResetDays <= 0 && client.ResetDayOfMonth <= 0 {
		// Misconfigured either way, and ResetClients skips such a row on
		// purpose. Leave whatever came in rather than inventing a boundary.
		return
	}
	recompute := client.NextReset <= 0
	if stored == nil {
		recompute = recompute || client.NextReset <= dt
	} else {
		recompute = recompute || stored.ResetDayOfMonth != client.ResetDayOfMonth ||
			(!stored.AutoReset && client.NextReset <= dt)
	}
	if recompute {
		client.NextReset = nextResetAt(client.ResetDays, client.ResetDayOfMonth, dt, loc)
	}
}

// ResetClients applies the per-client periodic reset. It returns the affected
// local inbound ids (to hot-restart) and the names whose reset state changed,
// which the caller fans out through the existing node reconciliation.
//
// loc is the panel's configured timezone, which only the monthly mode reads: a
// day-of-month boundary is a local midnight, while a plain N-day period is
// arithmetic on an absolute timestamp and has no calendar to align to.
func (s *ClientService) ResetClients(tx *gorm.DB, dt int64, loc *time.Location) ([]uint, []string, bool, error) {
	var err error
	var resetClients, allClients []*model.Client
	var changes []model.Changes
	var inboundIds []uint
	var reenabled []string
	// First use. Delay start holds the reset clock until the client's first
	// bytes; here the first boundary is set and delay_start is cleared. Expiry
	// is not touched: it applies as set, delayed start or not.
	//
	// No precondition beyond traffic, on purpose. On main this was two blocks
	// keyed on auto_reset, each with its own preconditions, and a delay-start
	// client that matched neither -- auto reset switched off, which zeroed
	// reset_days -- stayed delayed forever. Every write path now clears delay
	// start together with auto reset, but whatever wrote a row, one that stays
	// delayed forever must not be possible here.
	err = tx.Model(model.Client{}).
		Where("enable = true AND delay_start = true AND (Up + Down) > 0").Find(&resetClients).Error
	if err != nil {
		return nil, nil, false, err
	}
	for _, client := range resetClients {
		if client.AutoReset && (client.ResetDays > 0 || client.ResetDayOfMonth > 0) {
			client.NextReset = nextResetAt(client.ResetDays, client.ResetDayOfMonth, dt, loc)
		}
		client.DelayStart = false
		if client.Group != clusterGroup {
			reenabled = append(reenabled, client.Name)
		}
		changes = append(changes, model.Changes{
			DateTime: dt,
			Actor:    "ResetJob",
			Key:      "clients",
			Action:   "reset",
			Obj:      changeObjName(client.Name),
		})
	}
	allClients = append(allClients, resetClients...)

	// The periodic block needs a period above zero, or NextReset collapses to
	// dt and matches again on the very next tick, clearing the counters every
	// minute so the volume quota is never reached. A row like that is
	// misconfigured; leaving it untouched keeps it visible rather than quietly
	// breaking it. The panel forms cannot produce one, but apiv2 and older rows
	// can.
	// Set periodic reset
	err = tx.Model(model.Client{}).
		Where("delay_start = false AND auto_reset = true AND (reset_days > 0 OR reset_day_of_month > 0) AND next_reset < ?", dt).Find(&resetClients).Error
	if err != nil {
		return nil, nil, false, err
	}
	for _, client := range resetClients {
		// Record the actual scheduled boundary, not the cron tick time. A node
		// which already ran this reset will not clear its new bytes a second time.
		client.TrafficResetAt = max(client.TrafficResetAt, client.NextReset*1000)
		client.NextReset = nextResetAt(client.ResetDays, client.ResetDayOfMonth, dt, loc)
		client.TotalUp += client.Up
		client.TotalDown += client.Down
		client.Up = 0
		client.Down = 0
		canResume := !client.Enable && client.DisabledByQuota && (client.Expiry == 0 || client.Expiry >= dt)
		if client.Group != clusterGroup || canResume {
			// Masters still forward the reset event even when a client stays off.
			reenabled = append(reenabled, client.Name)
		}
		if canResume {
			client.Enable = true
			client.DisabledByQuota = false
			var clientInboundIds []uint
			json.Unmarshal(client.Inbounds, &clientInboundIds)
			inboundIds = common.UnionUintArray(inboundIds, clientInboundIds)
		}
	}
	allClients = append(allClients, resetClients...)

	// Save clients
	if len(allClients) > 0 {
		err = model.SaveAll(tx, allClients)
		if err != nil {
			return nil, nil, false, err
		}
	}

	// Save changes
	if len(changes) > 0 {
		err = writeChanges(tx, changes...)
		if err != nil {
			return nil, nil, false, err
		}
	}
	// Reported on any write, not only on the ones that log a Changes row: the
	// periodic-reset branch rewrites counters and can flip Enable back on
	// without recording a change, and DepleteClients gates both its mark and
	// its hub notify on this. Without it a re-enabled client stays greyed out
	// in every open panel while sing-box is already letting it back in.
	//
	// Reported rather than marked here: a mark invalidates the config cache,
	// and the caller's transaction is still open, so marking now would let a
	// reader racing that commit cache the pre-change rows under the
	// post-change key.
	wrote := len(allClients) > 0 || len(changes) > 0
	return inboundIds, reenabled, wrote, nil
}

// ResetAllClientsTraffic zeroes up/down for every client (accumulating into the
// total counters), and re-enables only unexpired clients stopped by quota.
// Used by the global periodic traffic reset and api/resetTraffic. Returns the
// inbounds of the clients it re-enabled -- the only user lists that changed -- for the
// caller to update in the running core.
//
// within, when not nil, runs inside the same transaction after the reset, and
// its error rolls the reset back. The scheduled reset records its next boundary
// there: written apart, a failed write left the boundary in the past, and the
// job, polled every minute, reset everyone again on each tick until one
// succeeded.
func (s *ClientService) ResetAllClientsTraffic(within func(tx *gorm.DB) error) ([]uint, error) {
	db := database.GetDB()
	dt := time.Now().Unix()
	var inboundIds []uint
	marked := false

	err := db.Transaction(func(tx *gorm.DB) error {
		// Read in the same transaction as the update, so a client the deplete
		// job disables in between is either in both or in neither.
		var disabled []model.Client
		const resumable = "enable = false AND disabled_by_quota = true AND (expiry = 0 OR expiry >= ?)"
		if err := tx.Model(model.Client{}).Select("inbounds").Where(resumable, dt).Find(&disabled).Error; err != nil {
			return err
		}
		for _, client := range disabled {
			var userInbounds []uint
			json.Unmarshal(client.Inbounds, &userInbounds)
			inboundIds = common.UnionUintArray(inboundIds, userInbounds)
		}

		result := tx.Model(model.Client{}).
			Where("(up + down) > 0 OR ("+resumable+")", dt).
			UpdateColumns(map[string]interface{}{
				"total_up":          gorm.Expr("total_up + up"),
				"total_down":        gorm.Expr("total_down + down"),
				"up":                0,
				"down":              0,
				"enable":            gorm.Expr("CASE WHEN "+resumable+" THEN true ELSE enable END", dt),
				"disabled_by_quota": gorm.Expr("CASE WHEN "+resumable+" THEN false ELSE disabled_by_quota END", dt),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected > 0 {
			if err := writeChanges(tx, model.Changes{
				DateTime: dt,
				Actor:    "ResetTrafficJob",
				Key:      "clients",
				Action:   "reset",
				Obj:      json.RawMessage("\"all\""),
			}); err != nil {
				return err
			}
			marked = true
		}
		// Record the reset for every master-owned client, including zero counters:
		// an unreachable node may still have bytes which have not been collected.
		// Managed clients belong to their own master's reset policy.
		stamp := time.Now().UnixMilli()
		if err := tx.Model(model.Client{}).Where("COALESCE(`group`, '') <> ?", clusterGroup).
			UpdateColumn("traffic_reset_at", gorm.Expr("CASE WHEN traffic_reset_at >= ? THEN traffic_reset_at + 1 ELSE ? END", stamp, stamp)).Error; err != nil {
			return err
		}
		// Even when nothing needed resetting: the boundary still has to move.
		if within != nil {
			return within(tx)
		}
		return nil
	})
	if err != nil {
		// marked may be set by a transaction that then rolled back.
		return nil, err
	}
	// After the commit, never inside it: the mark invalidates the config cache,
	// and a reader racing the commit would cache the pre-reset rows under the
	// post-reset key (see DepleteClients).
	if marked {
		SetLastUpdate(dt)
	}
	return inboundIds, nil
}

func setConfigIdentity(client *model.Client) error {
	if client.Name == "" || len(client.Config) < 2 {
		return nil
	}
	var configs map[string]map[string]interface{}
	if err := json.Unmarshal(client.Config, &configs); err != nil {
		return err
	}
	for _, cfg := range configs {
		if _, ok := cfg["name"]; ok {
			cfg["name"] = client.Name
		} else if _, ok := cfg["username"]; ok {
			cfg["username"] = client.Name
		}
	}
	newConfig, err := json.Marshal(configs)
	if err != nil {
		return err
	}
	client.Config = newConfig
	return nil
}

func (s *ClientService) findInboundsChanges(tx *gorm.DB, client *model.Client, fillOmitted bool, base ...*int64) ([]uint, error) {
	var err error
	var oldClient model.Client
	var oldInboundIds, newInboundIds []uint
	err = tx.Model(model.Client{}).Where("id = ?", client.Id).First(&oldClient).Error
	if err != nil {
		return nil, err
	}
	if fillOmitted {
		// The bulk path submits the client list projection, which does not carry
		// most of these columns; the payload's zero values would silently wipe
		// them — switching off periodic auto-reset and zeroing next_reset, so
		// ResetClientsTraffic's "next_reset < now" scan never matches again. The
		// reset columns it does carry are only shown: a row the list read before
		// a reset or a first connection would write the old boundary back.
		client.Links = oldClient.Links
		client.Config = oldClient.Config
		client.AutoReset = oldClient.AutoReset
		client.ResetDays = oldClient.ResetDays
		client.ResetDayOfMonth = oldClient.ResetDayOfMonth
		client.NextReset = oldClient.NextReset
		client.DelayStart = oldClient.DelayStart
		if len(base) > 0 && base[0] != nil {
			if client.Expiry == *base[0] {
				client.Expiry = oldClient.Expiry
			} else if oldClient.Expiry != *base[0] {
				return nil, common.NewError("client expiry changed, reload before renewing")
			}
		} else if client.Expiry == 0 {
			client.Expiry = oldClient.Expiry
		}
	}
	err = json.Unmarshal(oldClient.Inbounds, &oldInboundIds)
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(client.Inbounds, &newInboundIds)
	if err != nil {
		return nil, err
	}

	// Check client.Config changes
	if !bytes.Equal(oldClient.Config, client.Config) ||
		oldClient.Name != client.Name ||
		oldClient.Enable != client.Enable {
		return common.UnionUintArray(oldInboundIds, newInboundIds), nil
	}

	// Check client.Inbounds changes
	diffInbounds := common.DiffUintArray(oldInboundIds, newInboundIds)

	return diffInbounds, nil
}

// RebuildLocalLinks regenerates all panel-generated links, for a setting that
// changes how all of them are built.
//
// A local inbound with no Multi Domain addresses takes its links' server from
// the hostname of the request, so flipping a setting from 127.0.0.1 or
// through an SSH tunnel used to rewrite every such link to localhost. A
// setting changes how links are built, not where they point: such an inbound
// keeps the server its stored links already name (storedLinkHosts), and
// hostname is used only for one that has none yet. A replica's links take
// their server from its snapshot (util.LinkGenerator), never from hostname.
func (s *ClientService) RebuildLocalLinks(tx *gorm.DB, hostname string) error {
	var inbounds []model.Inbound
	err := tx.Model(model.Inbound{}).Preload("Tls").
		Where("type in ?", util.InboundTypeWithLink).Find(&inbounds).Error
	if err != nil {
		return err
	}
	stored, err := storedLinkHosts(tx)
	if err != nil {
		return err
	}
	byHost := map[string][]model.Inbound{}
	var hosts []string
	for _, inbound := range inbounds {
		host := hostname
		if !hasAddrs(inbound.Addrs) {
			if h := stored[inbound.Tag]; h != "" {
				host = h
			}
		}
		if _, seen := byHost[host]; !seen {
			hosts = append(hosts, host)
		}
		byHost[host] = append(byHost[host], inbound)
	}
	for _, host := range hosts {
		group := byHost[host]
		if err := s.UpdateLinksByInboundChange(tx, &group, host, ""); err != nil {
			return err
		}
	}
	return nil
}

// storedLinkHosts is, per inbound tag, the server its stored local links name:
// the first one found. Every client's link of an inbound without addresses was
// built with the same hostname, so any one of them says where they point.
func storedLinkHosts(tx *gorm.DB) (map[string]string, error) {
	var rows []model.Client
	if err := tx.Model(model.Client{}).Select("id", "links").Find(&rows).Error; err != nil {
		return nil, err
	}
	hosts := map[string]string{}
	for _, row := range rows {
		var links []map[string]string
		if json.Unmarshal(row.Links, &links) != nil {
			continue
		}
		for _, link := range links {
			if link["type"] != "local" || link["remark"] == "" || hosts[link["remark"]] != "" {
				continue
			}
			if host := util.LinkHost(link["uri"]); util.LinkHostUsable(host) {
				hosts[link["remark"]] = host
			}
		}
	}
	return hosts, nil
}

// hasAddrs reports whether an inbound's addrs column lists any address, the
// case in which LinkGenerator ignores the request hostname.
func hasAddrs(raw json.RawMessage) bool {
	var addrs []json.RawMessage
	return json.Unmarshal(raw, &addrs) == nil && len(addrs) > 0
}

// inboundLinks is a client's share links for one local inbound: none for a
// disabled one. Every stored local link is built through here, and each
// rebuild drops the local links it no longer returns, so switching an inbound
// off takes its links out of the subscription, the dashboard and the bot
// alike, and switching it back on brings them back. The gate is here rather
// than in util.LinkGenerator, where every Inbound literal -- enable being
// false at its zero value -- would have read as switched off.
//
// realityMLKEM is the subRealityMLKEM setting. util.WithRealityMLKEM leaves a
// node replica's links alone: its Reality server is the node's, of a version
// not known here, not the embedded sing-box.
func inboundLinks(config json.RawMessage, inbound *model.Inbound, stored []map[string]string, oldTag, hostname, remark string, realityMLKEM bool) []string {
	if !inbound.Enable {
		return nil
	}
	host := linkHostFor(inbound, hostname)
	if host == "" && !hasAddrs(inbound.Addrs) {
		// Legacy snapshots can lack a usable server even though the client's
		// link has one. Recover only its host, so changes to credentials,
		// port, TLS and remarks still reach the regenerated link.
		for _, link := range stored {
			if link["type"] != "local" || (link["remark"] != inbound.Tag && (oldTag == "" || link["remark"] != oldTag)) {
				continue
			}
			if h := util.LinkHost(link["uri"]); util.LinkHostUsable(h) {
				host = h
				break
			}
		}
		if host == "" {
			return nil
		}
	}
	links := util.LinkGenerator(config, inbound, host, remark)
	if realityMLKEM {
		links = util.WithRealityMLKEM(links, inbound)
	}
	return links
}

// linkRemark is the remark stored links are prefixed with: the client's own,
// or none when the subRemarkPrefix setting turns the prefix off.
func linkRemark(prefix bool, remark string) string {
	if !prefix {
		return ""
	}
	return remark
}
