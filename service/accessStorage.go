package service

import (
	"errors"

	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/core"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/internal/accesshistory"
	"github.com/shenaba/2s-ui/logger"
)

// Protected by historyPolicyMu. The core only sees a bounded memory queue.
var historyDisk *accesshistory.Disk
var historyStopped bool
var historyImporting bool
var historyNeedsCleanup bool
var historyPurgeFailed bool
var historyOpenFailed bool

func historyPath() string { return config.GetDBPath() + ".access.sqlite" }

// StartAccessHistory runs before the initial policy refresh. An imported
// panel must not inherit the previous installation's destination history.
func StartAccessHistory() {
	historyPolicyMu.Lock()
	defer historyPolicyMu.Unlock()
	historyStopped = false
	historyNeedsCleanup = true
	historyImporting = database.PendingImport()
}

// StopAccessHistory drains outstanding records and prevents an in-flight
// cron job from reopening the store during shutdown or restore.
func StopAccessHistory() {
	historyPolicyMu.Lock()
	defer historyPolicyMu.Unlock()
	historyStopped = true
	pauseHistory()
}

func pauseHistory() {
	localHistory.SetEnabled(false)
	core.SetAccessHistory(nil)
	closeHistoryDisk()
}

func closeHistoryDisk() {
	if historyDisk != nil {
		if err := historyDisk.Close(); err != nil {
			logger.Warning("closing access history failed: ", err)
		}
		historyDisk = nil
		historyNeedsCleanup = true
	}
}

func purgeHistoryFile() {
	if err := accesshistory.RemoveDisk(historyPath()); err != nil {
		historyPurgeFailed = true
		logger.Warning("removing access history failed: ", err)
		return
	}
	historyPurgeFailed = false
	historyNeedsCleanup = false
}

// Only newly routed connections go to disk. Switching storage never copies
// previously collected in-memory destinations to a more durable medium.
func applyHistoryPolicy(enabled, persist bool) {
	if historyStopped {
		return
	}
	if historyImporting {
		// Until activation succeeds the old database may still be restored.
		// Do not let the candidate panel read or purge the old destinations.
		if database.PendingImport() {
			return
		}
		historyImporting = false
		historyPurgeFailed = true
	}
	historyOpenFailed = false
	localHistory.SetEnabled(enabled && !persist)
	if enabled && persist {
		if historyDisk == nil {
			core.SetAccessHistory(nil)
			if historyPurgeFailed {
				purgeHistoryFile()
				if historyPurgeFailed {
					historyOpenFailed = true
					return
				}
			}
			disk, err := accesshistory.OpenDisk(historyPath(), accessRecordCapacity, func(err error) {
				logger.Warning("writing access history failed: ", err)
			})
			if err != nil {
				historyOpenFailed = true
				historyNeedsCleanup = true
				logger.Warning("opening access history failed: ", err)
				return
			}
			historyDisk = disk
		}
		core.SetAccessHistory(historyDisk.Queue)
		return
	}
	if enabled {
		core.SetAccessHistory(localHistory)
	} else {
		core.SetAccessHistory(nil)
	}
	closeHistoryDisk()
	if historyNeedsCleanup {
		purgeHistoryFile()
	}
}

func queryHistory(f accesshistory.Filter) (accesshistory.Result, error) {
	historyPolicyMu.Lock()
	disk, failed := historyDisk, historyOpenFailed
	historyPolicyMu.Unlock()
	if failed {
		return accesshistory.Result{}, errors.New("access history unavailable")
	}
	if disk == nil {
		return localHistory.Query(f), nil
	}
	result, err := disk.Query(f)
	if err != nil {
		logger.Warning("reading access history failed: ", err)
		return accesshistory.Result{}, errors.New("access history unavailable")
	}
	return result, nil
}
