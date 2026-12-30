package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service/notify"
	"github.com/shenaba/2s-ui/util"
	"github.com/shenaba/2s-ui/util/common"

	"gorm.io/gorm"
)

// Per-inbound traffic caps (#289). The counters are the row's own up/down,
// which the stats flush advances; the cap is judged here, once a minute, by
// DepleteJob -- the same cadence and the same comparison as a client's quota.
//
// A spent inbound is switched off with the inbound's own switch (Enable), so
// it ends up exactly where switching it off by hand leaves it: out of the core,
// its connections closed, its links out of every subscription. The job also
// records the reason so an automatic reset can restore it (#327).
//
// Unlike the job, a save refuses to switch off
// an inbound that an enabled listener hands its connections to, or that an
// enabled client config rides, because that breaks the rider without saying
// so. The cap cannot be refused -- the traffic is spent -- so it switches the
// inbound off regardless, and the chain behind it stops serving with it, which
// is what a spent cap means; the notification says which inbound it was.

// depletedInboundsWhere selects the local, enabled inbounds over their cap.
const depletedInboundsWhere = "enable = ? AND node_id IS NULL AND volume > 0 AND up + down > volume"

// DepleteInbounds switches off every local inbound over its cap and takes it
// out of the running core. Returns the tags it switched off.
//
// The caller holds the core's read side (HoldCore), as DepleteJob does for the
// clients: a restart that read its config before this commit would otherwise
// bring the inbound straight back.
func (s *InboundService) DepleteInbounds() ([]string, error) {
	db := database.GetDB()
	dt := time.Now().Unix()

	var tags []string
	var spent []model.Inbound
	err := db.Transaction(func(tx *gorm.DB) error {
		var ids []uint
		if err := tx.Model(model.Inbound{}).Where(depletedInboundsWhere, true).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		// Written first, which takes the write lock: the link rebuild below
		// reads and rewrites whole client rows, and must not interleave with a
		// stats flush adding to their counters.
		if err := tx.Model(model.Inbound{}).Where("id IN ?", ids).
			Updates(map[string]interface{}{"enable": false, "disabled_by_limit": true}).Error; err != nil {
			return err
		}
		if err := tx.Model(model.Inbound{}).Preload("Tls").Where("id IN ?", ids).Find(&spent).Error; err != nil {
			return err
		}
		// Off, an inbound has no links (inboundLinks), so this only takes
		// them out; no hostname is needed to build none.
		if err := s.ClientService.UpdateLinksByInboundChange(tx, &spent, "", ""); err != nil {
			return err
		}
		changes := make([]model.Changes, 0, len(spent))
		for _, inb := range spent {
			tags = append(tags, inb.Tag)
			changes = append(changes, model.Changes{
				DateTime: dt,
				Actor:    "DepleteJob",
				Key:      "inbounds",
				Action:   "disable",
				Obj:      changeObjName(inb.Tag),
			})
		}
		return writeChanges(tx, changes...)
	})
	if err != nil {
		return nil, err
	}
	if len(tags) == 0 {
		return nil, nil
	}

	// After the commit, as a save switching it off does (see Save): the row
	// already says off, so a removal that fails only leaves it running until
	// the next restart builds the config without it.
	for _, inb := range spent {
		if isOurOpenVPN(inb.NodeId, inb.Type) {
			removeOpenVPN(inb.Tag)
		} else if corePtr != nil {
			removeFromCore(inb.Tag)()
		}
	}
	// After the core, too: the push is what shows the inbound as spent, and a
	// reset sent from that view before the removal above had run would be
	// undone by it.
	SetLastUpdate(dt)
	logger.Info("switched off inbounds out of traffic: ", tags)
	publishInboundDepleted(tags)
	return tags, nil
}

