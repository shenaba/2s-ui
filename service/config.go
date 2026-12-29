package service

import (
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/core"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/network"
	"github.com/shenaba/2s-ui/service/notify"
	"github.com/shenaba/2s-ui/util"
	"github.com/shenaba/2s-ui/util/common"

	"gorm.io/gorm"
)

var (
	// Written by gin handlers (Save), the DepleteJob and node probe cron
	// goroutines, and read by every api/load handler plus the websocket hub's
	// read pump — a plain int64 here is a data race the detector flags.
	// Unexported so the atomics cannot be bypassed; nothing outside this
	// package touches them. lastUpdateSeq counts the marks instead of stamping
	// them, so a caller can tell whether its own run marked anything --
	// comparing lastUpdate cannot, since two writers landing in the same second
	// store the same unix value.
	lastUpdate    atomic.Int64
	lastUpdateSeq atomic.Int64
	corePtr       *core.Core
	// startMu's write side serializes everything that stops or starts the
	// core, and guards lastStartFailTime. The watchdog's StartCore only tries
	// it -- a start already under way is all it wanted -- but a restart waits
	// for it. It used to be a flag every path skipped on, so a restart for a
	// change committed while the watchdog was starting the core gave up, and
	// the core stayed on the config that start had read before the commit; and
	// RestartCore and StopCore did not take it at all, so a restart button
	// pressed during another restart could stop the core that one had just
	// started.
	//
	// Its read side is held by every write that also changes the running core
	// (HoldCore): ConfigService.Save for the whole save, and the jobs that
	// change users outside it. Without that, a write landing mid-restart found
	// the core "not running", skipped the hot change, and -- committed after
	// the restart had read its config -- was missing from the new core until
	// the next restart: a client added then could not connect, and one
	// depleted then kept its access.
	startMu sync.RWMutex
	// Cancels the gap between assembling a configuration and registering the
	// pending box with Core.
	startEpoch atomic.Uint64
	// restartQueued is set while a requested restart waits for startMu, and
	// queuedRestarts counts the ones that ran; see requestRestart.
	restartQueued  atomic.Bool
	queuedRestarts atomic.Int64
	// coreRetired is set while the panel is not holding the core: from
	// app.Stop until app.Start takes it back, and across the exec of an
	// in-place update. See RetireCore and ReclaimCore.
	coreRetired       atomic.Bool
	lastStartFailTime time.Time
	startCooldown     = 15 * time.Second
)

type ConfigService struct {
	ClientService
	TlsService
	SettingService
	InboundService
	OutboundService
	ServicesService
	EndpointService
	NodeService
}

// SingBoxConfig is the shape GetConfig decodes the stored base config into
// before filling in the objects held in the database. Every top-level sing-box
// key has to be listed here: anything missing is silently dropped on the way
// through, even when the operator wrote it by hand.
type SingBoxConfig struct {
	Schema string          `json:"$schema,omitempty"`
	Log    json.RawMessage `json:"log"`
	Dns    json.RawMessage `json:"dns"`
	Ntp    json.RawMessage `json:"ntp"`
	// Global certificate store settings, and the shared certificate providers
	// referenced by tag from a TLS config's certificate_provider. Providers are
	// edited alongside the TLS configs but stored in the base config.
	Certificate          json.RawMessage   `json:"certificate,omitempty"`
	CertificateProviders []json.RawMessage `json:"certificate_providers,omitempty"`
	// Named HTTP clients, referenced by remote rule-sets and by
	// route.default_http_client.
	HTTPClients       []json.RawMessage `json:"http_clients,omitempty"`
	NetworkNamespaces []json.RawMessage `json:"network_namespaces,omitempty"`
	Inbounds          []json.RawMessage `json:"inbounds"`
	Outbounds         []json.RawMessage `json:"outbounds"`
	Services          []json.RawMessage `json:"services"`
	Endpoints         []json.RawMessage `json:"endpoints"`
	Route             json.RawMessage   `json:"route"`
	Experimental      json.RawMessage   `json:"experimental"`
}

func NewConfigService(c *core.Core) *ConfigService {
	corePtr = c
	// The gate is read per connection rather than captured by each tracker, so
	// installing it here does not have to be ordered against the first StartCore.
	core.SetConnGate(ipLimits.allow)
	// Read once here rather than per start: this runs after the database is
	// open and before anything can start the core.
	loadMaintenance()
	return &ConfigService{}
}

func (s *ConfigService) GetConfig(data string) (*[]byte, error) {
	var err error
	if len(data) == 0 {
		data, err = runtimeBase(database.GetDB())
		if err != nil {
			return nil, err
		}
	}
	return s.configFromDB(database.GetDB(), data)
}

