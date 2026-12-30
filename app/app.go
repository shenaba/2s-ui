package app

import (
	"fmt"
	"log"

	"github.com/shenaba/2s-ui/cmd/migration"
	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/core"
	"github.com/shenaba/2s-ui/cronjob"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service"
	"github.com/shenaba/2s-ui/service/notify"
	"github.com/shenaba/2s-ui/service/openvpn"
	"github.com/shenaba/2s-ui/service/tgbot"
	"github.com/shenaba/2s-ui/sub"
	"github.com/shenaba/2s-ui/web"

	"github.com/op/go-logging"
)

type APP struct {
	service.SettingService
	configService *service.ConfigService
	webServer     *web.Server
	subServer     *sub.Server
	cronJob       *cronjob.CronJob
	logger        *logging.Logger
	core          *core.Core
	openvpn       *openvpn.Manager
}

func NewApp() *APP {
	return &APP{}
}

func (a *APP) Init() error {
	log.Printf("%v %v", config.GetName(), config.GetVersion())

	a.initLog()

	// Data repairs from older releases run here, before the panel opens the
	// database, on every start-up. The in-panel update button swaps the binary
	// and restarts the service without ever calling `sui migrate`, so leaving
	// this to the install script left every panel-updated instance unmigrated.
	// Each restart path — self-update, systemd, Docker, manual — ends up
	// executing this binary, so this one call covers all of them. A failure is
	// logged and start-up continues: a data repair that cannot be applied must
	// not keep the panel from booting.
	if err := migration.MigrateDbQuietly(); err != nil {
		if database.PendingImport() {
			return err
		}
		logger.Warning("database migration failed: ", err)
	}

	err := database.InitDB(config.GetDBPath())
	if err != nil {
		return err
	}

	// Init Setting
	if _, err = a.SettingService.GetAllSetting(); err != nil {
		return err
	}
	if err = service.MigrateRouting(); err != nil {
		return fmt.Errorf("migrate routing: %w", err)
	}

	// OpenVPN subscription port: Pritunl force-upgrades http to https, so the
	// sub server must speak TLS from the very first boot. Generate the
	// self-signed pair and persist the paths when the operator has not
	// configured any (spec §5.7). Before subServer.Start, which reads these
	// settings — no restart needed.
	if err = ensureSubTLS(&a.SettingService); err != nil {
		logger.Warning("openvpn: subscription TLS setup failed: ", err)
	}

	// Install the OpenVPN driver before anything can save an inbound.
	a.openvpn = openvpn.NewManager()
	service.SetOpenVPNManager(a.openvpn)

	// 升级上来的实例:把手填在设置里的证书路径归档成一条可管理的证书记录。
	// 幂等,且不改设置本身,所以每次启动跑一遍是安全的。
	var certService service.CertService
	certService.ArchiveLegacy()

	a.core = core.NewCore()

	a.cronJob = cronjob.NewCronJob()
	a.webServer = web.NewServer()
	a.subServer = sub.NewServer()

	a.configService = service.NewConfigService(a.core)

	return nil
}

func (a *APP) Start() error {
	// Take back the core Stop retired: on a SIGHUP this runs on the same core
	// right after Stop, and Init does not run again. First, so neither an
	// early return below nor maintenance mode can leave it retired: a retired
	// core stays down for the life of the process, the watchdog included
	// (#251).
	a.configService.ReloadMaintenance()
	a.configService.ReclaimCore()

	loc, err := a.SettingService.GetTimeLocation()
	if err != nil {
		return err
	}

	statsBucketSeconds, err := a.SettingService.GetStatsBucketSeconds()
	if err != nil {
		return err
	}

	// With traffic history switched off there must be nothing to read back or
	// back up from the start. A build that captured trafficAge when the stats
	// job was registered kept writing target_stats after it was set to 0, so a
	// panel upgraded from it still carries those rows; re-saving the setting
	// would clear them, but nothing says the operator will.
	if err = (&service.StatsService{}).PurgeTrafficHistoryIfDisabled(); err != nil {
		logger.Warning("clearing traffic history failed: ", err)
	}

	// Before the core starts: its PROXY-enabled inbounds read it from their
	// first connection on.
	service.ApplyProxyProtocol()

	// Once per start, ahead of the watchdog's first attempt: an upgrade to
	// sing-box 1.14.6 turns a rule naming a removed outbound from a few failed
	// connections into a core that never starts.
	a.configService.WarnRuleActions()

	// The hub must exist before the cron jobs first fire into it and before
	// the web server accepts the first upgrade.
	service.StartHub()

	// Notifications come up alongside the hub and before the cron jobs, so the
	// very first node probe or core start already has somewhere to report to.
	// GetNotifyConfig is passed as a method value rather than a snapshot: it is
	// called per event, which is what makes a settings change take effect
	// without a restart.
	notify.Start(a.SettingService.GetNotifyConfig)

	// The interactive bot supervises itself: it stays idle while switched off
	// and reconnects on its own when the token changes, so there is nothing to
	// re-read here on a settings save.
	tgbot.Start()

	err = a.cronJob.Start(loc, statsBucketSeconds)
	if err != nil {
		return err
	}

	err = a.webServer.Start()
	if err != nil {
		return err
	}

	err = a.subServer.Start()
	if err != nil {
		return err
	}

	// OpenVPN processes: reconcile from the database (restores every inbound
	// after a restart, acceptance #11), then keep watching them.
	if err = a.openvpn.Start(); err != nil {
		logger.Warning("openvpn manager start failed: ", err)
	}

	// StartCore is a no-op while the core is out of service, so say why
	// rather than leave the operator reading a boot log that just never
	// mentions sing-box.
	if a.configService.InMaintenance() {
		logger.Warning("maintenance mode is on: core not started, clients cannot connect")
	} else if database.PendingImport() {
		if err := a.configService.StartRestoredCore(); err != nil {
			return err
		}
	} else if err = a.configService.StartCore(); err != nil {
		logger.Error(err)
	}

	a.syncNginxProxy()

	return nil
}

