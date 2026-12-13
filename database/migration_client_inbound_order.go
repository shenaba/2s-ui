package database

import (
	"encoding/json"
	"slices"

	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/gorm"
)

// MigratedClientOrderKey must survive a settings reset along with the clients.
const MigratedClientOrderKey = "migratedClientOrder"

// The old editor sorted IDs as strings ([1,10,2]), but Clash and JSON
// subscriptions read the rows in numeric ID order ([1,2,10]). Seed that
// effective order once, before the stored list becomes an explicit priority.
func migrateClientInboundOrder() error {
	return db.Transaction(func(tx *gorm.DB) error {
		var flag model.Setting
		err := tx.Where("key = ?", MigratedClientOrderKey).First(&flag).Error
		if err != gorm.ErrRecordNotFound {
			return err
		}

		var clients []model.Client
		if err := tx.Select("id", "inbounds").Find(&clients).Error; err != nil {
			return err
		}
		for _, c := range clients {
			// Leave damaged rows alone. A null element decodes as zero,
			// which is never an assigned inbound ID.
			var ids []uint
			if json.Unmarshal(c.Inbounds, &ids) != nil || slices.Contains(ids, 0) || slices.IsSorted(ids) {
				continue
			}
			slices.Sort(ids)
			raw, err := json.Marshal(ids)
			if err != nil {
				return err
			}
			if err := tx.Model(&c).UpdateColumn("inbounds", raw).Error; err != nil {
				return err
			}
		}
		return tx.Create(&model.Setting{Key: MigratedClientOrderKey, Value: "true"}).Error
	})
}
