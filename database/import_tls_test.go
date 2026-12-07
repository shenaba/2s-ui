package database

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"

	"github.com/op/go-logging"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// writeKeyPair writes a self-signed certificate and its key into dir.
func writeKeyPair(t *testing.T, dir string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "panel.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDer, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDer}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// candidateWith writes a database holding only the given settings.
func candidateWith(t *testing.T, settings map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "candidate.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.Setting{}); err != nil {
		t.Fatal(err)
	}
	for k, v := range settings {
		if err := db.Create(&model.Setting{Key: k, Value: v}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if sqlDB, e := db.DB(); e == nil {
		sqlDB.Close()
	}
	return path
}

func settingsIn(t *testing.T, path string) map[string]string {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if sqlDB, e := db.DB(); e == nil {
			sqlDB.Close()
		}
	}()
	var rows []model.Setting
	if err := db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range rows {
		out[r.Key] = r.Value
	}
	return out
}

func TestClearUnusableTLS(t *testing.T) {
	logger.InitLogger(logging.ERROR)
	certPath, keyPath := writeKeyPair(t, t.TempDir())
	missing := filepath.Join(t.TempDir(), "gone.pem")

	cases := []struct {
		name     string
		settings map[string]string
		cleared  []string
	}{
		{
			name: "a pair this server cannot load is cleared, a loadable one kept",
			settings: map[string]string{
				"webCertFile": missing, "webKeyFile": missing,
				"subCertFile": certPath, "subKeyFile": keyPath,
				"webDomain": "panel.example.com",
			},
			cleared: []string{"webCertFile", "webKeyFile"},
		},
		{
			name: "a half-set pair is cleared",
			settings: map[string]string{
				"webCertFile": certPath, "webKeyFile": "",
				"subCertFile": "", "subKeyFile": keyPath,
			},
			cleared: []string{"webCertFile", "webKeyFile", "subCertFile", "subKeyFile"},
		},
		{
			name: "a pair the server does not read under ACME is left alone",
			settings: map[string]string{
				"webCertFile": missing, "webKeyFile": missing, "webCertMode": "acme",
			},
		},
		{
			name:     "no certificate at all is nothing to clear",
			settings: map[string]string{"webCertFile": "", "webKeyFile": ""},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := candidateWith(t, tc.settings)
			cleared, err := clearUnusableTLS(path)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(cleared, tc.cleared) {
				t.Fatalf("cleared = %v, want %v", cleared, tc.cleared)
			}
			after := settingsIn(t, path)
			for k, v := range tc.settings {
				want := v
				if slices.Contains(tc.cleared, k) {
					want = ""
				}
				if after[k] != want {
					t.Errorf("%s = %q, want %q", k, after[k], want)
				}
			}
		})
	}
}

// Behind the proxy the panel serves plain HTTP and nginx holds the paths:
// clearing them would only break the vhost the restore is about to rebuild.
func TestClearUnusableTLSLeavesTheNginxSideAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the nginx mode does not exist on Windows")
	}
	missing := filepath.Join(t.TempDir(), "gone.pem")
	path := candidateWith(t, map[string]string{
		"webCertFile": missing, "webKeyFile": missing, "webNginx": "true",
	})
	cleared, err := clearUnusableTLS(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cleared) != 0 {
		t.Fatalf("cleared = %v, want nothing", cleared)
	}
}

func TestClearUnusableTLSWithoutASettingsTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE other (id INTEGER)").Error; err != nil {
		t.Fatal(err)
	}
	if sqlDB, e := db.DB(); e == nil {
		sqlDB.Close()
	}
	if cleared, err := clearUnusableTLS(path); err != nil || cleared != nil {
		t.Fatalf("clearUnusableTLS = %v, %v; want nothing and no error", cleared, err)
	}
}
