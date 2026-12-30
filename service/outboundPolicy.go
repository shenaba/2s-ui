package service

import (
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

var (
	errPolicyTarget      = errors.New("no matching outbound tag and type")
	errWireGuardTarget   = errors.New("expected one WireGuard endpoint with this tag and no local tag conflicts")
	errPolicyCredentials = errors.New("supply credentials on the master or edit the node first to avoid clearing or forwarding its credentials to a different endpoint")
	errPolicyTLS         = errors.New("only basic, verified HTTP TLS is supported; active TLS cannot be disabled")
	errPolicyRules       = errors.New("expected one contiguous block of portable authenticated destination rules for this outbound")
	errPolicyUsers       = errors.New("source and target routing rules cover different authenticated users")
	errPolicyData        = errors.New("invalid outbound policy")
	errPolicyConfig      = errors.New("node configuration could not be validated")
	errPolicySave        = errors.New("node could not save outbound policy")
)

// OutboundPolicy carries only the connection fields shared by HTTP and SOCKS.
// An omitted rules block leaves routing alone; an empty block is never a delete.
type OutboundPolicy struct {
	Tag        string            `json:"tag"`
	Type       string            `json:"type"`
	Server     string            `json:"server"`
	ServerPort uint16            `json:"server_port"`
	Username   string            `json:"username,omitempty"`
	Password   string            `json:"password,omitempty"`
	TLS        json.RawMessage   `json:"tls,omitempty"`
	Rules      []json.RawMessage `json:"rules,omitempty"`
}

type policyRouteBlock struct {
	base, route map[string]json.RawMessage
	rules       []json.RawMessage
	first, end  int
	users       map[string]bool
}

func policyStringList(raw json.RawMessage) ([]string, bool) {
	var values []string
	if json.Unmarshal(raw, &values) != nil {
		var single string
		if json.Unmarshal(raw, &single) != nil {
			return nil, false
		}
		values = []string{single}
	}
	return values, len(values) > 0 && !slices.ContainsFunc(values, func(s string) bool { return strings.TrimSpace(s) == "" })
}

// Only route actions with both an authentication constraint and literal
// destination predicates travel. Node-local tags, logical rules and route
// overrides cannot be copied without changing their meaning.
func policyRuleUsers(raw json.RawMessage, tag string) ([]string, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil, errPolicyRules
	}
	var outbound string
	if json.Unmarshal(fields["outbound"], &outbound) != nil || outbound != tag {
		return nil, errPolicyRules
	}
	users, valid := policyStringList(fields["auth_user"])
	destination := false
	for key, value := range fields {
		switch key {
		case "outbound", "auth_user":
		case "action", "type":
			var name string
			if json.Unmarshal(value, &name) != nil || (key == "action" && name != "route") || (key == "type" && name != "default") {
				return nil, errPolicyRules
			}
		case "domain", "domain_suffix", "domain_keyword", "domain_regex", "ip_cidr":
			values, ok := policyStringList(value)
			if !ok {
				return nil, errPolicyRules
			}
			for _, v := range values {
				switch key {
				case "domain_regex":
					if _, err := regexp.Compile(v); err != nil {
						return nil, errPolicyRules
					}
				case "ip_cidr":
					if _, err := netip.ParsePrefix(v); err != nil {
						if _, err := netip.ParseAddr(v); err != nil {
							return nil, errPolicyRules
						}
					}
				}
			}
			destination = true
		default:
			return nil, errPolicyRules
		}
	}
	if !valid || !destination {
		return nil, errPolicyRules
	}
	return users, nil
}

func findPolicyBlock(base json.RawMessage, tag string) (*policyRouteBlock, error) {
	b := &policyRouteBlock{first: -1, users: make(map[string]bool)}
	if json.Unmarshal(base, &b.base) != nil || json.Unmarshal(b.base["route"], &b.route) != nil || json.Unmarshal(b.route["rules"], &b.rules) != nil {
		return nil, errPolicyRules
	}
	for i, raw := range b.rules {
		var header struct{ Outbound string }
		if json.Unmarshal(raw, &header) != nil {
			return nil, errPolicyRules
		}
		if header.Outbound != tag {
			continue
		}
		if b.first < 0 {
			b.first = i
		} else if i != b.end {
			return nil, errPolicyRules
		}
		users, err := policyRuleUsers(raw, tag)
		if err != nil {
			return nil, err
		}
		for _, user := range users {
			b.users[user] = true
		}
		b.end = i + 1
	}
	if b.first < 0 {
		return nil, errPolicyRules
	}
	return b, nil
}

