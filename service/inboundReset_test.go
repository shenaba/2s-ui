package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestInboundResetPolicySave(t *testing.T) {
	s := runningPanel(t)
	const base = `"type":"mixed","tag":"monthly","listen":"127.0.0.1","listen_port":0`
	const policy = `"autoReset":true,"resetDayOfMonth":31`
	now := time.Now().In(panelLocation())
	if err := save(t, s, "inbounds", "new", `{`+base+`,`+policy+`,"nextReset":1}`); err != nil {
		t.Fatal(err)
	}
	row := inboundRow(t, "monthly")
	want := nextMonthlyReset(now, 31).Unix()
	if !row.AutoReset || row.ResetDayOfMonth != 31 || row.ResetDays != 0 || row.NextReset != want {
		t.Fatalf("monthly schedule = %v/%d/%d/%d, want day 31 at %d", row.AutoReset, row.ResetDayOfMonth, row.ResetDays, row.NextReset, want)
	}
	full, err := row.MarshalFull()
	if err != nil {
		t.Fatal(err)
	}
	if (*full)["autoReset"] != true || (*full)["resetDayOfMonth"] != 31 || (*full)["nextReset"] != want {
		t.Fatalf("missing panel schedule: %v", *full)
	}
	raw, err := json.Marshal(*full)
	if err != nil {
		t.Fatal(err)
	}
	replica, err := buildReplicaInbound(raw, 1)
	if err != nil {
		t.Fatal(err)
	}
	if replica.AutoReset || replica.ResetDayOfMonth != 0 || replica.NextReset != 0 {
		t.Error("replica inherited the node's reset policy")
	}
	if strings.Contains(string(row.Options), "Reset") || strings.Contains(string(row.Options), "reset") {
		t.Errorf("reset fields reached sing-box options: %s", row.Options)
	}

	// A stale drawer or an older caller cannot move an already-due date.
	db := database.GetDB()
	if err := db.Model(&row).UpdateColumn("next_reset", 123).Error; err != nil {
		t.Fatal(err)
	}
	setTraffic(t, "monthly", 11, 22)
	edit := func(fields string) error {
		return save(t, s, "inbounds", "edit", fmt.Sprintf(`{"id":%d,%s%s}`, row.Id, base, fields))
	}
	for _, fields := range []string{"", "," + policy + `,"nextReset":9999999999`} {
		if err := edit(fields); err != nil {
			t.Fatal(err)
		}
		if got := inboundRow(t, "monthly"); got.NextReset != 123 || got.ResetDayOfMonth != 31 || got.Up != 11 || got.Down != 22 {
			t.Fatalf("edit changed the stored schedule or usage: %+v", got)
		}
	}
	for _, bad := range []string{
		`"autoReset":true`, `"autoReset":true,"resetDayOfMonth":32`,
		`"autoReset":true,"resetDays":-1`, `"autoReset":true,"resetDays":1.5`,
		`"autoReset":true,"resetDays":10000001`, `"autoReset":true,"resetDays":1,"resetDayOfMonth":1`,
	} {
		if err := edit("," + bad); err == nil {
			t.Errorf("accepted invalid schedule %s", bad)
		}
	}
	before := time.Now().Unix()
	if err := edit(`,"autoReset":true,"resetDays":7`); err != nil {
		t.Fatal(err)
	}
	changed := inboundRow(t, "monthly")
	if changed.NextReset < before+7*86400 || changed.NextReset > time.Now().Unix()+7*86400 || changed.ResetDayOfMonth != 0 {
		t.Fatalf("changing to a 7-day cycle did not rearm it: %+v", changed)
	}
	if err := save(t, s, "inbounds", "resetTraffic", `"monthly"`); err != nil {
		t.Fatal(err)
	}
	if got := inboundRow(t, "monthly"); got.Up+got.Down != 0 || got.NextReset != changed.NextReset {
		t.Fatalf("manual reset should clear only usage: %+v", got)
	}
	if err := edit(`,"autoReset":false`); err != nil {
		t.Fatal(err)
	}
	if got := inboundRow(t, "monthly"); got.AutoReset || got.NextReset != 0 || got.ResetDays != 0 || got.ResetDayOfMonth != 0 {
		t.Fatalf("disabled policy still armed: %+v", got)
	}
}

