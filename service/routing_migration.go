package service

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
						if err = migrateDNSServer(tx, i, row); err != nil {
							return fmt.Errorf("migrate dns.servers[%d]: %w", i, err)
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

func migrateDNSServer(tx *gorm.DB, index int, row json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(row, &fields); err != nil {
		return err
	}
	// Some backups already have the panel version that ran the old DNS
	// migration but still contain address-only rows. Keep normal saves strict.
	if _, typed := fields["type"]; !typed {
		if !upgradeDNSAddress(fields) {
			// Preserve unknown options for repair in the panel. A legacy
			// address must never silently select another resolver.
			fields["type"] = json.RawMessage(`""`)
			logger.Warningf("routing: DNS server at index %d has no type, check it in the DNS editor", index)
		}
		row = mustMarshal(fields)
	}
	var server model.DnsServer
	if err := json.Unmarshal(row, &server); err != nil {
		return err
	}
	server.Id = 0
	if server.Tag == "" {
		server.Tag = strconv.Itoa(index)
	}
	// Preserve the first binding of a tag (including implicit numeric
	// tags). All other database errors must still roll back the migration.
	result := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tag"}}, DoNothing: true,
	}).Create(&server)
	if result.Error == nil && result.RowsAffected == 0 {
		logger.Warningf("routing: duplicate DNS server tag %q at index %d, keeping the first", server.Tag, index)
	}
	return result.Error
}

func upgradeDNSAddress(fields map[string]json.RawMessage) bool {
	var address string
	if json.Unmarshal(fields["address"], &address) != nil || address == "" || fields["server"] != nil {
		return false
	}
	_, ipErr := netip.ParseAddr(address)
	switch {
	case address == "local":
		fields["type"] = json.RawMessage(`"local"`)
	case ipErr == nil:
		fields["type"] = json.RawMessage(`"udp"`)
		fields["server"] = fields["address"]
	default:
		u, err := url.Parse(address)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return false
		}
		switch u.Scheme {
		case "https", "h3":
			if u.Path != "" && fields["path"] != nil {
				return false
			}
		case "udp", "tcp", "tls", "quic":
			if u.Path != "" {
				return false
			}
		default:
			return false
		}
		if port := u.Port(); port != "" {
			n, err := strconv.ParseUint(port, 10, 16)
			if err != nil || n == 0 || fields["server_port"] != nil {
				return false
			}
			fields["server_port"] = mustMarshal(n)
		}
		fields["type"] = mustMarshal(u.Scheme)
		fields["server"] = mustMarshal(u.Hostname())
		if u.Path != "" {
			fields["path"] = mustMarshal(u.EscapedPath())
		}
	}
	delete(fields, "address")
	if resolver, ok := fields["address_resolver"]; ok && fields["domain_resolver"] == nil {
		fields["domain_resolver"] = resolver
		delete(fields, "address_resolver")
	}
	return true
}

func clearRouting(tx *gorm.DB) error {
	for _, table := range []any{&model.RouteRule{}, &model.DnsRule{}, &model.DnsServer{}} {
		if err := tx.Where("1=1").Delete(table).Error; err != nil {
			return err
		}
	}
	return nil
}
