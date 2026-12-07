package database

import (
	"path/filepath"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
)

// Rows from before the column get an identity; rows that have one keep it.
func TestBackfillInboundUids(t *testing.T) {
	if err := InitDB(filepath.Join(t.TempDir(), "uid.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = CloseDBForTest() })
	old := model.Inbound{Type: "vless", Tag: "old"}
	kept := model.Inbound{Type: "vless", Tag: "kept"}
	for _, row := range []*model.Inbound{&old, &kept} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if kept.PanelUid == "" {
		t.Fatal("BeforeCreate gave no identity")
	}
	if err := db.Model(&model.Inbound{}).Where("id = ?", old.Id).UpdateColumn("panel_uid", "").Error; err != nil {
		t.Fatal(err)
	}
	if err := backfillInboundUids(); err != nil {
		t.Fatal(err)
	}
	var got []model.Inbound
	if err := db.Order("id").Find(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got[0].PanelUid == "" || got[0].PanelUid == kept.PanelUid {
		t.Errorf("old row identity = %q", got[0].PanelUid)
	}
	if got[1].PanelUid != kept.PanelUid {
		t.Errorf("an existing identity changed: %q -> %q", kept.PanelUid, got[1].PanelUid)
	}
}