// A policy change starts a new cycle without clearing any traffic. Keep even
// an overdue boundary on an unrelated edit so the next tick can catch up.
func alignInboundReset(inb, old *model.Inbound, now int64) error {
	if !inb.ResetSet {
		inb.AutoReset, inb.ResetDays, inb.ResetDayOfMonth = old.AutoReset, old.ResetDays, old.ResetDayOfMonth
	}
	if !inb.AutoReset {
		inb.ResetDays, inb.ResetDayOfMonth, inb.NextReset = 0, 0, 0
		return nil
	}
	if err := validateResetSchedule(inb.ResetDays, inb.ResetDayOfMonth); err != nil {
		return err
	}
	if (inb.ResetDays > 0) == (inb.ResetDayOfMonth > 0) {
		return common.NewError("auto reset needs either reset days or a day of the month")
	}
	if old.AutoReset && old.ResetDays == inb.ResetDays && old.ResetDayOfMonth == inb.ResetDayOfMonth && old.NextReset > 0 {
		inb.NextReset = old.NextReset
	} else {
		inb.NextReset = nextResetAt(inb.ResetDays, inb.ResetDayOfMonth, now, panelLocation())
	}
	return nil
}

const dueInboundsWhere = "node_id IS NULL AND auto_reset = true AND next_reset > 0 AND next_reset <= ?" +
	" AND (reset_days > 0 OR reset_day_of_month > 0)"

// ResetDueInbounds runs under HoldCore before checking caps. Each listener
// gets its own transaction: a failed bind or a disabled detour must leave
// that reset due for retry without holding up the other listeners.
func (s *InboundService) ResetDueInbounds(now int64) error {
	db := database.GetDB()
	var ids []uint
	if err := db.Model(model.Inbound{}).Where(dueInboundsWhere, now).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
		return err
	}
	loc := panelLocation()
	statsFlushMu.Lock()
	defer statsFlushMu.Unlock()
	var failures []error
	changed := false
	for _, id := range ids {
		var inb model.Inbound
		var afterCommit func()
		err := db.Transaction(func(tx *gorm.DB) error {
			// Recheck after taking the write lock: an edit or another tick
			// may have changed the policy since the scan.
			if err := tx.Preload("Tls").Where("id = ?", id).Where(dueInboundsWhere, now).Take(&inb).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			// RestartInbounds is a no-op with the core down. Keep a spent
			// listener due until its port can actually be bound and checked.
			if inb.DisabledByLimit && inb.Type != "openvpn" && (corePtr == nil || !corePtr.IsRunning()) {
				return nil
			}
			afterCommit = stageInboundReset(inb.Tag)
			return s.scheduledReset(tx, inb, now, loc)
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("inbound %d (%s): %w", id, inb.Tag, err))
		} else if afterCommit != nil {
			afterCommit()
			changed = true
		}
	}
	if changed {
		SetLastUpdate(now)
	}
	return errors.Join(failures...)
}

func (s *InboundService) scheduledReset(tx *gorm.DB, inb model.Inbound, now int64, loc *time.Location) error {
	// Advance to the first future boundary. For a fixed interval, count
	// from the last boundary so late ticks and downtime don't move the hour.
	from := now
	if inb.ResetDayOfMonth == 0 {
		period := int64(inb.ResetDays) * 86400
		from -= (now - inb.NextReset) % period
	}
	next := nextResetAt(inb.ResetDays, inb.ResetDayOfMonth, from, loc)

	var host string
	if inb.DisabledByLimit && !hasAddrs(inb.Addrs) {
		var err error
		host, err = resetLinkHost(tx, &inb)
		if err != nil {
			return err
		}
	}
	if err := writeChanges(tx, model.Changes{
		DateTime: now, Actor: "ResetJob", Key: "inbounds", Action: "resetTraffic", Obj: changeObjName(inb.Tag),
	}); err != nil {
		return err
	}
	return s.resetInboundTraffic(tx, inb, host, next)
}

