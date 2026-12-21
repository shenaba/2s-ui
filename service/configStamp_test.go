package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

// stampEnv is a panel in maintenance, so a config save queues a restart that
// does nothing. The queued restart runs on its own goroutine: wait for it
// before maintenanceEnv's cleanup takes the switch and the core away under it.
func stampEnv(t *testing.T) *ConfigService {
	t.Helper()
	s := maintenanceEnv(t)
	maintenanceMode.Store(true)
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for restartQueued.Load() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	})
	return s
}

// A page saves the whole base config as it holds it. One that went stale --
// open across a restore, or in another tab while this one saved -- must not
// write its old config back (upstream #1374).
func TestAConfigSaveFromAStalePageIsRefused(t *testing.T) {
	s := stampEnv(t)
	// A running panel always has the row: GetAllSetting seeds it at start.
	if err := s.SettingService.SetConfig(`{"log":{"level":"info"}}`); err != nil {
		t.Fatal(err)
	}

	loaded, err := s.SettingService.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	stamp := ConfigStamp(loaded)

	// Another page saves first.
	if _, err := s.Save("config", "set", []byte(`{"log":{"level":"warn"}}`), "", "test", "localhost", stamp); err != nil {
		t.Fatalf("save from the current page: %v", err)
	}
	// The first page still holds the stamp of what it loaded.
	_, err = s.Save("config", "set", []byte(`{"log":{"level":"debug"}}`), "", "test", "localhost", stamp)
	if !errors.Is(err, ErrConfigChanged) {
		t.Fatalf("save from the stale page = %v, want ErrConfigChanged", err)
	}
	stored, _ := s.SettingService.GetConfig()
	if ConfigStamp(stored) == stamp || !strings.Contains(stored, `"warn"`) {
		t.Fatalf("stored config = %s, want the first save's", stored)
	}

	// The stamp the payload now carries is the one that is accepted.
	if _, err := s.Save("config", "set", []byte(`{"log":{"level":"error"}}`), "", "test", "localhost", ConfigStamp(stored)); err != nil {
		t.Fatalf("save from a page that reloaded: %v", err)
	}
	// No stamp at all is a caller that predates it: not checked.
	if _, err := s.Save("config", "set", []byte(`{"log":{"level":"info"}}`), "", "test", "localhost", ""); err != nil {
		t.Fatalf("save without a stamp: %v", err)
	}
}

// Before anything saved it, the read side serves the default config; the
// check has to stamp the same thing or the first save is always refused.
func TestTheFirstConfigSaveIsJudgedAgainstTheDefault(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		legacy     bool
	}{
		{"fresh", hardenedRoutingConfig, false},
		{"legacy", defaultConfig, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := stampEnv(t)
			db := database.GetDB()
			if err := db.Where("key = ?", "config").Delete(&model.Setting{}).Error; err != nil {
				t.Fatal(err)
			}
			if tc.legacy {
				if err := db.Where("key = ?", database.RoutingDefaultsProfileKey).Delete(&model.Setting{}).Error; err != nil {
					t.Fatal(err)
				}
			}
			served, err := s.SettingService.GetConfig()
			if err != nil || served != tc.want {
				t.Fatalf("served config differs from expected default: %v", err)
			}
			original := ConfigStamp(served)
			if _, err := s.Save("config", "set", []byte(`{"log":{"level":"warn"}}`), "", "test", "localhost", original); err != nil {
				t.Fatalf("first save: %v", err)
			}
			var stored model.Setting
			if err := db.Where("key = ?", "config").First(&stored).Error; err != nil || !strings.Contains(stored.Value, `"warn"`) {
				t.Fatalf("first save did not persist the new config: %v", err)
			}
			if _, err := s.Save("config", "set", []byte(`{"log":{"level":"error"}}`), "", "test", "localhost", original); !errors.Is(err, ErrConfigChanged) {
				t.Fatalf("save from before the first write = %v, want ErrConfigChanged", err)
			}
		})
	}
}

// Every page open when the process started was loaded from an earlier one,
// whose data a restore may have replaced: the first read reports a change
// whatever the page's stamp says.
func TestTheFirstChangeGateReadAfterStartReportsAChange(t *testing.T) {
	previous := lastUpdate.Load()
	t.Cleanup(func() { lastUpdate.Store(previous) })
	lastUpdate.Store(0)

	cs := &ConfigService{}
	changed, err := cs.CheckChanges("9999999999")
	if err != nil || !changed {
		t.Fatalf("first read = %v, %v; want a change", changed, err)
	}
	if lastUpdate.Load() == 0 {
		t.Fatal("the first read left no stamp behind")
	}
	changed, err = cs.CheckChanges("9999999999")
	if err != nil || changed {
		t.Fatalf("a page newer than the stamp = %v, %v; want no change", changed, err)
	}
}