// configFromDB also assembles an uncommitted candidate for validation.
func (s *ConfigService) configFromDB(db *gorm.DB, data string) (*[]byte, error) {
	singboxConfig := SingBoxConfig{}
	err := json.Unmarshal([]byte(data), &singboxConfig)
	if err != nil {
		return nil, err
	}

	singboxConfig.Inbounds, err = s.InboundService.GetAllConfig(db)
	if err != nil {
		return nil, err
	}
	singboxConfig.Outbounds, err = s.OutboundService.GetAllConfig(db)
	if err != nil {
		return nil, err
	}
	singboxConfig.Services, err = s.ServicesService.GetAllConfig(db)
	if err != nil {
		return nil, err
	}
	singboxConfig.Endpoints, err = s.EndpointService.GetAllConfig(db)
	if err != nil {
		return nil, err
	}
	rawConfig, err := json.MarshalIndent(singboxConfig, "", "  ")
	if err != nil {
		return nil, err
	}
	return &rawConfig, nil
}

// validateBaseConfig refuses a base config the core could not parse (see
// Core.ValidateConfig for what that does not cover). The save restarts the core
// after the commit, and a config sing-box cannot parse left it down -- retried
// by the watchdog every few seconds -- until someone found the field: a
// memory_limit of "512mb512mb", a gc_percent of 80.5.
//
// Only the base is judged, shaped the way GetConfig shapes it (keys
// SingBoxConfig does not list are dropped there too) and with the tables left
// out. Parsing checks each field on its own, so the tables add nothing for the
// base -- but one stored row the core cannot read would refuse every base save,
// including the log level an operator raises to find out why the core is down.
//
// Anything but a JSON object is refused first: an empty body used to be stored
// as null, a restart with no log, dns or route.
func (s *ConfigService) validateBaseConfig(data json.RawMessage) error {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil || root == nil {
		return common.NewErrorf("invalid config: the base config must be a JSON object")
	}
	rawConfig, err := baseForCore(data)
	if err != nil {
		return common.NewErrorf("invalid config: %v", err)
	}
	if err = corePtr.ValidateConfig(rawConfig); err != nil {
		return common.NewErrorf("invalid config: %v", err)
	}
	return nil
}

// Check rule targets independently of the complete build. An unreadable
// protocol row can stop that build before it gets to the rules. Read the
// tags in the transaction so a concurrent rename cannot invalidate them.
// Use the explicit pre-write snapshot. A routing save has already staged its
// changes in tx, so a second read there would compare the candidate to itself.
func checkBaseRuleActions(tx *gorm.DB, before, data []byte) error {
	rawConfig, err := baseForCore(data)
	if err != nil {
		return common.NewErrorf("invalid config: %v", err)
	}
	var outboundTags, endpointTags []string
	if err = tx.Model(model.Outbound{}).Pluck("tag", &outboundTags).Error; err != nil {
		return err
	}
	if err = tx.Model(model.Endpoint{}).Pluck("tag", &endpointTags).Error; err != nil {
		return err
	}
	if fault := corePtr.CheckRuleActions(rawConfig, outboundTags, endpointTags); fault != nil {
		previous, err := baseForCore(before)
		if err == nil {
			fault = core.NewConfigError(corePtr.CheckRuleActions(previous, outboundTags, endpointTags), fault)
		}
		if fault != nil {
			return common.NewErrorf("invalid config: %v", fault)
		}
	}
	return nil
}

// baseForCore shapes a base config the way GetConfig does, with the tables
// left out: keys SingBoxConfig does not list are dropped, and the four lists
// the tables fill are emptied.
func baseForCore(data []byte) ([]byte, error) {
	var base SingBoxConfig
	if err := json.Unmarshal(data, &base); err != nil {
		return nil, err
	}
	base.Inbounds, base.Outbounds, base.Services, base.Endpoints = nil, nil, nil, nil
	return json.Marshal(base)
}

