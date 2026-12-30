package service

import (
	"github.com/shenaba/2s-ui/database"
	"gorm.io/gorm"
)

// SetSubCertPaths persists the subscription server's TLS material paths
// (spec §5.7). Called from app start-up after the OpenVPN driver generated
// the self-signed pair, so the very first boot already serves
// https://<ip>:2096/sub/... — Pritunl's importUri force-upgrades http to
// https, so a plaintext sub server is unusable for it. subDomain is
// deliberately left empty: NewTLSConfig validates SNI only when it is set,
// and an IP-hosted client sends no SNI at all.
func (s *SettingService) SetSubCertPaths(crt, key string) error {
	return database.GetDB().Transaction(func(db *gorm.DB) error {
		if err := upsertSetting(db, "subCertFile", crt); err != nil {
			return err
		}
		return upsertSetting(db, "subKeyFile", key)
	})
}
