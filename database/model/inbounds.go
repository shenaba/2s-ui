package model

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

type Inbound struct {
	Id   uint   `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Type string `json:"type" form:"type"`
	Tag  string `json:"tag" form:"tag" gorm:"unique"`

	// Enable false keeps the inbound -- its row, its tag, its clients -- but
	// leaves it out of the core, and its links out of every subscription.
	// The default is what an existing row gets when the column is added, and
	// what an Inbound literal that never says gets on create.
	Enable bool `json:"enable" form:"enable" gorm:"default:true;not null"`
	// EnableSet reports that Enable was given on purpose: the decoded request
	// named it, or the code that built the struct said so. An edit that does
	// not -- an older apiv2 caller, a drawer that rebuilt the object -- keeps
	// the stored value rather than switching the inbound back on
	// (InboundService.Save), and a create stores false only when it is set.
	EnableSet bool `json:"-" form:"-" gorm:"-"`
	// createDisabled carries a false Enable across an INSERT; see BeforeCreate.
	createDisabled bool

	// A listener assigned panel clients must never fall back to its
	// legacy clientless mode when the last usable credential is gone.
	RequireClients bool `json:"-" gorm:"default:false;not null"`

	// Foreign key to tls table
	TlsId uint `json:"tls_id" form:"tls_id"`
	Tls   *Tls `json:"tls" form:"tls" gorm:"foreignKey:TlsId;references:Id"`

	// NULL = this inbound runs on the local core; set = it is a replica of an
	// inbound living on that managed node and must NEVER reach the local core
	// (see the node_id IS NULL guards in service/inbounds.go).
	NodeId *uint `json:"node_id,omitempty" form:"node_id" gorm:"index;uniqueIndex:idx_inbound_remote"`
	// RemoteId is the owner panel's inbound ID. Nil marks an old replica
	// that has not yet been matched, or a local inbound.
	RemoteId *uint `json:"-" gorm:"uniqueIndex:idx_inbound_remote"`
	// PanelUid identifies this row for good: random, set when the row is
	// created (BeforeCreate) and never changed by a save. Unlike Id it is not
	// handed out again -- a rebuilt database numbers its inbounds from 1, and
	// one restored from a backup hands the IDs created after that backup to
	// new inbounds -- so a master that adopted this inbound can tell it from
	// an unrelated one that later got the same ID. Named so that it cannot be
	// a sing-box field: everything not taken out in UnmarshalJSON is.
	PanelUid string `json:"panel_uid" form:"-" gorm:"index"`
	// RemoteUid is the PanelUid of the node inbound a replica stands for,
	// paired with RemoteId. Empty on a local inbound, and on a replica adopted
	// before the node reported one (bound on its next refresh).
	RemoteUid string `json:"-" form:"-"`

	Addrs   json.RawMessage `json:"addrs" form:"addrs"`
	OutJson json.RawMessage `json:"out_json" form:"out_json"`
	Options json.RawMessage `json:"-" form:"-"`

	// Traffic cap in bytes over Up+Down; 0 = unlimited (#289). DepleteJob
	// switches the inbound off (Enable) once it is spent. Local inbounds only:
	// a replica's traffic is counted on its node, which can cap it there.
	Volume int64 `json:"volume" form:"volume" gorm:"default:0;not null"`
	// VolumeSet reports that the decoded request named volume. An edit that
	// does not keeps the stored cap, as for Enable -- an older apiv2 caller
	// would otherwise lift it with an unrelated edit.
	VolumeSet bool `json:"-" form:"-" gorm:"-"`

	// Reset policy is panel-only, like volume. NextReset is set by the server
	// so a stale edit cannot replay a reset. ResetSet distinguishes an older
	// caller omitting the policy from one explicitly switching it off.
	AutoReset       bool  `json:"autoReset" gorm:"default:false;not null"`
	ResetDays       int   `json:"resetDays" gorm:"default:0;not null"`
	ResetDayOfMonth int   `json:"resetDayOfMonth" gorm:"default:0;not null"`
	NextReset       int64 `json:"nextReset" gorm:"default:0;not null"`
	ResetSet        bool  `json:"-" gorm:"-"`
	// Only a listener stopped by the quota job may be started unattended.
	// A manual stop can also be over quota, e.g. after lowering the cap.
	DisabledByLimit bool `json:"-" gorm:"default:false;not null"`
	// The host to use when a quota reset has no request or configured
	// domain to take it from. Some protocols have no out_json.server.
	LinkHost string `json:"-" gorm:"default:'';not null"`

	// Bytes counted on this inbound, maintained by the stats flush alone --
	// no save writes them (InboundService.Save omits both columns), so an edit
	// from a form loaded a minute ago cannot write an older count back. A
	// counter on the row rather than a sum over the stats table, which is
	// neither written with traffic history off nor kept past its retention.
	Up   int64 `json:"up" form:"up" gorm:"default:0;not null"`
	Down int64 `json:"down" form:"down" gorm:"default:0;not null"`
}

// Depleted reports whether the inbound has spent its cap. The same comparison
// as a client's (up+down > volume), so the two read alike in the panel.
func (i *Inbound) Depleted() bool {
	return i.Volume > 0 && i.Up+i.Down > i.Volume
}

func (i *Inbound) UnmarshalJSON(data []byte) error {
	var err error
	var raw map[string]interface{}
	if err = json.Unmarshal(data, &raw); err != nil {
		return err
	}

	// Extract fixed fields and store the rest in Options
	if val, exists := raw["id"].(float64); exists {
		i.Id = uint(val)
	}
	delete(raw, "id")
	i.Type, _ = raw["type"].(string)
	delete(raw, "type")
	i.Tag, _ = raw["tag"].(string)
	delete(raw, "tag")

	// Enable. Absent means enabled for a new inbound; Save keeps the stored
	// value for an edit. A script's "true" or 1 is taken as meant; anything
	// that says neither on nor off is refused rather than guessed at. Taken
	// out of raw either way: sing-box rejects the field.
	i.Enable, i.EnableSet = true, false
	if val, exists := raw["enable"]; exists && val != nil {
		enable, ok := parseEnable(val)
		if !ok {
			return fmt.Errorf("inbound %q: enable must be true or false, got %v", i.Tag, val)
		}
		i.Enable, i.EnableSet = enable, true
	}
	delete(raw, "enable")

	// TlsId
	if val, exists := raw["tls_id"].(float64); exists {
		i.TlsId = uint(val)
	}
	delete(raw, "tls_id")
	delete(raw, "tls")
	delete(raw, "users")
	i.RequireClients, _ = raw["require_clients"].(bool)
	delete(raw, "require_clients")

	// NodeId — must be pulled out of raw or it would land in Options and be
	// fed to sing-box, which rejects unknown fields.
	if val, exists := raw["node_id"].(float64); exists && val > 0 {
		nodeId := uint(val)
		i.NodeId = &nodeId
	}
	delete(raw, "node_id")
	// Internal identity is assigned by adoption, not by an API caller.
	delete(raw, "remote_id")
	delete(raw, "remote_uid")
	// Read here so a master can record it from a node's snapshot; a local
	// save overwrites it (InboundService.save), so a caller cannot set it.
	i.PanelUid, _ = raw["panel_uid"].(string)
	delete(raw, "panel_uid")

	// Addrs
	i.Addrs, _ = json.MarshalIndent(raw["addrs"], "", "  ")
	delete(raw, "addrs")

	// OutJson
	i.OutJson, _ = json.MarshalIndent(raw["out_json"], "", "  ")
	delete(raw, "out_json")

	// The traffic cap; up/down are the stats flush's to write and are dropped
	// whatever they hold. All three are panel fields, which sing-box refuses.
	i.Volume, i.VolumeSet = 0, false
	if val, exists := raw["volume"].(float64); exists {
		if val > 0 {
			i.Volume = int64(val)
		}
		i.VolumeSet = true
	}
	delete(raw, "volume")
	delete(raw, "up")
	delete(raw, "down")

	i.AutoReset, i.ResetSet = false, false
	i.ResetDays, i.ResetDayOfMonth, i.NextReset = 0, 0, 0
	if raw["autoReset"] != nil || raw["resetDays"] != nil || raw["resetDayOfMonth"] != nil {
		var policy struct {
			AutoReset       *bool `json:"autoReset"`
			ResetDays       int   `json:"resetDays"`
			ResetDayOfMonth int   `json:"resetDayOfMonth"`
		}
		if err := json.Unmarshal(data, &policy); err != nil {
			return err
		}
		if policy.AutoReset == nil {
			return fmt.Errorf("inbound %q: reset policy requires autoReset", i.Tag)
		}
		i.AutoReset, i.ResetSet = *policy.AutoReset, true
		i.ResetDays, i.ResetDayOfMonth = policy.ResetDays, policy.ResetDayOfMonth
	}
	delete(raw, "autoReset")
	delete(raw, "resetDays")
	delete(raw, "resetDayOfMonth")
	delete(raw, "nextReset")

	// Remaining fields
	i.Options, err = json.MarshalIndent(raw, "", "  ")
	return err
}

// MarshalJSON customizes marshalling
func (i Inbound) MarshalJSON() ([]byte, error) {
	// Combine fixed fields and dynamic fields into one map
	combined := make(map[string]interface{})
	combined["type"] = i.Type
	combined["tag"] = i.Tag
	if i.Tls != nil {
		combined["tls"] = i.Tls.Server
	}

	if i.Options != nil {
		var restFields map[string]json.RawMessage
		if err := json.Unmarshal(i.Options, &restFields); err != nil {
			return nil, err
		}

		for k, v := range restFields {
			combined[k] = v
		}
	}

	return json.Marshal(combined)
}

func (i Inbound) MarshalFull() (*map[string]interface{}, error) {
	combined := make(map[string]interface{})
	combined["id"] = i.Id
	combined["type"] = i.Type
	combined["tag"] = i.Tag
	combined["enable"] = i.Enable
	if i.RequireClients {
		combined["require_clients"] = true
	}
	combined["tls_id"] = i.TlsId
	combined["addrs"] = i.Addrs
	combined["out_json"] = i.OutJson
	combined["volume"] = i.Volume
	combined["up"] = i.Up
	combined["down"] = i.Down
	combined["autoReset"] = i.AutoReset
	combined["resetDays"] = i.ResetDays
	combined["resetDayOfMonth"] = i.ResetDayOfMonth
	combined["nextReset"] = i.NextReset
	combined["panel_uid"] = i.PanelUid
	// Panel shape only — MarshalJSON (sing-box shape) must never carry this.
	if i.NodeId != nil {
		combined["node_id"] = *i.NodeId
	}

	if i.Options != nil {
		var restFields map[string]interface{}
		if err := json.Unmarshal(i.Options, &restFields); err != nil {
			return nil, err
		}

		for k, v := range restFields {
			combined[k] = v
		}
	}
	return &combined, nil
}

// BeforeCreate and AfterCreate keep a deliberate false Enable through an
// INSERT. GORM leaves a zero value out of the INSERT for a column that has a
// default, so creating a disabled inbound -- a new one saved off, a disabled
// one cloned, a node's disabled inbound adopted -- stored it enabled, and read
// the default back into the struct as well.
//
// Only a deliberate one (EnableSet): false is also the zero value, and every
// literal that never mentions enable -- a migration's, a test fixture's -- is
// meant to get the column's default.
//
// BeforeCreate also gives a row without one its PanelUid, on every create
// path: a save, an adoption, a backup import, a migration.
func (i *Inbound) BeforeCreate(tx *gorm.DB) error {
	i.createDisabled = i.EnableSet && !i.Enable
	if i.PanelUid == "" {
		uid, err := NewPanelUid()
		if err != nil {
			return err
		}
		i.PanelUid = uid
	}
	return nil
}

// NewPanelUid returns a fresh random inbound identity.
func NewPanelUid() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (i *Inbound) AfterCreate(tx *gorm.DB) error {
	if !i.createDisabled {
		return nil
	}
	i.createDisabled = false
	i.Enable = false
	return tx.Model(&Inbound{}).Where("id = ?", i.Id).UpdateColumn("enable", false).Error
}

// parseEnable reads an enable flag in the shapes API callers send it: a JSON
// bool, the strings "true"/"false" (any case), or the numbers 1/0. Anything
// else reports false in ok.
func parseEnable(val interface{}) (enable bool, ok bool) {
	switch v := val.(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1":
			return true, true
		case "false", "0":
			return false, true
		}
	case float64:
		switch v {
		case 1:
			return true, true
		case 0:
			return false, true
		}
	}
	return false, false
}
