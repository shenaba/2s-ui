package database

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func legacyServicesDB(t *testing.T, services ...model.Service) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "old.db")
	if err := OpenDB(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = CloseDBForTest() })
	if err := db.AutoMigrate(&model.Setting{}, &model.Service{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&services).Error; err != nil {
		t.Fatal(err)
	}
	return path
}

func serviceRows(t *testing.T, conn *gorm.DB) []model.Service {
	t.Helper()
	var rows []model.Service
	if err := conn.Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func serviceBackups(t *testing.T, path string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(filepath.Dir(path), "s-ui-before-ccm-ocm-*.db"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestMigrateRemovedServices(t *testing.T) {
	// The implicit tag is the old position "1", not the row ID. Letting
	// it shift to "0" would conflict with the explicitly tagged API.
	old := []model.Service{
		{Id: 2, Type: "ccm", Tag: "legacy", Options: json.RawMessage(`{"users":[{"name":"test","token":"old"}]}`)},
		{Id: 6, Type: "oom-killer", Options: json.RawMessage(`{"memory_limit":"2048mb"}`)},
		{Id: 8, Type: "api", Tag: "0", Options: json.RawMessage(`{"listen":"127.0.0.1","secret":"preserve"}`)},
		{Id: 13, Type: "ocm", Tag: "old-ocm"},
	}
	path := legacyServicesDB(t, old...)
	if err := CloseDBForTest(); err != nil {
		t.Fatal(err)
	}
	want := []model.Service{old[1], old[2]}
	want[0].Tag = "1"
	for i := range 2 {
		if err := InitDB(path); err != nil {
			t.Fatal(err)
		}
		if got := serviceRows(t, db); !reflect.DeepEqual(got, want) {
			t.Fatalf("start %d: unexpected surviving services: %+v", i+1, got)
		}
		if err := CloseDBForTest(); err != nil {
			t.Fatal(err)
		}
	}
	files := serviceBackups(t, path)
	if len(files) != 1 {
		t.Fatalf("want a single backup, got %v", files)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(files[0])
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("want a private backup, got %v, %v", info, err)
		}
	}
	backup, err := gorm.Open(sqlite.Open(files[0]+"?mode=ro"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := backup.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := quickCheck(backup); err != nil {
		t.Fatal(err)
	}
	if got := serviceRows(t, backup); !reflect.DeepEqual(got, old) {
		t.Fatalf("backup did not retain the original services: %+v", got)
	}
	var flags int64
	if err := backup.Model(&model.Setting{}).Where("key = ?", MigratedRemovedServicesKey).Count(&flags).Error; err != nil || flags != 0 {
		t.Fatalf("backup should predate the migration: %d, %v", flags, err)
	}
}

func TestRemovedServicesMigrationDoesNotTouchOtherDatabases(t *testing.T) {
	path := legacyServicesDB(t, model.Service{Type: "resolved"}, model.Service{Type: "unknown", Tag: "other"})
	before := serviceRows(t, db)
	if err := migrateRemovedServices(path); err != nil {
		t.Fatal(err)
	}
	if got := serviceRows(t, db); !reflect.DeepEqual(got, before) || len(serviceBackups(t, path)) != 0 {
		t.Errorf("unexpected backup or changed rows: %+v", got)
	}
}

func TestRemovedServicesMigrationHonorsExplicitTags(t *testing.T) {
	path := legacyServicesDB(t,
		model.Service{Type: "ocm", Tag: "old"},
		model.Service{Type: "resolved"},
		model.Service{Type: "api", Tag: "1"},
		model.Service{Type: "unknown", Tag: "4"},
	)
	if err := migrateRemovedServices(path); err != nil {
		t.Fatal(err)
	}
	got := serviceRows(t, db)
	if len(got) != 3 || got[0].Tag != "5" || got[1].Tag != "1" || got[2].Tag != "4" {
		t.Fatalf("expected an unused fallback tag and unchanged explicit tags, got %+v", got)
	}
}

func TestRemovedServicesMigrationFailureIsRetryable(t *testing.T) {
	path := legacyServicesDB(t, model.Service{Type: "ocm", Tag: "old"}, model.Service{Type: "resolved"})
	before := serviceRows(t, db)
	checkUnchanged := func() {
		t.Helper()
		if got := serviceRows(t, db); !reflect.DeepEqual(got, before) {
			t.Fatalf("failed migration changed the services: %+v", got)
		}
		var count int64
		if err := db.Model(&model.Setting{}).Where("key = ?", MigratedRemovedServicesKey).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("unexpected migration flag: %d, %v", count, err)
		}
	}
	if err := migrateRemovedServices(filepath.Join(filepath.Dir(path), "missing", "old.db")); err == nil {
		t.Fatal("migration succeeded without a backup directory")
	}
	checkUnchanged()
	// Fail the final write, after both the tag change and the deletion.
	if err := db.Exec("CREATE TRIGGER fail_flag BEFORE INSERT ON settings BEGIN SELECT RAISE(ABORT, 'failed'); END").Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateRemovedServices(path); err == nil {
		t.Fatal("migration succeeded despite a failed marker write")
	}
	checkUnchanged()
	if err := db.Exec("DROP TRIGGER fail_flag").Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateRemovedServices(path); err != nil {
		t.Fatal(err)
	}
	if got := serviceRows(t, db); len(got) != 1 || got[0].Tag != "1" {
		t.Fatalf("failed retry: %+v", got)
	}
}

func TestMissingAPISecretBackfilledOnce(t *testing.T) {
	path := legacyServicesDB(t, model.Service{Type: "api", Tag: "panelAPI", Options: json.RawMessage(`{"listen":"127.0.0.1","secret":""}`)})
	var saved string
	for i := 0; i < 2; i++ {
		if err := CloseDBForTest(); err != nil {
			t.Fatal(err)
		}
		if err := InitDB(path); err != nil {
			t.Fatal(err)
		}
		var options map[string]string
		if err := json.Unmarshal(serviceRows(t, db)[0].Options, &options); err != nil {
			t.Fatal(err)
		}
		if options["listen"] != "127.0.0.1" || options["secret"] == "" || (i == 1 && options["secret"] != saved) {
			t.Fatal("secret missing, rotated, or listen changed")
		}
		saved = options["secret"]
	}
}
