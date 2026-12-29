package service

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"gorm.io/gorm"
)

const routingRowsKey = "routingRows"

func routingMigrated(tx *gorm.DB) (bool, error) {
	var count int64
	err := tx.Model(&model.Setting{}).Where("key = ?", routingRowsKey).Count(&count).Error
	return count > 0, err
}

// Run after legacy config repairs and default selection, including after a
// restore. No release number from the upstream fork is involved.
func MigrateRouting() error {
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		done, err := routingMigrated(tx)
		if err != nil || done {
			return err
		}
		base, err := readBaseConfig(tx)
		if err != nil {
			return err
		}
		var root map[string]json.RawMessage
		if err = json.Unmarshal([]byte(base), &root); err != nil || root == nil {
			return fmt.Errorf("cannot migrate invalid base config")
		}
		for _, section := range []string{"route", "dns"} {
			raw := root[section]
			if len(raw) == 0 || string(raw) == "null" {
				continue
			}
			var fields map[string]json.RawMessage
			if err = json.Unmarshal(raw, &fields); err != nil {
				return fmt.Errorf("migrate %s: %w", section, err)
			}
			keys := []string{"rules"}
			if section == "dns" {
				keys = append(keys, "servers")
			}
			for _, key := range keys {
				data, exists := fields[key]
				if !exists {
					continue
				}
				var rows []json.RawMessage
				if err = json.Unmarshal(data, &rows); err != nil {
					return fmt.Errorf("migrate %s.%s: %w", section, key, err)
				}
				for i, row := range rows {
					if len(row) == 0 || row[0] != '{' {
						return fmt.Errorf("migrate %s.%s[%d]: expected an object", section, key, i)
					}
					if key == "servers" {
						var server model.DnsServer
						if err = json.Unmarshal(row, &server); err != nil {
							return fmt.Errorf("migrate dns.servers[%d]: %w", i, err)
						}
						server.Id = 0
						if server.Tag == "" {
							server.Tag = strconv.Itoa(i)
						}
						if err = tx.Create(&server).Error; err != nil {
							return err
						}
					} else {
						// An old unsupported rule must remain editable even if the
						// current sing-box parser no longer accepts it.
						table := routeRuleTable
						if section == "dns" {
							table = dnsRuleTable
						}
						if err = tx.Table(table.table).Create(map[string]any{"position": i, "name": "", "enable": true, "rule": []byte(row)}).Error; err != nil {
							return err
						}
					}
				}
				delete(fields, key)
			}
			root[section] = mustMarshal(fields)
		}
		if err = (&SettingService{}).SaveConfig(tx, mustMarshal(root)); err != nil {
			return err
		}
		return upsertSetting(tx, routingRowsKey, "1")
	})
}

func clearRouting(tx *gorm.DB) error {
	for _, table := range []any{&model.RouteRule{}, &model.DnsRule{}, &model.DnsServer{}} {
		if err := tx.Where("1=1").Delete(table).Error; err != nil {
			return err
		}
	}
	return nil
}
