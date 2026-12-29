package database

import (
	"encoding/json"
	"log"
	"os"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/database/jsonsql"
	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var db *gorm.DB

func initUser() error {
	var count int64
	err := db.Model(&model.User{}).Count(&count).Error
	if err != nil {
		return err
	}
	if count == 0 {
		user := &model.User{
			Username: "admin",
			Password: "admin",
		}
		return db.Create(user).Error
	}
	return nil
}

func OpenDB(dbPath string) error {
	dir := path.Dir(dbPath)
	// 0700, not 01740. That leading 01000 is not Go's sticky bit -- os.ModeSticky
	// is 1<<24, so the bit was simply masked away and the directory came out
	// 0740, group-readable. MkdirAll does nothing to a directory that already
	// exists, hence the explicit Chmod: an install created before this keeps its
	// old mode otherwise.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}

	var gormLogger logger.Interface

	if config.IsDebug() {
		gormLogger = logger.Default
	} else {
		gormLogger = logger.Discard
	}

	c := &gorm.Config{
		Logger: gormLogger,
		// Every Create of a slice is split, so none can run into SQLite's
		// bound-variable limit. See model.InsertBatch.
		CreateBatchSize: model.InsertBatch,
	}
	sep := "?"
	if strings.Contains(dbPath, "?") {
		sep = "&"
	}
	// _cache_size=-200 caps each connection's page cache at ~200 KiB
	// (default is ~2 MiB), reducing memory amplification if a connection
	// escapes the pool.
	//
	// _txlock=immediate makes every transaction take the write lock up front.
	// Without it a deferred transaction that reads and then writes — which is
	// what every read-modify-write here is, client.Links being the hottest —
	// gets SQLITE_BUSY when another connection committed in between, and
	// _busy_timeout does NOT cover that case: the busy handler is not invoked
	// for a stale-snapshot conflict, so the transaction just fails. Taking the
	// lock at BEGIN turns that into an ordinary lock wait, which _busy_timeout
	// does cover. Every transaction in this codebase writes, so nothing pays
	// for a write lock it does not need.
	dsn := dbPath + sep + "_busy_timeout=10000&_journal_mode=WAL&_cache_size=-200&_txlock=immediate"
	var err error
	db, err = gorm.Open(sqlite.Open(dsn), c)
	if err != nil {
		return err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	sqlDB.SetMaxOpenConns(25)
	sqlDB.SetMaxIdleConns(2)
	sqlDB.SetConnMaxLifetime(time.Hour)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)

	// SQLite creates the file 0666 & ~umask. The owner-only directory above
	// already shields it in place, but a database that is copied, moved or
	// restored out of a backup carries its own mode with it -- and this file
	// holds every client's credentials and the panel's session secret. The two
	// sidecars hold the same pages.
	//
	// Not fatal on Windows, where Chmod only moves the read-only bit and the
	// directory ACL is what actually governs access.
	if runtime.GOOS != "windows" {
		for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
			if err := os.Chmod(p, 0o600); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}

	if config.IsDebug() {
		db = db.Debug()
	}
	return nil
}

func InitDB(dbPath string) error {
	err := OpenDB(dbPath)
	if err != nil {
		return err
	}

	if err := seedRoutingDefaultsProfile(db); err != nil {
		return err
	}

	// Default Outbounds
	if !db.Migrator().HasTable(&model.Outbound{}) {
		db.Migrator().CreateTable(&model.Outbound{})
		defaultOutbound := []model.Outbound{
			{Type: "direct", Tag: "direct", Options: json.RawMessage(`{}`)},
		}
		db.Create(&defaultOutbound)
	}

	if err = dedupStats(); err != nil {
		return err
	}

	models := []interface{}{
		&model.Setting{},
		&model.RouteRule{},
		&model.DnsRule{},
		&model.DnsServer{},
		&model.Tls{},
		&model.Inbound{},
		&model.Outbound{},
		&model.Service{},
		&model.Endpoint{},
		&model.User{},
		&model.Tokens{},
		&model.Stats{},
		&model.TargetStats{},
		&model.Client{},
		&model.Changes{},
		&model.Node{},
		&model.Cert{},
		&model.LoginAttempt{},
	}
	err = db.AutoMigrate(models...)
	if err != nil {
		return err
	}
	// Ahead of every migration below, each of which loads rows into these
	// columns and would fail on a TEXT one.
	err = normalizeJSONStorage(db, models...)
	if err != nil {
		return err
	}
	// Existing assignments (including disabled clients) establish that this
	// listener was configured for panel-managed credentials. Once true, the
	// marker stays set even if the last assignment is later deleted.
	if err := backfillInboundClientRequirements(db); err != nil {
		return err
	}
	err = initUser()
	if err != nil {
		return err
	}

	// Back up a database with retired services before the other 1.14
	// migrations rewrite any of its configuration.
	if err = migrateRemovedServices(dbPath); err != nil {
		return err
	}

	if err = backfillAPISecrets(db); err != nil {
		return err
	}
	// The sing-box 1.14 option migrations. Each is one-shot and marks itself
	// done with its own settings row, so they cost one indexed lookup per start
	// after the first. Order matters only for the first two: migrateSingBox114
	// rewrites an inline tls.acme block into a certificate_provider, which
	// migrateCertificateProviders then hoists into the shared list.
	err = migrateSingBox114()
	if err != nil {
		return err
	}
	err = migrateCertificateProviders()
	if err != nil {
		return err
	}
	err = repairRuleSetHTTPClients()
	if err != nil {
		return err
	}
	// After the repair, which can leave a rule-set with no client at all.
	err = migrateExplicitRuleSetHTTPClients()
	if err != nil {
		return err
	}
	err = migrateHysteriaQUICFields()
	if err != nil {
		return err
	}
	err = migrateRemovedOptions()
	if err != nil {
		return err
	}
	err = migrateRemovedServerECH()
	if err != nil {
		return err
	}
	if err = migrateRuleActionOptions(); err != nil {
		return err
	}
	err = migrateResetSchedule()
	if err != nil {
		return err
	}
	err = migrateInboundTraffic()
	if err != nil {
		return err
	}
	// Finish before accepting priority edits or a retry could undo them.
	if err := migrateClientInboundOrder(); err != nil {
		return err
	}
	// Not fatal: without it a client cannot use a mieru inbound, which is no
	// reason to stop every other inbound from starting.
	if err := backfillMieruClientConfig(); err != nil {
		log.Printf("clients: mieru credentials not backfilled: %v", err)
	}
	// Without one, a master refuses to sync this panel's inbounds until it has
	// them (readNodeInbounds); the next start retries.
	if err := backfillInboundUids(); err != nil {
		log.Printf("inbounds: identities not backfilled: %v", err)
	}
	if err := migrateReplicaLinks(); err != nil {
		log.Printf("nodes: replica links migration deferred: %v", err)
	}
	// After the replica links: it edits only this panel's own inbounds'.
	if err := migrateRealityMLKEMLinks(); err != nil {
		log.Printf("links: Reality ML-KEM parameter not added yet: %v", err)
	}
	if err := migrateNodeTrafficIDs(); err != nil {
		log.Printf("nodes: traffic ID migration deferred: %v", err)
	}
	// The two deprecations that cannot be migrated without changing how names
	// resolve are reported for the operator instead; see migrateSingBox114.
	reportSingBox114Manual()
	// Clients no query can read are left out of every answer rather than
	// failing it; this says which ones.
	reportUnreadableClients()

	return nil
}

// Upgrade only the old name-keyed cache in the existing Baselines column.
// A name is never used for identity during ordinary traffic collection.
func migrateNodeTrafficIDs() error {
	return db.Transaction(func(tx *gorm.DB) error {
		var nodes []model.Node
		if err := tx.Select("id", "baselines").Find(&nodes).Error; err != nil {
			return err
		}
		if len(nodes) == 0 {
			return nil
		}
		var clients []model.Client
		if err := tx.Select("id", "name").Find(&clients).Error; err != nil {
			return err
		}
		ids := map[string]uint{}
		for _, c := range clients {
			if _, exists := ids[c.Name]; exists {
				ids[c.Name] = 0
			} else {
				ids[c.Name] = c.Id
			}
		}
		for _, n := range nodes {
			if len(n.Baselines) == 0 {
				continue
			}
			var current model.NodeTrafficSnapshots
			if json.Unmarshal(n.Baselines, &current) == nil && current.ByID != nil {
				continue
			}
			var old map[string]model.NodeTrafficCounter
			if err := json.Unmarshal(n.Baselines, &old); err != nil {
				log.Printf("nodes: unreadable traffic cache for node %d: %v", n.Id, err)
				continue
			}
			current.ByID = map[uint]model.NodeTrafficCounter{}
			ambiguous := false
			for name, v := range old {
				if id, ok := ids[name]; ok {
					if id == 0 {
						ambiguous = true
						break
					}
					current.ByID[id] = v
				}
			}
			if ambiguous {
				log.Printf("nodes: traffic ID migration for node %d requires unique existing client names", n.Id)
				continue
			}
			raw, err := json.Marshal(current)
			if err != nil {
				return err
			}
			if err := tx.Model(&n).UpdateColumn("baselines", raw).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// dedupStats merges traffic for duplicate groups of (resource, tag, date_time, direction)
func dedupStats() error {
	if !db.Migrator().HasTable(&model.Stats{}) {
		return nil
	}

	var dupGroups int64
	err := db.Raw("SELECT COUNT(*) FROM (SELECT 1 FROM stats GROUP BY resource, tag, date_time, direction HAVING COUNT(*) > 1)").Scan(&dupGroups).Error
	if err != nil {
		return err
	}
	if dupGroups == 0 {
		return nil
	}
	log.Printf("stats: collapsing %d duplicate group(s) before adding unique index", dupGroups)

	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`CREATE TEMP TABLE stats_dedup AS
			SELECT MIN(id) AS id, resource, tag, date_time, direction, SUM(traffic) AS traffic
			FROM stats GROUP BY resource, tag, date_time, direction`).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM stats").Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO stats (id, resource, tag, date_time, direction, traffic)
			SELECT id, resource, tag, date_time, direction, traffic FROM stats_dedup`).Error; err != nil {
			return err
		}
		return tx.Exec("DROP TABLE stats_dedup").Error
	})
}

func GetDB() *gorm.DB {
	return db
}

// CloseDBForTest closes the pool and puts the package back to its pre-InitDB
// state. A test that installs a global DB has to call it: closing without
// clearing the handle would leave GetDB serving a live *gorm.DB wrapped around
// a dead pool, which fails as "sql: database is closed" from somewhere that
// never opened one.
//
// Named for tests because it must not become a shutdown hook. Clearing the
// handle makes GetDB return nil, which no caller checks; APP.Stop runs
// cronJob.Stop first but that does not wait for in-flight jobs, and the
// scheduler is built without cron.Recover, so the first GetDB().Model(...) in a
// still-running job would panic the process instead of logging. Shutdown leaves
// the pool open and lets the process exit take it down.
func CloseDBForTest() error {
	if db == nil {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	db = nil
	return sqlDB.Close()
}

func IsNotFound(err error) bool {
	return err == gorm.ErrRecordNotFound
}

func backfillInboundClientRequirements(db *gorm.DB) error {
	return db.Exec(`UPDATE inbounds SET require_clients = true
		WHERE node_id IS NULL AND require_clients = false AND EXISTS (
			SELECT 1 FROM clients, ` + jsonsql.Each("clients.inbounds") + ` AS bound
			WHERE bound.value = inbounds.id
		)`).Error
}

// Idempotent on every startup, including an older backup restored after
// the migration version has already advanced.
func backfillAPISecrets(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var services []model.Service
		if err := tx.Where("type = ?", "api").Find(&services).Error; err != nil {
			return err
		}
		for _, srv := range services {
			changed, err := srv.EnsureAPISecret()
			if err != nil {
				return err
			}
			if changed {
				if err := tx.Model(&srv).UpdateColumn("options", srv.Options).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}
