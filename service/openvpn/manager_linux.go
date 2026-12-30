package openvpn

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service"
)

// process is one running `openvpn --config ...`. done closes when the child
// has been reaped, which is how "is it alive" is answered without signals.
//
// cmd is nil for an adopted process: one that survived a panel restart (it was
// orphaned to init, so this panel has no child handle for it). Those are
// tracked by pid through the pidfile openvpn writes, and signalled by pid.
type process struct {
	tag  string
	cmd  *exec.Cmd
	pid  int
	done chan struct{}
}

func (p *process) alive() bool {
	if p.cmd != nil {
		select {
		case <-p.done:
			return false
		default:
			return true
		}
	}
	if p.pid <= 0 {
		return false
	}
	// Signal 0 only tests for existence; a zombie still answers, but openvpn
	// is reaped by init once it exits, so this is accurate enough.
	return syscall.Kill(p.pid, 0) == nil
}

// pidFilePath is where openvpn records its pid (via --writepid, see
// RenderServerConf). It is the only way to recognise a process that outlived
// the panel that started it.
func pidFilePath(tag string) string {
	return runDir(tag) + "/openvpn.pid"
}

// adopt returns the process recorded in the pidfile when it is still alive and
// is really this inbound's openvpn (a recycled pid would otherwise be killed
// later by Remove). Adoption keeps a panel restart from starting a second
// listener on the same port, which would fail to bind and leave the new
// config unapplied.
func adopt(tag string) *process {
	data, err := os.ReadFile(pidFilePath(tag))
	if err != nil {
		return nil
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return nil
	}
	if syscall.Kill(pid, 0) != nil {
		return nil
	}
	// Guard against pid reuse: only adopt when the command line is our child.
	cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil || !strings.Contains(string(cmdline), "\x00--config\x00"+runDir(tag)+"/server.conf\x00") {
		return nil
	}
	logger.Info("openvpn: adopted running ", tag, " (pid ", pid, ")")
	return &process{tag: tag, pid: pid}
}

// Manager drives every local OpenVPN inbound: it renders server.conf from the
// inbound row, keeps the process running (watchdog, spec §5.3), and tears it
// down when the row goes away. It is installed into the service package at
// app start-up (service.SetOpenVPNManager) so inbound saves reach it without
// an import cycle.
type Manager struct {
	mu      sync.Mutex
	procs   map[string]*process
	cleanup map[string]bool // failed firewall removals to retry on the next tick
	// Crash-loop state: how many times in a row this tag's child died young,
	// and when the last one did. Backoff caps at 30s (spec §5.3).
	failCount map[string]int
	lastFail  map[string]time.Time
	stop      chan struct{}
	wg        sync.WaitGroup
	once      sync.Once
}

func NewManager() *Manager {
	return &Manager{
		procs:     map[string]*process{},
		cleanup:   map[string]bool{},
		failCount: map[string]int{},
		lastFail:  map[string]time.Time{},
		stop:      make(chan struct{}),
	}
}

// localInbounds reads every OpenVPN inbound that belongs on THIS panel
// (node replicas are the node's business, never ours).
func localInbounds() ([]model.Inbound, error) {
	var inbounds []model.Inbound
	err := database.GetDB().
		Model(model.Inbound{}).
		Where("type = ? AND node_id IS NULL AND enable = ?", "openvpn", true).
		Find(&inbounds).Error
	return inbounds, err
}

// collectStats is the 10s loop body: read every running inbound's
// status-version-3 status.log, turn the deltas into model.Stats rows and hand
// them to the panel's own flush, which commits them and updates the clients'
// up/down exactly like sing-box traffic (spec §5.5).
func (m *Manager) collectStats() error {
	inbounds, err := localInbounds()
	if err != nil {
		return err
	}
	var rows []model.Stats
	for _, inb := range inbounds {
		if r := deltaFor(inb.Tag); r != nil {
			rows = append(rows, r...)
		}
	}
	service.EnqueueExternalStats(rows)
	return nil
}

