package database

import (
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shenaba/2s-ui/cmd/migration"
	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// Serialize restores, including the period while the panel restarts. Otherwise
// a second import could overwrite the first import's rollback database.
var restoreMu sync.Mutex

func restorePaths() (path, fallback, marker string) {
	path = config.GetDBPath()
	return path, path + ".backup", path + ".restore-pending"
}

func PendingImport() bool {
	_, _, marker := restorePaths()
	_, err := os.Stat(marker)
	return err == nil
}

// ImportDB validates and installs an uploaded database, then requests a restart.
// The original is kept until the app acknowledges successful activation.
func ImportDB(file multipart.File) ([]string, error) {
	if !restoreMu.TryLock() {
		return nil, fmt.Errorf("the app is restarting or restoring a database")
	}
	defer restoreMu.Unlock()

	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		return nil, err
	}
	cleared, err := importDB(file)
	if err != nil {
		return nil, err
	}
	_, _, marker := restorePaths()
	job, err := os.ReadFile(marker)
	if err != nil {
		if rollbackErr := resolvePendingImport(false, true); rollbackErr != nil {
			return nil, fmt.Errorf("reading restore marker: %w; rollback: %v", err, rollbackErr)
		}
		return nil, err
	}
	go func() {
		// Give the import response time to reach the browser before stopping
		// the web server. On Windows the service supervisor restarts us.
		time.Sleep(3 * time.Second)
		restoreMu.Lock()
		defer restoreMu.Unlock()
		// Another SIGHUP may have already processed this restore. A later
		// import has a different token and its own timer.
		pending, err := os.ReadFile(marker)
		if err != nil || string(pending) != string(job) {
			return
		}
		if runtime.GOOS == "windows" {
			err = p.Kill()
		} else {
			err = p.Signal(syscall.SIGHUP)
		}
		if err != nil {
			logger.Error("database restore restart signal failed: ", err)
			if err = resolvePendingImport(false, true); err != nil {
				logger.Error("database restore rollback failed: ", err)
			}
		}
	}()
	return cleared, nil
}

// RecoverInterruptedImport prevents InitDB from seeding a new default account
// if the process exited after moving the old file but before installing the new
// one. If both files are present, startup will try the candidate as usual.
func RecoverInterruptedImport() error {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	if !PendingImport() {
		return nil
	}
	path, fallback, marker := restorePaths()
	if _, err := os.Stat(fallback); os.IsNotExist(err) {
		if _, err := os.Stat(path); err != nil {
			return err
		}
		return os.Remove(marker)
	} else if err != nil {
		return err
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := restoreOriginal(path, fallback); err != nil {
			return err
		}
		return os.Remove(marker)
	} else {
		return err
	}
}

// FinishPendingImport confirms successful startup or restores the prior
// database. A rollback requires all users of the failed app to be stopped.
func FinishPendingImport(ok bool) error {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	return resolvePendingImport(ok, true)
}

// StartWithImportRecovery serializes the cold boot with ImportDB so the web
// listener cannot accept another restore before this one is finalized.
func StartWithImportRecovery(start func() error, stop, reset func()) error {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	if !PendingImport() {
		return start()
	}
	err := tryRestoreActivation(start)
	if err == nil {
		reportImportComplete()
		return nil
	}
	stop()
	logger.Error("database restore failed to start; restoring original: ", err)
	if err := resolvePendingImport(false, false); err != nil {
		return fmt.Errorf("database restore rollback failed: %w", err)
	}
	reset()
	return start()
}

// RestartWithImportRecovery also guards ordinary SIGHUP restarts from racing
// a database swap already underway.
func RestartWithImportRecovery(restart, start func() error, stop func()) error {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	if !PendingImport() {
		return restart()
	}
	err := tryRestoreActivation(restart)
	if err == nil {
		reportImportComplete()
		return nil
	}
	stop()
	logger.Error("database restore failed to restart; restoring original: ", err)
	if err := resolvePendingImport(false, true); err != nil {
		return fmt.Errorf("database restore rollback failed: %w", err)
	}
	return start()
}

