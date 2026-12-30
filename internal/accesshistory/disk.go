package accesshistory

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const (
	queueSize    = 1024
	maxDiskBytes = 128 << 20
)

// Disk stores a single panel's already-redacted records outside its settings
// database. Only Queue.Add runs on the routing path. A slow disk can drop
// records, but must never hold up connections or grow an unbounded buffer.
type Disk struct {
	Queue     *History
	db        *sql.DB
	limit     int
	mu        sync.Mutex
	stop      chan struct{}
	done      chan struct{}
	lastPurge int64
	lost      int64
}

// OpenDisk starts a batched writer. report must not include record contents.
func OpenDisk(path string, limit int, report func(error)) (*Disk, error) {
	if strings.Contains(path, "?") {
		return nil, errors.New("invalid access database path")
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("access database is not a regular file")
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Chmod(0600); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite3", filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	d := &Disk{Queue: New(queueSize), db: db, limit: max(limit, 1), stop: make(chan struct{}), done: make(chan struct{})}
	if err := d.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	go func() {
		defer close(d.done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-d.stop:
				return
			case <-tick.C:
				d.mu.Lock()
				err := d.flush(false)
				d.mu.Unlock()
				if err != nil && report != nil {
					report(err)
				}
			}
		}
	}()
	return d, nil
}

func (d *Disk) init() error {
	var pageSize, pages int
	if err := d.db.QueryRow("PRAGMA page_size").Scan(&pageSize); err != nil {
		return err
	}
	bound := maxDiskBytes / pageSize
	if err := d.db.QueryRow(fmt.Sprintf("PRAGMA max_page_count=%d", bound)).Scan(&pages); err != nil {
		return err
	}
	if pages > bound {
		return errors.New("access database exceeds size limit")
	}
	_, err := d.db.Exec(`PRAGMA journal_mode=DELETE;
		PRAGMA secure_delete=ON;
		CREATE TABLE IF NOT EXISTS events (
			id INTEGER PRIMARY KEY, ts INTEGER NOT NULL, user TEXT, node TEXT,
			domain TEXT, inbound TEXT, outbound TEXT, network TEXT, source TEXT
		);
		CREATE INDEX IF NOT EXISTS event_time ON events(ts);
		CREATE TABLE IF NOT EXISTS overflow (id INTEGER PRIMARY KEY, ts INTEGER);
		INSERT OR IGNORE INTO overflow VALUES(1,0);`)
	if err != nil {
		return err
	}
	return d.flush(false)
}

// take swaps out the new batch without holding the queue mutex for any I/O.
func (h *History) take(closing bool) ([]*Record, int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if closing {
		h.disabled = true
	}
	if h.size == 0 {
		return nil, 0
	}
	batch := make([]*Record, h.size)
	first := (h.next + len(h.rows) - h.size) % len(h.rows)
	n := copy(batch, h.rows[first:])
	copy(batch[n:], h.rows[:h.next])
	clear(h.rows)
	dropped := h.dropped
	h.next, h.size, h.dropped = 0, 0, 0
	return batch, dropped
}

func (d *Disk) flush(closing bool) (writeErr error) {
	batch, dropped := d.Queue.take(closing)
	now := time.Now().Unix()
	if len(batch) == 0 && !closing && now >= d.lastPurge && now-d.lastPurge < 60 {
		return nil
	}
	// A failed transaction discards a bounded batch. Mark the gap on
	// subsequent reads, even when a transient write error has cleared.
	defer func() {
		if writeErr != nil && len(batch) > 0 {
			d.lost = now
		}
	}()
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM events WHERE ts <= ? OR ts > ?", now-day, now); err != nil {
		return err
	}
	if len(batch) > 0 {
		stmt, err := tx.Prepare("INSERT INTO events VALUES(NULL,?,?,?,?,?,?,?,?)")
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, r := range batch {
			if r.Time <= now-day || r.Time > now {
				continue
			}
			if _, err = stmt.Exec(r.Time, r.User, r.Node, r.Domain, r.Inbound, r.Outbound, r.Network, r.Source); err != nil {
				return err
			}
		}
	}
	// Evict by insertion order, just like the memory ring. A clock correction
	// must not cause a new record to displace the wrong record on restart.
	var last int64
	if err = tx.QueryRow("SELECT coalesce((SELECT id FROM events ORDER BY id DESC LIMIT 1 OFFSET ?),0)", d.limit).Scan(&last); err != nil {
		return err
	}
	if last > 0 {
		var displaced int64
		if err = tx.QueryRow("SELECT max(ts) FROM events WHERE id<=?", last).Scan(&displaced); err != nil {
			return err
		}
		dropped = max(dropped, displaced)
		if _, err = tx.Exec("DELETE FROM events WHERE id<=?", last); err != nil {
			return err
		}
	}
	dropped = max(dropped, d.lost)
	if dropped > 0 {
		if _, err = tx.Exec("UPDATE overflow SET ts=max(ts,?) WHERE id=1", dropped); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.lastPurge = now
	d.lost = 0
	return nil
}

// Query streams one snapshot in the same order as the in-memory history.
// Avoid materializing all 50,000 destination records to read a single page.
func (d *Disk) Query(f Filter) (Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.flush(false); err != nil {
		return Result{}, err
	}
	var dropped int64
	if err := d.db.QueryRow("SELECT ts FROM overflow WHERE id=1").Scan(&dropped); err != nil {
		return Result{}, err
	}
	now := time.Now().Unix()
	var scanErr error
	stream := func(yield func(int, *Record) bool) {
		if scanErr != nil {
			return
		}
		rows, err := d.db.Query("SELECT ts,user,node,domain,inbound,outbound,network,source FROM events WHERE ts>? AND ts<=? ORDER BY ts DESC,id DESC LIMIT ?", now-day, now, d.limit)
		if err != nil {
			scanErr = err
			return
		}
		defer rows.Close()
		var r Record
		for i := 0; rows.Next(); i++ {
			scanErr = rows.Scan(&r.Time, &r.User, &r.Node, &r.Domain, &r.Inbound, &r.Outbound, &r.Network, &r.Source)
			if scanErr != nil || !yield(i, &r) {
				return
			}
		}
		scanErr = rows.Err()
	}
	result := collect(f.normalized(), stream, d.limit, now-day, max(dropped, d.lost) > now-day)
	if scanErr != nil {
		return Result{}, scanErr
	}
	return result, nil
}

// Close detaches the producer and drains the last batch on a graceful stop.
func (d *Disk) Close() error {
	close(d.stop)
	<-d.done
	d.mu.Lock()
	defer d.mu.Unlock()
	err := d.flush(true)
	return errors.Join(err, d.db.Close())
}

// RemoveDisk runs only after Close. Remove SQLite companions left by a crash.
func RemoveDisk(path string) error {
	for _, suffix := range []string{"-journal", "-wal", "-shm", ""} {
		if err := os.Remove(path + suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
