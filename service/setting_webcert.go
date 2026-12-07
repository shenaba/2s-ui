package service

import (
	"crypto/tls"
	"fmt"
	"path/filepath"
	"runtime"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/util/common"

	"gorm.io/gorm"
)

// SetWebCert changes the panel's certificate and key paths for
// `sui setting -certFile/-keyFile` (upstream alireza0/s-ui#1356). An empty
// argument keeps the stored value, so either side can be replaced alone.
//
// It is what an admin reaches for when the panel is already down, so it must
// not store a pair web.go refuses to start on: the pair has to end up both set
// or both empty (the rule checkCertPairs holds the settings page to), and a set
// pair has to load. A path is stored absolute: the service resolves a relative
// one against its own working directory, not the shell the command ran in.
//
// The pair is checked even when webNginx or ACME means no restart reads it
// (WebCertPairIgnored says so to the caller): it is stored for the day that
// mode is switched off, and a pair that does not load is no use then either.
func (s *SettingService) SetWebCert(certFile, keyFile string) error {
	cert, err := s.GetCertFile()
	if err != nil {
		return err
	}
	key, err := s.GetKeyFile()
	if err != nil {
		return err
	}
	if certFile != "" {
		if cert, err = s.webCertPath("cert", certFile); err != nil {
			return err
		}
	}
	if keyFile != "" {
		if key, err = s.webCertPath("key", keyFile); err != nil {
			return err
		}
	}
	if (cert == "") != (key == "") {
		return common.NewError("TLS needs both a certificate and a key: set both, or clear both (-clearCert) to serve HTTP")
	}
	if cert != "" {
		if _, err := tls.LoadX509KeyPair(cert, key); err != nil {
			return fmt.Errorf("certificate %s and key %s do not load as a pair: %v", cert, key, err)
		}
	}
	return setWebCertPair(cert, key)
}

// ClearWebCert empties both paths, so the panel serves HTTP from its next
// start: the way back in when a certificate locks the panel out.
func (s *SettingService) ClearWebCert() error {
	return setWebCertPair("", "")
}

// WebCertPairIgnored names the setting that keeps web.go from reading the
// certificate pair at all, or "" when the pair is what decides HTTP or HTTPS.
// It follows web.go's order: a reverse proxy (not on Windows) first, then ACME.
func (s *SettingService) WebCertPairIgnored() (string, error) {
	if runtime.GOOS != "windows" {
		nginx, err := s.GetWebNginx()
		if err != nil {
			return "", err
		}
		if nginx {
			return "webNginx (a reverse proxy terminates TLS; the panel serves HTTP)", nil
		}
	}
	mode, err := s.GetWebCertMode()
	if err != nil {
		return "", err
	}
	if mode == "acme" {
		return "webCertMode=acme (the certificate is issued automatically)", nil
	}
	return "", nil
}

func (s *SettingService) webCertPath(what, path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%s file %s: %v", what, path, err)
	}
	if err := s.fileExists(abs); err != nil {
		return "", fmt.Errorf("%s file %s: %v", what, abs, err)
	}
	return abs, nil
}

// setWebCertPair writes both paths in one transaction: a failure between the
// two writes would otherwise leave exactly the half pair this guards against.
func setWebCertPair(cert, key string) error {
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		if err := upsertSetting(tx, "webCertFile", cert); err != nil {
			return err
		}
		return upsertSetting(tx, "webKeyFile", key)
	})
}
