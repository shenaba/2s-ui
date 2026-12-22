package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestNewOutboundAlwaysGetsANewID(t *testing.T) {
	s := maintenanceEnv(t)
	if err := s.SetMaintenance(true); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	orig := model.Outbound{Tag: "original", Type: "direct"}
	if err := db.Create(&orig).Error; err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`{"id":%d,"type":"direct","tag":"imported"}`, orig.Id)
	if err := save(t, s, "outbounds", "new", data); err != nil {
		t.Fatal(err)
	}
	var saved, retained model.Outbound
	if err := db.Where("tag = ?", "imported").First(&saved).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&retained, orig.Id).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Id == orig.Id || retained.Tag != orig.Tag {
		t.Fatalf("import did not preserve original row: got %+v and %+v", saved, retained)
	}
}

func TestSaveReportsCommitFailureWithoutPublishing(t *testing.T) {
	s := maintenanceEnv(t)
	db := database.GetDB()
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	// A deferred constraint makes INSERT succeed, then makes COMMIT fail.
	for _, sql := range []string{
		"PRAGMA foreign_keys = ON",
		"CREATE TABLE batch_save_parent (id INTEGER PRIMARY KEY)",
		"CREATE TABLE batch_save_child (parent_id INTEGER REFERENCES batch_save_parent(id) DEFERRABLE INITIALLY DEFERRED)",
		"CREATE TRIGGER batch_save_test AFTER INSERT ON changes BEGIN INSERT INTO batch_save_child VALUES (1); END",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	before := lastUpdateSeq.Load()
	result, err := s.Save("outbounds", "new", []byte(`{"type":"direct","tag":"failed-save"}`), "", "test", "localhost", "")
	if result != nil || err == nil || !strings.Contains(err.Error(), "commit outbounds") {
		t.Fatalf("got result %v and error %v, want commit error only", result, err)
	}
	if got := lastUpdateSeq.Load(); got != before {
		t.Fatalf("published failed save: sequence %d -> %d", before, got)
	}
	var count int64
	if err := db.Model(&model.Outbound{}).Where("tag = ?", "failed-save").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("failed save left %d rows, count error %v", count, err)
	}
}