// Router construction and startup can panic on malformed options. Treat that
// like any other activation failure for a restore, not for ordinary startup.
func tryRestoreActivation(start func() error) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = fmt.Errorf("restored database activation panicked: %v", value)
		}
	}()
	return start()
}

func reportImportComplete() {
	if err := resolvePendingImport(true, true); err != nil {
		logger.Error("finalizing database restore: ", err)
	}
}

func resolvePendingImport(ok, reopen bool) error {
	if !PendingImport() {
		return nil
	}
	path, fallback, marker := restorePaths()
	if !ok {
		if db != nil {
			if pool, err := db.DB(); err == nil {
				if err := pool.Close(); err != nil {
					return err
				}
			}
		}
		if err := restoreOriginal(path, fallback); err != nil {
			return err
		}
		if reopen {
			if err := OpenDB(path); err != nil {
				return err
			}
		}
	}
	if err := os.Remove(marker); err != nil {
		return err
	}
	if ok {
		// Clear the marker first. If cleanup is interrupted, the fallback
		// is kept and archived by the next import, not assumed pending.
		if err := os.Remove(fallback); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func restoreOriginal(path, fallback string) error {
	// These sidecars belong to the failed candidate, not the original.
	// The original's WAL was checkpointed on closing the live pool.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.Remove(path + suffix); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("removing failed database sidecar: %w (original kept at %s)", err, fallback)
		}
	}
	if err := os.Rename(fallback, path); err != nil {
		return fmt.Errorf("restoring original database: %w (kept at %s)", err, fallback)
	}
	return nil
}

