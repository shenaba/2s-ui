package model

import (
	"encoding/json"
)

type Endpoint struct {
	Id   uint   `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Type string `json:"type" form:"type"`
	Tag  string `json:"tag" form:"tag" gorm:"unique"`

	// Foreign key to tls table. Only the endpoint types that terminate or
	// present TLS themselves use it; see projectEndpointTLS.
	TlsId uint `json:"tls_id" form:"tls_id"`
	Tls   *Tls `json:"tls" form:"tls" gorm:"foreignKey:TlsId;references:Id"`

	Options json.RawMessage `json:"-" form:"-"`
	Ext     json.RawMessage `json:"ext" form:"ext"`
}

func (o *Endpoint) UnmarshalJSON(data []byte) error {
	var err error
	var raw map[string]interface{}
	if err = json.Unmarshal(data, &raw); err != nil {
		return err
	}

	// Extract fixed fields and store the rest in Options
	if val, exists := raw["id"].(float64); exists {
		o.Id = uint(val)
	}
	delete(raw, "id")
	o.Type, _ = raw["type"].(string)
	delete(raw, "type")
	o.Tag, _ = raw["tag"].(string)
	delete(raw, "tag")
	if val, exists := raw["tls_id"].(float64); exists {
		o.TlsId = uint(val)
	}
	delete(raw, "tls_id")
	// Endpoint types with protocol-specific TLS accept inline material in
	// sing-box JSON and imported OpenVPN profiles. Keep that object alongside
	// other options, not in the database association. A chosen panel TLS
	// template still takes precedence in MarshalJSON.
	switch o.Type {
	case "openconnect", "openvpn-client", "openvpn-server":
		if _, ok := raw["tls"].(map[string]interface{}); !ok {
			delete(raw, "tls")
		}
	default:
		delete(raw, "tls")
	}
	// The import drawer asks for a template when only the trust anchor
	// is missing. Remember that intent across reads and restarts. Previously
	// saved endpoints keep the full-template replacement behavior.
	if o.Id == 0 && o.Type == "openvpn-client" && o.TlsId != 0 && raw["mode"] != "static_key" {
		if inline, ok := raw["tls"].(map[string]any); ok && len(inline) > 0 && !hasVPNTrust(inline) {
			ext, _ := raw["ext"].(map[string]any)
			if ext == nil {
				ext = make(map[string]any)
			}
			ext["supplement_tls"] = true
			raw["ext"] = ext
		}
	}
	o.Ext, _ = json.MarshalIndent(raw["ext"], "", "  ")
	delete(raw, "ext")

	// Remaining fields
	o.Options, err = json.MarshalIndent(raw, "", "  ")
	return err
}

// MarshalJSON customizes marshalling
func (o Endpoint) MarshalJSON() ([]byte, error) {
	// Combine fixed fields and dynamic fields into one map
	combined := make(map[string]interface{})
	switch o.Type {
	case "warp":
		combined["type"] = "wireguard"
	default:
		combined["type"] = o.Type
	}
	combined["tag"] = o.Tag

	if o.Options != nil {
		var restFields map[string]json.RawMessage
		if err := json.Unmarshal(o.Options, &restFields); err != nil {
			return nil, err
		}

		for k, v := range restFields {
			combined[k] = v
		}
	}

	// A referenced TLS config is the explicit choice, so it replaces whatever
	// TLS fields the endpoint carries inline rather than losing to them.
	//
	// Only when it has something to replace them with. A config that projects
	// to nothing -- an openvpn-server pointed at a client-only config, or one
	// whose every field this endpoint type has no equivalent for -- must not
	// take the inline block down with it: that would hand sing-box an endpoint
	// with no TLS at all and no way to tell it was meant to have some. Leaving
	// the inline block is either right or loudly wrong; deleting it is quietly
	// wrong.
	if o.Tls != nil {
		projected, err := projectEndpointTLS(o.Type, o.Tls)
		if err != nil {
			return nil, err
		}
		if projected != nil {
			var policy struct {
				Supplement bool `json:"supplement_tls"`
			}
			if inline, ok := combined["tls"].(json.RawMessage); ok && o.Type == "openvpn-client" && json.Unmarshal(o.Ext, &policy) == nil && policy.Supplement {
				projected, err = mergeImportedVPNClientTLS(inline, projected)
				if err != nil {
					return nil, err
				}
			}
			combined["tls"] = projected
		}
	}

	return json.Marshal(combined)
}
