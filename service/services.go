package service

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util/common"

	C "github.com/sagernet/sing-box/constant"
	"gorm.io/gorm"
)

type ServicesService struct{}

func (s *ServicesService) GetAll() (*[]map[string]interface{}, error) {
	db := database.GetDB()
	services := []model.Service{}
	err := db.Model(model.Service{}).Scan(&services).Error
	if err != nil {
		return nil, err
	}
	var data []map[string]interface{}
	for _, srv := range services {
		srvData := map[string]interface{}{
			"id":     srv.Id,
			"type":   srv.Type,
			"tag":    srv.Tag,
			"tls_id": srv.TlsId,
		}
		if srv.Options != nil {
			var restFields map[string]json.RawMessage
			if err := json.Unmarshal(srv.Options, &restFields); err != nil {
				return nil, err
			}
			for k, v := range restFields {
				srvData[k] = v
			}
		}

		data = append(data, srvData)
	}
	return &data, nil
}

func (s *ServicesService) GetAllConfig(db *gorm.DB) ([]json.RawMessage, error) {
	var servicesJson []json.RawMessage
	var services []*model.Service
	err := db.Model(model.Service{}).Preload("Tls").Order("id").Find(&services).Error
	if err != nil {
		return nil, err
	}
	for _, srv := range services {
		srvJson, err := srv.MarshalJSON()
		if err != nil {
			return nil, err
		}
		servicesJson = append(servicesJson, srvJson)
	}
	return servicesJson, nil
}

func (s *ServicesService) Save(tx *gorm.DB, act string, data json.RawMessage) (bool, error) {
	var err error

	switch act {
	case "new", "edit":
		var srv model.Service
		err = srv.UnmarshalJSON(data)
		if err != nil {
			return false, err
		}
		if act == "new" {
			// An imported ID must not overwrite a referenced service.
			srv.Id = 0
		}
		if _, err := srv.EnsureAPISecret(); err != nil {
			return false, err
		}
		if srv.Type == C.TypeCCM || srv.Type == C.TypeOCM {
			return false, common.NewErrorf("%s service was removed in sing-box 1.14.10", strings.ToUpper(srv.Type))
		}

		if srv.TlsId > 0 {
			err = tx.Model(model.Tls{}).Where("id = ?", srv.TlsId).Find(&srv.Tls).Error
			if err != nil {
				return false, err
			}
		}

		err = tagFree(tx, model.Service{}, "service", srv.Tag, srv.Id)
		if err != nil {
			return false, err
		}

		var old model.Service
		if act == "edit" {
			err = tx.Preload("Tls").Where("id = ?", srv.Id).Find(&old).Error
			if err != nil {
				return false, err
			}
		}
		if act == "edit" && (old.Tag != srv.Tag || old.Type != srv.Type) {
			if _, err = tagUse(tx, "service", old.Tag, true); err != nil {
				return false, err
			}
		}
		err = tx.Save(&srv).Error
		if err != nil {
			return false, err
		}
		if act == "edit" && old.Tag == srv.Tag {
			raw, err := srv.MarshalJSON()
			if err != nil {
				return false, err
			}
			if box := corePtr.GetInstance(); box != nil && sameConfig(old.MarshalJSON, raw) {
				if _, ok := box.Service().Get(srv.Tag); ok {
					return false, nil
				}
			}
			if held, err := checkHeldEdit(tx, "service", srv.Tag); err != nil || held {
				return held, err
			}
		}
		if corePtr.IsRunning() {
			configData, err := srv.MarshalJSON()
			if err != nil {
				return false, err
			}
			// See InboundService.Save.
			if act == "edit" && old.Tag != srv.Tag {
				err = corePtr.RenameService(old.Tag, configData)
			} else {
				err = corePtr.AddService(configData)
			}
			if err != nil {
				return false, err
			}
		}

	case "del":
		var tag string
		err = json.Unmarshal(data, &tag)
		if err != nil {
			return false, err
		}
		if _, err = tagUse(tx, "service", tag, true); err != nil {
			return false, err
		}
		err = tx.Where("tag = ?", tag).Delete(model.Service{}).Error
		if err != nil {
			return false, err
		}
		if corePtr.IsRunning() {
			err = corePtr.RemoveService(tag)
			if err != nil && err != os.ErrInvalid {
				return false, err
			}
		}
	default:
		return false, common.NewErrorf("unknown action: %s", act)
	}
	return false, nil
}

func (s *ServicesService) RestartServices(tx *gorm.DB, ids []uint) error {
	if !corePtr.IsRunning() {
		return nil
	}
	var services []*model.Service
	err := tx.Model(model.Service{}).Preload("Tls").Where("id in ?", ids).Find(&services).Error
	if err != nil {
		return err
	}
	for _, srv := range services {
		// Replaced in place rather than removed first: a certificate that
		// does not load then leaves the old one running (core/managers.go).
		srvConfig, err := srv.MarshalJSON()
		if err != nil {
			return err
		}
		err = corePtr.AddService(srvConfig)
		if err != nil {
			return err
		}
	}
	return nil
}