// refuseRuleNamedTag refuses taking an outbound or endpoint out of the config
// -- a delete, or a rename away from tag -- while a route rule of the stored
// base config names it: since sing-box 1.14.6 the core would then refuse to
// start at all. A running core refuses the same itself (core/ruleTargets.go);
// this is what covers a core that is down or in maintenance, whose next start
// would otherwise be the first to find out. Read through tx so that it sees
// the transaction's own view. A stored base the core cannot read is left to
// the start to report rather than blocking every delete.
func refuseRuleNamedTag(tx *gorm.DB, kind string, tag string) error {
	// Inactive rules have no live references but still need their targets
	// when an operator enables them again.
	rows, err := routeRuleTable.list(tx)
	if err != nil {
		return err
	}
	for i, row := range rows {
		if row.Enable {
			continue
		}
		var target struct{ Outbound string }
		if json.Unmarshal(row.Rule, &target) == nil && (target.Outbound == tag || rulePrefers(row.Rule, tag)) {
			return common.NewErrorf("%s[%s] is named by %s", kind, tag, describe(routeRuleTable.label, i, row.Name))
		}
	}
	if _, err := tagUse(tx, kind, tag, true); err != nil {
		return err
	}
	stored, err := runtimeBase(tx)
	if err != nil {
		return err
	}
	rawConfig, err := baseForCore([]byte(stored))
	if err != nil {
		return nil
	}
	named, err := corePtr.RuleNamedOutbounds(rawConfig)
	if err != nil {
		return nil
	}
	if i, found := named[tag]; found {
		return common.NewErrorf("%s[%s] is named by route rule %s; change the rule first", kind, tag, core.RuleNumber(i))
	}
	return nil
}

// WarnRuleActions says once, at panel start, that the stored config names an
// outbound or DNS server that is gone. sing-box 1.14.4 ran such a config and
// failed only what the rule matched; 1.14.6 refuses to start the core at all.
// The start itself reports the error on every watchdog retry, but in words
// that do not say the upgrade is what changed, or that editing the rule is the
// whole fix. A config the core cannot parse is left to the start to report.
func (s *ConfigService) WarnRuleActions() {
	rawConfig, err := s.GetConfig("")
	if err != nil {
		return
	}
	if corePtr.ValidateConfig(*rawConfig) != nil {
		return
	}
	err = corePtr.CheckConfigRuleActions(*rawConfig)
	if err == nil {
		return
	}
	const why = " -- since sing-box 1.14.6 a rule naming a missing outbound or DNS server stops the whole core;" +
		" before, only what the rule matched failed. Edit or remove the rule in the panel's config."
	if s.InMaintenance() {
		// The core is meant to be down: not a failure yet, but it will be one
		// the moment maintenance is switched off.
		logger.Warning("the core will not start when maintenance mode is switched off until these rules are fixed: ", err, why)
		return
	}
	logger.Error("the core will not start until these rules are fixed: ", err, why)
}

// checkRuleSetDownloads refuses a base config that leaves a remote rule-set on
// either download form sing-box 1.14 deprecated and 1.16 removes: the legacy
// download_detour, or no client at all with no default client declared, which
// falls back to the implicit client riding the default outbound.
//
// The panel used to cover the second case when generating the config, by
// declaring a client on route.final. That only reproduced the deprecated
// behaviour under another name, and not when route.final was unset. Stored
// configs were made explicit once (database.migrateExplicitRuleSetHTTPClients);
// this keeps every later save, the API's included, from putting either back.
//
// A config the panel cannot read is not judged here: validateBaseConfig, which
// Save runs right after this, refuses it.
func checkRuleSetDownloads(data json.RawMessage) error {
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil
	}
	if tags := util.LegacyDownloadDetourRuleSets(root); len(tags) > 0 {
		return common.NewErrorf("rule-set %s: download_detour is deprecated since sing-box 1.14, use http_client instead", quoteTags(tags))
	}
	if tags := util.ImplicitHTTPClientRuleSets(root); len(tags) > 0 {
		return common.NewErrorf("rule-set %s: no http_client and no default HTTP client to fall back on; sing-box 1.14 deprecated the implicit one, so choose how it downloads", quoteTags(tags))
	}
	return nil
}

func quoteTags(tags []string) string {
	quoted := ""
	for i, tag := range tags {
		if i > 0 {
			quoted += ", "
		}
		quoted += strconv.Quote(tag)
	}
	return quoted
}

// StartCore starts the core if it is down, waiting for whatever holds startMu:
// a restart that is under way, or a save. Waiting matters since saves hold its
// read side -- trying instead let a save in progress turn "maintenance off"
// into a success that started nothing.
func (s *ConfigService) StartCore() error {
	return s.startCore(false)
}

// StartRestoredCore verifies real activation of a restored configuration. In
// contrast to a watchdog retry, a previous failure's cooldown must not be
// mistaken for a successful start of the replacement.
func (s *ConfigService) StartRestoredCore() error {
	startMu.Lock()
	defer startMu.Unlock()
	if maintenanceMode.Load() || corePtr.IsRunning() {
		return nil
	}
	return s.startLocked(true)
}

