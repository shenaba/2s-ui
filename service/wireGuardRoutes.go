package service

import (
	"encoding/json"
	"strings"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

// WireGuardRoutes is the complete payload. Each node owns its endpoint,
// including addresses, keys, peer settings and panel-only metadata.
type WireGuardRoutes struct {
	Tag   string            `json:"tag"`
	Rules []json.RawMessage `json:"rules"`
}

// Look up by the selected ID on the master and by the exact tag on the node.
// Endpoints share both the local inbound and outbound tag namespaces.
func wireGuardTag(tx *gorm.DB, match model.Endpoint) (string, error) {
	var ep model.Endpoint
	if tx.Select("id", "type", "tag").Where(&match).Take(&ep).Error != nil ||
		ep.Type != "wireguard" || strings.TrimSpace(ep.Tag) == "" ||
		(match.Tag != "" && ep.Tag != match.Tag) ||
		tagFreeAcross(tx, model.Endpoint{}, "endpoint", ep.Tag, ep.Id) != nil {
		return "", errWireGuardTarget
	}
	return ep.Tag, nil
}

// WireGuardRoutesForNode reads only the endpoint identity and active rules,
// together in one snapshot. Never load or serialize endpoint options here.
func (s *ConfigService) WireGuardRoutesForNode(id uint) (WireGuardRoutes, error) {
	if id == 0 {
		return WireGuardRoutes{}, errPolicyData
	}
	var routes WireGuardRoutes
	err := database.GetDB().Session(&gorm.Session{Logger: gormlog.Discard}).Transaction(func(tx *gorm.DB) error {
		tag, err := wireGuardTag(tx, model.Endpoint{Id: id})
		if err != nil {
			return err
		}
		routes.Tag = tag
		routes.Rules, err = policyRules(tx, tag)
		return err
	})
	if err != nil {
		return WireGuardRoutes{}, policyError(err)
	}
	return routes, nil
}

// ApplyWireGuardRoutes replaces only an existing portable block. A missing
// or empty list never removes local rules.
func (s *ConfigService) ApplyWireGuardRoutes(routes WireGuardRoutes, actor string) (bool, error) {
	if strings.TrimSpace(routes.Tag) == "" || len(routes.Rules) == 0 {
		return false, errPolicyData
	}
	return s.applyNodePolicy(OutboundPolicy{Type: "wireguard", Tag: routes.Tag, Rules: routes.Rules}, actor)
}
