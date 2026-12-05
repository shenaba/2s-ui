package service

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service/notify"

	"github.com/op/go-logging"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("open in-memory db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db handle: %v", err)
	}
	// One connection, or each pooled connection gets its own empty :memory: db.
	sqlDB.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&model.Client{}, &model.Inbound{}, &model.Node{}, &model.Tls{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

// A node push must never be blocked by a name the node happens to use locally:
// An API caller creating a client has nothing to put in links, and the error it
// used to get named neither the field nor the request: json.Unmarshal on a nil
// RawMessage says "unexpected end of JSON input". The panel never hit it because
// its own forms always send both fields.
func TestCreateAcceptsOmittedLinksAndInbounds(t *testing.T) {
	db := newTestDB(t)
	var svc ClientService

	t.Run("new without links or inbounds", func(t *testing.T) {
		data := json.RawMessage(`{"name":"lean","config":{}}`)
		write, err := svc.Save(db, "new", data, "example.com")
		if err != nil {
			t.Fatalf("create rejected a payload with no links/inbounds: %v", err)
		}
		var stored model.Client
		if err := db.Where("name = ?", "lean").First(&stored).Error; err != nil {
			t.Fatalf("read back: %v", err)
		}
		if string(stored.Links) != "[]" {
			t.Errorf("links stored as %q, want []", stored.Links)
		}
		if string(stored.Inbounds) != "[]" {
			t.Errorf("inbounds stored as %q, want []", stored.Inbounds)
		}
		if len(write.Ids) != 1 || write.Ids[0] != stored.Id {
			t.Errorf("reported %v, row is %d", write.Ids, stored.Id)
		}
	})

	t.Run("addbulk without links or inbounds", func(t *testing.T) {
		data := json.RawMessage(`[{"name":"lean-a","config":{}},{"name":"lean-b","config":{}}]`)
		if _, err := svc.Save(db, "addbulk", data, "example.com"); err != nil {
			t.Fatalf("addbulk rejected a payload with no links/inbounds: %v", err)
		}
	})

	// An edit is decoded over the stored row, so an absent inbounds or links
	// keeps the stored value. Read as empty, it would have meant "remove from
	// every inbound" and dropped the external entries the payload was the only
	// source of; such an edit used to fail for that reason.
	t.Run("edit keeps what it omits", func(t *testing.T) {
		var stored model.Client
		if err := db.Where("name = ?", "lean").First(&stored).Error; err != nil {
			t.Fatalf("read back: %v", err)
		}
		external := `[{"type":"external","remark":"mine","uri":"vless://x@example.com:443"}]`
		if err := db.Model(model.Client{}).Where("id = ?", stored.Id).
			Update("links", json.RawMessage(external)).Error; err != nil {
			t.Fatalf("seed links: %v", err)
		}
		data := json.RawMessage(`{"id":` + strconv.FormatUint(uint64(stored.Id), 10) + `,"name":"lean","config":{}}`)
		if _, err := svc.Save(db, "edit", data, "example.com"); err != nil {
			t.Fatalf("edit without links/inbounds: %v", err)
		}
		var after model.Client
		if err := db.Where("id = ?", stored.Id).First(&after).Error; err != nil {
			t.Fatalf("read back: %v", err)
		}
		var links []map[string]interface{}
		if err := json.Unmarshal(after.Links, &links); err != nil {
			t.Fatalf("links %q: %v", after.Links, err)
		}
		if len(links) != 1 || links[0]["remark"] != "mine" {
			t.Errorf("the external link did not survive an edit that omitted links: %s", after.Links)
		}
		if string(after.Inbounds) != string(stored.Inbounds) {
			t.Errorf("inbounds = %s, want the stored %s", after.Inbounds, stored.Inbounds)
		}
	})
}

// The save reply is built from these ids, so a create that does not report the
// row it inserted leaves an API caller with no way to name what it just made --
// which is the whole reason the reply stopped being the full client list.
func TestSaveReportsTheRowsItWrote(t *testing.T) {
	db := newTestDB(t)
	var svc ClientService

	var created uint
	t.Run("new reports the id the insert assigned", func(t *testing.T) {
		data := json.RawMessage(`{"name":"a","group":"user","inbounds":[],"links":[],"config":{}}`)
		write, err := svc.Save(db, "new", data, "example.com")
		if err != nil {
			t.Fatalf("save: %v", err)
		}
		if len(write.Ids) != 1 {
			t.Fatalf("expected one written row, got %v", write.Ids)
		}
		var stored model.Client
		if err := db.Where("name = ?", "a").First(&stored).Error; err != nil {
			t.Fatalf("read back: %v", err)
		}
		if write.Ids[0] != stored.Id {
			t.Errorf("reported id %d, row is %d", write.Ids[0], stored.Id)
		}
		created = stored.Id
	})

	t.Run("edit reports the same row", func(t *testing.T) {
		data := json.RawMessage(`{"id":` + strconv.FormatUint(uint64(created), 10) +
			`,"name":"a2","group":"user","inbounds":[],"links":[],"config":{}}`)
		write, err := svc.Save(db, "edit", data, "example.com")
		if err != nil {
			t.Fatalf("save: %v", err)
		}
		if len(write.Ids) != 1 || write.Ids[0] != created {
			t.Errorf("expected [%d], got %v", created, write.Ids)
		}
	})

	t.Run("addbulk reports every inserted row", func(t *testing.T) {
		data := json.RawMessage(`[{"name":"b","group":"user","inbounds":[],"links":[],"config":{}},` +
			`{"name":"c","group":"user","inbounds":[],"links":[],"config":{}}]`)
		write, err := svc.Save(db, "addbulk", data, "example.com")
		if err != nil {
			t.Fatalf("save: %v", err)
		}
		if len(write.Ids) != 2 {
			t.Fatalf("expected two written rows, got %v", write.Ids)
		}
		for _, id := range write.Ids {
			if id == 0 {
				t.Errorf("addbulk reported an unassigned id: %v", write.Ids)
			}
		}
	})

	// Deleted rows cannot be read back, so the ids are the only answer there --
	// and they are what the reply carries in place of a client object.
	t.Run("del reports the removed row", func(t *testing.T) {
		data := json.RawMessage(strconv.FormatUint(uint64(created), 10))
		write, err := svc.Save(db, "del", data, "example.com")
		if err != nil {
			t.Fatalf("save: %v", err)
		}
		if len(write.Ids) != 1 || write.Ids[0] != created {
			t.Errorf("expected [%d], got %v", created, write.Ids)
		}
	})
}

// The core's name-based local accounting requires unique local names even
// though the controller identifies managed clients by their master ID.
func TestSaveRejectsDuplicateClusterName(t *testing.T) {
	db := newTestDB(t)
	var svc ClientService

	local := model.Client{
		Name: "X", Group: "user",
		Inbounds: json.RawMessage(`[]`), Links: json.RawMessage(`[]`), Config: json.RawMessage(`{}`),
	}
	if err := db.Create(&local).Error; err != nil {
		t.Fatalf("seed local client: %v", err)
	}

	t.Run("normal create still rejects a duplicate", func(t *testing.T) {
		data := json.RawMessage(`{"name":"X","group":"user","inbounds":[],"links":[],"config":{}}`)
		if _, err := svc.Save(db, "new", data, "example.com"); err == nil {
			t.Fatal("duplicate name accepted on a normal create")
		}
	})

	t.Run("cluster push cannot overwrite a local user", func(t *testing.T) {
		data := json.RawMessage(`{"name":"X","masterId":5,"group":"@cluster","inbounds":[],"links":[],"config":{}}`)
		if _, err := svc.Save(db, "new", data, "example.com"); err == nil { t.Fatal("duplicate local name accepted") }
		var n int64
		db.Model(model.Client{}).Where("name = ?", "X").Count(&n)
		if n != 1 { t.Fatalf("local client changed: %d rows", n) }
	})
}

func TestManagedClientKeepsLocalIDAndTrafficOnRename(t *testing.T) {
	db := newTestDB(t)
	svc := &ClientService{}
	local := model.Client{Id: 5, Name: "local"}
	if err := db.Create(&local).Error; err != nil { t.Fatal(err) }
	data := json.RawMessage(`{"id":5,"masterId":5,"name":"old","group":"@cluster","inbounds":[],"links":[],"config":{}}`)
	created, err := svc.Save(db, "new", data, "example.com")
	if err != nil { t.Fatal(err) }
	id := created.Ids[0]
	if id == local.Id { t.Fatal("master ID replaced a local primary key") }
	if err := db.Model(model.Client{}).Where("id = ?", id).UpdateColumns(map[string]interface{}{"up": 123, "down": 456}).Error; err != nil { t.Fatal(err) }
	edit := json.RawMessage(`{"id":` + strconv.FormatUint(uint64(id), 10) + `,"masterId":5,"name":"new","group":"@cluster"}`)
	if _, err := svc.Save(db, "edit", edit, "example.com"); err != nil { t.Fatal(err) }
	var got model.Client
	if err := db.First(&got, id).Error; err != nil { t.Fatal(err) }
	if got.MasterId != 5 || got.Name != "new" || got.Up != 123 || got.Down != 456 { t.Fatalf("rename changed identity or counters: %+v", got) }
	if _, err := svc.Save(db, "new", json.RawMessage(`{"masterId":5,"name":"duplicate","group":"@cluster","inbounds":[],"links":[],"config":{}}`), "example.com"); err == nil { t.Fatal("duplicate master ID accepted") }
	if _, err := svc.Save(db, "edit", json.RawMessage(`{"id":` + strconv.FormatUint(uint64(id), 10) + `,"masterId":8}`), "example.com"); err == nil { t.Fatal("bound master ID was changed") }
}

// editbulk validates only the names that actually change: the SPA submits the
// list projection back unchanged, so the ordinary path must not trip the check,
// while an apiv2 caller can rename through here.
func TestSaveEditbulkRenames(t *testing.T) {
	db := newTestDB(t)
	var svc ClientService

	seed := func(name string) uint {
		c := model.Client{
			Name: name, Group: "user",
			Inbounds: json.RawMessage(`[]`), Links: json.RawMessage(`[]`), Config: json.RawMessage(`{}`),
		}
		if err := db.Create(&c).Error; err != nil {
			t.Fatalf("seed %q: %v", name, err)
		}
		return c.Id
	}
	idA, idB := seed("a"), seed("b")

	row := func(id uint, name string) map[string]any {
		return map[string]any{
			"id": id, "name": name, "group": "user",
			"inbounds": []uint{}, "links": []map[string]string{}, "config": map[string]any{},
		}
	}
	editbulk := func(rows ...map[string]any) error {
		data, err := json.Marshal(rows)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		_, err = svc.Save(db, "editbulk", data, "example.com")
		return err
	}

	t.Run("rename onto an existing name is rejected", func(t *testing.T) {
		if err := editbulk(row(idA, "b")); err == nil {
			t.Error("rename onto a name another row holds was accepted")
		}
	})
	// Neither row is committed yet, so the table cannot show this collision.
	t.Run("two rows renamed to the same new name are rejected", func(t *testing.T) {
		if err := editbulk(row(idA, "same"), row(idB, "same")); err == nil {
			t.Error("batch-internal duplicate was accepted")
		}
	})
	t.Run("unchanged names pass", func(t *testing.T) {
		if err := editbulk(row(idA, "a"), row(idB, "b")); err != nil {
			t.Errorf("the SPA's ordinary submit was rejected: %v", err)
		}
	})

	// Nothing above may have renamed anything.
	var names []string
	if err := db.Model(model.Client{}).Order("id").Pluck("name", &names).Error; err != nil {
		t.Fatalf("read back: %v", err)
	}
	if len(names) != 2 || names[0] != "a" || names[1] != "b" {
		t.Errorf("names changed by a rejected batch: %v", names)
	}
}

// limit_ip rides in the client list projection, which is what editbulk submits
// back. Two mistakes zero it here: leaving it out of clientListColumns (the SPA
// never receives it, so the round-trip writes 0), or adding it to
// findInboundsChanges' fillOmitted list (the old value would overwrite whatever
// the request carried, making bulk edits of the limit impossible).
func TestSaveEditbulkKeepsLimitIp(t *testing.T) {
	db := newTestDB(t)
	var svc ClientService

	seeded := model.Client{
		Name: "a", Group: "user", LimitIp: 3,
		Inbounds: json.RawMessage(`[]`), Links: json.RawMessage(`[]`), Config: json.RawMessage(`{}`),
	}
	if err := db.Create(&seeded).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Exactly what the SPA sends back: the list projection, unchanged.
	var projected []model.Client
	if err := db.Model(model.Client{}).Select(clientListColumns).Scan(&projected).Error; err != nil {
		t.Fatalf("read projection: %v", err)
	}
	if len(projected) != 1 || projected[0].LimitIp != 3 {
		t.Fatalf("clientListColumns does not carry limit_ip: %+v", projected)
	}

	data, err := json.Marshal(projected)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := svc.Save(db, "editbulk", data, "example.com"); err != nil {
		t.Fatalf("editbulk: %v", err)
	}

	var after model.Client
	if err := db.Model(model.Client{}).Where("id = ?", seeded.Id).First(&after).Error; err != nil {
		t.Fatalf("read back: %v", err)
	}
	if after.LimitIp != 3 {
		t.Errorf("LimitIp = %d after a bulk edit that did not touch it, want 3", after.LimitIp)
	}

	t.Run("a new value goes through", func(t *testing.T) {
		projected[0].LimitIp = 5
		data, err := json.Marshal(projected)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if _, err := svc.Save(db, "editbulk", data, "example.com"); err != nil {
			t.Fatalf("editbulk: %v", err)
		}
		var after model.Client
		if err := db.Model(model.Client{}).Where("id = ?", seeded.Id).First(&after).Error; err != nil {
			t.Fatalf("read back: %v", err)
		}
		if after.LimitIp != 5 {
			t.Errorf("LimitIp = %d, want the submitted 5", after.LimitIp)
		}
	})
}

// payloadFields is what separates a master's node push (omits the counters, so
// they must be preserved) from the SPA's per-client Reset (sends zeroed ones,
// which must be written). Getting it wrong either wipes a node's traffic
// history or silently undoes a reset.
func TestPayloadFields(t *testing.T) {
	tests := []struct {
		name string
		data string
		want map[string]bool
	}{
		{
			name: "node push omits the counters",
			// Mirrors expectedClients' payload field for field; keep the two in
			// step, since this doubles as the record of what a push carries.
			data: `{"name":"x","enable":true,"config":{},"inbounds":[1],"links":[],"volume":0,"expiry":0,"group":"@cluster","desc":"","limitIp":0}`,
			want: map[string]bool{
				"name": true, "enable": true, "config": true, "inbounds": true,
				"links": true, "volume": true, "expiry": true, "group": true,
				"desc": true, "limitIp": true,
			},
		},
		{
			name: "reset carries all four",
			data: `{"id":3,"name":"x","up":0,"down":0,"totalUp":50,"totalDown":60}`,
			want: map[string]bool{
				"id": true, "name": true, "up": true, "down": true,
				"totalUp": true, "totalDown": true,
			},
		},
		{
			name: "explicit null still counts as carried",
			data: `{"up":null}`,
			want: map[string]bool{"up": true},
		},
		{
			name: "empty object carries nothing",
			data: `{}`,
			want: map[string]bool{},
		},
		{
			name: "malformed payload reports nothing rather than guessing",
			data: `[1,2,3]`,
			want: nil,
		},
		{
			name: "garbage reports nothing",
			data: `not json`,
			want: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := payloadFields(json.RawMessage(tc.data))
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("payloadFields(%s) = %v, want %v", tc.data, got, tc.want)
			}
		})
	}
}