func TestScheduledInboundResetRestoresListenerAndLinks(t *testing.T) {
	s := runningPanel(t)
	client := seedLinkClient(t)
	raw := []byte(`{"type":"mixed","tag":"capped","listen":"127.0.0.1","listen_port":0,"volume":100,"autoReset":true,"resetDayOfMonth":31}`)
	if _, err := s.Save("inbounds", "new", raw, strconv.Itoa(int(client.Id)), "test", "edge.example.org", ""); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	if err := db.Model(&client).UpdateColumn("up", 987).Error; err != nil {
		t.Fatal(err)
	}
	setTraffic(t, "capped", 40, 61)
	if _, err := s.InboundService.DepleteInbounds(); err != nil {
		t.Fatal(err)
	}
	row := inboundRow(t, "capped")
	if row.Enable || !row.DisabledByLimit || inCore("capped") || localLinks(t, client.Id, "capped") != 0 {
		t.Fatal("expected a spent listener")
	}
	// Catch up a missed reset in a short month and return to the 31st.
	loc := panelLocation()
	due := time.Date(2028, time.February, 29, 0, 0, 0, 0, loc).Unix()
	if err := db.Model(&row).UpdateColumn("next_reset", due).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.InboundService.ResetDueInbounds(due - 1); err != nil {
		t.Fatal(err)
	}
	if inCore("capped") || inboundRow(t, "capped").Down != 61 {
		t.Fatal("reset ran early")
	}
	if err := s.InboundService.ResetDueInbounds(due + 65); err != nil {
		t.Fatal(err)
	}
	got := inboundRow(t, "capped")
	want := time.Date(2028, time.March, 31, 0, 0, 0, 0, loc).Unix()
	if !got.Enable || got.DisabledByLimit || !inCore("capped") || got.Up != 0 || got.Down != 0 || got.Volume != 100 || got.NextReset != want {
		t.Fatalf("after automatic reset: %+v, want running with fresh quota until %d", got, want)
	}
	var after model.Client
	if err := db.First(&after, client.Id).Error; err != nil {
		t.Fatal(err)
	}
	if after.Up != 987 || !strings.Contains(string(after.Links), "edge.example.org") {
		t.Fatalf("client counter or restored link host changed: up=%d links=%s", after.Up, after.Links)
	}
	setTraffic(t, "capped", 1, 2)
	if err := s.InboundService.ResetDueInbounds(due + 125); err != nil {
		t.Fatal(err)
	}
	if got := inboundRow(t, "capped"); got.Up != 1 || got.Down != 2 {
		t.Fatal("repeated reset cleared new traffic")
	}
	var count int64
	if err := db.Model(model.Changes{}).Where("actor = ? AND key = ? AND action = ?", "ResetJob", "inbounds", "resetTraffic").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("reset log count = %d (%v), want 1", count, err)
	}
}

func TestScheduledInboundResetIsolatedAndRetried(t *testing.T) {
	s := runningPanel(t)
	db := database.GetDB()
	for _, raw := range []string{
		`{"type":"mixed","tag":"target","listen":"127.0.0.1","listen_port":0,"volume":10}`,
		`{"type":"mixed","tag":"blocked","listen":"127.0.0.1","listen_port":0,"volume":10,"autoReset":true,"resetDays":7,"detour":"target"}`,
		`{"type":"mixed","tag":"active","listen":"127.0.0.1","listen_port":0,"autoReset":true,"resetDays":7}`,
		`{"type":"mixed","tag":"manual","listen":"127.0.0.1","listen_port":0,"enable":false,"volume":10,"autoReset":true,"resetDays":7}`,
	} {
		if err := save(t, s, "inbounds", "new", raw); err != nil {
			t.Fatal(err)
		}
	}
	for _, tag := range []string{"target", "blocked", "active", "manual"} {
		setTraffic(t, tag, 15, 7)
	}
	if _, err := s.InboundService.DepleteInbounds(); err != nil {
		t.Fatal(err)
	}
	node := uint(5)
	replica := model.Inbound{Tag: "remote", NodeId: &node, AutoReset: true, ResetDays: 7, Up: 100}
	if err := db.Create(&replica).Error; err != nil {
		t.Fatal(err)
	}
	const week = 7 * 86400
	due := time.Now().Unix() - 2*week - 120
	if err := db.Model(model.Inbound{}).Where("auto_reset = ?", true).UpdateColumn("next_reset", due).Error; err != nil {
		t.Fatal(err)
	}
	now := due + 2*week + 120
	before, _ := corePtr.GetInstance().Inbound().Get("active")
	if err := s.InboundService.ResetDueInbounds(now); err == nil || !strings.Contains(err.Error(), "target") {
		t.Fatalf("expected detour failure for blocked inbound, got %v", err)
	}
	if got := inboundRow(t, "blocked"); got.Enable || got.NextReset != due || got.Up != 15 || !got.DisabledByLimit {
		t.Fatalf("failed reset was committed: %+v", got)
	}
	for _, tag := range []string{"manual", "active"} {
		got := inboundRow(t, tag)
		if got.Enable != (tag == "active") || got.NextReset != due+3*week || got.Up+got.Down != 0 {
			t.Errorf("missed cycles or wrong enable state for %s: %+v", tag, got)
		}
	}
	if after, _ := corePtr.GetInstance().Inbound().Get("active"); after != before || inCore("manual") {
		t.Fatal("a counter reset restarted an active listener or started a manually disabled one")
	}
	if got := inboundRow(t, "remote"); got.Up != 100 || got.NextReset != due {
		t.Fatal("the local reset affected a replica")
	}
	if got := inboundRow(t, "target"); got.Enable || got.Up != 15 {
		t.Fatal("an inbound without a schedule was reset")
	}
	if err := save(t, s, "inbounds", "resetTraffic", `"target"`); err != nil {
		t.Fatal(err)
	}
	if err := s.InboundService.ResetDueInbounds(now + 60); err != nil {
		t.Fatal(err)
	}
	if got := inboundRow(t, "blocked"); !got.Enable || !inCore("blocked") || got.NextReset != due+3*week || got.Up+got.Down != 0 {
		t.Fatalf("retry failed: %+v", got)
	}
}

