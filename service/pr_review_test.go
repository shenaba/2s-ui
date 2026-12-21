package service

import (
	"fmt"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestReviewSaveRevertsAfterAuditFailure(t *testing.T) {
	s := runningPanel(t)
	db := database.GetDB()
	if err := db.Exec("CREATE TRIGGER review_reject BEFORE INSERT ON changes BEGIN SELECT RAISE(ABORT, 'review audit refused'); END").Error; err != nil {
		t.Fatal(err)
	}
	err := save(t, s, "inbounds", "new", `{"type":"mixed","tag":"review-orphan","listen":"127.0.0.1","listen_port":0}`)
	if err == nil {
		t.Fatal("expected refusal")
	}
	var count int64
	if e := db.Model(&model.Inbound{}).Where("tag = ?", "review-orphan").Count(&count).Error; e != nil {
		t.Fatal(e)
	}
	_, found := corePtr.GetInstance().Inbound().Get("review-orphan")
	if found || count != 0 {
		t.Errorf("save returned %v but db count=%d, live=%t", err, count, found)
	}
}

func TestReviewQuotaCommitFailure(t *testing.T) {
	s := newResetDB(t)
	seedClient(t, &model.Client{Name: "review-quota", Enable: true, Up: 50, Volume: 20})
	db := database.GetDB()
	pool, e := db.DB()
	if e != nil {
		t.Fatal(e)
	}
	pool.SetMaxOpenConns(2)
	for _, stmt := range []string{"PRAGMA foreign_keys = ON", "CREATE TABLE rev_parent (id INTEGER PRIMARY KEY)", "CREATE TABLE rev_child (id INTEGER REFERENCES rev_parent(id) DEFERRABLE INITIALLY DEFERRED)", "CREATE TRIGGER review_fail AFTER INSERT ON changes BEGIN INSERT INTO rev_child VALUES (1); END"} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	before := lastUpdateSeq.Load()
	_, changed, err := s.DepleteClients()
	var saved model.Client
	if e := db.Where("name = ?", "review-quota").First(&saved).Error; e != nil {
		t.Fatal(e)
	}
	if err == nil || !saved.Enable || lastUpdateSeq.Load() != before || len(changed) != 0 {
		t.Errorf("expected failure with no publish. err=%v, db.enable=%v, seq=%v->%v, changed=%v", err, saved.Enable, before, lastUpdateSeq.Load(), changed)
	}
}

func TestBulkExpiryRespectsNewerSchedule(t *testing.T) {
	svc := newResetDB(t)
	db := database.GetDB()
	c := &model.Client{Name: "scheduled", Expiry: 2100000000, Enable: true}
	seedClient(t, c)
	apply := func(expiry int64, extra string) error {
		_, err := svc.Save(db, "editbulk", []byte(fmt.Sprintf(`[{"id":%d,"name":"scheduled","enable":true,"inbounds":[],"expiry":%d%s}]`, c.Id, expiry, extra)), "")
		return err
	}
	for _, tc := range []struct {
		expiry   int64
		extra    string
		want     int64
		conflict bool
	}{
		{0, "", 2100000000, false},
		{2000000000, `,"expiryBase":2000000000`, 2100000000, false},
		{2110000000, `,"expiryBase":2000000000`, 2100000000, true},
		{2110000000, `,"expiryBase":2100000000`, 2110000000, false},
	} {
		if err := apply(tc.expiry, tc.extra); (err != nil) != tc.conflict {
			t.Fatalf("edit: %v", err)
		}
		var got model.Client
		if err := db.First(&got, c.Id).Error; err != nil || got.Expiry != tc.want {
			t.Fatalf("expiry=%d want=%d err=%v", got.Expiry, tc.want, err)
		}
	}
}

func TestHotInboundCommitFailureRestoresCoreBeforeReturning(t *testing.T) {
	s := runningPanel(t)
	db := database.GetDB()
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	for _, stmt := range []string{
		"PRAGMA foreign_keys = ON",
		"CREATE TABLE commit_parent (id INTEGER PRIMARY KEY)",
		"CREATE TABLE commit_child (id INTEGER REFERENCES commit_parent(id) DEFERRABLE INITIALLY DEFERRED)",
		"CREATE TRIGGER commit_fail AFTER INSERT ON changes BEGIN INSERT INTO commit_child VALUES (1); END",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	before := lastUpdateSeq.Load()
	if err := save(t, s, "inbounds", "new", `{"type":"mixed","tag":"commit-orphan","listen":"127.0.0.1","listen_port":0}`); err == nil {
		t.Fatal("expected failed commit")
	}
	if !s.CoreRunning() {
		t.Fatal("core was left down")
	}
	if _, found := corePtr.GetInstance().Inbound().Get("commit-orphan"); found || lastUpdateSeq.Load() != before {
		t.Fatal("failed commit reached the live panel")
	}
}