func (b *policyRouteBlock) replace(p OutboundPolicy) ([]byte, bool, error) {
	users := make(map[string]bool)
	for _, rule := range p.Rules {
		names, err := policyRuleUsers(rule, p.Tag)
		if err != nil {
			return nil, false, err
		}
		for _, name := range names {
			users[name] = true
		}
	}
	if len(p.Rules) == 0 {
		return nil, false, errPolicyRules
	}
	if !maps.Equal(users, b.users) {
		return nil, false, errPolicyUsers
	}
	if jsonEqual(b.rules[b.first:b.end], mustJSON(p.Rules)) {
		return nil, false, nil
	}
	merged := slices.Replace(b.rules, b.first, b.end, p.Rules...)
	// Every raw value came from a parsed document or the decoded request.
	b.route["rules"], _ = json.Marshal(merged)
	b.base["route"], _ = json.Marshal(b.route)
	raw, err := json.Marshal(b.base)
	return raw, true, err
}

// Never forward local certificates, keys or paths. Refuse unknown options
// rather than weakening the source or overwriting the target's trust policy.
func policyTLS(typ string, raw json.RawMessage) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}
	var fields map[string]any
	if typ != "http" || json.Unmarshal(raw, &fields) != nil || fields == nil {
		return false, errPolicyTLS
	}
	// The HTTP editor stores an empty TLS object for a plain connection.
	if len(fields) == 0 {
		return false, nil
	}
	enabled, ok := fields["enabled"].(bool)
	if !ok {
		return false, errPolicyTLS
	}
	for key, value := range fields {
		switch key {
		case "enabled":
		case "server_name":
			if _, ok := value.(string); !ok {
				return false, errPolicyTLS
			}
		case "insecure":
			if value != false {
				return false, errPolicyTLS
			}
		default:
			return false, errPolicyTLS
		}
	}
	return enabled, nil
}

func (p OutboundPolicy) validate() error {
	if (p.Type != "http" && p.Type != "socks") || strings.TrimSpace(p.Tag) == "" || strings.TrimSpace(p.Server) == "" || p.ServerPort == 0 {
		return errPolicyData
	}
	_, err := policyTLS(p.Type, p.TLS)
	return err
}

// Policy indices describe active rules. Keep disabled rows, local names and
// stable IDs when a node replaces its portable block. Additional entries go
// immediately after the last active rule of that block.
func (b *policyRouteBlock) store(tx *gorm.DB, rules []json.RawMessage, replacement []byte) error {
	migrated, err := routingMigrated(tx)
	if err != nil {
		return err
	}
	if !migrated {
		return (&SettingService{}).SaveConfig(tx, replacement)
	}
	rows, err := routeRuleTable.list(tx)
	if err != nil {
		return err
	}
	active, position := 0, 0
	for _, row := range rows {
		if row.Enable {
			i := active
			active++
			if i >= b.first && i < b.end {
				offset := i - b.first
				if offset >= len(rules) {
					if err = tx.Delete(&model.RouteRule{}, row.Id).Error; err != nil {
						return err
					}
					continue
				}
				if err = tx.Model(&model.RouteRule{}).Where("id = ?", row.Id).Update("rule", []byte(rules[offset])).Error; err != nil {
					return err
				}
			}
		}
		if row.Position != position {
			if err = tx.Model(&model.RouteRule{}).Where("id = ?", row.Id).Update("position", position).Error; err != nil {
				return err
			}
		}
		position++
		if row.Enable && active == b.end {
			for j := b.end - b.first; j < len(rules); j++ {
				if err = tx.Create(&model.RouteRule{Position: position, Enable: true, Rule: rules[j]}).Error; err != nil {
					return err
				}
				position++
			}
		}
	}
	return nil
}

func policyRules(tx *gorm.DB, tag string) ([]json.RawMessage, error) {
	base, err := runtimeBase(tx)
	if err != nil {
		return nil, err
	}
	block, err := findPolicyBlock([]byte(base), tag)
	if err != nil {
		return nil, err
	}
	return block.rules[block.first:block.end], nil
}

// OutboundPolicyForNode reads the saved outbound and its optional route block
// in one snapshot. Neither remote addresses nor credentials come from the browser.
func (s *ConfigService) OutboundPolicyForNode(id uint, includeRules bool) (OutboundPolicy, error) {
	var p OutboundPolicy
	if id == 0 {
		return p, errPolicyData
	}
	err := database.GetDB().Session(&gorm.Session{Logger: gormlog.Discard}).Transaction(func(tx *gorm.DB) error {
		var out model.Outbound
		if err := tx.Take(&out, id).Error; err != nil {
			return errPolicyTarget
		}
		if json.Unmarshal(out.Options, &p) != nil {
			return errPolicyData
		}
		p.Type, p.Tag, p.Rules = out.Type, out.Tag, nil
		if err := p.validate(); err != nil {
			return err
		}
		if includeRules {
			var err error
			p.Rules, err = policyRules(tx, p.Tag)
			return err
		}
		return nil
	})
	if err != nil {
		return OutboundPolicy{}, policyError(err)
	}
	return p, nil
}

