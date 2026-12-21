package service

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/gorm"
)

func newResetDB(t *testing.T) *ClientService {
	t.Helper()
	if err := database.InitDB(filepath.Join(t.TempDir(), "reset.db")); err != nil {
		t.Fatalf("init db: %v", err)
	}
	t.Cleanup(func() {
		if err := database.CloseDBForTest(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})
	return &ClientService{}
}

func seedClient(t *testing.T, c *model.Client) {
	t.Helper()
	if c.Config == nil {
		c.Config = json.RawMessage(`{}`)
	}
	if c.Inbounds == nil {
		c.Inbounds = json.RawMessage(`[]`)
	}
	if c.Links == nil {
		c.Links = json.RawMessage(`[]`)
	}
	if err := database.GetDB().Create(c).Error; err != nil {
		t.Fatalf("seed client %q: %v", c.Name, err)
	}
}

// reset_days is a period, and zero is not one. A client with auto_reset on and
// reset_days zero got NextReset = dt, which matches again on the very next tick
// -- so its counters were wiped every minute and its volume quota could never
// be reached.
func TestResetClientsIgnoresAZeroPeriod(t *testing.T) {
	svc := newResetDB(t)
	now := time.Now().Unix()

	seedClient(t, &model.Client{
		Enable: true, Name: "no-period",
		AutoReset: true, ResetDays: 0,
		NextReset: now - 60,
		Up:        500, Down: 500, Volume: 1000,
	})
	seedClient(t, &model.Client{
		Enable: true, Name: "weekly",
		AutoReset: true, ResetDays: 7,
		NextReset: now - 60,
		Up:        500, Down: 500, Volume: 1000,
	})

	db := database.GetDB()
	tx := db.Begin()
	if _, _, _, err := svc.ResetClients(tx, now, time.UTC); err != nil {
		tx.Rollback()
		t.Fatalf("ResetClients: %v", err)
	}
	tx.Commit()

	var zero, weekly model.Client
	if err := db.Where("name = ?", "no-period").First(&zero).Error; err != nil {
		t.Fatalf("read back: %v", err)
	}
	if err := db.Where("name = ?", "weekly").First(&weekly).Error; err != nil {
		t.Fatalf("read back: %v", err)
	}

	if zero.Up != 500 || zero.Down != 500 {
		t.Errorf("a zero period must not reset the counters, got up=%d down=%d", zero.Up, zero.Down)
	}
	if weekly.Up != 0 || weekly.Down != 0 {
		t.Errorf("a real period must still reset, got up=%d down=%d", weekly.Up, weekly.Down)
	}
	if weekly.NextReset <= now {
		t.Errorf("next_reset = %d, want it moved past %d", weekly.NextReset, now)
	}
}

// A delay-start client with a zero period had its expiry set to the moment it
// sent its first byte, killing it outright.
func TestResetClientsDoesNotExpireAZeroPeriodDelayStart(t *testing.T) {
	svc := newResetDB(t)
	now := time.Now().Unix()

	seedClient(t, &model.Client{
		Enable: true, Name: "delayed",
		DelayStart: true, AutoReset: false, ResetDays: 0,
		Up: 1, Down: 1,
	})

	db := database.GetDB()
	tx := db.Begin()
	if _, _, _, err := svc.ResetClients(tx, now, time.UTC); err != nil {
		tx.Rollback()
		t.Fatalf("ResetClients: %v", err)
	}
	tx.Commit()

	var c model.Client
	if err := db.Where("name = ?", "delayed").First(&c).Error; err != nil {
		t.Fatalf("read back: %v", err)
	}
	if c.Expiry != 0 {
		t.Errorf("expiry = %d, want it left unset rather than set to now", c.Expiry)
	}
	// The client has started, so the flag clears. This used to assert the
	// opposite, and a row left delayed forever is exactly what the first-use
	// step no longer allows to exist.
	if c.DelayStart {
		t.Error("delay_start should clear on first use")
	}
}

// The Obj column is json.RawMessage. Built by concatenation, a name holding a
// quote or a backslash wrote invalid JSON into the changes log.
func TestChangeObjNameIsValidJSON(t *testing.T) {
	for _, name := range []string{
		"plain",
		`quo"ted`,
		`back\slash`,
		"new\nline",
		"表情 🙂",
		`{"not":"an object"}`,
		"",
	} {
		raw := changeObjName(name)
		var got string
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Errorf("name %q encoded to invalid JSON %s: %v", name, raw, err)
			continue
		}
		if got != name {
			t.Errorf("name %q round-tripped to %q", name, got)
		}
	}
}

