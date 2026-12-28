package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/shenaba/2s-ui/core"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"gorm.io/gorm"
)

// A config save must be checked against the rows it will actually run with.
// Build the box outside the SQLite writer lock, then compare the inputs again
// in the transaction. A concurrent edit can invalidate a successful check.
type configCheck struct {
	base      string
	candidate []byte
}

func validationConfig(db *gorm.DB, base string) ([]byte, error) {
	var s ConfigService
	s.InboundService.sampleUsers = true
	raw, err := s.configFromDB(db, base)
	if err != nil {
		return nil, err
	}
	return *raw, nil
}

func prepareConfig(data json.RawMessage, stamp string) (*configCheck, error) {
	db := database.GetDB()
	base, err := readBaseConfig(db)
	if err != nil {
		return nil, err
	}
	if stamp != "" && stamp != ConfigStamp(base) {
		return nil, ErrConfigChanged
	}
	candidate, err := validationConfig(db, string(data))
	if err != nil {
		return nil, err
	}
	if fault := corePtr.CheckConfig(candidate); fault != nil {
		// Let an operator repair a damaged installation in steps. For example,
		// an unrelated unreadable row must not prevent raising the log level.
		current, err := validationConfig(db, base)
		if err != nil {
			return nil, err
		}
		if added := core.NewConfigError(corePtr.CheckConfig(current), fault); added != nil {
			return nil, fmt.Errorf("invalid config: %w", added)
		}
	}
	return &configCheck{base, candidate}, nil
}

func (check *configCheck) confirm(tx *gorm.DB, data json.RawMessage) error {
	base, err := readBaseConfig(tx)
	if err != nil {
		return err
	}
	if base != check.base {
		return ErrConfigChanged
	}
	current, err := validationConfig(tx, string(data))
	if err != nil {
		return err
	}
	if !bytes.Equal(current, check.candidate) {
		return ErrConfigChanged
	}
	return checkRemovedReferences(tx, base, data)
}

// A TLS template or a disabled listener can still need a resolver when it
// next starts. They need not appear in the assembled runtime config.
func checkRemovedReferences(tx *gorm.DB, before string, after []byte) error {
	type named struct{ Tag string }
	type names struct {
		DNS       struct{ Servers []named }
		Providers []named `json:"certificate_providers"`
	}
	var old, next names
	if json.Unmarshal([]byte(before), &old) != nil {
		// A damaged base can be replaced with a valid one.
		return nil
	}
	if err := json.Unmarshal(after, &next); err != nil {
		return err
	}
	removed := func(prev, cur []named, localFallback bool) map[string]bool {
		tags := make(map[string]bool)
		for _, item := range prev {
			if item.Tag != "" {
				tags[item.Tag] = true
			}
		}
		for _, item := range cur {
			delete(tags, item.Tag)
		}
		if localFallback && len(cur) == 0 {
			delete(tags, "local")
		}
		return tags
	}
	resolvers := removed(old.DNS.Servers, next.DNS.Servers, true)
	providers := removed(old.Providers, next.Providers, false)
	if len(resolvers)+len(providers) == 0 {
		return nil
	}
	return visitStoredOptions(tx, func(kind, tag, _ string, fields map[string]any) error {
		return walkOptions(fields, func(key string, v any, _ bool) error {
			name, _ := v.(string)
			switch key {
			case "domain_resolver":
				if obj, ok := v.(map[string]any); ok {
					name, _ = obj["server"].(string)
				}
				if resolvers[name] {
					return fmt.Errorf("DNS server [%s] is used by %s [%s]", name, kind, tag)
				}
			case "certificate_provider":
				if providers[name] {
					return fmt.Errorf("certificate provider [%s] is used by %s [%s]", name, kind, tag)
				}
			}
			return nil
		})
	})
}

