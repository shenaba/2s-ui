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
var storagePolicy struct {
	disk         *accesshistory.Disk
	stopped      bool
	importing    bool
	needsCleanup bool // check once at startup and after closing a disk store
	mustPurge    bool // never reopen data left by an opt-out or a previous installation
	unavailable  bool
}

func historyPath() string { return config.GetDBPath() + ".access.sqlite" }

// StartAccessHistory runs before the initial policy refresh. An imported
// panel must not inherit the previous installation's destination history.
func StartAccessHistory() {
	historyPolicyMu.Lock()
	defer historyPolicyMu.Unlock()
	storagePolicy.stopped = false
	storagePolicy.needsCleanup = true
	storagePolicy.importing = database.PendingImport()
}

// StopAccessHistory drains outstanding records and prevents an in-flight
// cron job from reopening the store during shutdown or restore.
func StopAccessHistory() {
	historyPolicyMu.Lock()
	defer historyPolicyMu.Unlock()
	storagePolicy.stopped = true
	pauseHistory()
}

func pauseHistory() {
	localHistory.SetEnabled(false)
	core.SetAccessHistory(nil)
	closeHistoryDisk()
}

func closeHistoryDisk() {
	if storagePolicy.disk != nil {
		if err := storagePolicy.disk.Close(); err != nil {
			logger.Warning("closing access history failed: ", err)
		}
		storagePolicy.disk = nil
		storagePolicy.needsCleanup = true
	}
}

func purgeHistoryFile() {
	if err := accesshistory.RemoveDisk(historyPath()); err != nil {
		storagePolicy.mustPurge = true
		logger.Warning("removing access history failed: ", err)
		return
	}
	storagePolicy.mustPurge = false
	storagePolicy.needsCleanup = false
}

// Only newly routed connections go to disk. Switching storage never copies
// previously collected in-memory destinations to a more durable medium.
func applyHistoryPolicy(enabled, persist bool) {
	if storagePolicy.stopped {
		return
	}
	if storagePolicy.importing {
		// Until activation succeeds the old database may still be restored.
		// Do not let the candidate panel read or purge the old destinations.
		if database.PendingImport() {
			return
		}
		storagePolicy.importing = false
		storagePolicy.mustPurge = true
	}
	storagePolicy.unavailable = false
	localHistory.SetEnabled(enabled && !persist)
	if enabled && persist {
		if storagePolicy.disk == nil {
			core.SetAccessHistory(nil)
			if storagePolicy.mustPurge {
				purgeHistoryFile()
				if storagePolicy.mustPurge {
					storagePolicy.unavailable = true
					return
				}
			}
			disk, err := accesshistory.OpenDisk(historyPath(), accessRecordCapacity, func(err error) {
				logger.Warning("writing access history failed: ", err)
			})
			if err != nil {
				storagePolicy.unavailable = true
				storagePolicy.needsCleanup = true
				logger.Warning("opening access history failed: ", err)
				return
			}
			storagePolicy.disk = disk
		}
		core.SetAccessHistory(storagePolicy.disk.Queue)
		return
	}
	if enabled {
		core.SetAccessHistory(localHistory)
	} else {
		core.SetAccessHistory(nil)
	}
	closeHistoryDisk()
	if storagePolicy.needsCleanup {
		purgeHistoryFile()
	}
}

func queryHistory(f accesshistory.Filter) (accesshistory.Result, error) {
	historyPolicyMu.Lock()
	disk, failed := storagePolicy.disk, storagePolicy.unavailable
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
