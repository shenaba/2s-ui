package database

import (
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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

// Only a successful, fully closed candidate reaches the main loop. The
// active pool, credentials, sockets and statistics remain on the original
// database until the old application has shut down.
var restoreReady = make(chan struct{}, 1)
var stagedPath string // guarded by restoreMu

func RestoreReady() <-chan struct{} { return restoreReady }

type RestorePreview struct {
	ClearedTLS  []string
	Removed     []string
	WebSettings map[string]string
}

func ImportDB(file multipart.File) (*RestorePreview, error) {
	if !restoreMu.TryLock() {
		return nil, fmt.Errorf("the app is restarting or restoring a database")
	}
	defer restoreMu.Unlock()
	if stagedPath != "" {
		return nil, fmt.Errorf("a database restore is already awaiting restart")
	}
	preview, err := stageImport(file)
	if err != nil {
		return nil, err
	}
	restoreReady <- struct{}{}
	return preview, nil
}

// ActivateImport must run outside the HTTP handler. Shutdown drains the
// response and flushes counters before the old pool closes. Never open
// the new file in a process that still owns old workers and token caches.
func ActivateImport(stop func(), restart func() error) error {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	if stagedPath == "" {
		return fmt.Errorf("missing staged database")
	}
	defer func() { cleanupStage(stagedPath); stagedPath = "" }()
	stop()
	if err := installImport(stagedPath); err != nil {
		return err
	}
	err := restart()
	// A successful process replacement never returns.
	if rollbackErr := resolvePendingImport(false, true); rollbackErr != nil {
		return fmt.Errorf("restore restart: %v; rollback failed: %w", err, rollbackErr)
	}
	return fmt.Errorf("could not restart with restored database: %v", err)
}

func cleanupStage(path string) {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		_ = os.Remove(path + suffix)
	}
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

// Serialize ordinary restarts with staging. A queued restore will restart
// the process itself and takes precedence over a redundant SIGHUP.
func RestartUnlessRestoring(restart func() error) error {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	if stagedPath != "" {
		return nil
	}
	return restart()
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

func stageImport(file multipart.File) (*RestorePreview, error) {
	path, _, marker := restorePaths()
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
		if stagedPath != tempPath {
			cleanupStage(tempPath)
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
	if err := migration.MigrateImport(tempPath); err != nil {
		return nil, fmt.Errorf("Error migrating db: %w", err)
	}
	cleared, err := clearUnusableTLS(tempPath)
	if err != nil {
		return nil, err
	}
	preview := &RestorePreview{ClearedTLS: cleared, WebSettings: make(map[string]string)}
	if err := cleanCandidate(tempPath, preview); err != nil {
		return nil, err
	}
	if err := restoreSidecarsClosed(tempPath); err != nil {
		return nil, err
	}
	stagedPath = tempPath
	return preview, nil
}

func cleanCandidate(path string, preview *RestorePreview) error {
	candidate, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		return err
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
	return candidate.Transaction(func(tx *gorm.DB) error {
		var err error
		if preview.Removed, err = stripImportedHostOptions(tx); err != nil {
			return err
		}
		var settings []model.Setting
		if err := tx.Where("key IN ?", []string{"webURI", "webDomain", "webPort", "webPath", "webNginx", "webCertMode", "webCertFile", "webKeyFile"}).Find(&settings).Error; err != nil {
			return err
		}
		for _, row := range settings {
			preview.WebSettings[row.Key] = row.Value
		}
		return nil
	})
}

func installImport(tempPath string) error {
	path, fallback, marker := restorePaths()
	if _, err := os.Stat(fallback); err == nil {
		archived := fallback + "." + fmt.Sprint(time.Now().UnixNano())
		if err := os.Rename(fallback, archived); err != nil {
			return err
		}
		logger.Warning("previous database rollback copy archived at ", archived)
	} else if !os.IsNotExist(err) {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	reopen := func(cause error) error {
		if err := OpenDB(path); err != nil {
			return fmt.Errorf("%w; reopening original database: %v", cause, err)
		}
		return cause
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
			return fmt.Errorf("installing uploaded database: %w; rollback: %v", err, rollbackErr)
		}
		return err
	}
	return nil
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
	// GORM can rebuild a table during AutoMigrate. Do not let an
	// imported CREATE statement carry additional SQL into that step.
	if err := candidate.Raw("SELECT count(*) FROM sqlite_schema WHERE instr(rtrim(trim(sql), ';'), ';') > 0 AND type IN ('table','index')").Scan(&unsupported).Error; err != nil {
		return err
	}
	if unsupported != 0 {
		return fmt.Errorf("unsupported database backup schema: embedded semicolon")
	}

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