// TryStartCore is StartCore for the five-second watchdog, which gives up when
// startMu is held: a start already under way is all it wanted, and a save will
// be over by its next tick.
func (s *ConfigService) TryStartCore() error {
	return s.startCore(true)
}

func (s *ConfigService) startCore(try bool) error {
	// First, so the five-second watchdog stops at this line while the core is
	// out of service.
	if maintenanceMode.Load() {
		return nil
	}
	if corePtr.IsRunning() {
		return nil
	}
	if try {
		if !startMu.TryLock() {
			return nil
		}
	} else {
		startMu.Lock()
	}
	defer startMu.Unlock()
	// A restart may have brought it up between the check above and the lock.
	if corePtr.IsRunning() {
		return nil
	}
	if remaining := startCooldown - time.Since(lastStartFailTime); remaining > 0 {
		// Not startCooldown/time.Second: dividing a Duration by a Duration
		// yields a Duration, so that printed "15ns" for a 15s cooldown. And
		// checkCoreJob lands here every 5s, so the useful number is what is
		// left rather than the constant.
		logger.Info("start core in cooldown, retrying in ", remaining.Truncate(time.Second))
		return nil
	}
	return s.startLocked(true)
}

// startLocked starts the core from the stored config. The caller holds
// startMu. A failure is recorded for the watchdog's cooldown and published;
// announce publishes CoreUp on success.
func (s *ConfigService) startLocked(announce bool) error {
	// Every start comes through here holding startMu, and RetireCore sets the
	// flag before it takes startMu to stop the core: a start that got in first
	// is stopped by it, and one that comes after stops here.
	if coreRetired.Load() {
		logger.Info("not starting core: the panel is done with it")
		return nil
	}
	epoch := startEpoch.Load()
	logger.Info("starting core")
	rawConfig, err := s.GetConfig("")
	if err != nil {
		// A config that cannot even be assembled fails the same way as one the
		// core rejects, and looks identical from outside the panel.
		notify.Publish(notify.Event{Kind: notify.CoreCrash, Data: &notify.CoreData{Err: err.Error()}})
		return err
	}
	up, err := startBox(*rawConfig, func() bool {
		return startEpoch.Load() == epoch && !coreRetired.Load() && !maintenanceMode.Load()
	})
	if errors.Is(err, core.ErrStartCancelled) {
		logger.Info("core startup superseded")
		return err
	}
	if err != nil {
		lastStartFailTime = time.Now()
		logger.Error("start sing-box err:", err.Error())
		// checkCoreJob retries every 5s, so this is published on every attempt
		// for as long as the core stays down. The suppressor only lets the
		// first one through, and only lets the next one through after a
		// recovery has been reported in between.
		notify.Publish(notify.Event{Kind: notify.CoreCrash, Data: &notify.CoreData{Err: err.Error()}})
		return err
	}
	if !up {
		return nil
	}
	logger.Info("sing-box started")
	if announce {
		notify.Publish(notify.Event{Kind: notify.CoreUp})
	}
	return nil
}

// stopLocked stops the core, first leaving what it has counted since the last
// stats flush for the next one (carryOverStats). The caller holds startMu.
//
// The core is down even when this returns an error: Core.Stop drops the box
// before closing it, and the error is what some component's cleanup reported.
// So a restart logs it and starts anyway -- returning there left the core down
// until the watchdog came round.
func stopLocked() error {
	carryOverStats()
	if err := corePtr.Stop(); err != nil {
		return err
	}
	logger.Info("sing-box stopped")
	return nil
}

// CoreRunning reports whether the embedded sing-box is up. corePtr is package
// state, so callers outside service (the scheduled report) need this.
func (s *ConfigService) CoreRunning() bool {
	return corePtr != nil && corePtr.IsRunning()
}

// interruptCoreStart is called before taking the lifecycle lock. A pending
// startup may hold that lock while waiting on a remote resource.
func interruptCoreStart() {
	startEpoch.Add(1)
	corePtr.CancelStart()
}

func (s *ConfigService) RestartCore() error {
	// Reported rather than ignored, unlike StartCore above: every caller of
	// this one is somebody asking for a restart -- the panel button, the bot,
	// the scheduled reset -- and one that quietly left the core down would
	// read as the button being broken.
	if maintenanceMode.Load() {
		return common.NewError("the core is stopped for maintenance")
	}
	interruptCoreStart()
	startMu.Lock()
	defer startMu.Unlock()
	// Same reason, and under the lock because that is where RetireCore's stop
	// is ordered: startLocked refuses a retired core by returning nil, which
	// here turned a restart that started nothing into a success (#251).
	if coreRetired.Load() {
		return common.NewError("the panel is restarting or shutting down: the core comes back with it")
	}
	if err := stopLocked(); err != nil {
		logger.Warning("restart sing-box (stop): ", err)
	}
	return s.startLocked(true)
}

