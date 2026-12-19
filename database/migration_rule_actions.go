package database

import (
	"log"

	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/gorm"
)

const MigratedRuleActionOptionsKey = "migratedRuleActionOptions"

// Older editors could leave action options on a rule after its action
// changed. sing-box ignored them until 1.14.10, which rejects the whole
// config. Repair stored rules once. New writes go through strict validation.
func migrateRuleActionOptions() error {
	var flag model.Setting
	if err := db.Where("key = ?", MigratedRuleActionOptionsKey).First(&flag).Error; err != gorm.ErrRecordNotFound {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		changed, err := rewriteStoredConfig(tx, stripStaleRuleOptions)
		if err != nil {
			return err
		}
		if changed > 0 {
			log.Print("sing-box 1.14.10: cleared unused options from stored rule actions")
		}
		return tx.Create(&model.Setting{Key: MigratedRuleActionOptionsKey, Value: "true"}).Error
	})
}

// Only drop known options of other actions. In particular, outbound is a
// matcher in DNS rules, and nested rules contain matchers only.
func stripStaleRuleOptions(value any) bool {
	root, _ := value.(map[string]any)
	changed := false
	for _, section := range []struct {
		name         string
		routeOptions []string
		otherActions []string
	}{
		{
			name: "route",
			routeOptions: []string{
				"override_address", "override_port", "network_strategy", "fallback_delay",
				"udp_disable_domain_unmapping", "udp_connect", "udp_timeout",
				"tls_fragment", "tls_fragment_fallback_delay", "tls_record_fragment", "tls_spoof", "tls_spoof_method",
			},
			otherActions: []string{"outbound", "sniffer", "timeout", "strategy", "server", "disable_cache", "disable_optimistic_cache", "rewrite_ttl", "client_subnet"},
		},
		{
			name:         "dns",
			routeOptions: []string{"timeout", "strategy", "disable_cache", "disable_optimistic_cache", "rewrite_ttl", "client_subnet", "remove_client_subnet"},
			otherActions: []string{"server", "tag", "speculative", "rcode", "answer", "ns", "extra"},
		},
	} {
		config, _ := root[section.name].(map[string]any)
		rules, _ := config["rules"].([]any)
		for _, entry := range rules {
			rule, _ := entry.(map[string]any)
			before := len(rule)
			switch rule["action"] {
			case "reject":
				for _, key := range section.routeOptions {
					delete(rule, key)
				}
			case "route-options":
				delete(rule, "method")
				delete(rule, "no_drop")
			default:
				continue
			}
			for _, key := range section.otherActions {
				delete(rule, key)
			}
			changed = changed || len(rule) != before
		}
	}
	return changed
}
