package database

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/op/go-logging"
	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/logger"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func restoreFixture(t *testing.T, value string, mutate func(*gorm.DB)) *os.File {
	t.Helper()
	logger.InitLogger(logging.ERROR)
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	path := config.GetDBPath()
	if err := InitDB(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = CloseDBForTest() })
	if err := GetDB().Exec("INSERT INTO settings (key,value) VALUES ('test_restore_marker','original'),('version',?)", config.GetVersion()).Error; err != nil {
		t.Fatal(err)
	}
	raw, err := GetDb("")
	if err != nil {
		t.Fatal(err)
	}
	uploadPath := filepath.Join(filepath.Dir(path), "upload.db")
	if err := os.WriteFile(uploadPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	candidate, err := gorm.Open(sqlite.Open(uploadPath))
	if err != nil {
		t.Fatal(err)
	}
	if err := candidate.Exec("UPDATE settings SET value = ? WHERE key='test_restore_marker'", value).Error; err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(candidate)
	}
	pool, err := candidate.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(uploadPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func assertRestoreMarker(t *testing.T, want string) {
	t.Helper()
	var marker string
	if err := GetDB().Raw("SELECT value FROM settings WHERE key='test_restore_marker'").Scan(&marker).Error; err != nil {
		t.Fatal(err)
	}
	if marker != want {
		t.Fatalf("live database marker = %q, want %q", marker, want)
	}
}

func TestRestoreKeepsOriginalUntilAppStarts(t *testing.T) {
	for _, activated := range []bool{true, false} {
		name := "rollback"
		if activated {
			name = "confirm"
		}
		t.Run(name, func(t *testing.T) {
			f := restoreFixture(t, "candidate", nil)
			if _, err := importDB(f); err != nil {
				t.Fatal(err)
			}
			if _, err := f.Seek(0, 0); err != nil {
				t.Fatal(err)
			}
			if _, err := importDB(f); err == nil || !strings.Contains(err.Error(), "awaiting restart") {
				t.Fatalf("second restore = %v", err)
			}
			_, fallback, _ := restorePaths()
			if _, err := os.Stat(fallback); err != nil || !PendingImport() {
				t.Fatalf("original not preserved until activation: %v", err)
			}
			assertRestoreMarker(t, "candidate")
			startedOriginal := false
			err := RestartWithImportRecovery(func() error {
				if activated {
					return nil
				}
				panic("test start failure")
			}, func() error {
				startedOriginal = true
				assertRestoreMarker(t, "original")
				return nil
			}, func() {})
			if err != nil {
				t.Fatal(err)
			}
			if startedOriginal == activated {
				t.Fatal("original did not restart exactly on candidate failure")
			}
			if _, err := os.Stat(fallback); !os.IsNotExist(err) || PendingImport() {
				t.Fatalf("pending import not resolved: %v", err)
			}
			want := "original"
			if activated {
				want = "candidate"
			}
			assertRestoreMarker(t, want)
		})
	}
}

func TestRestoreRejectsInvalidPanelSettingBeforeSwap(t *testing.T) {
	f := restoreFixture(t, "candidate", func(candidate *gorm.DB) {
		if err := candidate.Exec("INSERT INTO settings (key,value) VALUES ('webPort','invalid')").Error; err != nil {
			t.Fatal(err)
		}
	})
	live := GetDB()
	if _, err := importDB(f); err == nil || !strings.Contains(err.Error(), "webPort") {
		t.Fatalf("expected preflight rejection for webPort, got %v", err)
	}
	if PendingImport() || GetDB() != live {
		t.Fatal("invalid candidate changed live pool or pending state")
	}
	assertRestoreMarker(t, "original")
}

func TestRestoreRecoversWhenInterruptedBetweenRenames(t *testing.T) {
	_ = restoreFixture(t, "candidate", nil)
	path, fallback, marker := restorePaths()
	if pool, err := db.DB(); err != nil {
		t.Fatal(err)
	} else if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("restore"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, fallback); err != nil {
		t.Fatal(err)
	}
	if err := RecoverInterruptedImport(); err != nil {
		t.Fatal(err)
	}
	if PendingImport() {
		t.Fatal("interrupted restore still pending")
	}
	if err := OpenDB(path); err != nil {
		t.Fatal(err)
	}
	assertRestoreMarker(t, "original")
}
