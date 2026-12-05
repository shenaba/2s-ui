package database

import (
	"encoding/json"
	"strconv"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
	"gorm.io/gorm"
)

// Convert the old node-name external cache into ordinary generated links.
// This is an upgrade only; all future writes use ClientService.
func migrateReplicaLinks() error {
	const key = "migratedReplicaLinks"
	var flag model.Setting
	if err := db.Where("key = ?", key).First(&flag).Error; err == nil {
		return nil
	} else if err != gorm.ErrRecordNotFound {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := rebuildReplicaLinks(tx); err != nil {
			return err
		}
		return tx.Create(&model.Setting{Key: key, Value: "true"}).Error
	})
}

func rebuildReplicaLinks(tx *gorm.DB) error {
	var replicas []model.Inbound
	if err := tx.Where("node_id IS NOT NULL").Find(&replicas).Error; err != nil || len(replicas) == 0 {
		return err
	}
	var nodes []model.Node
	if err := tx.Select("id", "name").Find(&nodes).Error; err != nil {
		return err
	}
	names := map[uint]string{}
	for _, n := range nodes {
		names[n.Id] = n.Name
	}
	byID := map[uint]model.Inbound{}
	tags := map[string]bool{}
	for _, r := range replicas {
		byID[r.Id] = r
		tags[r.Tag] = true
	}
	var setting model.Setting
	if err := tx.Where("key = ?", "subRemarkPrefix").First(&setting).Error; err != nil && err != gorm.ErrRecordNotFound {
		return err
	}
	prefix, err := strconv.ParseBool(setting.Value)
	prefix = prefix || err != nil
	var clients []model.Client
	if err := tx.Select("id", "inbounds", "links", "config", "remark").Find(&clients).Error; err != nil {
		return err
	}
	for _, c := range clients {
		var ids []uint
		var links []map[string]string
		if json.Unmarshal(c.Inbounds, &ids) != nil || json.Unmarshal(c.Links, &links) != nil {
			continue
		}
		// Legacy external links have no provenance. Only remove a confirmed
		// duplicate with an identical replacement URI, never by remark alone.
		generated := []map[string]string{}
		duplicates := map[string]map[string]bool{}
		remark := ""
		if prefix {
			remark = c.Remark
		}
		for _, id := range ids {
			r, ok := byID[id]
			if !ok || !r.Enable {
				continue
			}
			for _, uri := range util.LinkGenerator(c.Config, &r, "", remark) {
				generated = append(generated, map[string]string{"type": "local", "remark": r.Tag, "uri": uri})
				if name, ok := names[*r.NodeId]; ok {
					label := "["+name+"] "+r.Tag
					if duplicates[label] == nil { duplicates[label] = map[string]bool{} }
					duplicates[label][uri] = true
				}
			}
		}
		kept := []map[string]string{}
		changed := len(generated) > 0
		for _, l := range links {
			if (l["type"] == "external" && duplicates[l["remark"]][l["uri"]]) || (l["type"] == "local" && tags[l["remark"]]) {
				changed = true
				continue
			}
			kept = append(kept, l)
		}
		kept = append(kept, generated...)
		if !changed {
			continue
		}
		raw, err := json.MarshalIndent(kept, "", "  ")
		if err != nil {
			return err
		}
		if err := tx.Model(&c).Update("links", raw).Error; err != nil {
			return err
		}
	}
	return nil
}
