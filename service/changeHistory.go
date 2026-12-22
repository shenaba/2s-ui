package service

import (
	"strconv"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util/common"

	"gorm.io/gorm"
)

const (
	changesLogKey = "changesLog"
	changesAgeKey = "changesAge"
)

// writeChanges only controls the optional audit rows. Callers still advance
// configuration stamps and run forwarding, quota rules, and hub notifications
// according to the actual committed resource changes, not the audit decision.
func writeChanges(tx *gorm.DB, rows ...model.Changes) error {
	if len(rows) == 0 {
		return nil
	}
	setting, err := changeHistorySetting(tx, changesLogKey)
	if err != nil {
		return err
	}
	if setting == "false" {
		return nil
	}
	return tx.Create(&rows).Error
}

func changeHistorySetting(tx *gorm.DB, key string) (string, error) {
	var setting model.Setting
	err := tx.Select("value").Where("key = ?", key).Order("id DESC").Take(&setting).Error
	if database.IsNotFound(err) {
		return defaultValueMap[key], nil
	}
	return setting.Value, err
}

func changeRetentionDays(raw string) (int64, error) {
	days, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || days < 0 {
		return 0, common.NewError("invalid changesAge: enter a whole number of days, or 0 to keep all entries")
	}
	return days, nil
}

// ClearChangeHistory only removes audit rows. Never clear settings, clients,
// counters, or the independent configuration version when clearing history.
func (s *ConfigService) ClearChangeHistory() error {
	return database.GetDB().Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Changes{}).Error
}

// PruneChangeHistory reads the current policy each run, independent of whether
// recording is on. Policy and deletion share the write transaction, so a change
// to keep a longer history cannot commit in the middle of a prune.
func (s *ConfigService) PruneChangeHistory(now time.Time) error {
	db := database.GetDB()
	// Most panels keep everything. Avoid opening a write transaction just to
	// find the default policy in that case.
	value, err := changeHistorySetting(db, changesAgeKey)
	if err != nil {
		return err
	}
	days, err := changeRetentionDays(value)
	if err != nil || days == 0 {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		value, err := changeHistorySetting(tx, changesAgeKey)
		if err != nil {
			return err
		}
		days, err := changeRetentionDays(value)
		if err != nil || days == 0 {
			return err
		}
		cutoff := now.Unix() - days*86400
		return tx.Where("date_time < ?", cutoff).Delete(&model.Changes{}).Error
	})
}
