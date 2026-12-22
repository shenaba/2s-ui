package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// The hub's decisions are factored into pure helpers for the same reason
// acme_test.go's are: they can then be verified without a database, a running
// core, or a live socket.

func TestMergeResources(t *testing.T) {
	tests := []struct {
		name  string
		lists [][]string
		want  []string
	}{
		// One sample per tick serves every subscriber, so the sampled set is the
		// union — a tab with the resources tile closed must not shrink what a
		// tab with it open receives.
		{
			name:  "union across subscribers",
			lists: [][]string{{"net", "sbd"}, {"net", "sbd", "cpu", "mem"}},
			want:  []string{"net", "sbd", "cpu", "mem"},
		},
		// Duplicates would make ServerService sample the same resource twice.
		{
			name:  "dedupes",
			lists: [][]string{{"net", "net"}, {"net"}},
			want:  []string{"net"},
		},
		// First-seen order keeps the request string stable across ticks, which
		// keeps the sampled key set deterministic.
		{
			name:  "preserves first-seen order",
			lists: [][]string{{"cpu", "net"}, {"mem", "cpu"}},
			want:  []string{"cpu", "net", "mem"},
		},
		{name: "no subscribers", lists: nil, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mergeResources(tt.lists); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("mergeResources(%v) = %v, want %v", tt.lists, got, tt.want)
			}
		})
	}
}

func TestShouldPushNodes(t *testing.T) {
	// Empty→empty is the zero-node panel: pushing every 5s forever would cost
	// every open tab a message for news that never changes.
	if shouldPushNodes(0, 0) {
		t.Error("empty -> empty should not push")
	}
	// The transition to empty MUST go out, or the last deleted node keeps its
	// badge: the client reads a missing/unchanged nodesStatus as "no news".
	if !shouldPushNodes(0, 2) {
		t.Error("last node deleted must push one final empty map")
	}
	if !shouldPushNodes(1, 0) {
		t.Error("first node appearing must push")
	}
	if !shouldPushNodes(3, 3) {
		t.Error("same count must still push — the states inside changed")
	}
}

func TestSeedNodesStatus(t *testing.T) {
	// A full payload omits the key when there are no nodes, but the client
	// treats a missing key as "unchanged" — so full payloads must say "none"
	// explicitly or a deletion never clears on screen.
	data := map[string]interface{}{"config": "x"}
	seedNodesStatus(data)
	got, ok := data["nodesStatus"]
	if !ok {
		t.Fatal("seedNodesStatus must add the key when absent")
	}
	if m, isMap := got.(map[uint]NodeStatus); !isMap || len(m) != 0 {
		t.Errorf("want an empty map, got %#v", got)
	}

	// An existing value must survive untouched.
	live := map[uint]NodeStatus{1: {State: "online"}}
	data = map[string]interface{}{"nodesStatus": live}
	seedNodesStatus(data)
	if !reflect.DeepEqual(data["nodesStatus"], live) {
		t.Errorf("seedNodesStatus must not overwrite live statuses: %#v", data["nodesStatus"])
	}
}

func TestStatsEnvelopeEchoesKey(t *testing.T) {
	// The key is echoed so a client can drop a push that raced a period switch;
	// without it a slow answer for "hour" would render under "90day" labels.
	key := statsSubKey{Resource: "client", Tag: "u1", Period: "hour"}
	var env struct {
		Topic string `json:"topic"`
		Data  struct {
			Resource string        `json:"resource"`
			Tag      string        `json:"tag"`
			Period   string        `json:"period"`
			Stats    []interface{} `json:"stats"`
		} `json:"data"`
	}
	if err := json.Unmarshal(statsEnvelope(key, nil), &env); err != nil {
		t.Fatalf("statsEnvelope produced invalid JSON: %v", err)
	}
	if env.Topic != "stats" {
		t.Errorf("topic = %q, want stats", env.Topic)
	}
	if env.Data.Resource != key.Resource || env.Data.Tag != key.Tag || env.Data.Period != key.Period {
		t.Errorf("key not echoed back: %+v", env.Data)
	}
	// A failed query answers with no rows rather than staying silent, so the
	// modal can render its empty state instead of a chart that never fills.
	if env.Data.Stats != nil {
		t.Errorf("nil rows should serialize as null, got %#v", env.Data.Stats)
	}
}