// importDB is called with restoreMu held (or synchronously by tests).
func importDB(file multipart.File) ([]string, error) {
	path, fallback, marker := restorePaths()
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("a database restore is already awaiting restart")
	}
	valid, err := IsSQLiteDB(file)
	if err != nil {
		return nil, fmt.Errorf("checking uploaded database header: %w", err)
	}
	if !valid {
		return nil, fmt.Errorf("invalid database file format")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	temp, err := os.CreateTemp(filepath.Dir(path), ".restore-*.db")
	if err != nil {
		return nil, err
	}
	tempPath := temp.Name()
	defer func() {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			_ = os.Remove(tempPath + suffix)
		}
	}()
	_, copyErr := io.Copy(temp, file)
	closeErr := temp.Close()
	if copyErr != nil {
		return nil, copyErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	// No upload is ever moved into place before it passes preflight. In
	// particular, bad backups don't interrupt users of the live pool.
	if err := validateRestoreDB(tempPath); err != nil {
		return nil, err
	}
	cleared, err := clearUnusableTLS(tempPath)
	if err != nil {
		return nil, err
	}
	if err := restoreSidecarsClosed(tempPath); err != nil {
		return nil, err
	}

	if _, err := os.Stat(fallback); err == nil {
		archived := fallback + "." + fmt.Sprint(time.Now().UnixNano())
		if err := os.Rename(fallback, archived); err != nil {
			return nil, err
		}
		logger.Warning("previous database rollback copy archived at ", archived)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	pool, err := db.DB()
	if err != nil {
		return nil, err
	}
	reopen := func(cause error) ([]string, error) {
		if err := OpenDB(path); err != nil {
			return nil, fmt.Errorf("%w; reopening original database: %v", cause, err)
		}
		return nil, cause
	}
	if err := pool.Close(); err != nil {
		return reopen(err)
	}
	if err := restoreSidecarsClosed(path); err != nil {
		return reopen(err)
	}
	if err := os.WriteFile(marker, []byte(filepath.Base(tempPath)), 0o600); err != nil {
		return reopen(err)
	}
	if err := os.Rename(path, fallback); err != nil {
		_ = os.Remove(marker)
		return reopen(err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		if rollbackErr := resolvePendingImport(false, true); rollbackErr != nil {
			return nil, fmt.Errorf("installing uploaded database: %w; rollback: %v", err, rollbackErr)
		}
		return nil, err
	}
	// Keep applying the normal migrations for supported older backups.
	err = migration.MigrateDbQuietly()
	if err == nil {
		err = InitDB(path)
	}
	if err != nil {
		if rollbackErr := resolvePendingImport(false, true); rollbackErr != nil {
			return nil, fmt.Errorf("Error migrating db: %w; rollback: %v", err, rollbackErr)
		}
		return nil, fmt.Errorf("Error migrating db: %w", err)
	}
	return cleared, nil
}

func restoreSidecarsClosed(path string) error {
	// When SQLite closes the last connection, it checkpoints the WAL and
	// deletes its sidecars. Never discard nonempty data left in a sidecar.
	for _, suffix := range []string{"-wal", "-journal", "-shm"} {
		sidecar := path + suffix
		if info, err := os.Stat(sidecar); err == nil {
			if suffix != "-shm" && info.Size() != 0 {
				return fmt.Errorf("database sidecar %s still contains data; cannot restore safely", suffix)
			}
			if err := os.Remove(sidecar); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func validateRestoreDB(path string) error {
	candidate, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		return fmt.Errorf("opening restore candidate: %w", err)
	}
	pool, err := candidate.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if err := candidate.Exec("PRAGMA trusted_schema=OFF").Error; err != nil {
		return err
	}
	if err := quickCheck(candidate); err != nil {
		return err
	}
	var unsupported int64
	if err := candidate.Raw("SELECT count(*) FROM sqlite_schema WHERE type IN ('trigger','view')").Scan(&unsupported).Error; err != nil {
		return err
	}
	if unsupported != 0 {
		return fmt.Errorf("unsupported database backup schema: views or triggers")
	}
	if err := candidate.Raw(`SELECT count(*) FROM pragma_table_list WHERE "schema"='main' AND type IN ('virtual','shadow')`).Scan(&unsupported).Error; err != nil {
		return err
	}
	if unsupported != 0 {
		return fmt.Errorf("unsupported database backup schema: virtual tables")
	}
	// Missing optional/new tables remain valid; AutoMigrate fills them in.
	for _, required := range []struct {
		table   any
		columns []string
	}{
		{&model.Setting{}, []string{"id", "key", "value"}},
		{&model.User{}, []string{"id", "username", "password"}},
	} {
		for _, column := range required.columns {
			if !candidate.Migrator().HasColumn(required.table, column) {
				return fmt.Errorf("backup lacks required application column: %T.%s", required.table, column)
			}
		}
	}
	var users int64
	if err := candidate.Model(&model.User{}).Where("length(trim(username)) > 0 AND length(password) > 0").Count(&users).Error; err != nil {
		return err
	}
	if users == 0 {
		return fmt.Errorf("database backup does not contain a usable panel account")
	}

	var settings []model.Setting
	keys := []string{"webPort", "subPort", "webNginx", "subNginx", "webPath", "subPath", "webDomain", "subDomain", "config"}
	if err := candidate.Where("key IN ?", keys).Find(&settings).Error; err != nil {
		return err
	}
	seen := make(map[string]bool, len(keys))
	for _, setting := range settings {
		if seen[setting.Key] {
			return fmt.Errorf("duplicate restore setting: %s", setting.Key)
		}
		seen[setting.Key] = true
		switch setting.Key {
		case "webPort", "subPort":
			port, err := strconv.Atoi(setting.Value)
			// Keep port 0's longstanding behavior: let the OS choose a port.
			if err != nil || port < 0 || port > 65535 {
				return fmt.Errorf("invalid restore setting: %s", setting.Key)
			}
		case "webNginx", "subNginx":
			if _, err := strconv.ParseBool(setting.Value); setting.Value != "" && err != nil {
				return fmt.Errorf("invalid restore setting: %s", setting.Key)
			}
		case "webPath", "subPath":
			// These settings are literal URL prefixes, not Gin route
			// expressions. Marker characters break handler registration.
			if strings.ContainsAny(setting.Value, "*:?#\r\n") {
				return fmt.Errorf("invalid restore setting: %s", setting.Key)
			}
		case "webDomain", "subDomain":
			// Same wildcard restriction as the settings save.
			if strings.Contains(setting.Value, "*") {
				return fmt.Errorf("invalid restore setting: %s", setting.Key)
			}
		case "config":
			var opts map[string]json.RawMessage
			if err := json.Unmarshal([]byte(setting.Value), &opts); err != nil || opts == nil {
				return fmt.Errorf("invalid core configuration in database backup")
			}
		}
	}
	return nil
}