// The global reset updates users in place instead of restarting the core, so it
// has to report the inbounds whose user lists changed: those of the clients it
// re-enabled, and only those. A client that merely had traffic is already in
// its inbounds' user lists.
func TestResetAllClientsTrafficReturnsReenabledInbounds(t *testing.T) {
	svc := newResetDB(t)
	seedClient(t, &model.Client{Enable: true, Name: "depleted", Up: 10, Down: 10, Inbounds: json.RawMessage(`[1,2]`)})
	seedClient(t, &model.Client{Enable: true, Name: "active", Up: 5, Inbounds: json.RawMessage(`[3]`)})
	seedClient(t, &model.Client{Enable: true, Name: "idle", Inbounds: json.RawMessage(`[4]`)})
	seedClient(t, &model.Client{Name: "manual", Up: 8, Inbounds: json.RawMessage(`[5]`)})
	seedClient(t, &model.Client{Name: "expired", DisabledByQuota: true, Expiry: time.Now().Unix() - 60, Up: 9, Inbounds: json.RawMessage(`[6]`)})
	// Created enabled, then disabled: a false bool is GORM's zero value and
	// would be replaced by the column default on create.
	if err := database.GetDB().Model(model.Client{}).Where("name = ?", "depleted").UpdateColumns(map[string]any{"enable": false, "disabled_by_quota": true}).Error; err != nil {
		t.Fatal(err)
	}

	ids, err := svc.ResetAllClientsTraffic(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0]+ids[1] != 3 {
		t.Errorf("want inbounds [1 2] of the re-enabled client, got %v", ids)
	}

	var stored []model.Client
	if err := database.GetDB().Order("id").Find(&stored).Error; err != nil {
		t.Fatal(err)
	}
	for _, c := range stored {
		wantEnabled := c.Name != "manual" && c.Name != "expired"
		if c.Enable != wantEnabled || c.Up+c.Down != 0 {
			t.Errorf("%s: want enable=%v with zero traffic, got enable=%v up=%d down=%d", c.Name, wantEnabled, c.Enable, c.Up, c.Down)
		}
	}
	if stored[0].TotalUp != 10 || stored[0].TotalDown != 10 {
		t.Errorf("depleted: traffic must accumulate into the totals, got %d/%d", stored[0].TotalUp, stored[0].TotalDown)
	}
}

// Nothing to reset is not a change: no audit row, and no inbound to touch.
func TestResetAllClientsTrafficIdle(t *testing.T) {
	svc := newResetDB(t)
	seedClient(t, &model.Client{Enable: true, Name: "idle", Inbounds: json.RawMessage(`[1]`)})

	ids, err := svc.ResetAllClientsTraffic(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 0 {
		t.Errorf("want no inbounds, got %v", ids)
	}
	var n int64
	database.GetDB().Model(model.Changes{}).Count(&n)
	if n != 0 {
		t.Errorf("want no change row for an idle reset, got %d", n)
	}
}

// The scheduled reset commits its next boundary through within. A failure
// there has to take the reset back with it: committed apart, the boundary
// stayed in the past and the job, polled every minute, reset everyone again on
// every tick.
func TestResetAllClientsTrafficRollsBackWithWithin(t *testing.T) {
	svc := newResetDB(t)
	seedClient(t, &model.Client{Enable: true, Name: "used", Up: 7, Down: 3, Inbounds: json.RawMessage(`[1]`)})

	if _, err := svc.ResetAllClientsTraffic(func(tx *gorm.DB) error {
		return errors.New("boundary write failed")
	}); err == nil {
		t.Fatal("want the within error returned")
	}
	var stored model.Client
	if err := database.GetDB().Where("name = ?", "used").First(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Up != 7 || stored.Down != 3 || stored.TotalUp != 0 {
		t.Errorf("the reset must roll back, got up=%d down=%d totalUp=%d", stored.Up, stored.Down, stored.TotalUp)
	}
	var n int64
	database.GetDB().Model(model.Changes{}).Count(&n)
	if n != 0 {
		t.Errorf("want no change row for a rolled-back reset, got %d", n)
	}
}

// within runs even when no client needed resetting: the boundary still moves.
func TestResetAllClientsTrafficRunsWithinWhenIdle(t *testing.T) {
	svc := newResetDB(t)
	seedClient(t, &model.Client{Enable: true, Name: "idle", Inbounds: json.RawMessage(`[1]`)})

	ran := false
	if _, err := svc.ResetAllClientsTraffic(func(tx *gorm.DB) error {
		ran = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Error("within must run on an idle reset")
	}
}

func TestPeriodicClientResetOnlyResumesQuotaDisabledClients(t *testing.T) {
	svc := newResetDB(t)
	db := database.GetDB()
	now := time.Now().Unix()
	for i, name := range []string{"manual", "quota", "expired"} {
		c := &model.Client{Name: name, DisabledByQuota: name != "manual", Up: 7,
			AutoReset: true, ResetDays: 1, NextReset: now - 5,
			Inbounds: json.RawMessage([]byte{'[', byte('1' + i), ']'})}
		if name == "expired" {
			c.Expiry = now - 10
		}
		seedClient(t, c)
	}
	inbounds, _, wrote, err := svc.ResetClients(db, now, time.UTC)
	if err != nil || !wrote || len(inbounds) != 1 || inbounds[0] != 2 {
		t.Fatalf("unexpected reset: inbounds=%v wrote=%v err=%v", inbounds, wrote, err)
	}
	var stored []model.Client
	if err := db.Find(&stored).Error; err != nil {
		t.Fatal(err)
	}
	for _, c := range stored {
		if c.Enable != (c.Name == "quota") || c.Up != 0 || c.TotalUp != 7 || c.NextReset <= now {
			t.Errorf("%s: wrong state after reset: %+v", c.Name, c)
		}
	}
}