func TestInboundResetFollowsPanelTimezone(t *testing.T) {
	newResetDB(t)
	db := database.GetDB()
	loc := resolvePanelLocation("Asia/Shanghai")
	old := time.Date(2027, time.January, 1, 0, 0, 0, 0, loc)
	want := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)
	row := model.Inbound{Tag: "monthly", AutoReset: true, ResetDayOfMonth: 1, NextReset: old.Unix()}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := rebaseMonthlyResets(db, loc.String(), "UTC", old.Unix()-86400); err != nil {
		t.Fatal(err)
	}
	if got := inboundRow(t, row.Tag); got.NextReset != want.Unix() {
		t.Errorf("next reset = %v, want %v", time.Unix(got.NextReset, 0), want)
	}
}

func TestInboundResetSeparatesPendingAndLiveTraffic(t *testing.T) {
	s := runningPanel(t)
	resetPending()
	t.Cleanup(resetPending)
	db := database.GetDB()
	if err := save(t, s, "inbounds", "new", `{"type":"mixed","tag":"metered","listen":"127.0.0.1","listen_port":0,"volume":100,"autoReset":true,"resetDays":7}`); err != nil {
		t.Fatal(err)
	}
	seedLinkClient(t)
	if err := db.Create(&model.Inbound{Tag: "other", Type: "mixed"}).Error; err != nil {
		t.Fatal(err)
	}
	// A failed history write rolls the entire batch back, including counters.
	if err := db.Exec("CREATE TRIGGER fail_stats BEFORE INSERT ON stats BEGIN SELECT RAISE(ABORT, 'test'); END").Error; err != nil {
		t.Fatal(err)
	}
	carryPending([]model.Stats{
		{Resource: "inbound", Tag: "metered", Traffic: 120},
		{Resource: "inbound", Tag: "other", Traffic: 35},
		{Resource: "user", Tag: "alice", Traffic: 42},
	})
	stats := StatsService{}
	if err := stats.SaveStats(true, 60); err == nil {
		t.Fatal("expected failed stats write")
	}

	// Keep a real connection open across the reset. Its old partial sample
	// is in the core, not yet in either the database or the retry queue.
	box := corePtr.GetInstance()
	near, far := net.Pipe()
	defer far.Close()
	conn := box.StatsTracker().RoutedConnection(context.Background(), near, adapter.InboundContext{Inbound: "metered", User: "alice"}, nil, box.Outbound().Default())
	defer conn.Close()
	go func() { _, _ = io.Copy(io.Discard, far) }()
	write := func(n int) {
		t.Helper()
		if _, err := conn.Write(make([]byte, n)); err != nil {
			t.Fatal(err)
		}
	}
	write(13)
	due := inboundRow(t, "metered").NextReset
	if err := s.InboundService.ResetDueInbounds(due); err != nil {
		t.Fatal(err)
	}
	write(7)
	// Merge both cycles and fail once more before the retry succeeds.
	if err := stats.SaveStats(true, 60); err == nil {
		t.Fatal("expected another failed stats write")
	}
	if err := db.Exec("DROP TRIGGER fail_stats").Error; err != nil {
		t.Fatal(err)
	}
	write(8)
	if err := stats.SaveStats(true, 60); err != nil {
		t.Fatal(err)
	}
	if got := inboundRow(t, "metered"); got.Down != 15 || got.Up != 0 || got.Depleted() {
		t.Fatalf("new cycle charged %d/%d, want 0/15", got.Up, got.Down)
	}
	if got := inboundRow(t, "other"); got.Down != 35 {
		t.Fatalf("other inbound lost traffic: %d", got.Down)
	}
	var client model.Client
	if err := db.Where("name = ?", "alice").First(&client).Error; err != nil || client.Down != 70 {
		t.Fatalf("client down = %d (%v), want 70", client.Down, err)
	}
	var total int64
	if err := db.Model(model.Stats{}).Where("resource = ? AND tag = ?", "inbound", "metered").Select("SUM(traffic)").Scan(&total).Error; err != nil || total != 148 {
		t.Fatalf("history = %d (%v), want 148", total, err)
	}

	// A failed manual reset must not exempt any pending bytes from quota.
	carryPending([]model.Stats{{Resource: "inbound", Tag: "metered", Direction: true, Traffic: 30}})
	if err := db.Exec("CREATE TRIGGER fail_reset BEFORE INSERT ON changes BEGIN SELECT RAISE(ABORT, 'test'); END").Error; err != nil {
		t.Fatal(err)
	}
	if err := save(t, s, "inbounds", "resetTraffic", `"metered"`); err == nil {
		t.Fatal("expected failed reset")
	}
	if err := stats.SaveStats(false, 60); err != nil {
		t.Fatal(err)
	}
	if got := inboundRow(t, "metered"); got.Up != 30 || got.Down != 15 {
		t.Fatalf("failed reset changed quota: %d/%d", got.Up, got.Down)
	}
}

