package app

import (
	"github.com/shenaba/2s-ui/service"
	"github.com/shenaba/2s-ui/service/openvpn"
)

// ensureSubTLS generates the subscription port's self-signed certificate the
// first time it is needed and persists its paths (spec §5.7). An operator who
// configured their own material is left alone. subDomain is never touched
// here: it must stay empty for IP-based Pritunl access.
func ensureSubTLS(s *service.SettingService) error {
	allSetting, err := s.GetAllSetting()
	if err != nil {
		return err
	}
	if (*allSetting)["subCertFile"] != "" || (*allSetting)["subKeyFile"] != "" {
		return nil
	}
	crt, key, err := openvpn.EnsureSubTLS()
	if err != nil {
		return err
	}
	return s.SetSubCertPaths(crt, key)
}