// In particular, keep SQL errors and the core's parse diagnostics (both
// potentially containing credentials) out of responses to either caller.
func policyError(err error) error {
	switch err {
	case errPolicyTarget, errWireGuardTarget, errPolicyRules, errPolicyUsers, errPolicyConfig, errPolicyData, errPolicyTLS, errPolicyCredentials:
		return err
	default:
		return errPolicySave
	}
}

func (p OutboundPolicy) connectionOptions(old json.RawMessage) ([]byte, bool, error) {
	var opts map[string]json.RawMessage
	if json.Unmarshal(old, &opts) != nil || opts == nil {
		return nil, false, errPolicyConfig
	}
	wasTLS, err := policyTLS(p.Type, opts["tls"])
	if err != nil {
		return nil, false, err
	}
	enabled, err := policyTLS(p.Type, p.TLS)
	if err != nil || (wasTLS && !enabled) {
		return nil, false, errPolicyTLS
	}
	// Empty credentials are useful for a shared template with per-node auth.
	// Never move a node's credentials to a different server, mix two pairs
	// or silently erase a saved field when only half a pair was supplied.
	var current OutboundPolicy
	if json.Unmarshal(old, &current) != nil {
		return nil, false, errPolicyConfig
	}
	if p.Username == "" && p.Password == "" {
		if (current.Username != "" || current.Password != "") &&
			(p.Server != current.Server || p.ServerPort != current.ServerPort) {
			return nil, false, errPolicyCredentials
		}
	} else {
		if (p.Username == "" && current.Username != "") || (p.Password == "" && current.Password != "") {
			return nil, false, errPolicyCredentials
		}
		if p.Username != "" {
			opts["username"] = mustJSON(p.Username)
		}
		if p.Password != "" {
			opts["password"] = mustJSON(p.Password)
		}
	}
	if enabled {
		opts["tls"] = p.TLS
	}
	opts["server"] = mustJSON(p.Server)
	opts["server_port"] = mustJSON(p.ServerPort)
	if jsonEqual(opts, old) {
		return old, false, nil
	}
	raw, err := json.Marshal(opts)
	return raw, true, err
}

// ApplyOutboundPolicy commits the outbound and its route block together. In
// contrast to an ordinary outbound edit, neither is applied to the live core
// before the candidate has been checked and the transaction has committed.
func (s *ConfigService) ApplyOutboundPolicy(p OutboundPolicy, actor string) (bool, error) {
	if err := p.validate(); err != nil {
		return false, err
	}
	return s.applyNodePolicy(p, actor)
}

func (p OutboundPolicy) stageConnection(tx *gorm.DB) (bool, error) {
	var out model.Outbound
	if err := tx.Where("tag = ? AND type = ?", p.Tag, p.Type).Take(&out).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, errPolicyTarget
		}
		return false, errPolicySave
	}
	opts, changed, err := p.connectionOptions(out.Options)
	if err != nil || !changed {
		return false, err
	}
	if tx.Model(&out).Update("options", json.RawMessage(opts)).Error != nil {
		return false, errPolicySave
	}
	return true, nil
}

func (s *ConfigService) applyNodePolicy(p OutboundPolicy, actor string) (bool, error) {
	startMu.RLock()
	defer startMu.RUnlock()
	changed := false
	// Do not interpolate secrets into SQL error/trace logs for this transfer.
	db := database.GetDB().Session(&gorm.Session{Logger: gormlog.Discard})
	err := db.Transaction(func(tx *gorm.DB) error {
		key := "outbounds"
		if p.Type == "wireguard" {
			key = "rules"
			if _, err := wireGuardTag(tx, model.Endpoint{Tag: p.Tag}); err != nil {
				return err
			}
		} else {
			var err error
			changed, err = p.stageConnection(tx)
			if err != nil {
				return err
			}
		}
		base, err := runtimeBase(tx)
		if err != nil {
			return err
		}
		if p.Rules != nil {
			b, err := findPolicyBlock([]byte(base), p.Tag)
			if err != nil {
				return err
			}
			replacement, updated, err := b.replace(p)
			if err != nil {
				return err
			}
			if updated {
				changed = true
				base = string(replacement)
				if b.store(tx, p.Rules, replacement) != nil {
					return errPolicySave
				}
			}
		}
		if !changed {
			return nil
		}
		candidate, err := s.configFromDB(tx, base)
		if err != nil || corePtr.CheckConfigRuleActions(*candidate) != nil {
			return errPolicyConfig
		}
		audit, _ := json.Marshal(map[string]string{"tag": p.Tag})
		return writeChanges(tx, model.Changes{DateTime: time.Now().Unix(), Actor: actor, Key: key, Action: "edit", Obj: audit})
	})
	if err != nil {
		return false, policyError(err)
	}
	if changed {
		SetLastUpdate(time.Now().Unix())
		if corePtr.IsRunning() {
			s.requestRestart()
		}
	}
	return changed, nil
}