// HoldCore runs fn holding off any restart: none begins while fn runs, and fn
// does not begin while one is under way. For a write that is applied to the
// running core as well -- see startMu. fn must not start or stop the core.
func HoldCore(fn func()) {
	startMu.RLock()
	defer startMu.RUnlock()
	fn()
}

// ResetTraffic runs reset -- a global traffic reset, which re-enables depleted
// clients and returns the inbounds they are on -- and brings the running core
// up to date with it. In place where it can be, so the reset does not drop
// every connection on the panel; and under HoldCore, so a restart cannot come
// between the two and leave the re-enabled clients out of the new core.
//
// UpdateInboundsUsers stops at the first inbound it cannot update, leaving the
// rest on their old user lists: the re-enabled clients would stay rejected
// with nothing to retry it, because the reset is already committed. A full
// restart is the fallback that cannot leave part of the core stale -- and if
// that fails too, the core is down, which the watchdog does recover.
//
// resetErr is reset's own, and means nothing changed; coreErr is a core the
// fallback restart could not bring up.
func (s *ConfigService) ResetTraffic(reset func() ([]uint, error)) (resetErr error, coreErr error) {
	var updateErr error
	HoldCore(func() {
		var inboundIds []uint
		inboundIds, resetErr = reset()
		if resetErr == nil && len(inboundIds) > 0 {
			updateErr = s.InboundService.UpdateInboundsUsers(database.GetDB(), inboundIds)
		}
	})
	if resetErr != nil || updateErr == nil {
		return resetErr, nil
	}
	logger.Warning("in-place user update after the traffic reset failed, restarting the core: ", updateErr)
	return nil, s.RestartCore()
}

// requestRestart restarts the core, off the caller's goroutine, for a change
// already committed. A request arriving while an earlier one still waits for
// startMu is folded into it: that one reads the config only once it holds the
// lock, so it carries the later change too. Editing five members of a group in
// a row costs one restart, not five back to back.
func (s *ConfigService) requestRestart() {
	if restartQueued.Swap(true) {
		return
	}
	go func() { _ = s.restartQueuedCore() }()
}

func (s *ConfigService) restartQueuedCore() error {
	// The config is saved either way; it takes effect when the core is
	// started again.
	if maintenanceMode.Load() {
		restartQueued.Store(false)
		return nil
	}
	interruptCoreStart()
	startMu.Lock()
	defer startMu.Unlock()
	// From here on a request needs a restart of its own: this one may already
	// have read the config by the time that request's change commits.
	restartQueued.Store(false)
	queuedRestarts.Add(1)
	if err := stopLocked(); err != nil {
		logger.Warning("restart sing-box (stop): ", err)
	}
	return s.startLocked(false)
}

// startBox starts the core, and undoes it when maintenance was switched on
// while the config was being assembled -- the stop that switch issued found
// nothing running, and the gates above are all it would otherwise pass.
// Assembling a config reads most of the database, so on a busy panel that
// window is wide enough for the five-second watchdog to sit in.
//
// up is false when the start was undone that way. It is not an error -- the
// operator got what they asked for -- but the callers must not go on to log
// a start or publish CoreUp for a core that is down.
func startBox(rawConfig []byte, admission ...func() bool) (up bool, err error) {
	var allowed func() bool
	if len(admission) > 0 {
		allowed = admission[0]
	}
	if err = corePtr.StartIf(rawConfig, allowed); err != nil {
		return false, err
	}
	if maintenanceMode.Load() {
		logger.Warning("maintenance switched on mid-start: stopping the core again")
		if stopErr := corePtr.Stop(); stopErr != nil {
			logger.Error("stop core after a mid-start maintenance switch:", stopErr.Error())
		}
		return false, nil
	}
	return true, nil
}

// RetireCore stops the core and keeps it down until ReclaimCore: for app.Stop,
// and for the exec of an in-place update.
//
// StopCore alone was not enough. A restart queued by a save just before
// (requestRestart), or a watchdog tick already under way -- cron.Stop does not
// wait for one -- could take startMu after the stop and start the core again.
// On a shutdown that left it running into the process exit, and before an
// exec it carried the core's auto-route rules into the new process, which is
// what stopping it first is for: those rules are not tied to a descriptor, so
// neither the exit nor the exec reclaims them.
func (s *ConfigService) RetireCore() error {
	coreRetired.Store(true)
	return s.StopCore()
}

