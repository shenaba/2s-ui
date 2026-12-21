package service

import (
	"encoding/json"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
	"github.com/shenaba/2s-ui/util/common"

	"gorm.io/gorm"
)

type TlsService struct {
	InboundService
	ServicesService
	EndpointService
}

func (s *TlsService) GetAll() ([]model.Tls, error) {
	db := database.GetDB()
	tlsConfig := []model.Tls{}
	err := db.Model(model.Tls{}).Scan(&tlsConfig).Error
	if err != nil {
		return nil, err
	}

	return tlsConfig, nil
}

// Save writes a TLS config. restartCore reports that an endpoint using it is
// one a group depends on, which cannot be swapped in a running core: the
// caller restarts the core after the commit (EndpointService.RestartEndpoints).
func (s *TlsService) Save(tx *gorm.DB, action string, data json.RawMessage, hostname string) (restartCore bool, err error) {
	var applied bool
	return s.save(tx, action, data, hostname, &applied)
}
func (s *TlsService) save(tx *gorm.DB, action string, data json.RawMessage, hostname string, applied *bool) (restartCore bool, err error) {
	switch action {
	case "new", "edit":
		var tls model.Tls
		err = json.Unmarshal(data, &tls)
		if err != nil {
			return false, err
		}
		normalizeServerName(&tls)
		setCertFingerprint(&tls)
		err = tx.Save(&tls).Error
		if err != nil {
			return false, err
		}
		if action == "edit" {
			var inbounds []model.Inbound
			err = tx.Model(model.Inbound{}).Preload("Tls").Where("tls_id = ?", tls.Id).Find(&inbounds).Error
			if err != nil {
				return false, err
			}
			if len(inbounds) > 0 {
				err = s.ClientService.UpdateLinksByInboundChange(tx, &inbounds, hostname, "")
				if err != nil {
					return false, err
				}
				var inboundIds []uint
				for _, inbound := range inbounds {
					inboundIds = append(inboundIds, inbound.Id)
				}
				err = s.InboundService.UpdateOutJsons(tx, inboundIds, hostname)
				if err != nil {
					return false, common.NewError("unable to update out_json of inbounds: ", err.Error())
				}
				*applied = true
				err = s.InboundService.RestartInbounds(tx, inboundIds)
				if err != nil {
					return false, err
				}
			}
			var serviceIds []uint
			err = tx.Model(model.Service{}).Where("tls_id = ?", tls.Id).Pluck("id", &serviceIds).Error
			if err != nil {
				return false, err
			}
			if len(serviceIds) > 0 {
				*applied = true
				err = s.ServicesService.RestartServices(tx, serviceIds)
				if err != nil {
					return false, err
				}
			}
			// Endpoints can reference a TLS config since 1.14, so they have to
			// be restarted on a certificate change like the other two.
			var endpointIds []uint
			err = tx.Model(model.Endpoint{}).Where("tls_id = ?", tls.Id).Pluck("id", &endpointIds).Error
			if err != nil {
				return false, err
			}
			if len(endpointIds) > 0 {
				*applied = true
				restartCore, err = s.EndpointService.RestartEndpoints(tx, endpointIds)
				if err != nil {
					return false, err
				}
			}
		}
	case "del":
		var id uint
		err = json.Unmarshal(data, &id)
		if err != nil {
			return false, err
		}
		var inboundCount int64
		err = tx.Model(model.Inbound{}).Where("tls_id = ?", id).Count(&inboundCount).Error
		if err != nil {
			return false, err
		}
		var serviceCount int64
		err = tx.Model(model.Service{}).Where("tls_id = ?", id).Count(&serviceCount).Error
		if err != nil {
			return false, err
		}
		var endpointCount int64
		err = tx.Model(model.Endpoint{}).Where("tls_id = ?", id).Count(&endpointCount).Error
		if err != nil {
			return false, err
		}
		if inboundCount > 0 || serviceCount > 0 || endpointCount > 0 {
			return false, common.NewError("tls in use")
		}
		err = tx.Where("id = ?", id).Delete(model.Tls{}).Error
		if err != nil {
			return false, err
		}
	}

	return restartCore, nil
}

// normalizeServerName stores the SNI trimmed, or not at all when it is blank.
// It goes into every share link and subscription as stored: a pasted name keeps
// stray spaces the certificate the panel issued for it does not have, and a
// blank one -- SNI switched on and left empty -- became sni= / servername: "".
// The SPA does the same before it saves; this covers apiv2 and every other
// writer. Rows stored before it are read through util.TlsServerName wherever an
// SNI is handed on, so they need no migration.
func normalizeServerName(t *model.Tls) {
	var server map[string]interface{}
	if len(t.Server) == 0 || json.Unmarshal(t.Server, &server) != nil || server == nil {
		return
	}
	if !util.NormalizeTlsServerName(server) {
		return
	}
	if newServer, err := json.MarshalIndent(server, "", "  "); err == nil {
		t.Server = newServer
	}
}

func setCertFingerprint(t *model.Tls) {
	var server map[string]interface{}
	if len(t.Server) > 0 {
		_ = json.Unmarshal(t.Server, &server)
	}

	pin := ""
	isReality := false
	if r, ok := server["reality"].(map[string]interface{}); ok {
		isReality, _ = r["enabled"].(bool)
	}
	if !isReality {
		if certPEM := util.CertPEMFromTLS(server); util.CertIsSelfSigned(certPEM) {
			pin = util.CertPublicKeySha256(certPEM)
		}
	}

	var client map[string]interface{}
	if len(t.Client) > 0 {
		if err := json.Unmarshal(t.Client, &client); err != nil {
			return
		}
	}
	if client == nil {
		client = map[string]interface{}{}
	}

	// client.certificate is left alone either way: it is the CA an OpenConnect
	// or OpenVPN endpoint verifies its server with, and what a subscriber is
	// told to trust is decided in util.addTls, which never ships the stored one.
	if pin != "" {
		client["certificate_public_key_sha256"] = []string{pin}
	} else {
		delete(client, "certificate_public_key_sha256")
	}

	// Server-only fields must never sit in the client config regardless of
	// how they got there (#51).
	util.StripServerTlsFields(client)

	if newClient, err := json.MarshalIndent(client, "", "  "); err == nil {
		t.Client = newClient
	}
}
