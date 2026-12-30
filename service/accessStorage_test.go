package service

import (
	"os"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/internal/accesshistory"
)

func TestAccessDiskPolicy(t *testing.T) {
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	installSessionsDB(t)
	resetAccessHistory(t)
	StartAccessHistory()
	t.Cleanup(func() { StopAccessHistory(); StartAccessHistory() })
	save := func(body string) {
		t.Helper()
		if err := (&SettingService{}).Save(database.GetDB(), []byte(body)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := refreshAccessHistory(); err != nil {
			t.Fatal(err)
		}
	}
	absent := func() {
		t.Helper()
		if _, err := os.Stat(historyPath()); !os.IsNotExist(err) {
			t.Fatalf("unexpected history file: %v", err)
		}
	}
	if _, err := (&SettingService{}).GetAllSetting(); err != nil {
		t.Fatal(err)
	}
	if err := (&SettingService{}).Save(database.GetDB(), []byte(`{"accessHistoryDisk":"yes"}`)); err == nil {
		t.Fatal("accepted invalid opt-in")
	}
	save(`{"accessHistory":"true"}`)
	localHistory.Add(accesshistory.Record{User: "memory"})
	absent()
	save(`{"accessHistoryDisk":"true"}`)
	if historyDisk == nil {
		t.Fatal("disk queue not attached")
	}
	historyDisk.Queue.Add(accesshistory.Record{User: "retained"})
	StopAccessHistory()
	if _, _, err := refreshAccessHistory(); err != nil || historyDisk != nil {
		t.Fatalf("background tick reopened store after stop: %v", err)
	}
	StartAccessHistory()
	got, err := (&NodeService{}).AccessRecords(accesshistory.Filter{}, false)
	if err != nil || got.Total != 1 || got.Items[0].User != "retained" {
		t.Fatalf("wrong records after restart: %+v %v", got, err)
	}
	save(`{"accessHistoryDisk":"false"}`)
	absent()
	if got, err := queryHistory(accesshistory.Filter{}); err != nil || got.Total != 0 {
		t.Fatalf("unexpected memory records: %+v %v", got, err)
	}
	save(`{"accessHistoryDisk":"true"}`)
	historyDisk.Queue.Add(accesshistory.Record{User: "discard"})
	save(`{"trafficAge":"0"}`)
	absent()
	save(`{"trafficAge":"1"}`)
	got, err = queryHistory(accesshistory.Filter{})
	if err != nil || got.Total != 0 {
		t.Fatalf("opt-out restored stale records: %+v %v", got, err)
	}
	save(`{"accessHistory":"false"}`)
	absent()
}