// Match the API's canonical host. Without a request, fall back to the
// host in use before depletion, then to the snapshot for older inbounds.
func resetLinkHost(tx *gorm.DB, inb *model.Inbound) (string, error) {
	var domain model.Setting
	if err := tx.Where("key = ?", "webDomain").Limit(1).Find(&domain).Error; err != nil {
		return "", err
	}
	if host := util.BareHost(domain.Value); util.LinkHostUsable(host) {
		return host, nil
	}
	if host := util.BareHost(inb.LinkHost); util.LinkHostUsable(host) {
		return host, nil
	}
	var out struct{ Server string }
	if len(inb.OutJson) > 0 {
		if err := json.Unmarshal(inb.OutJson, &out); err != nil {
			return "", err
		}
	}
	if host := util.BareHost(out.Server); util.LinkHostUsable(host) {
		return host, nil
	}
	return "", nil
}

func publishInboundDepleted(tags []string) {
	var settingService SettingService
	if !settingService.NotifyWants(notify.InboundDepleted) {
		return
	}
	notify.Publish(notify.Event{
		Kind:    notify.InboundDepleted,
		Subject: "batch",
		Data:    &notify.InboundData{Tags: tags},
	})
}

// resetTraffic zeroes one local inbound's counters, the "resetTraffic" action
// of an inbounds save. data is the tag, as for "del".
//
// An inbound the cap had switched off -- off and over its cap until now -- is
// switched back on, as a save switching it on would: its own detours checked,
// started in the core, its links back. One the operator switched off with
// traffic to spare stays off: nothing about a reset says they changed their
// mind.
func (s *InboundService) resetTraffic(tx *gorm.DB, data json.RawMessage, hostname string, afterCommit *func()) error {
	var tag string
	if err := json.Unmarshal(data, &tag); err != nil {
		return err
	}
	var inbound model.Inbound
	err := tx.Model(model.Inbound{}).Preload("Tls").Where("tag = ?", tag).Limit(1).Find(&inbound).Error
	if err != nil {
		return err
	}
	if inbound.Id == 0 {
		return common.NewErrorf("inbound %s not found", tag)
	}
	if inbound.NodeId != nil {
		return common.NewError("inbound belongs to a node: manage it on the node panel")
	}
	*afterCommit = stageInboundReset(inbound.Tag)
	return s.resetInboundTraffic(tx, inbound, hostname, 0)
}

// A manual reset leaves the schedule alone. A scheduled reset advances it
// in the same write as the counters and only undoes a quota job's stop.
func (s *InboundService) resetInboundTraffic(tx *gorm.DB, inbound model.Inbound, hostname string, next int64) error {
	reenable := !inbound.Enable && inbound.Depleted() && (next == 0 || inbound.DisabledByLimit)
	if reenable {
		// The checks a save switching it on makes: an inbound whose own
		// detour is off would come back unable to serve.
		inbound.Enable = true
		if err := checkListenDetour(tx, &inbound, inbound.Tag); err != nil {
			return err
		}
		if err := checkClientDetour(tx, &inbound, inbound.Tag); err != nil {
			return err
		}
	}
	update := map[string]interface{}{"up": 0, "down": 0, "disabled_by_limit": false}
	if next > 0 {
		update["next_reset"] = next
	}
	if reenable {
		update["enable"] = true
	}
	if err := tx.Model(model.Inbound{}).Where("id = ?", inbound.Id).Updates(update).Error; err != nil {
		return err
	}
	if !reenable {
		return nil
	}
	// Finish all DB work before starting a listener. If the bind fails,
	// its counters, schedule, links and enabled state roll back together.
	if err := s.ClientService.UpdateLinksByInboundChange(tx, &[]model.Inbound{inbound}, hostname, inbound.Tag); err != nil {
		return err
	}
	if isOurOpenVPN(inbound.NodeId, inbound.Type) {
		return applyOpenVPN(inbound.Tag, inbound.Options)
	}
	return s.RestartInbounds(tx, []uint{inbound.Id})
}
