package model

import (
	"crypto/rand"
	"encoding/json"
	"strings"
)

type Service struct {
	Id   uint   `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Type string `json:"type" form:"type"`
	Tag  string `json:"tag" form:"tag" gorm:"unique"`

	// Foreign key to tls table
	TlsId uint `json:"tls_id" form:"tls_id"`
	Tls   *Tls `json:"tls" form:"tls" gorm:"foreignKey:TlsId;references:Id"`

	Options json.RawMessage `json:"-" form:"-"`
}

func (i *Service) UnmarshalJSON(data []byte) error {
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

	// TlsId
	if val, exists := raw["tls_id"].(float64); exists {
		i.TlsId = uint(val)
	}
	delete(raw, "tls_id")
	delete(raw, "tls")

	// Remaining fields
	i.Options, err = json.MarshalIndent(raw, "", "  ")
	return err
}

// MarshalJSON customizes marshalling
func (i Service) MarshalJSON() ([]byte, error) {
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

func (i Service) MarshalFull() (*map[string]interface{}, error) {
	combined := make(map[string]interface{})
	combined["id"] = i.Id
	combined["type"] = i.Type
	combined["tag"] = i.Tag
	combined["tls_id"] = i.TlsId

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

// EnsureAPISecret is shared by startup repair and interactive saves. It
// never rotates a configured secret or changes an unrelated service.
func (s *Service) EnsureAPISecret() (bool, error) {
	if s.Type != "api" {
		return false, nil
	}
	var opts map[string]json.RawMessage
	if len(s.Options) > 0 {
		if err := json.Unmarshal(s.Options, &opts); err != nil {
			return false, err
		}
	}
	if opts == nil {
		opts = make(map[string]json.RawMessage)
	}
	var value string
	for k, raw := range opts {
		if strings.EqualFold(k, "secret") {
			if err := json.Unmarshal(raw, &value); err != nil {
				return false, err
			}
			if value != "" {
				return false, nil
			}
			delete(opts, k)
		}
	}
	opts["secret"], _ = json.Marshal(rand.Text())
	raw, err := json.Marshal(opts)
	if err != nil {
		return false, err
	}
	s.Options = raw
	return true, nil
}