// The DepleteJob fires every minute whether or not there is anything to do, and
// its notify makes the hub push a full config payload -- which the SPA applies
// by replacing its whole config object, taking any edit the operator has open
// but unsaved on the rules/DNS/settings pages with it. The notify is gated on
// this round having marked a change, so an idle round has to mark nothing.
func TestDepleteClientsMarksOnlyRealChanges(t *testing.T) {
	// DepleteClients reads the package-level handle rather than taking one, so
	// the DB has to be installed globally. CloseDBForTest puts it back on the
	// way out, and is registered after TempDir's own cleanup so LIFO runs it
	// first: Windows refuses to delete the file while the pool holds it open.
	// The deplete path logs each client it disables, and package logger panics
	// on a nil handle -- nothing installs one in a test binary.
	logger.InitLogger(logging.CRITICAL)

	dir := t.TempDir()
	if err := database.InitDB(filepath.Join(dir, "test.db")); err != nil {
		t.Fatalf("init db: %v", err)
	}
	t.Cleanup(func() {
		if err := database.CloseDBForTest(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})
	db := database.GetDB()
	var svc ClientService

	// Inside its quota, no expiry, no periodic reset due: nothing to report.
	healthy := model.Client{
		Name: "healthy", Enable: true, Group: "user", Up: 1, Down: 1,
		Inbounds: json.RawMessage(`[]`), Links: json.RawMessage(`[]`), Config: json.RawMessage(`{}`),
	}
	if err := db.Create(&healthy).Error; err != nil {
		t.Fatalf("seed healthy client: %v", err)
	}

	before := lastUpdateSeq.Load()
	if _, _, err := svc.DepleteClients(); err != nil {
		t.Fatalf("idle round: %v", err)
	}
	if got := lastUpdateSeq.Load(); got != before {
		t.Fatalf("an idle round marked %d change(s); the hub would push a full config and discard unsaved edits", got-before)
	}

	// Over quota: now the round has real news and must say so, or the panel
	// never hears that the client was cut off.
	over := model.Client{
		Name: "over", Enable: true, Group: "user", Up: 10, Down: 10, Volume: 5,
		Inbounds: json.RawMessage(`[]`), Links: json.RawMessage(`[]`), Config: json.RawMessage(`{}`),
	}
	if err := db.Create(&over).Error; err != nil {
		t.Fatalf("seed over-quota client: %v", err)
	}
	if _, _, err := svc.DepleteClients(); err != nil {
		t.Fatalf("depleting round: %v", err)
	}
	if lastUpdateSeq.Load() == before {
		t.Error("depleting a client marked nothing, so no push would ever report it")
	}
	var stillEnabled bool
	if err := db.Model(model.Client{}).Where("name = ?", "over").Select("enable").Scan(&stillEnabled).Error; err != nil {
		t.Fatalf("read back client: %v", err)
	}
	if stillEnabled {
		t.Error("over-quota client was not disabled")
	}
}

// findExpiringClients decides who gets a warning before they are cut off, and
// its selection is all boundary conditions: one sign wrong and it either warns
// about clients that already ran out (the depletion pass owns those) or misses
// the ones that are about to.
func TestFindExpiringClients(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)

	dir := t.TempDir()
	if err := database.InitDB(filepath.Join(dir, "expiring.db")); err != nil {
		t.Fatalf("init db: %v", err)
	}
	t.Cleanup(func() {
		if err := database.CloseDBForTest(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})
	db := database.GetDB()

	// Warn 3 days ahead and with 5 GiB left.
	for key, value := range map[string]string{
		"notifyExpireDays": "3",
		"notifyVolumeGB":   "5",
	} {
		if err := db.Create(&model.Setting{Key: key, Value: value}).Error; err != nil {
			t.Fatalf("seed setting %s: %v", key, err)
		}
	}

	const gib = int64(1) << 30
	now := time.Now().Unix()
	day := int64(86400)

	seed := func(c model.Client) {
		t.Helper()
		c.Enable = c.Enable || c.Name == ""
		c.Inbounds = json.RawMessage(`[]`)
		c.Links = json.RawMessage(`[]`)
		c.Config = json.RawMessage(`{}`)
		if err := db.Create(&c).Error; err != nil {
			t.Fatalf("seed %s: %v", c.Name, err)
		}
	}

	seed(model.Client{Name: "expires-tomorrow", Enable: true, Expiry: now + day, TgId: 4242})
	seed(model.Client{Name: "expires-in-two-days", Enable: true, Expiry: now + 2*day})
	seed(model.Client{Name: "low-traffic", Enable: true, Volume: 100 * gib, Up: 96 * gib, Down: 0})
	// Selected by the volume threshold while its expiry is nowhere near: the
	// margin reported has to be the one that tripped, or the client is told
	// "expires in 30 days" about a subscription that is running out of traffic.
	seed(model.Client{
		Name: "low-traffic-far-expiry", Enable: true,
		Volume: 100 * gib, Up: 96 * gib, Expiry: now + 30*day,
	})
	// Excluded: the depletion pass owns everything already over a limit.
	seed(model.Client{Name: "already-expired", Enable: true, Expiry: now - day})
	seed(model.Client{Name: "already-over-quota", Enable: true, Volume: 10 * gib, Up: 11 * gib})
	// Excluded: outside both windows, unlimited, or switched off.
	seed(model.Client{Name: "expires-next-month", Enable: true, Expiry: now + 30*day})
	seed(model.Client{Name: "plenty-of-traffic", Enable: true, Volume: 100 * gib, Up: gib})
	seed(model.Client{Name: "unlimited", Enable: true})
	seed(model.Client{Name: "disabled", Enable: false, Expiry: now + day})

	var svc ClientService
	got, err := svc.findExpiringClients(db, now)
	if err != nil {
		t.Fatalf("findExpiringClients: %v", err)
	}

	byName := make(map[string]expiringClient, len(got))
	for _, c := range got {
		byName[c.Name] = c
	}
	want := []string{"expires-tomorrow", "expires-in-two-days", "low-traffic", "low-traffic-far-expiry"}
	for _, name := range want {
		if _, ok := byName[name]; !ok {
			t.Errorf("%s should have been warned about", name)
		}
	}
	if len(byName) != len(want) {
		t.Errorf("warned about %d clients, want %d: %v", len(byName), len(want), byName)
	}

	// Whichever threshold selected a client is the one the message has to name.
	// render.describe prefers DaysLeft whenever it is set, so a stray value
	// there silently overrides the reason the client was picked at all.
	if c := byName["low-traffic-far-expiry"]; c.DaysLeft != 0 || c.BytesLeft != 4*gib {
		t.Errorf("a volume warning came back as DaysLeft=%d BytesLeft=%d; want 0 and %d",
			c.DaysLeft, c.BytesLeft, 4*gib)
	}
	if c := byName["low-traffic"]; c.DaysLeft != 0 || c.BytesLeft != 4*gib {
		t.Errorf("low-traffic: DaysLeft=%d BytesLeft=%d; want 0 and %d",
			c.DaysLeft, c.BytesLeft, 4*gib)
	}
	if c := byName["expires-tomorrow"]; c.DaysLeft != 1 || c.BytesLeft != 0 {
		t.Errorf("an expiry warning came back as DaysLeft=%d BytesLeft=%d; want 1 and 0",
			c.DaysLeft, c.BytesLeft)
	}

	// The Telegram binding has to come through, or the client never hears about
	// their own expiry -- publishClientEvents has nowhere else to read it from.
	if got := byName["expires-tomorrow"].TgId; got != 4242 {
		t.Errorf("the telegram binding was dropped: TgId = %d, want 4242", got)
	}
	if got := byName["low-traffic"].TgId; got != 0 {
		t.Errorf("an unbound client came back with TgId %d", got)
	}

	// A client with just under a full day left has to read as 1 day, not 0 --
	// "expires in 0 days" looks like a bug rather than a warning.
	seed(model.Client{Name: "expires-in-six-hours", Enable: true, Expiry: now + 6*3600})
	got, err = svc.findExpiringClients(db, now)
	if err != nil {
		t.Fatalf("findExpiringClients (rounding): %v", err)
	}
	for _, c := range got {
		if c.Name == "expires-in-six-hours" && c.DaysLeft != 1 {
			t.Errorf("six hours left rendered as %d days, want 1", c.DaysLeft)
		}
	}

	// Both thresholds at zero turns the warning off rather than selecting
	// everything.
	if err := db.Model(model.Setting{}).Where("key IN ?", []string{"notifyExpireDays", "notifyVolumeGB"}).
		Update("value", "0").Error; err != nil {
		t.Fatalf("zero the thresholds: %v", err)
	}
	got, err = svc.findExpiringClients(db, now)
	if err != nil {
		t.Fatalf("findExpiringClients (disabled): %v", err)
	}
	if len(got) != 0 {
		t.Errorf("thresholds at zero still warned about %d clients", len(got))
	}
}

// The client name became the running inbound's user key when core/protocol
// moved off list positions, so an empty or padded name is no longer cosmetic:
// two nameless clients on one inbound are one identity to the service.
func TestSaveNormalizesClientName(t *testing.T) {
	db := newTestDB(t)
	var svc ClientService

	t.Run("empty name is rejected on create", func(t *testing.T) {
		data := json.RawMessage(`{"name":"","group":"user","inbounds":[],"links":[],"config":{}}`)
		if _, err := svc.Save(db, "new", data, "example.com"); err == nil {
			t.Fatal("a nameless client was accepted")
		}
	})

	t.Run("whitespace-only name is rejected", func(t *testing.T) {
		data := json.RawMessage(`{"name":"   ","group":"user","inbounds":[],"links":[],"config":{}}`)
		if _, err := svc.Save(db, "new", data, "example.com"); err == nil {
			t.Fatal("a whitespace-only name was accepted")
		}
	})

	// Not exempted for a cluster push either: the master keys its client map by
	// name, so it never pushes a nameless one, and one arriving anyway would
	// break the node's own inbound rather than just the sync.
	t.Run("cluster push is not exempt from the empty check", func(t *testing.T) {
		data := json.RawMessage(`{"name":"","group":"@cluster","inbounds":[],"links":[],"config":{}}`)
		if _, err := svc.Save(db, "new", data, "example.com"); err == nil {
			t.Fatal("a nameless cluster push was accepted")
		}
	})

	t.Run("the stored name is trimmed", func(t *testing.T) {
		data := json.RawMessage(`{"name":"  alice  ","group":"user","inbounds":[],"links":[],"config":{}}`)
		if _, err := svc.Save(db, "new", data, "example.com"); err != nil {
			t.Fatalf("save: %v", err)
		}
		var names []string
		db.Model(model.Client{}).Pluck("name", &names)
		if len(names) != 1 || names[0] != "alice" {
			t.Fatalf("stored names = %q, want [alice]", names)
		}
	})

	// Trimming has to happen before the duplicate check, or a padded copy of an
	// existing name walks straight past it and lands as a second row.
	t.Run("a padded duplicate is still a duplicate", func(t *testing.T) {
		data := json.RawMessage(`{"name":" alice","group":"user","inbounds":[],"links":[],"config":{}}`)
		if _, err := svc.Save(db, "new", data, "example.com"); err == nil {
			t.Fatal("a padded copy of an existing name was accepted")
		}
	})
}

// The bulk paths carry the same rule: addbulk imports hundreds at a time and
// editbulk is what apiv2 renames through.
func TestSaveBulkNormalizesClientNames(t *testing.T) {
	t.Run("addbulk rejects an empty name", func(t *testing.T) {
		db := newTestDB(t)
		var svc ClientService
		data := json.RawMessage(`[{"name":"ok","inbounds":[],"links":[],"config":{}},` +
			`{"name":"","inbounds":[],"links":[],"config":{}}]`)
		if _, err := svc.Save(db, "addbulk", data, "example.com"); err == nil {
			t.Fatal("a nameless client was accepted in a batch")
		}
		var n int64
		db.Model(model.Client{}).Count(&n)
		if n != 0 {
			t.Errorf("the batch was rejected but %d rows were written", n)
		}
	})

	t.Run("addbulk catches a duplicate that only trimming reveals", func(t *testing.T) {
		db := newTestDB(t)
		var svc ClientService
		data := json.RawMessage(`[{"name":"bob","inbounds":[],"links":[],"config":{}},` +
			`{"name":"bob ","inbounds":[],"links":[],"config":{}}]`)
		if _, err := svc.Save(db, "addbulk", data, "example.com"); err == nil {
			t.Fatal("two names differing only by padding were accepted in one batch")
		}
	})

	t.Run("editbulk rejects an empty name", func(t *testing.T) {
		db := newTestDB(t)
		var svc ClientService
		seed := model.Client{
			Name: "carol", Group: "user",
			Inbounds: json.RawMessage(`[]`), Links: json.RawMessage(`[]`), Config: json.RawMessage(`{}`),
		}
		if err := db.Create(&seed).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}
		data := json.RawMessage(`[{"id":` + strconv.Itoa(int(seed.Id)) +
			`,"name":"","inbounds":[],"links":[],"config":{}}]`)
		if _, err := svc.Save(db, "editbulk", data, "example.com"); err == nil {
			t.Fatal("a client was renamed to nothing")
		}
	})
}

