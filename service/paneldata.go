package service

import (
	"encoding/json"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// PanelDataService assembles the api/load payloads. It exists so the HTTP
// handler and the websocket hub share one implementation; all embedded
// services are stateless, so the zero value is ready to use.
type PanelDataService struct {
	SettingService
	ClientService
	TlsService
	InboundService
	OutboundService
	EndpointService
	ServicesService
	NodeService
	StatsService
	ServerService
}

// OnlinesPayload is onlinesHalf plus the client list — the per-flush live push
// and api/load's live answer, both of which have to carry it themselves.
//
// Everything here runs on the caller's goroutine, which is what lets
// HubAfterStatsFlush call it straight after SaveStats and still read
// onlineResources unsynchronized (see onlinesHalf). Keep it that way: moving
// either read off this goroutine widens that access.
func (s *PanelDataService) OnlinesPayload() (map[string]interface{}, error) {
	data, err := s.onlinesHalf()
	if err != nil {
		return nil, err
	}
	// Client up/down is rewritten by every stats flush, which does not mark
	// LastUpdate -- so it rides the live payload rather than waiting for a
	// config push that may never come on a panel nobody is editing. Sending it
	// here is what keeps the traffic columns, quota bars and per-client totals
	// moving.
	//
	// Versioned off the same counter the config half uses, and allocated BEFORE
	// the read for the same reason: the two payload kinds are built on
	// different goroutines, so a list read here can still be enqueued after a
	// full payload built later, and applying it would put pre-change rows back
	// on screen. One shared counter gives both kinds a total order, so the
	// client can always tell which list was read last.
	clientsSeq := configSeq.Add(1)
	clients, err := s.ClientService.GetAll()
	if err != nil {
		return nil, err
	}
	data["clients"] = clients
	data["clientsSeq"] = clientsSeq
	return data, nil
}

// onlinesHalf is the per-flush live data: which tags are online, plus the
// newest core log line when sing-box is down (the UI surfaces it as a toast).
// Callers that run on the StatsJob goroutine right after SaveStats get a value
// snapshot of onlineResources before anything crosses a goroutine boundary.
//
// Split out of OnlinesPayload for FullPayload's sake: that one takes its client
// list from the config half, so going through OnlinesPayload had it scan the
// whole clients table only to overwrite the result a few lines later — and on a
// config-cache hit that discarded scan was the only query the call ran.
func (s *PanelDataService) onlinesHalf() (map[string]interface{}, error) {
	data := make(map[string]interface{})
	onlines, err := s.StatsService.GetClusterOnlines()

	// Ask the core directly rather than via GetSingboxInfo: that one opens with
	// a stop-the-world runtime.ReadMemStats, and sing-box runs in-process, so
	// on the 10s push path the pause would hit the data plane for one boolean.
	if corePtr == nil || !corePtr.IsRunning() {
		logs := s.ServerService.GetLogs("1", "debug")
		if len(logs) > 0 {
			data["lastLog"] = logs[0]
		}
	}

	if err != nil {
		return nil, err
	}
	data["onlines"] = onlines
	// Always sent, even empty. The frontend treats a missing key as "unchanged",
	// so omitting it once nobody is over their limit would leave the last
	// non-empty counts on screen forever.
	data["ipCounts"] = GetIPCounts()
	data["clusterIpActive"] = ClusterIPActive()
	// Rides the live payload for the same reason client up/down does: it moves
	// with traffic, not with config, so carrying it on the config half would
	// freeze it until the next save.
	data["inboundTraffic"] = s.StatsService.GetInboundTraffic()
	return data, nil
}

// LivePayload is OnlinesPayload plus live node status — api/load's response
// when nothing changed since the client's lu.
func (s *PanelDataService) LivePayload() (map[string]interface{}, error) {
	data, err := s.OnlinesPayload()
	if err != nil {
		return nil, err
	}
	s.attachNodesStatus(data)
	s.attachClientRates(data)
	return data, nil
}

// The config half of a full payload costs ~10 queries and is rebuilt far more
// often than it changes: once per reconnect, once per api/load that arrives
// without an lu, and once per distinct hostname on every config push. Caching
// it against the change timestamp collapses a burst of those into one build.
//
// Invalidation keys on lastUpdateSeq -- the count of marks -- and NOT on
// lastUpdate. Both move together on every write, but lastUpdate is unix
// SECONDS: two writes inside one second store the same value, so an entry built
// between them still compared equal and the second write's config was served
// from the pre-write snapshot for the rest of the TTL. That is not academic --
// the panel refreshes through this path right after a save, and the websocket
// push that would repair it lands 200ms later, inside the same TTL, on the same
// stale entry. The counter has no such collision; the hazard is spelled out
// where it is declared (see lastUpdateSeq in config.go).
//
// The TTL is only a backstop -- if some future write forgets to mark, staleness
// is bounded by it instead of being permanent. Deliberately a single entry:
// hostname varies only with how the panel is reached, and an unbounded map would
// be attacker-growable through the Host header wherever DomainValidator is not
// pinning it.
const configCacheTTL = 2 * time.Second

var configCache struct {
	mu       sync.Mutex
	valid    bool
	hostname string
	markKey  int64  // the lastUpdateSeq this entry was built against
	stamp    int64  // the lu served alongside it
	seq      uint64 // the config version served alongside it
	builtAt  time.Time
	data     map[string]interface{}
}

// configSeq versions every config payload so a client can tell which of two it
// read later, which is what lets the hub add a subscriber to the broadcast set
// BEFORE building its snapshot: a push that lands mid-build carries a higher
// version and the older snapshot is then discarded rather than applied over it.
//
// Seeded from the wall clock so it keeps rising across restarts. A counter
// starting at zero would make every payload after a restart look older than
// what open tabs had already applied, and they would ignore all of them.
var configSeq atomic.Uint64

func init() {
	configSeq.Store(uint64(time.Now().UnixMilli()))
}

// NextConfigSeq allocates a version for a client list assembled outside this
// package — api/save and api/clients answer with the whole list, and an
// unversioned one leaves the SPA's high-water mark untouched, so a live push
// that read the table before the save could still land after it and put the old
// rows back. Call it BEFORE the read, for the same reason configHalf does: the
// version has to order this read against a later one.
func NextConfigSeq() uint64 {
	return configSeq.Add(1)
}

// configCacheUsable is the whole staleness decision, kept pure so it can be
// verified without a database. Serving a stale config is the one way this cache
// can break the panel, so every reason to rebuild is spelled out here.
func configCacheUsable(valid bool, cachedHost, host string, cachedMarks, curMarks int64, age time.Duration) bool {
	if !valid {
		return false
	}
	if cachedHost != host {
		// subURI is derived from the hostname, so an entry built for one is
		// wrong for another.
		return false
	}
	if cachedMarks != curMarks {
		return false // a write landed
	}
	return age >= 0 && age < configCacheTTL
}

// configHalf returns the cacheable part of a full payload plus the lu stamp and
// config version that belong with it. The returned map is shared and must not
// be mutated -- callers copy out of it.
func (s *PanelDataService) configHalf(hostname string) (map[string]interface{}, int64, uint64, error) {
	// Read before the lock and before the reads below: a write landing after
	// this is not represented in the entry we are about to build, and the next
	// call must rebuild rather than trust it.
	marks := lastUpdateSeq.Load()
	configCache.mu.Lock()
	defer configCache.mu.Unlock()
	if configCacheUsable(configCache.valid, configCache.hostname, hostname,
		configCache.markKey, marks, time.Since(configCache.builtAt)) {
		return configCache.data, configCache.stamp, configCache.seq, nil
	}

	// Stamped BEFORE the reads: a change committing during the build is then
	// strictly newer than the stamp, so the next gate still reports it. It has
	// to come from the server because lu is compared against the server's own
	// change timestamp -- a client deriving it from its own clock either misses
	// changes (clock ahead) or refetches the whole config on every reconnect
	// (clock behind). A cache hit reuses the older stamp on purpose: it means
	// nothing changed since, so the earlier value is the conservative one.
	stamp := time.Now().Unix()
	// Allocated before the reads for the same reason as the stamp: it must
	// order this payload against one built from a later read.
	seq := configSeq.Add(1)
	data := make(map[string]interface{}, 11)
	config, err := s.SettingService.GetConfig()
	if err != nil {
		return nil, 0, 0, err
	}
	clients, err := s.ClientService.GetAll()
	if err != nil {
		return nil, 0, 0, err
	}
	tlsConfigs, err := s.TlsService.GetAll()
	if err != nil {
		return nil, 0, 0, err
	}
	inbounds, err := s.InboundService.GetAll()
	if err != nil {
		return nil, 0, 0, err
	}
	outbounds, err := s.OutboundService.GetAll()
	if err != nil {
		return nil, 0, 0, err
	}
	endpoints, err := s.EndpointService.GetAll()
	if err != nil {
		return nil, 0, 0, err
	}
	services, err := s.ServicesService.GetAll()
	if err != nil {
		return nil, 0, 0, err
	}
	subURI, err := s.SettingService.GetFinalSubURI(hostname)
	if err != nil {
		return nil, 0, 0, err
	}
	trafficAge, err := s.SettingService.GetTrafficAge()
	if err != nil {
		return nil, 0, 0, err
	}
	nodes, err := s.NodeService.GetAll()
	if err != nil {
		return nil, 0, 0, err
	}
	if data["rules"], err = (&RouteRuleService{}).GetAll(); err != nil {
		return nil, 0, 0, err
	}
	if data["dnsrules"], err = (&DnsRuleService{}).GetAll(); err != nil {
		return nil, 0, 0, err
	}
	if data["dnsservers"], err = (&DnsServerService{}).GetAll(); err != nil {
		return nil, 0, 0, err
	}
	data["config"] = json.RawMessage(config)
	data["configStamp"] = ConfigStamp(config)
	data["clients"] = clients
	data["tls"] = tlsConfigs
	data["inbounds"] = inbounds
	data["outbounds"] = outbounds
	data["endpoints"] = endpoints
	data["services"] = services
	data["nodes"] = nodes
	data["subURI"] = subURI
	data["enableTraffic"] = trafficAge > 0
	data["os"] = runtime.GOOS

	configCache.valid = true
	configCache.hostname = hostname
	configCache.markKey = marks
	configCache.stamp = stamp
	configCache.seq = seq
	configCache.builtAt = time.Now()
	configCache.data = data
	return data, stamp, seq, nil
}

// FullPayload is LivePayload plus the whole panel config — api/load's response
// when the lu gate opens. hostname feeds the subscription-URI fallback.
func (s *PanelDataService) FullPayload(hostname string) (map[string]interface{}, error) {
	cfg, stamp, seq, err := s.configHalf(hostname)
	if err != nil {
		return nil, err
	}
	// The live half is never cached — onlines and the core's last log move on
	// their own schedule, not the config's. onlinesHalf rather than
	// OnlinesPayload: the client list below comes from cfg, so reading a second
	// one here would only be overwritten.
	data, err := s.onlinesHalf()
	if err != nil {
		return nil, err
	}
	for k, v := range cfg {
		data[k] = v
	}
	data["lu"] = stamp
	data["cseq"] = seq
	// The client list came from cfg, so its version is the config half's --
	// claiming a newer read than the rows actually carry would make the next
	// live push look stale.
	data["clientsSeq"] = seq
	s.attachNodesStatus(data)
	s.attachClientRates(data)
	return data, nil
}

// attachClientRates puts the rates on the answer to a load request only -- the
// HTTP api/load and the websocket subscribe snapshot -- so a page opens with
// them. The periodic pushes leave them to their own 2s push (pushClientRates):
// a payload reads the rates when it is built, on another goroutine, and one
// landing after a newer rate push would put an older speed back on screen.
// Always sent, even empty: a missing key reads as "unchanged".
func (s *PanelDataService) attachClientRates(data map[string]interface{}) {
	data["clientRates"] = s.StatsService.GetClientRates()
}

// attachNodesStatus rides live node status outside the lu gate (it changes
// every heartbeat); the key is omitted when empty so zero-node setups pay
// nothing.
func (s *PanelDataService) attachNodesStatus(data map[string]interface{}) {
	nodesStatus := s.NodeService.GetStatuses()
	if len(nodesStatus) > 0 {
		data["nodesStatus"] = nodesStatus
	}
}