func TestScheduledInboundResetWaitsForRunningCore(t *testing.T) {
	s := runningPanel(t)
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	if err := save(t, s, "inbounds", "new", fmt.Sprintf(`{"type":"mixed","tag":"spent","listen":"127.0.0.1","listen_port":%d,"volume":10,"autoReset":true,"resetDays":1}`, port)); err != nil {
		t.Fatal(err)
	}
	setTraffic(t, "spent", 15, 0)
	if _, err := s.InboundService.DepleteInbounds(); err != nil {
		t.Fatal(err)
	}
	due := inboundRow(t, "spent").NextReset
	if err := s.SetMaintenance(true); err != nil {
		t.Fatal(err)
	}
	taken, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	assertDue := func() {
		t.Helper()
		if got := inboundRow(t, "spent"); got.Enable || !got.DisabledByLimit || got.NextReset != due || got.Up != 15 {
			t.Fatalf("unverified listener was restored: %+v", got)
		}
	}
	if err := s.InboundService.ResetDueInbounds(due); err != nil {
		t.Fatal(err)
	}
	assertDue()
	if err := s.SetMaintenance(false); err != nil {
		t.Fatalf("leaving maintenance: %v", err)
	}
	if err := s.InboundService.ResetDueInbounds(due + 60); err == nil {
		t.Fatal("expected the port conflict to prevent recovery")
	}
	assertDue()
	taken.Close()
	if err := s.InboundService.ResetDueInbounds(due + 120); err != nil {
		t.Fatal(err)
	}
	if got := inboundRow(t, "spent"); !got.Enable || !inCore("spent") || got.NextReset != due+86400 || got.Up != 0 {
		t.Fatalf("retry after releasing the port failed: %+v", got)
	}
}

func TestScheduledInboundResetUsesCurrentLinkHost(t *testing.T) {
	for _, tc := range []struct{ name, domain, want string }{
		{"restores the actual link when no domain is set", "", "public.example.org"},
		{"current web domain wins", "new.example.org:2095", "new.example.org"},
		{"invalid pasted URL falls back to saved link", "https://invalid.example.org", "public.example.org"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := runningPanel(t)
			db := database.GetDB()
			client := seedLinkClient(t)
			if err := save(t, s, "inbounds", "new", `{"type":"mixed","tag":"edge","listen":"127.0.0.1","listen_port":0,"volume":10,"autoReset":true,"resetDays":7}`); err != nil {
				t.Fatal(err)
			}
			row := inboundRow(t, "edge")
			// A later client save used a different hostname from the one
			// that created the inbound and its out_json snapshot.
			if err := s.ClientService.UpdateClientsOnInboundAdd(db, strconv.Itoa(int(client.Id)), row.Id, "public.example.org"); err != nil {
				t.Fatal(err)
			}
			setTraffic(t, "edge", 0, 11)
			if _, err := s.InboundService.DepleteInbounds(); err != nil {
				t.Fatal(err)
			}
			if got := inboundRow(t, "edge"); got.LinkHost != "public.example.org" || localLinks(t, client.Id, "edge") != 0 {
				t.Fatalf("depletion did not retain the previous host: %q", got.LinkHost)
			}
			if err := upsertSetting(db, "webDomain", tc.domain); err != nil {
				t.Fatal(err)
			}
			if err := s.InboundService.ResetDueInbounds(row.NextReset); err != nil {
				t.Fatal(err)
			}
			hosts, err := storedLinkHosts(db)
			if err != nil || hosts["edge"] != tc.want {
				t.Fatalf("restored host %q (%v), want %q", hosts["edge"], err, tc.want)
			}
		})
	}
}
