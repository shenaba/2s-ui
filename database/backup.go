package database

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/shenaba/2s-ui/cmd/migration"
	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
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
	if err := db.Model(&model.Setting{}).Scan(&settings).Error; err != nil {
		return nil, err
	} else if len(settings) > 0 {
		if err := backupDb.CreateInBatches(settings, backupBatchSize).Error; err != nil {
			return nil, err
		}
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

// ImportDB replaces the live database with the upload and restarts the app. It
// returns the TLS settings it had to clear because this server cannot load the
// certificate they point at (see clearUnusableTLS); those servers come back on
// HTTP.
func ImportDB(file multipart.File) ([]string, error) {
	cleared, err := importDB(file)
	if err != nil {
		return nil, err
	}

	// Restart app
	if err = SendSighup(); err != nil {
		return cleared, common.NewErrorf("Error restarting app: %v", err)
	}
	return cleared, nil
}

func importDB(file multipart.File) (cleared []string, err error) {
	// Check if the file is a SQLite database
	isValidDb, err := IsSQLiteDB(file)
	if err != nil {
		return nil, common.NewErrorf("Error checking db file format: %v", err)
	}
	if !isValidDb {
		return nil, common.NewError("Invalid db file format")
	}

	// Reset the file reader to the beginning
	_, err = file.Seek(0, 0)
	if err != nil {
		return nil, common.NewErrorf("Error resetting file reader: %v", err)
	}

	// Save the file as temporary file
	tempPath := fmt.Sprintf("%s.temp", config.GetDBPath())
	// Remove the existing fallback file (if any) before creating one
	_, err = os.Stat(tempPath)
	if err == nil {
		errRemove := os.Remove(tempPath)
		if errRemove != nil {
			return nil, common.NewErrorf("Error removing existing temporary db file: %v", errRemove)
		}
	}
	// Create the temporary file
	tempFile, err := os.Create(tempPath)
	if err != nil {
		return nil, common.NewErrorf("Error creating temporary db file: %v", err)
	}
	defer tempFile.Close()

	// Remove temp file before returning
	defer os.Remove(tempPath)

	// Close old DB
	old_db, _ := db.DB()
	old_db.Close()

	// The package-level handle outlives that Close, so any path returning from
	// here on without reopening leaves GetDB serving a *gorm.DB whose pool is
	// shut: every later query fails with "sql: database is closed" and the
	// panel stays up but unusable until someone restarts it by hand. Reopen on
	// the way out unless the success path below already did.
	dbReopened := false
	// Whether config.GetDBPath() still holds the panel's own database. It stops
	// doing so the moment the upload is moved into place, and only a successful
	// rollback puts it back -- reopening in between would bring the panel up on
	// the uploaded data, whose users table is not the operator's.
	dbPathIsOriginal := true
	defer func() {
		if dbReopened {
			return
		}
		if !dbPathIsOriginal {
			logger.Error("import left the uploaded database in place and could not roll back, not reopening")
			return
		}
		// Only reopen a database that is still there. InitDB creates the file
		// when it is missing and initUser then seeds admin/admin, so on the path
		// that leaves nothing behind -- the move below failing and the rollback
		// failing with it -- reopening would swap the operator's data for an
		// empty panel anyone can log into. Their database is kept at
		// fallbackPath there; putting it back is not this defer's job.
		if _, statErr := os.Stat(config.GetDBPath()); statErr != nil {
			logger.Error("import left no database in place, not reopening: ", statErr)
			return
		}
		if err := InitDB(config.GetDBPath()); err != nil {
			logger.Warning("import aborted and reopening the database failed: ", err)
		}
	}()

	// Save uploaded file to temporary file
	_, err = io.Copy(tempFile, file)
	if err != nil {
		return nil, common.NewErrorf("Error saving db: %v", err)
	}
	// Close before the renames below rather than leaving it to the deferred
	// Close, which only runs once this function returns: Windows refuses to
	// rename a file that is still open, so every import on that platform used
	// to die at "Error moving db file". The defer stays as a safety net for
	// the early returns above.
	if err = tempFile.Close(); err != nil {
		return nil, common.NewErrorf("Error saving db: %v", err)
	}

	// Check if we can init db or not
	newDb, err := gorm.Open(sqlite.Open(tempPath), &gorm.Config{})
	if err != nil {
		return nil, common.NewErrorf("Error checking db: %v", err)
	}
	// Opening reads nothing past the header, so a file with the right magic
	// and corrupt pages got this far and was moved into place (upstream
	// #1358). quick_check is the cheap scan: integrity_check also re-validates
	// every index entry, which an upload the operator is waiting on is not
	// worth.
	integrity := quickCheck(newDb)
	newDb_db, _ := newDb.DB()
	if newDb_db != nil {
		newDb_db.Close()
	}
	if integrity != nil {
		return nil, integrity
	}

	// Before the upload replaces anything: a pair this server cannot load
	// would stop the panel at the restart below, with nothing left to reach
	// it through and fix it from (upstream #1374).
	if cleared, err = clearUnusableTLS(tempPath); err != nil {
		return nil, err
	}

	// Backup the current database for fallback
	fallbackPath := fmt.Sprintf("%s.backup", config.GetDBPath())
	// An existing one here is not stale scratch. An earlier import that could
	// not roll back deliberately leaves the operator's database at this path and
	// names it in the error it returns, and retrying the import is the natural
	// reaction to that failure -- so deleting it, which is what this used to do,
	// would destroy the last copy on exactly the path that was trying to save
	// it. Archive it under a dated name instead and say where it went.
	if _, statErr := os.Stat(fallbackPath); statErr == nil {
		archived := fallbackPath + "." + time.Now().Format("20060102-150405")
		if errRename := os.Rename(fallbackPath, archived); errRename != nil {
			return nil, common.NewErrorf("Error archiving the database an earlier failed import left at %s: %v", fallbackPath, errRename)
		}
		logger.Warning("a database preserved by an earlier failed import was archived at ", archived)
	}
	// Move the current database to the fallback location
	err = os.Rename(config.GetDBPath(), fallbackPath)
	if err != nil {
		return nil, common.NewErrorf("Error backing up temporary db file: %v", err)
	}

	// Removed only once the import has actually taken. On the two paths below
	// where restoring it failed, this file is the operator's last copy of their
	// data, and deleting it here would turn a failed rename into an
	// unrecoverable one.
	importDone := false
	defer func() {
		if importDone {
			os.Remove(fallbackPath)
		}
	}()

	// Move temp to DB path
	err = os.Rename(tempPath, config.GetDBPath())
	if err != nil {
		errRename := os.Rename(fallbackPath, config.GetDBPath())
		if errRename != nil {
			return nil, common.NewErrorf("Error moving db file and restoring fallback: %v -- the original database is kept at %s", errRename, fallbackPath)
		}
		return nil, common.NewErrorf("Error moving db file: %v", err)
	}
	dbPathIsOriginal = false

	// Migrate DB. A failed migration leaves the imported file half-repaired,
	// so restore the fallback instead of booting on it.
	err = migration.MigrateDb()
	if err == nil {
		err = InitDB(config.GetDBPath())
	}
	if err != nil {
		// InitDB opens the pool before it can fail in AutoMigrate or initUser,
		// and the rollback below renames over that very path -- which Windows
		// refuses while this process still holds it open, making the rollback
		// impossible rather than merely unlikely. Release it first.
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
		errRename := os.Rename(fallbackPath, config.GetDBPath())
		if errRename != nil {
			return nil, common.NewErrorf("Error migrating db and restoring fallback: %v -- the original database is kept at %s", errRename, fallbackPath)
		}
		dbPathIsOriginal = true
		return nil, common.NewErrorf("Error migrating db: %v", err)
	}
	dbReopened = true
	importDone = true
	return cleared, nil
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
			_, loadErr := tls.LoadX509KeyPair(cert, key)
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
	_, err := file.Read(buf)
	if err != nil {
		return false, err
	}
	return bytes.Equal(buf, signature), nil
}

func SendSighup() error {
	// Get the current process
	process, err := os.FindProcess(os.Getpid())
	if err != nil {
		return err
	}

	// Send SIGHUP to the current process
	go func() {
		time.Sleep(3 * time.Second)
		if runtime.GOOS == "windows" {
			err = process.Kill()
		} else {
			err = process.Signal(syscall.SIGHUP)
		}
		if err != nil {
			logger.Error("send signal SIGHUP failed:", err)
		}
	}()
	return nil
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