// ReclaimCore undoes RetireCore: from here on the core may be started again.
// It starts nothing itself: under maintenance the core has to stay down -- and
// that is also why it cannot wait for app.Start's own StartCore, since
// switching maintenance off later goes through StartCore, which starts nothing
// while the core is retired.
//
// app.Start calls it first, before anything that can fail or start the core,
// because a SIGHUP restarts the panel as app.Stop then app.Start on the same
// Core: Init, and with it NewConfigService, never runs again. In 1.9.1 nothing
// else took it back (#251), so every panel restart -- api/restartApp, which
// the settings page calls after any save that needs it, the restart button,
// a database import -- left the core down for the life of the process, with
// the watchdog logging every five seconds that it would not start it.
func (s *ConfigService) ReclaimCore() {
	startMu.Lock()
	defer startMu.Unlock()
	// An explicit panel startup is not a watchdog retry. After a failed
	// restore, the cooldown for the failed candidate must not delay starting
	// the known previous database.
	lastStartFailTime = time.Time{}
	coreRetired.Store(false)
}

func (s *ConfigService) StopCore() error {
	interruptCoreStart()
	startMu.Lock()
	defer startMu.Unlock()
	return stopLocked()
}

// TestAcme attempts to obtain a certificate for the domain right now, so the UI
// can verify ACME actually works (domain resolves, port 80 reachable, etc.)
// BEFORE the user commits the setting. On success the certificate is cached, so
// the subsequent panel restart serves HTTPS without another challenge.
func (s *ConfigService) TestAcme(domain, email string) error {
	if domain == "" {
		return common.NewError("domain is required for ACME")
	}
	_, err := network.ACMETLSConfig(domain, email, config.GetCertFolderPath())
	return err
}

func (s *ConfigService) CheckOutbound(tag string, link string) core.CheckOutboundResult {
	if tag == "" {
		return core.CheckOutboundResult{Error: "missing query parameter: tag"}
	}
	if corePtr == nil {
		return core.CheckOutboundResult{Error: "core not running"}
	}
	// The running check moved inside: asking here and dereferencing there is
	// the pattern that hands out a box a restart has already replaced.
	return corePtr.CheckOutbound(tag, link)
}

// SaveResult describes what a save wrote -- never what a caller should read
// next. The panel used to get a list of tables to refresh back from here, which
// is how a write ended up answering with the whole client list: a view concern
// decided a service return value. Refreshing is api/load's job now.
//
// Ids covers the primary object only. A tls edit also rewrites client links and
// an inbound edit touches clients, but naming every knock-on row would make this
// a change feed, and nothing needs one -- the panel reloads, and an integrator
// saving a certificate is not waiting to hear which links moved.
type SaveResult struct {
	Object string `json:"object"`
	Action string `json:"action"`
	// Rows written, or removed for a delete. Only clients reports these today;
	// the other services would each need their own id plumbing.
	Ids []uint `json:"ids,omitempty"`
}

