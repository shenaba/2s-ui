package openvpn

import (
	"bufio"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/service"
)

// statusSample is one client's session counters from status.log. They are
// per-SESSION bytes: OpenVPN resets them to zero on every reconnect, so the
// panel must only be given the difference (spec §7.6).
type statusSample struct {
	recv int64
	sent int64
}

// lastSeen holds, per inbound tag, the previous sample of each connected
// client. Guarded by statsMu; written by the stats loop, read by nobody else.
var (
	statsMu  sync.Mutex
	lastSeen = map[string]map[string]statusSample{}
)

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

// deltaFor reads one inbound's status.log and returns the stats rows for what
// moved since the previous read, or nil when there is nothing to report.
func deltaFor(tag string) []model.Stats {
	f, err := os.Open(runDir(tag) + "/status.log")
	if err != nil {
		return nil
	}
	defer f.Close()

	samples, err := parseStatusV3(f)
	if err != nil {
		return nil
	}

	statsMu.Lock()
	defer statsMu.Unlock()
	prev := lastSeen[tag]
	if prev == nil {
		prev = map[string]statusSample{}
		lastSeen[tag] = prev
	}

	dt := time.Now().Unix()
	var rows []model.Stats
	var inboundUp, inboundDown int64
	for cn, cur := range samples {
		last, seen := prev[cn]
		var dRecv, dSent int64
		switch {
		case !seen:
			// First sighting of this session: everything it already moved
			// counts (a short-lived connection between two reads is otherwise
			// lost entirely).
			dRecv, dSent = cur.recv, cur.sent
		case cur.recv >= last.recv && cur.sent >= last.sent:
			dRecv = cur.recv - last.recv
			dSent = cur.sent - last.sent
		default:
			// Counters went backwards: the client reconnected and this is a
			// fresh session (spec §7.6). The whole current value is new.
			dRecv, dSent = cur.recv, cur.sent
		}
		prev[cn] = cur
		if dRecv <= 0 && dSent <= 0 {
			continue
		}
		// The SERVER's counters: "Bytes Received" is what the client pushed
		// (client up), "Bytes Sent" is what the client pulled (client down).
		if dRecv > 0 {
			rows = append(rows, model.Stats{DateTime: dt, Resource: "user", Tag: cn, Direction: true, Traffic: dRecv})
		}
		if dSent > 0 {
			rows = append(rows, model.Stats{DateTime: dt, Resource: "user", Tag: cn, Direction: false, Traffic: dSent})
		}
		inboundUp += dRecv
		inboundDown += dSent
	}

	// Clients that vanished disconnected; their last sample was already fed
	// in as it grew. Drop them so a future reconnect counts as first sighting.
	for cn := range prev {
		if _, still := samples[cn]; !still {
			delete(prev, cn)
		}
	}

	if inboundUp > 0 {
		rows = append(rows, model.Stats{DateTime: dt, Resource: "inbound", Tag: tag, Direction: true, Traffic: inboundUp})
	}
	if inboundDown > 0 {
		rows = append(rows, model.Stats{DateTime: dt, Resource: "inbound", Tag: tag, Direction: false, Traffic: inboundDown})
	}
	return rows
}

// parseStatusV3 reads the CLIENT LIST section of a status-version-3 file.
// That format is tab-separated throughout:
//
//	HEADER\tCLIENT_LIST\tCommon Name\tReal Address\t... Bytes Received\tBytes Sent ...
//	CLIENT_LIST\tu1\tudp4:...:port\t10.8.0.3\t\t4821\t5035\t...
//
// The columns are read from the HEADER line's order, never hardcoded
// (OpenVPN 2.5/2.6/2.7 differ); the data rows carry the same fields starting
// at index 1, after the "CLIENT_LIST" marker itself.
func parseStatusV3(f *os.File) (map[string]statusSample, error) {
	if _, err := f.Seek(0, 0); err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)

	samples := map[string]statusSample{}
	var cols map[string]int
	for sc.Scan() {
		fields := strings.Split(sc.Text(), "\t")
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "HEADER":
			// HEADER\tCLIENT_LIST\t<col names...> — the client-list column
			// order. A ROUTING_TABLE header line clears the previous mapping.
			if len(fields) >= 3 && fields[1] == "CLIENT_LIST" {
				cols = map[string]int{}
				for i, name := range fields[2:] {
					cols[name] = i
				}
			}
		case "CLIENT_LIST":
			if cols == nil {
				continue
			}
			// fields[0] is the marker; column i lives at fields[i+1].
			nameIdx, ok := cols["Common Name"]
			if !ok || nameIdx+1 >= len(fields) {
				continue
			}
			cn := strings.TrimSpace(fields[nameIdx+1])
			if cn == "" || cn == "UNDEF" {
				continue
			}
			var s statusSample
			s.recv = tabInt(fields, cols, "Bytes Received")
			s.sent = tabInt(fields, cols, "Bytes Sent")
			samples[cn] = s
		case "END":
			return samples, nil
		case "GLOBAL_STATS":
			cols = nil
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	// A status file read mid-rewrite must not erase the previous counters.
	return nil, io.ErrUnexpectedEOF
}

// tabInt reads column `name` from a CLIENT_LIST data row: `cols` holds the
// column indexes (0-based over the fields AFTER the marker), so the value sits
// one field further right in the line itself.
func tabInt(fields []string, cols map[string]int, name string) int64 {
	idx, ok := cols[name]
	if !ok || idx+1 >= len(fields) {
		return 0
	}
	v, err := strconv.ParseInt(strings.TrimSpace(fields[idx+1]), 10, 64)
	if err != nil {
		return 0
	}
	return v
}
