package database

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/gorm"
)

const MigratedRemovedServicesKey = "migratedRemovedServices"

// sing-box 1.14.10 rejects a config containing CCM or OCM. Retire those
// services once, including on import of a database from an older panel.
func migrateRemovedServices(dbPath string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var flag model.Setting
		if err := tx.Where("key = ?", MigratedRemovedServicesKey).First(&flag).Error; err != gorm.ErrRecordNotFound {
			return err
		}

		var services []model.Service
		if err := tx.Select("id", "type", "tag").Order("id").Find(&services).Error; err != nil {
			return err
		}
		if slices.ContainsFunc(services, isRemovedService) {
			backup, err := backupBeforeServiceRemoval(dbPath)
			if err != nil {
				return fmt.Errorf("back up database before removing CCM and OCM: %w", err)
			}
			log.Printf("sing-box 1.14.10: backed up database before removing CCM and OCM to %s", backup)

			if err := pinShiftedServiceTags(tx, services); err != nil {
				return err
			}
			if err := tx.Where("type IN ?", removedServiceTypes).Delete(&model.Service{}).Error; err != nil {
				return err
			}
		}
		return tx.Create(&model.Setting{Key: MigratedRemovedServicesKey, Value: "true"}).Error
	})
}

var removedServiceTypes = []string{"ccm", "ocm"}

func isRemovedService(s model.Service) bool {
	return slices.Contains(removedServiceTypes, s.Type)
}

// core/box.go assigns an empty tag its zero-based position. Pin that
// position only for services that will move when earlier rows disappear.
func pinShiftedServiceTags(tx *gorm.DB, services []model.Service) error {
	taken := make(map[string]bool)
	for _, srv := range services {
		taken[srv.Tag] = true
	}
	shifted := false
	next := len(services)
	for i, srv := range services {
		if isRemovedService(srv) {
			shifted = true
			continue
		}
		if !shifted || srv.Tag != "" {
			continue
		}
		// If an explicit tag already claimed this position, choose a
		// free number beyond the range of all implicit tags.
		tag := strconv.Itoa(i)
		for taken[tag] {
			tag = strconv.Itoa(next)
			next++
		}
		if err := tx.Model(&srv).UpdateColumn("tag", tag).Error; err != nil {
			return err
		}
	}
	return nil
}

// OpenDB uses BEGIN IMMEDIATE. While the migration holds the writer lock,
// read the last committed snapshot (including WAL pages) on a second
// connection. SQLite cannot run VACUUM inside the transaction itself.
func backupBeforeServiceRemoval(dbPath string) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(dbPath), "s-ui-before-ccm-ocm-*.db")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if err = f.Close(); err == nil {
		err = db.Exec("VACUUM INTO ?", name).Error
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}
