package service

import "github.com/shenaba/2s-ui/database/model"

// EnqueueExternalStats feeds traffic counted OUTSIDE the sing-box core —
// OpenVPN sessions, whose counters live in a status.log file, not in
// StatsTracker — into the same pending buffer SaveStats commits. From there
// they ride the regular 10s flush: bucketed upserts into stats, clients'
// up/down and online_at updates, the works. Nothing in the flush pipeline
// distinguishes them from core traffic.
func EnqueueExternalStats(rows []model.Stats) {
	if len(rows) == 0 {
		return
	}
	carryPending(rows)
}
