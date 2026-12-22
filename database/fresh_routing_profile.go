package database

import (
	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/gorm"
)

// RoutingDefaultsProfileKey tracks which baseline to use when an operator has
// not saved a base config. Absence is the pre-upgrade behavior, even for an old
// DB restored without a config row.
const RoutingDefaultsProfileKey = "routingDefaultsProfile"
const HardenedRoutingDefaults = "hardened-v1"

func seedRoutingDefaultsProfile(db *gorm.DB) error {
	if db.Migrator().HasTable(&model.Setting{}) {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		// Check under the write lock before AutoMigrate or any default rows
		// make the schema look initialized. A partial but existing schema is
		// not a fresh install. A newly created empty SQLite file is.
		var initialized bool
		if err := tx.Raw("SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*')").
			Scan(&initialized).Error; err != nil {
			return err
		}
		if initialized {
			return nil
		}
		if err := tx.Migrator().CreateTable(&model.Setting{}); err != nil {
			return err
		}
		return tx.Create(&model.Setting{
			Key: RoutingDefaultsProfileKey, Value: HardenedRoutingDefaults,
		}).Error
	})
}
