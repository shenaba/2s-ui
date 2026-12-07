package database

import (
	"github.com/shenaba/2s-ui/database/model"
	"gorm.io/gorm"
)

// backfillInboundUids gives every inbound created before the column existed
// its PanelUid; BeforeCreate gives one to every row created since. Not
// one-shot: a row is only written while it has none, so a second start finds
// nothing to do.
func backfillInboundUids() error {
	return backfillInboundUidsIn(db)
}

func backfillInboundUidsIn(tx *gorm.DB) error {
	var ids []uint
	if err := tx.Model(model.Inbound{}).Where("panel_uid IS NULL OR panel_uid = ''").Pluck("id", &ids).Error; err != nil {
		return err
	}
	return tx.Transaction(func(tx *gorm.DB) error {
		for _, id := range ids {
			uid, err := model.NewPanelUid()
			if err != nil {
				return err
			}
			if err := tx.Model(model.Inbound{}).Where("id = ?", id).UpdateColumn("panel_uid", uid).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