func TestHubClientAllowQuery(t *testing.T) {
	// Read limits bound message size, not rate; this is what stops a client
	// looping subscribe frames from driving unbounded database work.
	c := &hubClient{}
	now := time.Now()
	if !c.allowQuery("load", now) {
		t.Fatal("first query must be allowed")
	}
	if c.allowQuery("load", now.Add(minQueryInterval/2)) {
		t.Error("a second query inside the window must be refused")
	}
	if !c.allowQuery("load", now.Add(minQueryInterval*2)) {
		t.Error("a query past the window must be allowed again")
	}
	// Budgets are per topic: a reconnect re-sends every subscription at once,
	// and one topic must not starve the next.
	if !c.allowQuery("stats", now.Add(minQueryInterval*2)) {
		t.Error("a different topic must have its own budget")
	}
}

func TestStartStopHubIsIdempotent(t *testing.T) {
	// StopHub runs on every RestartApp (SIGHUP / api/restartApp); it must leave
	// no hub behind and must not deadlock waiting on its own goroutines.
	if getHub() != nil {
		t.Fatal("test started with a hub already running")
	}
	StartHub()
	h := getHub()
	if h == nil {
		t.Fatal("StartHub did not install a hub")
	}
	StartHub() // second call must not replace the singleton
	if getHub() != h {
		t.Error("StartHub must be idempotent")
	}

	// Every notify entry point must be safe with no clients attached.
	NotifyConfigChanged()
	HubPushNodesStatus()

	done := make(chan struct{})
	go func() { StopHub(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("StopHub did not return — goroutine leak or deadlock")
	}
	if getHub() != nil {
		t.Error("StopHub must clear the singleton")
	}
	// After teardown the notify hooks are still reachable from in-flight cron
	// jobs (cron.Stop does not wait for them) and must no-op rather than panic.
	NotifyConfigChanged()
	HubAfterStatsFlush()
	HubPushNodesStatus()
}

func TestConfigCacheUsable(t *testing.T) {
	const host = "panel.example"
	fresh := configCacheTTL / 2

	if configCacheUsable(false, host, host, 7, 7, fresh) {
		t.Error("an empty cache must never be served")
	}
	if !configCacheUsable(true, host, host, 7, 7, fresh) {
		t.Error("same host, no write since, inside the TTL: should be served")
	}
	// subURI is derived from the hostname, so an entry built for one host would
	// hand the wrong subscription link to another.
	if configCacheUsable(true, host, "other.example", 7, 7, fresh) {
		t.Error("a different hostname must rebuild")
	}
	// The load-bearing one: every write marks, and missing this would serve the
	// pre-change config to every reconnect for the whole TTL. The key is the
	// mark COUNT, not LastUpdate -- see
	// TestConfigCacheRebuildsForASecondWriteInTheSameSecond for why seconds are
	// not enough.
	if configCacheUsable(true, host, host, 7, 8, fresh) {
		t.Error("a write since this entry was built must rebuild")
	}
	// Backstop for a write path that forgets to mark: staleness stays bounded
	// by the TTL instead of lasting until the next real change.
	if configCacheUsable(true, host, host, 7, 7, configCacheTTL) {
		t.Error("an entry at the TTL boundary must rebuild")
	}
}

func TestConfigSeqSeededAboveZero(t *testing.T) {
	// Clients ignore a config payload whose version is not above the one they
	// applied. A counter starting at zero would make everything after a restart
	// look stale to an already-open tab, and it would ignore every push until
	// the counter climbed past its stored value.
	if got := configSeq.Load(); got == 0 {
		t.Fatal("configSeq must be seeded, not start at zero")
	}
	first := configSeq.Add(1)
	if second := configSeq.Add(1); second <= first {
		t.Errorf("configSeq must increase: %d then %d", first, second)
	}
}

// "cpu" throughout the tests below: the default resource set includes "sbd",
// which reaches corePtr — nil without a running core.
const testStatusParams = `{"r":["cpu"]}`

func TestStatusLoopStartsAndStopsWithSubscribers(t *testing.T) {
	// The 2s gopsutil sampler must exist only while somebody watches: it is the
	// one piece of periodic work an idle panel would otherwise keep paying for.
	StartHub()
	defer StopHub()
	h := getHub()

	c := &hubClient{send: make(chan []byte, hubSendBuffer), closed: make(chan struct{})}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	// Runs before StopHub (LIFO): this client has no conn, and StopHub would
	// dereference it.
	defer func() {
		h.mu.Lock()
		delete(h.clients, c)
		h.mu.Unlock()
	}()

	running := func() bool {
		h.statusMu.Lock()
		defer h.statusMu.Unlock()
		return h.statusStop != nil
	}

	if running() {
		t.Fatal("sampler must not run before anyone subscribes")
	}

	h.subscribe(c, "status", json.RawMessage(testStatusParams))
	if !running() {
		t.Error("subscribing to status must start the sampler")
	}
	// Subscribes are answered immediately; waiting a full tick is what the
	// ticker alone would do.
	select {
	case msg := <-c.send:
		var env struct {
			Topic string                 `json:"topic"`
			Data  map[string]interface{} `json:"data"`
		}
		if err := json.Unmarshal(msg, &env); err != nil {
			t.Fatalf("subscribe answer is not valid JSON: %v", err)
		}
		if env.Topic != "status" {
			t.Errorf("topic = %q, want status", env.Topic)
		}
		if _, ok := env.Data["t"]; !ok {
			t.Error("sample must carry the server timestamp clients derive rates from")
		}
	default:
		t.Error("subscribe must answer immediately, not wait for the first tick")
	}

	h.unsubscribe(c, "status")
	if running() {
		t.Error("the last unsubscribe must stop the sampler")
	}
}

func TestHubServeSubscribeAndDisconnect(t *testing.T) {
	// Covers what the pure helpers cannot: HubServe registering a real
	// connection, the read pump decoding a frame, the write pump delivering the
	// answer, and the drop path deregistering on disconnect. A leak here means
	// every closed tab keeps a goroutine pair for the panel's lifetime.
	StartHub()
	defer StopHub()
	h := getHub()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Origin checking is WsHandler's business, not the hub's.
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		// This test exercises ordinary disconnect rather than session revocation.
		HubServe(conn, "test.local", context.Background())
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cl, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer cl.CloseNow()

	clients := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.clients)
	}

	sub := `{"op":"subscribe","topic":"status","params":` + testStatusParams + `}`
	if err := cl.Write(ctx, websocket.MessageText, []byte(sub)); err != nil {
		t.Fatalf("write subscribe: %v", err)
	}
	_, data, err := cl.Read(ctx)
	if err != nil {
		t.Fatalf("read answer: %v", err)
	}
	var env struct {
		Topic string                 `json:"topic"`
		Data  map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("answer is not valid JSON: %v", err)
	}
	if env.Topic != "status" {
		t.Errorf("topic = %q, want status", env.Topic)
	}
	if _, ok := env.Data["cpu"]; !ok {
		t.Errorf("requested resource missing from the sample: %v", env.Data)
	}

	if got := clients(); got != 1 {
		t.Fatalf("registered clients = %d, want 1", got)
	}

	_ = cl.Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(5 * time.Second)
	for clients() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := clients(); got != 0 {
		t.Errorf("client still registered %v after disconnect: %d", time.Since(deadline), got)
	}
}