// Scan options only, never user lists or node replicas. Attached TLS is
// checked at its source, so a shared template is read once.
func visitStoredOptions(tx *gorm.DB, visit func(string, string, string, map[string]any) error) error {
	for _, table := range []struct {
		model any
		kind  string
	}{
		{model.Inbound{}, "inbound"}, {model.Outbound{}, "outbound"},
		{model.Endpoint{}, "endpoint"}, {model.Service{}, "service"}, {model.Tls{}, "TLS"},
	} {
		q := tx.Model(table.model)
		if table.kind == "inbound" {
			q = q.Where("node_id IS NULL")
		}
		if table.kind == "TLS" {
			q = q.Select("name AS tag, CAST(server AS TEXT) AS options")
		} else {
			q = q.Select("tag, type, CAST(options AS TEXT) AS options")
		}
		var rows []struct{ Tag, Type, Options string }
		if err := q.Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			var fields map[string]any
			if json.Unmarshal([]byte(row.Options), &fields) == nil {
				if err := visit(table.kind, row.Tag, row.Type, fields); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Walk dial options including nested handshakes, skipping free-form maps
// whose keys are host names, HTTP headers or account data.
func walkOptions(fields map[string]any, visit func(string, any, bool) error) error {
	var walk func(any, string) error
	walk = func(value any, parent string) error {
		switch obj := value.(type) {
		case map[string]any:
			for key, v := range obj {
				switch key {
				case "headers", "predefined", "users":
					continue
				}
				if parent == "stun" && key == "detour" {
					continue // DERP's STUN listen options point to an inbound.
				}
				if err := visit(key, v, parent == ""); err != nil {
					return err
				}
				if err := walk(v, key); err != nil {
					return err
				}
			}
		case []any:
			for _, v := range obj {
				if err := walk(v, parent); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(fields, "")
}

func namesTag(v any, tag string) bool {
	if list, ok := v.([]any); ok {
		return slices.Contains(list, any(tag))
	}
	return v == tag
}

// A route action and route.final look up their destination by tag. DNS,
// preferred_by and dialers can instead retain the old instance indefinitely.
// Refuse removing either kind of reference, and restart after an edit of the
// latter so the consumers bind to the replacement.
func tagUse(tx *gorm.DB, kind, tag string, removing bool) (bool, error) {
	if tag == "" {
		return false, nil
	}
	base, err := readBaseConfig(tx)
	if err != nil {
		return false, err
	}
	var config map[string]any
	_ = json.Unmarshal([]byte(base), &config)
	held := false
	used := func(by string, retain bool) error {
		if removing {
			return fmt.Errorf("%s [%s] is depended by %s", kind, tag, by)
		}
		held = held || retain
		return nil
	}
	dns, _ := config["dns"].(map[string]any)
	servers, _ := dns["servers"].([]any)
	for _, item := range servers {
		server, _ := item.(map[string]any)
		if (kind == "service" && server["service"] == tag) || (kind == "endpoint" && server["endpoint"] == tag) {
			return true, used(fmt.Sprintf("DNS server [%v]", server["tag"]), true)
		}
	}
	if kind == "service" {
		return false, nil
	}
	if kind == "endpoint" {
		providers, _ := config["certificate_providers"].([]any)
		for _, item := range providers {
			provider, _ := item.(map[string]any)
			if provider["endpoint"] == tag {
				return true, used(fmt.Sprintf("certificate provider [%v]", provider["tag"]), true)
			}
		}
	}
	route, _ := config["route"].(map[string]any)
	if removing && route["final"] == tag {
		return false, used("route.final", false)
	}
	for _, section := range []string{"dns", "route", "ntp", "experimental", "http_clients", "certificate_providers"} {
		err := walkOptions(map[string]any{section: config[section]}, func(key string, v any, _ bool) error {
			switch key {
			case "detour", "download_detour", "external_ui_download_detour":
				if v == tag {
					return used(section+"."+key, true)
				}
			case "preferred_by":
				if section == "route" && namesTag(v, tag) {
					return used("route.preferred_by", true)
				}
			}
			return nil
		})
		if err != nil {
			return false, err
		}
	}
	if held {
		return true, nil
	}
	err = visitStoredOptions(tx, func(owner, name, protocol string, fields map[string]any) error {
		if owner == kind && name == tag {
			return nil
		}
		return walkOptions(fields, func(key string, v any, top bool) error {
			switch key {
			case "outbounds":
				if owner == "outbound" && top && namesTag(v, tag) {
					return used(owner+" ["+name+"]", true)
				}
			case "detour":
				// A listener's own detour goes to an inbound. Its handshake
				// and other nested dialers still go through outbounds.
				if top && (owner == "inbound" || owner == "service" || protocol == "openvpn-server") {
					return nil
				}
				if v == tag {
					return used(owner+" ["+name+"]", true)
				}
			}
			return nil
		})
	})
	return held, err
}

// The new row is visible in tx, but has not reached the running box. A failed
// build can still be rolled back without affecting existing connections.
func checkHeldEdit(tx *gorm.DB, kind, tag string) (bool, error) {
	held, err := tagUse(tx, kind, tag, false)
	if err != nil || !held {
		return false, err
	}
	base, err := readBaseConfig(tx)
	if err != nil {
		return false, err
	}
	candidate, err := validationConfig(tx, base)
	if err != nil {
		return false, err
	}
	if err := corePtr.CheckConfig(candidate); err != nil {
		return false, fmt.Errorf("invalid config: %w", err)
	}
	return true, nil
}