// Start launches the reconcile/watchdog and stats loops and does one
// immediate sync, so processes come back with the panel after a restart
// (acceptance #11). Called again after Stop (SIGHUP restart path): the stop
// channel is rebuilt, since closing it was what retired the last loops.
func (m *Manager) Start() error {
	m.mu.Lock()
	select {
	case <-m.stop:
		m.stop = make(chan struct{})
		m.once = sync.Once{}
	default:
	}
	m.mu.Unlock()
	m.wg.Add(2)
	go m.loop(5*time.Second, m.reconcile)
	go m.loop(10*time.Second, m.collectStats)
	if err := m.reconcile(); err != nil {
		logger.Warning("openvpn: initial reconcile failed: ", err)
	}
	return nil
}

// Stop kills every child and ends the loops. It waits for the loops, not for
// the children: the SIGKILL fallback below bounds each teardown.
func (m *Manager) Stop() {
	m.once.Do(func() { close(m.stop) })
	m.wg.Wait()
	m.mu.Lock()
	defer m.mu.Unlock()
	for tag := range m.procs {
		if err := m.removeLocked(tag); err != nil {
			logger.Warning("openvpn: cleanup ", tag, ": ", err)
		}
	}
}

func (m *Manager) loop(every time.Duration, fn func() error) {
	defer m.wg.Done()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			if err := fn(); err != nil {
				logger.Warning("openvpn: ", err)
			}
		}
	}
}

