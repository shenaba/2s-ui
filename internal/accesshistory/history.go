// Package accesshistory keeps a rolling, in-memory history of routed connections.
package accesshistory

import (
	"sync"
	"time"
)

// Record contains only display metadata. Never keep the connection, raw source
// address, matched rule, request URL or payload in history.
type Record struct {
	Time     int64  `json:"time"`
	User     string `json:"user"`
	Node     string `json:"node"`
	Domain   string `json:"domain"`
	Inbound  string `json:"inbound"`
	Outbound string `json:"outbound"`
	Network  string `json:"network"`
	Source   string `json:"source"`
}

const day = int64(24 * time.Hour / time.Second)

// History owns a bounded ring of immutable records. Query snapshots only the
// pointers under the data-plane lock, then sorts and filters after releasing it.
type History struct {
	mu       sync.Mutex
	rows     []*Record
	next     int
	size     int
	disabled bool
	dropped  int64 // newest timestamp displaced by the size cap
}

// New returns an enabled history with space for capacity connections.
func New(capacity int) *History {
	return &History{rows: make([]*Record, max(1, capacity))}
}

// SetEnabled discards all history when disabled. The periodic settings refresh
// also releases expired records on quiet nodes where no new connections arrive.
func (h *History) SetEnabled(enabled bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !enabled && !h.disabled {
		clear(h.rows)
		h.next, h.size, h.dropped = 0, 0, 0
	}
	h.disabled = !enabled
	h.expire(time.Now().Unix() - day)
}

func (h *History) expire(cutoff int64) {
	for h.size > 0 {
		first := (h.next + len(h.rows) - h.size) % len(h.rows)
		if h.rows[first].Time > cutoff {
			break
		}
		h.rows[first] = nil
		h.size--
	}
}

// Add records a connection, using the current Unix second if Time is zero.
// A future timestamp (for example after clock correction) cannot extend retention.
func (h *History) Add(r Record) {
	now := time.Now().Unix()
	if r.Time == 0 || r.Time > now {
		r.Time = now
	}
	if r.Time <= now-day {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.disabled {
		return
	}
	if h.size == len(h.rows) {
		h.dropped = max(h.dropped, h.rows[h.next].Time)
	} else {
		h.size++
	}
	h.rows[h.next] = &r
	h.next = (h.next + 1) % len(h.rows)
}

func (h *History) snapshot() ([]*Record, int64, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cutoff := time.Now().Unix() - day
	h.expire(cutoff)
	rows := make([]*Record, h.size)
	if h.size > 0 {
		first := (h.next + len(h.rows) - h.size) % len(h.rows)
		n := copy(rows, h.rows[first:])
		copy(rows[n:], h.rows[:h.next])
	}
	return rows, cutoff, h.dropped > cutoff
}
