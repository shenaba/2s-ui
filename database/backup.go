package database

import (
	"bytes"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/util"
	"github.com/shenaba/2s-ui/util/common"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// backupBatchSize bounds how many rows go into one INSERT. The backup file is
// opened with a plain gorm.Config, so the CreateBatchSize OpenDB sets does not
// reach it; without this the whole export fails with "too many SQL variables",
// stats being the table that gets there first. See model.InsertBatch.
const backupBatchSize = model.InsertBatch

func GetDb(exclude string) ([]byte, error) {
	exclude_changes, exclude_stats := false, false
	for _, table := range strings.Split(exclude, ",") {
		if table == "changes" {
			exclude_changes = true
		} else if table == "stats" {
			exclude_stats = true
		}
	}

	// A unique scratch path rather than a timestamped one: two exports entering
	// the same second would otherwise share it, and whichever finished first
	// would delete the file out from under the other.
	scratch, err := os.CreateTemp(config.GetDBFolderPath(), config.GetName()+"_*.db")
	if err != nil {
		return nil, err
	}
	dbPath := scratch.Name()
	// Only the name was wanted; SQLite opens the path itself, and on Windows it
	// cannot while this handle is still on it.
	scratch.Close()
	// Registered here rather than after the open below: CreateTemp has already
	// made the file, so a failing open would return above the registration and
	// leave it behind. Still registered before the close for the reason it
	// always was -- defers are LIFO, so this one runs last, and Windows refuses
	// to delete a file that is still open.
	defer os.Remove(dbPath)

	backupDb, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		return nil, err
	}
	defer func() {
		if sqlDB, e := backupDb.DB(); e == nil {
			_ = sqlDB.Close()
		}
	}()

	// Mirrors db.go's AutoMigrate list, minus model.LoginAttempt. That one is
	// deliberately left out: it holds the login limiter's in-flight failure
	// tallies and bans, so restoring a stale copy would either resurrect a ban
	// the operator has already waited out or hand an attacker back a spent
	// budget. Everything else has to be here -- a table missing from this list
	// is silently dropped on restore. Keep the order in step with db.go so the
	// two lists stay diffable.
	err = backupDb.AutoMigrate(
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
	)
	if err != nil {
		return nil, err
	}

	var settings []model.Setting
	var tls []model.Tls
	var certs []model.Cert
	var inbound []model.Inbound
	var outbound []model.Outbound
	var services []model.Service
	var endpoint []model.Endpoint
	var users []model.User
	var tokens []model.Tokens
	var clients []model.Client
	var nodes []model.Node
	var stats []model.Stats
	var targetStats []model.TargetStats
	var changes []model.Changes

	// Perform scans and handle errors
	// The rule sets in settings and the rules referencing them must come
	// from one snapshot, including when an import commits during a backup.
	var servers []model.DnsServer
	var routeRules []model.RouteRule
	var dnsRules []model.DnsRule
	if err := db.Transaction(func(tx *gorm.DB) error {
		for _, rows := range []any{&settings, &servers, &routeRules, &dnsRules} {
			if err := tx.Find(rows).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if len(settings) > 0 {
		if err := backupDb.CreateInBatches(settings, backupBatchSize).Error; err != nil {
			return nil, err
		}
	}
	if len(servers) > 0 {
		if err := backupDb.CreateInBatches(servers, backupBatchSize).Error; err != nil {
			return nil, err
		}
	}
	if err := backupRules(backupDb, routeRules, func(row model.RouteRule) (uint, bool) { return row.Id, row.Enable }); err != nil {
		return nil, err
	}
	if err := backupRules(backupDb, dnsRules, func(row model.DnsRule) (uint, bool) { return row.Id, row.Enable }); err != nil {
		return nil, err
	}
	if err := db.Model(&model.Tls{}).Scan(&tls).Error; err != nil {
		return nil, err
	} else if len(tls) > 0 {
		if err := backupDb.CreateInBatches(tls, backupBatchSize).Error; err != nil {
			return nil, err
		}
	}
	if err := db.Model(&model.Inbound{}).Scan(&inbound).Error; err != nil {
		return nil, err
	} else if len(inbound) > 0 {
		// Taken before the insert, which reads the default back into
		// the rows.
		var off []uint
		for _, row := range inbound {
			if !row.Enable {
				off = append(off, row.Id)
			}
		}
		if err := backupDb.CreateInBatches(inbound, backupBatchSize).Error; err != nil {
			return nil, err
		}
		if err := keepDisabled(backupDb, &model.Inbound{}, off); err != nil {
			return nil, err
		}
	}
	if err := db.Model(&model.Outbound{}).Scan(&outbound).Error; err != nil {
		return nil, err
	} else if len(outbound) > 0 {
		if err := backupDb.CreateInBatches(outbound, backupBatchSize).Error; err != nil {
			return nil, err
		}
	}
	if err := db.Model(&model.Service{}).Scan(&services).Error; err != nil {
		return nil, err
	} else if len(services) > 0 {
		if err := backupDb.CreateInBatches(services, backupBatchSize).Error; err != nil {
			return nil, err
		}
	}
	if err := db.Model(&model.Endpoint{}).Scan(&endpoint).Error; err != nil {
		return nil, err
	} else if len(endpoint) > 0 {
		if err := backupDb.CreateInBatches(endpoint, backupBatchSize).Error; err != nil {
			return nil, err
		}
	}
	if err := db.Model(&model.User{}).Scan(&users).Error; err != nil {
		return nil, err
	} else if len(users) > 0 {
		if err := backupDb.CreateInBatches(users, backupBatchSize).Error; err != nil {
			return nil, err
		}
	}
	// apiv2 tokens. Dropping them logs out every integration that talks to this
	// panel, and the token values cannot be read back out of the UI to restore
	// them by hand -- addToken only ever shows a token once.
	if err := db.Model(&model.Tokens{}).Scan(&tokens).Error; err != nil {
		return nil, err
	} else if len(tokens) > 0 {
		if err := backupDb.CreateInBatches(tokens, backupBatchSize).Error; err != nil {
			return nil, err
		}
	}
	if err := db.Model(&model.Client{}).Scan(&clients).Error; err != nil {
		return nil, err
	} else if len(clients) > 0 {
		if err := backupDb.CreateInBatches(clients, backupBatchSize).Error; err != nil {
			return nil, err
		}
	}
	// Node rows carry the apiv2 token this panel authenticates to each node
	// with, and it is write-only in the UI (service/node.go redacts it on read),
	// so a backup without them cannot rebuild a cluster. That the backup file
	// therefore holds live credentials is not new -- it already carries the
	// users table's password hashes and the settings table's session secret.
	if err := db.Model(&model.Node{}).Scan(&nodes).Error; err != nil {
		return nil, err
	} else if len(nodes) > 0 {
		// Taken before the insert, which reads the default back into
		// the rows.
		var off []uint
		for _, row := range nodes {
			if !row.Enable {
				off = append(off, row.Id)
			}
		}
		if err := backupDb.CreateInBatches(nodes, backupBatchSize).Error; err != nil {
			return nil, err
		}
		if err := keepDisabled(backupDb, &model.Node{}, off); err != nil {
			return nil, err
		}
	}
	// 手动登记的证书记录也要带走,漏了它们会在恢复后从证书页静默消失
	if err := db.Model(&model.Cert{}).Scan(&certs).Error; err != nil {
		return nil, err
	} else if len(certs) > 0 {
		if err := backupDb.CreateInBatches(certs, backupBatchSize).Error; err != nil {
			return nil, err
		}
	}

	if !exclude_stats {
		if err := db.Model(&model.Stats{}).Scan(&stats).Error; err != nil {
			return nil, err
		}
		if len(stats) > 0 {
			if err := backupDb.CreateInBatches(stats, backupBatchSize).Error; err != nil {
				return nil, err
			}
		}
		if err := db.Model(&model.TargetStats{}).Scan(&targetStats).Error; err != nil {
			return nil, err
		}
		if len(targetStats) > 0 {
			if err := backupDb.CreateInBatches(targetStats, backupBatchSize).Error; err != nil {
				return nil, err
			}
		}
	}
	if !exclude_changes {
		if err := db.Model(&model.Changes{}).Scan(&changes).Error; err != nil {
			return nil, err
		}
		if len(changes) > 0 {
			if err := backupDb.CreateInBatches(changes, backupBatchSize).Error; err != nil {
				return nil, err
			}
		}
	}

	// Update WAL
	err = backupDb.Exec("PRAGMA wal_checkpoint;").Error
	if err != nil {
		return nil, err
	}

	bdb, _ := backupDb.DB()
	bdb.Close()

	// Open the file for reading
	file, err := os.Open(dbPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	// Read the file contents
	fileContents, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}

	return fileContents, nil
}

// tlsPairSides are the certificate/key settings the web and sub servers load
// when they start, with the two settings under which they do not: the proxy
// terminates TLS (not on Windows, where the nginx mode does not exist), or ACME
// issues the certificate. service.certPairSides judges a settings save the same
// way.
var tlsPairSides = []struct{ cert, key, mode, nginx string }{
	{"webCertFile", "webKeyFile", "webCertMode", "webNginx"},
	{"subCertFile", "subKeyFile", "subCertMode", "subNginx"},
}

// clearUnusableTLS empties every certificate/key pair in the database at path
// that this server would load and cannot, and returns the keys it emptied. A
// backup carries the paths of the server it was taken on; restored elsewhere,
// they stopped the panel at the restart that follows the import (upstream
// #1374). A half-set pair is cleared too: the servers refuse to start on one of
// those just the same.
func clearUnusableTLS(path string) ([]string, error) {
	candidate, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		return nil, common.NewErrorf("Error checking db: %v", err)
	}
	defer func() {
		if sqlDB, e := candidate.DB(); e == nil {
			_ = sqlDB.Close()
		}
	}()
	if !candidate.Migrator().HasTable(&model.Setting{}) {
		return nil, nil
	}

	var cleared []string
	for _, side := range tlsPairSides {
		values := map[string]string{}
		for _, key := range []string{side.cert, side.key, side.mode, side.nginx} {
			var row model.Setting
			if err := candidate.Where("key = ?", key).Limit(1).Find(&row).Error; err != nil {
				return nil, common.NewErrorf("Error reading %s: %v", key, err)
			}
			values[key] = strings.TrimSpace(row.Value)
		}
		if runtime.GOOS != "windows" && values[side.nginx] == "true" {
			continue
		}
		if values[side.mode] == "acme" {
			continue
		}
		cert, key := values[side.cert], values[side.key]
		if cert == "" && key == "" {
			continue
		}
		if cert != "" && key != "" {
			_, loadErr := util.LoadX509KeyPair(cert, key)
			if loadErr == nil {
				continue
			}
			logger.Warning("import: clearing ", side.cert, " and ", side.key, ": ", loadErr)
		} else {
			logger.Warning("import: clearing ", side.cert, " and ", side.key, ": only one of the pair is set")
		}
		pair := []string{side.cert, side.key}
		if err := candidate.Model(&model.Setting{}).Where("key IN ?", pair).Update("value", "").Error; err != nil {
			return nil, common.NewErrorf("Error clearing %s and %s: %v", side.cert, side.key, err)
		}
		cleared = append(cleared, pair...)
	}
	return cleared, nil
}

func IsSQLiteDB(file io.Reader) (bool, error) {
	signature := []byte("SQLite format 3\x00")
	buf := make([]byte, len(signature))
	_, err := io.ReadFull(file, buf)
	if err != nil {
		return false, err
	}
	return bytes.Equal(buf, signature), nil
}

// keepDisabled writes enable=false back onto rows an insert switched on. The
// column defaults to true, and gorm leaves a false value that has a default out
// of an insert -- and then reads the default back into the struct -- so every
// switched-off inbound or node came back switched on from a backup.
func keepDisabled(tx *gorm.DB, table any, ids []uint) error {
	for start := 0; start < len(ids); start += backupBatchSize {
		end := min(start+backupBatchSize, len(ids))
		if err := tx.Model(table).Where("id IN ?", ids[start:end]).Update("enable", false).Error; err != nil {
			return err
		}
	}
	return nil
}

// quickCheck runs PRAGMA quick_check on db: nil for "ok", otherwise an error
// naming the first problems it reports (it reports one per row).
func quickCheck(db *gorm.DB) error {
	var results []string
	if err := db.Raw("PRAGMA quick_check").Scan(&results).Error; err != nil {
		return common.NewErrorf("Error checking db integrity: %v", err)
	}
	if len(results) == 1 && results[0] == "ok" {
		return nil
	}
	if len(results) > 3 {
		results = append(results[:3], "...")
	}
	return common.NewErrorf("Database integrity check failed: %s", strings.Join(results, "; "))
}

func backupRules[T any](dest *gorm.DB, rows []T, state func(T) (uint, bool)) error {
	if len(rows) == 0 {
		return nil
	}
	var off []uint
	for _, row := range rows {
		if id, on := state(row); !on {
			off = append(off, id)
		}
	}
	if err := dest.CreateInBatches(rows, backupBatchSize).Error; err != nil {
		return err
	}
	return keepDisabled(dest, new(T), off)
}