// Save applies one object's change. configBase is the ConfigStamp of the base
// config the caller's page was loaded with: a config save from a page that went
// stale is refused (see prepareConfig). Empty skips that check.
func (s *ConfigService) Save(obj string, act string, data json.RawMessage, initUsers string, loginUser string, hostname string, configBase string) (result *SaveResult, err error) {
	if obj == "config" || isRoutingObject(obj) {
		migrated, e := routingMigrated(database.GetDB())
		if e != nil {
			return nil, e
		}
		if !migrated && isRoutingObject(obj) {
			if e = MigrateRouting(); e != nil {
				return nil, e
			}
			migrated = true
		}
		if migrated {
			return s.saveRouting(routingWrite{obj, act, configBase, data}, loginUser)
		}
	}
	var savedIds []uint
	// Set for every successful config save, even if the audit log is off.
	var dt int64
	// Set when the base config changed, or a change reached an outbound or
	// endpoint a group depends on, which cannot be swapped in place. The
	// restart waits for the commit: launched from inside the transaction, a
	// later failure -- the changes row, or anything after it -- rolls the
	// write back while the core is already running a config that was never
	// saved.
	var restartCore bool
	// What a write leaves for the core once it has committed (InboundService.Save).
	var afterCommit func()
	// A batch can fail after a previous listener has already changed.
	var partialApply bool
	var checked *configCheck

	// Judged before the transaction: neither needs it, and the write lock BEGIN
	// takes would hold the stats flush and every other save behind them.
	if obj == "config" {
		if err = checkRuleSetDownloads(data); err != nil {
			return nil, err
		}
		if err = s.validateBaseConfig(data); err != nil {
			return nil, err
		}
		checked, err = prepareConfig(data, configBase)
		if err != nil {
			return nil, err
		}
		interruptCoreStart()
	}

	// See HoldCore. Released before the restart below, which needs the write
	// side, and before StartCore, which only tries it.
	startMu.RLock()
	resetInbound := obj == "inbounds" && act == "resetTraffic"
	if resetInbound {
		statsFlushMu.Lock()
	}
	unlock := func() {
		if resetInbound {
			statsFlushMu.Unlock()
		}
		startMu.RUnlock()
	}
	db := database.GetDB()
	tx := db.Begin()
	if tx.Error != nil {
		unlock()
		return nil, tx.Error
	}
	// A failed commit or a partially applied multi-listener update must
	// be reconciled before returning the failure. Never wait for startMu
	// while holding the read side or the SQLite writer lock.
	recoverLive := func() {
		startMu.Lock()
		defer startMu.Unlock()
		if maintenanceMode.Load() || coreRetired.Load() {
			return
		}
		if stopErr := stopLocked(); stopErr != nil {
			logger.Warning("rollback: stop core: ", stopErr)
		}
		if startErr := s.startLocked(false); startErr != nil {
			err = common.NewErrorf("%v (core recovery failed: %v)", err, startErr)
		}
	}
	defer func() {
		if result == nil || err != nil {
			tx.Rollback()
			recoverCore := partialApply && s.CoreRunning()
			unlock()
			if recoverCore {
				recoverLive()
			}
			return
		}
		if cerr := tx.Commit().Error; cerr != nil {
			result = nil
			err = common.NewErrorf("commit %s changes: %v", obj, cerr)
			var recoverCore bool
			switch obj {
			case "clients", "inbounds", "outbounds", "endpoints", "services", "tls":
				recoverCore = s.CoreRunning()
			}
			unlock()
			if recoverCore {
				recoverLive()
			}
			return
		}
		// Still under the read side: the core cannot be restarted between
		// the commit and this.
		if afterCommit != nil {
			afterCommit()
		}
		// Marks the change and wakes the hub, and both halves have to
		// happen after the commit. The hub reads on its own pooled
		// connection, so notifying earlier publishes a pre-commit view.
		// The mark is also what invalidates the config cache, and the DB
		// runs in WAL -- a reader racing the commit sees the old snapshot
		// rather than blocking -- so marking earlier let such a reader
		// cache the pre-change config under the post-change key and serve
		// it for the whole TTL, outliving the push that would repair it
		// (same entry, same cseq, so the SPA drops it as not newer).
		SetLastUpdate(dt)
		unlock()
		if obj == "settings" {
			if _, _, err := refreshAccessHistory(); err != nil {
				logger.Warning("refreshing access history failed: ", err)
			}
			ApplyProxyProtocol()
			// A newly added package list URL is downloaded now rather than on
			// the next hourly tick. Asynchronous, and a no-op without URLs.
			RequestExcludePkgRefresh(false)
		}
		if restartCore {
			s.requestRestart()
		} else if !corePtr.IsRunning() {
			// Try to start core if it is not running
			s.StartCore()
		}
	}()

	// Audit writes are transactional and can fail. Do them before any hot
	// mutation, so even an abort on the changes table leaves the core alone.
	auditData := data
	if obj == "nodes" {
		auditData = redactNodeToken(data)
	} else if obj == "endpoints" && (act == "new" || act == "edit") {
		auditData = redactEndpointAudit(data)
	}
	dt = time.Now().Unix()
	change := model.Changes{
		DateTime: dt,
		Actor:    loginUser,
		Key:      obj,
		Action:   act,
		Obj:      auditData,
	}
	if obj != "settings" {
		if err = writeChanges(tx, change); err != nil {
			return nil, err
		}
	}

	switch obj {
	case "clients":
		var write *ClientWrite
		write, err = s.ClientService.Save(tx, act, data, hostname)
		if err == nil {
			savedIds = write.Ids
			if len(write.InboundIds) > 0 {
				partialApply = true
				err = s.InboundService.UpdateInboundsUsers(tx, write.InboundIds)
				if err != nil {
					return nil, common.NewErrorf("failed to update users for inbounds: %v", err)
				}
			}
		}
	case "tls":
		restartCore, err = s.TlsService.save(tx, act, data, hostname, &partialApply)
	case "inbounds":
		afterCommit, err = s.InboundService.Save(tx, act, data, initUsers, hostname)
	case "outbounds":
		restartCore, err = s.OutboundService.Save(tx, act, data)
	case "services":
		restartCore, err = s.ServicesService.Save(tx, act, data)
	case "endpoints":
		restartCore, err = s.EndpointService.Save(tx, act, data)
	case "config":
		// Inside the transaction, which is what makes it a compare-and-set:
		// _txlock=immediate holds every other writer until this one commits.
		err = checked.confirm(tx, data)
		if err != nil {
			return nil, err
		}
		// Parsed above, ahead of the transaction; the rules against the
		// tables here, inside it (checkBaseRuleActions).
		err = checkBaseRuleActions(tx, []byte(checked.base), data)
		if err != nil {
			return nil, err
		}
		err = s.SettingService.SaveConfig(tx, data)
		if err != nil {
			return nil, err
		}
		restartCore = true
	case "settings":
		remarkPrefix := s.SettingService.SubRemarkPrefix(tx)
		realityMLKEM := s.SettingService.SubRealityMLKEM(tx)
		err = s.SettingService.Save(tx, data)
		// Stored client links carry the remark prefix and the Reality ML-KEM
		// switch, so flipping either has to rebuild them, the way a TLS edit
		// does.
		if err == nil && (s.SettingService.SubRemarkPrefix(tx) != remarkPrefix ||
			s.SettingService.SubRealityMLKEM(tx) != realityMLKEM) {
			err = s.ClientService.RebuildLocalLinks(tx, hostname)
		}
	case "nodes":
		// Nodes are a panel-local concept: no corePtr involvement, so saving
		// one never disturbs the running sing-box.
		err = s.NodeService.Save(tx, act, data)
	default:
		return nil, common.NewError("unknown object: ", obj)
	}
	if err != nil {
		return nil, err
	}

	// Respect the newly saved recording policy for this settings change.
	if obj == "settings" {
		if err = writeChanges(tx, change); err != nil {
			return nil, err
		}
	}
	return &SaveResult{Object: obj, Action: act, Ids: savedIds}, nil
}