// reconcile is the DB → processes half of the watchdog: apply every row that
// should be running, stop every process whose row is gone or moved to a node.
func (m *Manager) reconcile() error {
	inbounds, err := localInbounds()
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	want := map[string]json.RawMessage{}
	for _, inb := range inbounds {
		want[inb.Tag] = inb.Options
	}
	for tag, options := range want {
		if err := m.Apply(tag, options); err != nil {
			logger.Warning("openvpn: ensure ", tag, " failed: ", err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for tag := range m.procs {
		if _, keep := want[tag]; !keep {
			m.cleanup[tag] = true
		}
	}
	for tag := range m.cleanup {
		if _, keep := want[tag]; !keep {
			if err := m.removeLocked(tag); err != nil {
				logger.Warning("openvpn: cleanup ", tag, ": ", err)
			}
		}
	}
	return nil
}

// Apply makes the running state match one inbound row: certificates in place,
// server.conf current, process started (or restarted when the config
// changed). Idempotent, and safe to call on every save and every watchdog
// tick. Implements service.OpenVPNManager.
func (m *Manager) Apply(tag string, options json.RawMessage) error {
	if !validTag(tag) {
		return fmt.Errorf("invalid OpenVPN tag")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	opts, err := ParseOptions(options)
	if err != nil {
		return err
	}
	if _, err = exec.LookPath("openvpn"); err != nil {
		return fmt.Errorf("openvpn executable: %w", err)
	}
	if _, _, err = EnsureCA(); err != nil {
		return fmt.Errorf("CA: %w", err)
	}
	if err = EnsureServerCert(tag); err != nil {
		return fmt.Errorf("server cert: %w", err)
	}
	conf, err := RenderServerConf(tag, opts)
	if err != nil {
		return err
	}
	if err = writeHookScripts(tag); err != nil {
		return err
	}
	// Forwarding + MASQUERADE for the pool, before the process can accept a
	// single client: without it a "connected" tunnel still cannot reach the
	// internet (the exit packets keep their 10.8.0.x source address).
	if err = EnsureNAT(tag, opts.Pool); err != nil {
		if m.procs[tag] == nil {
			return errors.Join(err, m.removeLocked(tag))
		}
		return err
	}
	delete(m.cleanup, tag)
	changed, err := writeConf(tag, conf)
	if err != nil {
		if m.procs[tag] == nil {
			return errors.Join(err, m.removeLocked(tag))
		}
		return err
	}

	p := m.procs[tag]
	if p == nil {
		// Nothing tracked: the panel may have just started while this inbound's
		// openvpn was still running from the previous instance.
		p = adopt(tag)
		if p != nil {
			m.procs[tag] = p
		}
	}
	if p != nil && !p.alive() {
		// Already reaped: record the death and drop it so the start below is
		// unconditional (the backoff gate decides whether it happens now).
		m.failCount[tag]++
		m.lastFail[tag] = time.Now()
		logger.Info("openvpn: ", tag, " exited, restarting")
		if p.done != nil {
			<-p.done
		}
		delete(m.procs, tag)
		p = nil
	}
	if p != nil {
		if !changed {
			return nil
		}
		// Config changed: a clean restart with the new file.
		killProcess(p)
		m.failCount[tag] = 0
		delete(m.procs, tag)
		logger.Info("openvpn: restarting ", tag, " (config changed)")
	} else if n := m.failCount[tag]; n > 0 {
		// Exponential backoff before the next start of a tag that keeps dying
		// young: 1s, 2s, 4s ... capped at 30s. A later tick retries.
		delay := time.Duration(1<<uint(min(n, 5)-1)) * time.Second
		if delay > 30*time.Second {
			delay = 30 * time.Second
		}
		if time.Since(m.lastFail[tag]) < delay {
			return nil
		}
	}
	if err := m.startLocked(tag); err != nil {
		return errors.Join(err, m.removeLocked(tag))
	}
	return nil
}

// Remove stops the process for a deleted inbound. Files stay under
// db/openvpn/ on purpose: the row may come back (undo, re-adopt), and the
// certificates in particular are not cheap to recreate.
func (m *Manager) Remove(tag string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.removeLocked(tag)
}

func (m *Manager) removeLocked(tag string) error {
	if p := m.procs[tag]; p != nil {
		killProcess(p)
		delete(m.procs, tag)
	}
	delete(m.failCount, tag)
	delete(m.lastFail, tag)
	if err := RemoveNAT(tag); err != nil {
		m.cleanup[tag] = true
		return err
	}
	delete(m.cleanup, tag)
	return nil
}

// startLocked launches one child. The caller holds m.mu. Restart attempts
// back off exponentially up to 30s so a config openvpn refuses does not turn
// into a fork bomb (spec §5.3).
func (m *Manager) startLocked(tag string) error {
	confPath := runDir(tag) + "/server.conf"

	cmd := exec.Command("openvpn", "--config", confPath, "--writepid", pidFilePath(tag))
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start openvpn for %s: %w", tag, err)
	}
	p := &process{tag: tag, cmd: cmd, pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	m.procs[tag] = p

	// Survival reset: a child that lives past 10 seconds clears the crash
	// counter, so the next manual kill (acceptance #10) restarts instantly.
	go func() {
		select {
		case <-p.done:
		case <-time.After(10 * time.Second):
			m.mu.Lock()
			if m.procs[tag] == p {
				m.failCount[tag] = 0
			}
			m.mu.Unlock()
		}
	}()
	return nil
}

// killProcess: SIGTERM, then SIGKILL after the grace period (spec §5.3).
func killProcess(p *process) {
	if !p.alive() {
		return
	}
	term := func() error {
		if p.cmd != nil {
			return p.cmd.Process.Signal(syscall.SIGTERM)
		}
		return syscall.Kill(p.pid, syscall.SIGTERM)
	}
	hard := func() {
		if p.cmd != nil {
			_ = p.cmd.Process.Kill()
			<-p.done
			return
		}
		_ = syscall.Kill(p.pid, syscall.SIGKILL)
	}
	_ = term()
	if p.cmd != nil {
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
			hard()
		}
		return
	}
	// Adopted process: no child handle, so poll the pid instead of waiting on
	// a channel. init reaps it, which makes the pid disappear here.
	for i := 0; i < 50; i++ {
		if syscall.Kill(p.pid, 0) != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	hard()
}

// ensure compile-time shape for the interface installed into service.
var _ interface {
	Apply(tag string, options json.RawMessage) error
	Remove(tag string) error
} = (*Manager)(nil)
