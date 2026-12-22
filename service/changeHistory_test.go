package service

import (
	"testing"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/gorm"
)

func TestChangeHistoryRecordingDoesNotControlConfigInvalidation(t *testing.T) {
	s := stampEnv(t)
	oldTimestamp, oldSequence := lastUpdate.Load(), lastUpdateSeq.Load()
	t.Cleanup(func() {
		// Settings saves nudge the existing async subscription refresher.
		// Let its empty-settings read finish before the fixture closes SQLite.
		deadline := time.Now().Add(5 * time.Second)
		for excludePkgRefreshing() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		lastUpdate.Store(oldTimestamp)
		lastUpdateSeq.Store(oldSequence)
	})

	save := func(data string) {
		t.Helper()
		if _, err := s.Save("settings", "set", []byte(data), "", "admin", "localhost", ""); err != nil {
			t.Fatal(err)
		}
	}
	assertEntries := func(want int) {
		t.Helper()
		if got := len(s.GetChanges("", "", "20")); got != want {
			t.Fatalf("logged %d changes, want %d", got, want)
		}
	}

	db := database.GetDB()
	// A not-yet-initialized settings row must not make upgrade recordings stop.
	if err := db.Transaction(func(tx *gorm.DB) error {
		return writeChanges(tx, model.Changes{DateTime: time.Now().Unix(), Actor: "NodeSync", Key: "inbounds", Action: "edit"})
	}); err != nil {
		t.Fatal(err)
	}
	assertEntries(1)

	save(`{"changesLog":"false"}`)
	assertEntries(1) // disabling is not destructive
	before := lastUpdateSeq.Load()
	// Simulate a later configuration save while recording is disabled.
	save(`{"changesAge":"7"}`)
	if lastUpdateSeq.Load() <= before {
		t.Fatal("disabling the audit log stopped configuration invalidation")
	}
	if got, err := changeHistorySetting(db, changesAgeKey); err != nil || got != "7" {
		t.Fatalf("new retention policy not saved: %q, %v", got, err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return writeChanges(tx, model.Changes{DateTime: time.Now().Unix(), Actor: "DepleteJob", Key: "clients", Action: "disable"})
	}); err != nil {
		t.Fatal(err)
	}
	assertEntries(1)
	save(`{"changesLog":"true"}`)
	assertEntries(2)
}

func TestChangeHistoryRetentionAndClearStayScopedToHistory(t *testing.T) {
	s := stampEnv(t)
	db := database.GetDB()
	now := time.Unix(2_000_000_000, 0)
	history := []model.Changes{
		{DateTime: now.Add(-8 * 24 * time.Hour).Unix(), Actor: "test", Key: "settings", Action: "set"},
		{DateTime: now.Add(-7 * 24 * time.Hour).Unix(), Actor: "test", Key: "settings", Action: "set"},
		{DateTime: now.Unix(), Actor: "test", Key: "settings", Action: "set"},
	}
	if err := db.Create(&history).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.PruneChangeHistory(now); err != nil {
		t.Fatal(err)
	}
	if got := len(s.GetChanges("", "", "20")); got != 3 {
		t.Fatalf("the default retention pruned history: got %d rows", got)
	}

	set := func(data string) error {
		return db.Transaction(func(tx *gorm.DB) error { return s.SettingService.Save(tx, []byte(data)) })
	}
	for _, invalid := range []string{`{"changesAge":"-1"}`, `{"changesAge":"1.5"}`, `{"changesAge":"99999999999"}`, `{"changesLog":"maybe"}`} {
		if err := set(invalid); err == nil {
			t.Fatalf("accepted invalid policy %s", invalid)
		}
	}
	if err := set(`{"changesAge":"7","changesLog":"false"}`); err != nil {
		t.Fatal(err)
	}
	before := lastUpdateSeq.Load()
	if err := s.PruneChangeHistory(now); err != nil {
		t.Fatal(err)
	}
	rows := s.GetChanges("", "", "20")
	if len(rows) != 2 || rows[1].Id != history[1].Id {
		t.Fatalf("retention removed wrong rows: %+v", rows)
	}
	if err := s.ClearChangeHistory(); err != nil {
		t.Fatal(err)
	}
	if got := s.GetChanges("", "", "20"); len(got) != 0 {
		t.Fatalf("clear left history: %+v", got)
	}
	if lastUpdateSeq.Load() != before {
		t.Fatal("history-only housekeeping changed the config stamp")
	}
	if got, err := changeHistorySetting(db, changesAgeKey); err != nil || got != "7" {
		t.Fatalf("clear disturbed settings: %q, %v", got, err)
	}
	var direct model.Outbound
	if err := db.Where("tag = ?", "direct").Take(&direct).Error; err != nil {
		t.Fatalf("clear disturbed an outbound: %v", err)
	}
}
