package database

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/logger"

	"github.com/op/go-logging"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// A file with SQLite's magic and corrupt pages opens without complaint --
// opening reads nothing past the header -- so it used to be moved into place
// as the panel's database (upstream #1358). It has to be refused before that,
// with the operator's own database left as it was.
func TestImportDBRefusesCorruptPages(t *testing.T) {
	logger.InitLogger(logging.ERROR)
	dir := t.TempDir()
	t.Setenv("SUI_DB_FOLDER", dir)
	if err := InitDB(config.GetDBPath()); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	defer CloseDBForTest()
	if err := GetDB().Exec("INSERT INTO settings (key, value) VALUES (?, ?)", "test_marker", "original").Error; err != nil {
		t.Fatalf("seed marker: %v", err)
	}

	corrupt := filepath.Join(dir, "corrupt.db")
	db, err := gorm.Open(sqlite.Open(corrupt), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"PRAGMA page_size = 4096",
		"CREATE TABLE settings (id INTEGER PRIMARY KEY AUTOINCREMENT, key TEXT UNIQUE, value TEXT)",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Enough rows that the table spans several pages.
	for i := 0; i < 200; i++ {
		if err := db.Exec("INSERT INTO settings (key, value) VALUES (?, ?)", "k"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+strings.Repeat("y", i), strings.Repeat("v", 100)).Error; err != nil {
			t.Fatal(err)
		}
	}
	if sqlDB, e := db.DB(); e == nil {
		sqlDB.Close()
	}
	raw, err := os.ReadFile(corrupt)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 4*4096 {
		t.Fatalf("fixture too small to corrupt a data page: %d bytes", len(raw))
	}
	// Page 3 is a b-tree page of the table; its header is overwritten and the
	// file header (what IsSQLiteDB reads) is left intact.
	for i := 0; i < 64; i++ {
		raw[2*4096+i] = 0xff
	}
	if err := os.WriteFile(corrupt, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	f, err := os.Open(corrupt)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, err = ImportDB(f)
	if err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("ImportDB = %v, want the integrity check to refuse the file", err)
	}

	var marker string
	if err := GetDB().Raw("SELECT value FROM settings WHERE key = ?", "test_marker").Scan(&marker).Error; err != nil {
		t.Fatalf("connection pool unusable after a refused import: %v", err)
	}
	if marker != "original" {
		t.Fatalf("the operator's database was replaced: marker = %q", marker)
	}
}