// The operator is told which client by its label, description included (#261),
// while the client's own copy and the event's Subject keep the bare name: the
// description is the operator's note about the customer and must never reach
// the customer's Telegram, and the Subject is the cooldown key and the webhook's
// field.
func TestClientEventsKeepDescriptionsFromClients(t *testing.T) {
	const desc = "小龙 欠费30"
	events := clientEvents(
		[]model.Client{{Name: "gN3qa8", Desc: desc, TgId: 42}},
		[]expiringClient{{Name: "nprGX5", Desc: desc, TgId: 43, DaysLeft: 2}},
	)
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2", len(events))
	}

	depleted, expiring := events[0], events[1]
	if d := depleted.Data.(*notify.ClientData); !reflect.DeepEqual(d.Names, []string{"gN3qa8 (" + desc + ")"}) {
		t.Errorf("depleted names %q, want the label", d.Names)
	}
	if d := expiring.Data.(*notify.ClientData); d.Label != "nprGX5 ("+desc+")" {
		t.Errorf("expiring label %q, want the label", d.Label)
	}
	if expiring.Subject != "nprGX5" {
		t.Errorf("expiring subject %q, want the bare name", expiring.Subject)
	}

	for _, e := range events {
		d := e.Data.(*notify.ClientData)
		if len(d.Targets) != 1 {
			t.Fatalf("%s: %d targets, want 1", e.Kind, len(d.Targets))
		}
		for _, lang := range notify.Langs {
			if got := notify.RenderClient(e, d.Targets[0], lang); strings.Contains(got, "小龙") {
				t.Errorf("%s in %s tells the client the operator's note: %q", e.Kind, lang, got)
			}
		}
	}
}

