package database

import (
	"encoding/json"
	"strconv"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
	"gorm.io/gorm"
)

// migrateRealityMLKEMLinks gives the vless Reality links already stored for
// this panel's own inbounds the support-x25519mlkem768=true that new ones get
// (#346, util.WithRealityMLKEM), once, on upgrade. Without it they waited for
// the next rebuild -- an inbound, client or TLS save -- while the Clash export
// changed on its next fetch, so on a quiet panel the plain link subscription
// and the QR codes kept mihomo's default indefinitely.
//
// The links are edited in place rather than rebuilt: a rebuild needs the
// hostname of a request, which an address-less inbound's links are built
// from and a migration does not have. WithRealityMLKEM only appends the
// parameter to a link that carries the inbound's own key, so nothing else in
// a link changes. Skipped, but still marked done, when subRealityMLKEM is off.
func migrateRealityMLKEMLinks() error {
	const key = "migratedRealityMLKEM"
	var flag model.Setting
	err := db.Where("key = ?", key).First(&flag).Error
	if err == nil && flag.Value == "1" {
		return nil
	}
	if err != nil && err != gorm.ErrRecordNotFound {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if realityMLKEMEnabled(tx) {
			if err := addRealityMLKEMToLinks(tx); err != nil {
				return err
			}
		}
		if flag.Id != 0 {
			return tx.Model(&flag).Update("value", "1").Error
		}
		return tx.Create(&model.Setting{Key: key, Value: "1"}).Error
	})
}

// realityMLKEMEnabled reads subRealityMLKEM the way the service does: on
// unless it parses as false.
func realityMLKEMEnabled(tx *gorm.DB) bool {
	var setting model.Setting
	if tx.Where("key = ?", "subRealityMLKEM").First(&setting).Error != nil {
		return true
	}
	enabled, err := strconv.ParseBool(setting.Value)
	return err != nil || enabled
}

func addRealityMLKEMToLinks(tx *gorm.DB) error {
	var inbounds []model.Inbound
	if err := tx.Preload("Tls").Where("node_id IS NULL AND type = ? AND tls_id > 0", "vless").Find(&inbounds).Error; err != nil {
		return err
	}
	byTag := map[string]*model.Inbound{}
	for i := range inbounds {
		if util.OwnRealityPublicKey(&inbounds[i]) != "" {
			byTag[inbounds[i].Tag] = &inbounds[i]
		}
	}
	if len(byTag) == 0 {
		return nil
	}
	var clients []model.Client
	if err := tx.Select("id", "links").Find(&clients).Error; err != nil {
		return err
	}
	for _, c := range clients {
		var links []map[string]string
		if json.Unmarshal(c.Links, &links) != nil {
			continue
		}
		changed := false
		for _, l := range links {
			inbound := byTag[l["remark"]]
			if l["type"] != "local" || inbound == nil {
				continue
			}
			if uri := util.WithRealityMLKEM([]string{l["uri"]}, inbound)[0]; uri != l["uri"] {
				l["uri"] = uri
				changed = true
			}
		}
		if !changed {
			continue
		}
		raw, err := json.MarshalIndent(links, "", "  ")
		if err != nil {
			return err
		}
		if err := tx.Model(&model.Client{}).Where("id = ?", c.Id).Update("links", raw).Error; err != nil {
			return err
		}
	}
	return nil
}
