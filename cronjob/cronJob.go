package cronjob

import (
	"time"

	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service"

	"github.com/robfig/cron/v3"
)

type CronJob struct {
	cron *cron.Cron
}

func NewCronJob() *CronJob {
	return &CronJob{}
}

func (c *CronJob) Start(loc *time.Location, statsBucketSeconds int64) error {
	// Recover: robfig/cron does not recover a panicking job, and a panic in a
	// job goroutine takes the whole process down -- gin only covers the HTTP
	// side. Fourteen jobs run here, several of them doing network I/O against
	// managed nodes and notification endpoints on data this panel does not own.
	//
	// SkipIfStillRunning: the stats and IP-limit jobs fire every ten seconds and
	// can block that long on a database write lock. Overlapping runs of the
	// stats job each drain the core traffic counters, so the second one records
	// what the first already took.
	c.cron = cron.New(
		cron.WithLocation(loc),
		cron.WithParser(service.CronParser),
		// Order matters, and not in the obvious direction. Chain applies the
		// first wrapper outermost, and SkipIfStillRunning returns its token
		// with a plain `ch <- v` after j.Run() rather than a defer -- so with
		// Recover on the outside a panicking job unwinds straight past that
		// line, the token is never returned, and the job is skipped forever
		// after. Recover has to be the inner one, where it turns the panic
		// into an ordinary return before Skip's bookkeeping runs.
		cron.WithChain(
			cron.SkipIfStillRunning(cron.DefaultLogger),
			cron.Recover(cron.DefaultLogger),
		),
	)

	// Registered before Start, and not from a goroutine racing it. Every one of
	// these used to be added from a goroutine started after the scheduler was
	// already running, so which jobs existed at any given tick was a race -- and
	// AddJob returns an error that was dropped, so a bad spec registered nothing
	// and said nothing.
	addJob := func(spec string, job cron.Job, name string) {
		if _, err := c.cron.AddJob(spec, job); err != nil {
			logger.Warning("unable to schedule ", name, " <", spec, ">: ", err)
		}
	}

	statsJob := NewStatsJob(statsBucketSeconds)
	addJob("@every 10s", statsJob, "stats job")
	// So a shutdown can flush once more before it stops the core.
	service.SetStatsFlush(statsJob.Run)
	// Per-client rates for the clients list, sampled apart from the flush
	addJob("@every 2s", NewClientRateJob(), "client rate job")
	// Enforce per-client IP limits (no-op unless some client sets one)
	addJob("@every 10s", NewIpLimitJob(), "ip limit job")
	addJob("@every 1m", NewDepleteJob(), "deplete job")
	// Periodic global traffic reset. Polled rather than scheduled on the spec
	// itself, so a saved schedule applies without a panel restart; a no-op
	// while the spec is off.
	addJob("@every 1m", NewResetTrafficJob(), "traffic reset job")
	// Keyed off trafficAge, which is re-read on every run rather than here: the
	// entry is registered unconditionally, and the job no-ops while the setting
	// is 0. Registering it only when the panel started with a positive value
	// left the cleanup dead after turning history on at runtime.
	addJob("@daily", NewDelStatsJob(), "old stats cleanup")
	addJob("@daily", cron.FuncJob(func() {
		if err := (&service.ConfigService{}).PruneChangeHistory(time.Now()); err != nil {
			logger.Warning("unable to prune change history: ", err)
		}
	}), "retention cleanup for change history")
	// Start core if it is not running
	addJob("@every 5s", NewCheckCoreJob(), "core watchdog")
	// One existing node controller, with independent cron slots: a slow
	// traffic/sync request must not block health probes or IP-limit leases.
	// The scheduler's SkipIfStillRunning already prevents job overlap.
	nodes := &service.NodeSyncService{}
	addJob("@every 5s", cron.FuncJob(nodes.Poll), "node probe")
	addJob("@every 10s", cron.FuncJob(service.EnforceClusterIPLimits), "cluster IP limit job")
	addJob("@every 1m", cron.FuncJob(nodes.CollectTraffic), "node traffic")
	addJob("@every 1h", cron.FuncJob(nodes.ReconcileAllOnline), "node reconcile")
	// Download the JSON subscription's package lists that are due (no-op
	// without URLs). Hourly; the interval itself is in days, per URL.
	addJob("@every 1h", cron.FuncJob(func() { service.RequestExcludePkgRefresh(false) }), "package list refresh")
	// Sample CPU/memory for threshold alerts (no-op unless a threshold is set)
	addJob("@every 1m", NewCheckSystemJob(), "system check")
	// Probe outbound reachability (no-op unless the alerts are enabled)
	addJob("@every 5m", NewCheckOutboundJob(), "outbound check")
	// Daily database backup to Telegram (no-op unless switched on)
	addJob("@daily", NewNotifyBackupJob(), "notify backup")
	// Periodic status digest, only when a valid cron spec is configured.
	// Read here rather than passed in: it is a notification setting, and a
	// cron entry's schedule is fixed at registration, so changing it needs a
	// panel restart either way.
	var settingService service.SettingService
	if spec := settingService.GetNotifyReportSpec(); spec != "" && spec != "off" {
		if _, err := service.CronParser.Parse(spec); err != nil {
			logger.Warning("invalid notifyReport cron spec <", spec, ">: ", err)
		} else {
			addJob(spec, NewNotifyReportJob(), "notify report")
		}
	}
	// Renew acme.sh certificates that are due (no-op without acme.sh or on
	// Windows). The image has no crond, so acme.sh's own crontab never fires.
	// Hourly on a fixed wall-clock minute, not @every 1h: see acmeRenewSpec.
	// Seeded by the install id, so installs do not share a minute. Unreadable
	// or not yet storable, it would be a different random value every start:
	// fall back to the hostname, which at least stays put.
	installId, err := settingService.GetInstallId()
	if err != nil {
		logger.Warning("install id unavailable, acme renew minute falls back to the hostname: ", err)
	}
	addJob(acmeRenewSpec(installId), NewAcmeRenewJob(), "acme renew")
	// database WAL checkpoint
	addJob("@every 10m", NewWALCheckpointJob(), "WAL checkpoint")

	c.cron.Start()
	// Once at start too: "@every 1h" first fires an hour in, and lists that
	// fell due while the panel was down should not wait that long.
	service.RequestExcludePkgRefresh(false)
	return nil
}

func (c *CronJob) Drain() {
	if c.cron != nil {
		ctx := c.cron.Stop()
		select {
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
			logger.Warning("timed out waiting for cron jobs before database restore")
		}
	}
}

func (c *CronJob) Stop() {
	if c.cron != nil {
		c.cron.Stop()
	}
}