// Deleting a client's only inbound used to store `"inbounds": null` (and
// `"links": null`): the filtered slice started nil and marshals to null. The
// edit drawer then failed to render its inbounds selector (issue #264).
func TestInboundDeleteLeavesEmptyArrays(t *testing.T) {
	db := newTestDB(t)
	client := model.Client{
		Name:     "solo",
		Config:   json.RawMessage(`{}`),
		Inbounds: json.RawMessage(`[7]`),
		Links:    json.RawMessage(`[{"type":"local","remark":"in-7","uri":"vless://x@example.com:443"}]`),
	}
	if err := db.Create(&client).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}
	var svc ClientService
	if err := svc.UpdateClientsOnInboundDelete(db, 7, "in-7"); err != nil {
		t.Fatalf("UpdateClientsOnInboundDelete: %v", err)
	}
	var after model.Client
	if err := db.First(&after, client.Id).Error; err != nil {
		t.Fatalf("read back: %v", err)
	}
	if got := strings.TrimSpace(string(after.Inbounds)); got != "[]" {
		t.Errorf("inbounds stored as %q, want []", got)
	}
	if got := strings.TrimSpace(string(after.Links)); got != "[]" {
		t.Errorf("links stored as %q, want []", got)
	}
}


func TestClusterClientResetEventIsAppliedOnce(t *testing.T) {
	db := newTestDB(t)
	svc := &ClientService{}
	seed := model.Client{
		Name: "managed-reset", Group: clusterGroup, Enable: true,
		Inbounds: json.RawMessage(`[]`), Links: json.RawMessage(`[]`), Config: json.RawMessage(`{}`),
		Up: 100, Down: 200, TotalUp: 300, TotalDown: 400,
	}
	if err := db.Create(&seed).Error; err != nil { t.Fatal(err) }
	edit := func(fields map[string]interface{}) model.Client {
		t.Helper()
		fields["id"] = seed.Id
		raw, err := json.Marshal(fields)
		if err != nil { t.Fatal(err) }
		if _, err := svc.Save(db, "edit", raw, "example.com"); err != nil { t.Fatal(err) }
		var got model.Client
		if err := db.First(&got, seed.Id).Error; err != nil { t.Fatal(err) }
		return got
	}
	got := edit(map[string]interface{}{"trafficResetAt": int64(0), "volume": int64(999)})
	if got.Up != 100 || got.Down != 200 || got.Volume != 999 { t.Fatalf("ordinary edit changed counters or lost limit: %+v", got) }
	got = edit(map[string]interface{}{"trafficResetAt": int64(1000)})
	if got.Up != 0 || got.Down != 0 || got.TotalUp != 400 || got.TotalDown != 600 || got.TrafficResetAt != 1000 {
		t.Fatalf("reset did not apply exactly once: %+v", got)
	}
	if err := db.Model(&seed).Updates(map[string]interface{}{"up": 7, "down": 9}).Error; err != nil { t.Fatal(err) }
	for _, marker := range []int64{1000, 500} {
		got = edit(map[string]interface{}{"trafficResetAt": marker})
		if got.Up != 7 || got.Down != 9 || got.TrafficResetAt != 1000 { t.Fatalf("repeated/stale reset cleared new usage: %+v", got) }
	}
}

func TestManualClientResetRecordsEventEvenWithZeroTraffic(t *testing.T) {
	db := newTestDB(t)
	svc := &ClientService{}
	seed := model.Client{Name: "manual-reset", Inbounds: json.RawMessage(`[]`), Links: json.RawMessage(`[]`), Config: json.RawMessage(`{}`)}
	if err := db.Create(&seed).Error; err != nil { t.Fatal(err) }
	data, err := json.Marshal(map[string]interface{}{"id": seed.Id, "up": 0, "down": 0})
	if err != nil { t.Fatal(err) }
	if _, err := svc.Save(db, "edit", data, "example.com"); err != nil { t.Fatal(err) }
	var got model.Client
	if err := db.First(&got, seed.Id).Error; err != nil { t.Fatal(err) }
	if got.TrafficResetAt <= 0 { t.Fatal("manual reset event was not stored") }
}