func TestHubServeClosesAnEstablishedSocketOnSessionRevocation(t *testing.T) {
	StartHub()
	defer StopHub()

	session, revoke := context.WithCancel(context.Background())
	defer revoke()
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		conn, err := websocket.Accept(w, r, nil)
		if err == nil {
			HubServe(conn, "test.local", session)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer client.CloseNow()

	// A reply ensures the socket has actually been registered before revocation.
	if err := client.Write(ctx, websocket.MessageText, []byte(`{"op":"subscribe","topic":"status","params":`+testStatusParams+`}`)); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if _, _, err := client.Read(ctx); err != nil {
		t.Fatalf("read reply: %v", err)
	}
	revoke()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("websocket remained open after session revocation")
	}
}

// The 2s rate push carries the rates alone, reaches load subscribers only, and
// goes out empty too -- the frontend reads a missing key as "unchanged", and
// every tick is what corrects a snapshot that landed after a newer push.
func TestPushClientRates(t *testing.T) {
	StartHub()
	defer StopHub()
	h := getHub()
	resetClientRates(t)

	sub := &hubClient{send: make(chan []byte, hubSendBuffer), closed: make(chan struct{}), subLoad: true}
	other := &hubClient{send: make(chan []byte, hubSendBuffer), closed: make(chan struct{})}
	h.mu.Lock()
	h.clients[sub] = struct{}{}
	h.clients[other] = struct{}{}
	h.mu.Unlock()
	// Before StopHub (LIFO): these clients have no conn.
	defer func() {
		h.mu.Lock()
		delete(h.clients, sub)
		delete(h.clients, other)
		h.mu.Unlock()
	}()

	next := func() map[string]json.RawMessage {
		t.Helper()
		select {
		case msg := <-sub.send:
			var env struct {
				Topic string                     `json:"topic"`
				Data  map[string]json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(msg, &env); err != nil {
				t.Fatalf("push is not valid JSON: %v", err)
			}
			if env.Topic != "load" {
				t.Errorf("topic = %q, want load", env.Topic)
			}
			return env.Data
		default:
			return nil
		}
	}

	setClientRates(map[string]ClientRate{"alice": {Up: 1, Down: 2}})
	h.pushClientRates(h.loadSubscribers())
	data := next()
	if len(data) != 1 || string(data["clientRates"]) != `{"alice":{"up":1,"down":2}}` {
		t.Errorf("push = %s, want clientRates alone", data)
	}
	if len(other.send) != 0 {
		t.Error("a client not subscribed to load got the push")
	}

	setClientRates(map[string]ClientRate{})
	for range 2 {
		h.pushClientRates(h.loadSubscribers())
		if data := next(); string(data["clientRates"]) != `{}` {
			t.Errorf("push with nobody moving = %s, want an empty map", data)
		}
	}
}

// With no tab subscribed the first tick stops sampling and empties the rates,
// so api/load does not serve stale ones; the idle ticks after it touch nothing,
// and the next subscriber resumes it.
func TestTickClientRatesPausesAndResumes(t *testing.T) {
	StartHub()
	defer StopHub()
	resetClientRates(t)
	t.Cleanup(func() { ratesLive.Store(false) })

	ratesLive.Store(true)
	setClientRates(map[string]ClientRate{"alice": {Up: 1}})
	TickClientRates()
	if ratesLive.Load() {
		t.Error("a tick with no subscriber left sampling live")
	}
	var ss StatsService
	if rates := ss.GetClientRates(); len(rates) != 0 {
		t.Errorf("rates while nobody watches = %v, want none", rates)
	}
	marker := map[string]ClientRate{"bob": {Up: 7}}
	setClientRates(marker)
	TickClientRates()
	if rates := ss.GetClientRates(); rates["bob"].Up != 7 {
		t.Errorf("an idle tick after the pause rewrote the rates to %v", rates)
	}

	resumeClientRates(time.Now())
	if !ratesLive.Load() {
		t.Error("the first subscriber after a pause did not resume sampling")
	}
}

// cron.Stop does not wait for a tick already running, and StopHub runs right
// after it: a tick that finds no hub while sampling is live pauses it, and
// must not look for subscribers on the hub that is gone.
func TestTickClientRatesWithNoHub(t *testing.T) {
	StopHub()
	resetClientRates(t)
	t.Cleanup(func() { ratesLive.Store(false) })

	ratesLive.Store(true)
	setClientRates(map[string]ClientRate{"alice": {Up: 1}})
	TickClientRates()
	if ratesLive.Load() {
		t.Error("a tick with no hub left sampling live")
	}
	var ss StatsService
	if rates := ss.GetClientRates(); len(rates) != 0 {
		t.Errorf("rates with no hub = %v, want none", rates)
	}
}

// Only the answer to a load request carries the rates; the periodic pushes,
// built on other goroutines, could otherwise land after a newer rate push.
func TestClientRatesOnlyOnLoadAnswers(t *testing.T) {
	maintenanceEnv(t)
	resetClientRates(t)
	var pd PanelDataService
	live, err := pd.LivePayload()
	if err != nil {
		t.Fatalf("live payload: %v", err)
	}
	if _, ok := live["clientRates"]; !ok {
		t.Error("api/load's live answer lacks clientRates")
	}
	full, err := pd.FullPayload("test.local")
	if err != nil {
		t.Fatalf("full payload: %v", err)
	}
	if _, ok := full["clientRates"]; !ok {
		t.Error("api/load's full answer lacks clientRates")
	}
	onlines, err := pd.OnlinesPayload()
	if err != nil {
		t.Fatalf("onlines payload: %v", err)
	}
	if _, ok := onlines["clientRates"]; ok {
		t.Error("the 10s onlines push carries clientRates")
	}

	// The config push is built from FullPayload, and has to take them off.
	StartHub()
	defer StopHub()
	h := getHub()
	sub := &hubClient{send: make(chan []byte, hubSendBuffer), closed: make(chan struct{}), subLoad: true, hostname: "test.local"}
	h.mu.Lock()
	h.clients[sub] = struct{}{}
	h.mu.Unlock()
	// Before StopHub (LIFO): this client has no conn.
	defer func() {
		h.mu.Lock()
		delete(h.clients, sub)
		h.mu.Unlock()
	}()
	h.pushFullPayloads()
	select {
	case msg := <-sub.send:
		var env struct {
			Data map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(msg, &env); err != nil {
			t.Fatalf("config push is not valid JSON: %v", err)
		}
		if _, ok := env.Data["config"]; !ok {
			t.Errorf("config push lacks the config: %v", env.Data)
		}
		if _, ok := env.Data["clientRates"]; ok {
			t.Error("the config push carries clientRates")
		}
	default:
		t.Fatal("pushFullPayloads sent nothing to a load subscriber")
	}
}