// SetLastUpdate records a config-change timestamp and wakes the websocket
// hub's debounced full-payload push. CheckChanges' lazy seeding below must NOT
// go through it — that is a cache warm-up after a restart, not a change.
//
// Only call this OUTSIDE a write transaction. The hub reads the DB on its own
// pooled connection, so notifying before the commit lands publishes pre-commit
// state, and since the client stamps its own lastLoad from that push, even a
// reconnect's lu gate then reports "unchanged" — the stale config sticks.
// Inside a transaction use MarkLastUpdate and call NotifyConfigChanged after
// the commit.
func SetLastUpdate(dt int64) {
	MarkLastUpdate(dt)
	NotifyConfigChanged()
}

// MarkLastUpdate advances the change timestamp without waking the hub.
func MarkLastUpdate(dt int64) {
	lastUpdate.Store(dt)
	lastUpdateSeq.Add(1)
}

func (s *ConfigService) CheckChanges(lu string) (bool, error) {
	if lu == "" {
		return true, nil
	}
	intLu, err := strconv.ParseInt(lu, 10, 64)
	if err != nil {
		return false, err
	}
	// One load, then decide: reading the var twice let the gate branch on one
	// value and answer with another.
	cur := lastUpdate.Load()
	if cur == 0 {
		// The first read since this process started. Its page was loaded from
		// an earlier process, whose data may since have been replaced -- a
		// database swapped in while the panel was down says nothing newer in
		// its changes log than the page does -- so every page reloads once
		// (upstream #1374). Deliberately not SetLastUpdate, which would wake
		// the hub for news that isn't news.
		lastUpdate.CompareAndSwap(0, time.Now().Unix())
		return true, nil
	}
	return cur > intLu, nil
}

func (s *ConfigService) GetChanges(actor string, chngKey string, count string) []model.Changes {
	c, _ := strconv.Atoi(count)
	db := database.GetDB()
	tx := db.Model(model.Changes{}).Where("`id` > 0")
	if len(actor) > 0 {
		tx = tx.Where("`actor` = ?", actor)
	}
	if len(chngKey) > 0 {
		tx = tx.Where("`key` = ?", chngKey)
	}
	var chngs []model.Changes
	err := tx.Order("`id` desc").Limit(c).Scan(&chngs).Error
	if err != nil {
		logger.Warning(err)
	}
	return chngs
}