// syncNginxProxy aligns the auto-generated reverse-proxy configs in nginx with the
// settings ALREADY PERSISTED in the DB. It runs after both servers are up, so the
// panel has already decided whether it serves plaintext or TLS and touching nginx
// cannot open a window where neither side is serving.
//
// Turning the proxy OFF can only be finished here. The frontend dares not delete the
// vhost while switching the panel side off — that vhost is the 443 the current page
// arrives on, so the follow-up api/save and api/restartApp would never be sent, and
// the panel would end up plaintext with nobody answering on 443. It also heals
// pre-rename s-ui-panel-*.conf files and orphans left by an earlier switch-off —
// this instance's own only: another panel on the same host (a second SUI_DB_FOLDER)
// shares conf.d, and its vhosts are not ours to remove.
//
// Failures are logged only: whether nginx is installed, or whether the panel runs as
// root, must never block startup.
func (a *APP) syncNginxProxy() {
	sides, err := a.SettingService.ProxyVhostSpecs()
	if err != nil {
		// Never reconcile on a failed read: the side comes back disabled and SyncVhosts
		// would delete a 443 entrypoint that is serving fine. Doing nothing is recoverable.
		logger.Warning("读取反代设置失败,跳过启动时的 nginx 对账(nginx 保持原样):", err)
		return
	}
	specs, err := service.BuildVhostSpecs(sides...)
	if err != nil {
		// 典型是「开关开着但域名空」这种半成品状态。同样不能继续:那一侧被跳过后 specs
		// 会少一份甚至变空,对账随即把已生成的 vhost 当成多余的删掉。
		logger.Warning("反代设置不完整,跳过启动时的 nginx 对账(nginx 保持原样):", err)
		return
	}
	var acme service.AcmeService
	if _, err := acme.SyncVhosts(specs); err != nil {
		logger.Warning("启动时对账 nginx 反代配置失败(不影响面板运行):", err)
	}
}

func (a *APP) StopForRestore() {
	a.cronJob.Drain()
	a.Stop()
	// RetireCore carries the last counters into the retry buffer.
	service.FlushStats()
}

func (a *APP) Stop() {
	// cron.Stop does not wait for in-flight jobs; every hub entry point is a
	// safe no-op once StopHub has swapped the singleton out.
	a.cronJob.Stop()
	a.openvpn.Stop()
	err := a.subServer.Stop()
	if err != nil {
		logger.Warning("stop Sub Server err:", err)
	}
	err = a.webServer.Stop()
	if err != nil {
		logger.Warning("stop Web Server err:", err)
	}
	// After webServer.Stop: the listener is closed, so no new handshake can
	// race the teardown. Shutdown ignores hijacked connections — closing the
	// live sockets is the hub's job, or every restart leaks them.
	service.StopHub()
	// After the servers and before the core: a core teardown that reports a
	// failure should still find the notifier up.
	tgbot.Stop()
	notify.Stop()
	// While the core still runs: what it counted since the last flush has no
	// next flush to go to once the process exits.
	service.FlushStats()
	err = a.configService.RetireCore()
	if err != nil {
		logger.Warning("stop Core err:", err)
	}
}

func (a *APP) initLog() {
	switch config.GetLogLevel() {
	case config.Debug:
		logger.InitLogger(logging.DEBUG)
	case config.Info:
		logger.InitLogger(logging.INFO)
	case config.Warn:
		logger.InitLogger(logging.WARNING)
	case config.Error:
		logger.InitLogger(logging.ERROR)
	default:
		log.Fatal("unknown log level:", config.GetLogLevel())
	}
}

// RestartApp stops everything and starts it again. Its error used to be
// dropped: a start that failed (a certificate the panel cannot load, say) left
// the process running with no web server, so the service looked up while the
// panel could not be reached, and nothing said why (upstream #1374).
func (a *APP) RestartApp() error {
	a.Stop()
	return a.Start()
}

func (a *APP) GetCore() *core.Core {
	return a.core
}
