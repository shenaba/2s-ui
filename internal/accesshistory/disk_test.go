package accesshistory

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func testDisk(t *testing.T, path string, limit int) *Disk {
	t.Helper()
	d, err := OpenDisk(path, limit, func(err error) { t.Errorf("flush: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDiskRestartAndBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.sqlite")
	d := testDisk(t, path, 3)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("permissions %v", info.Mode())
	}
	var size, pages int
	if err := d.db.QueryRow("PRAGMA page_size").Scan(&size); err != nil {
		t.Fatal(err)
	}
	if err := d.db.QueryRow("PRAGMA max_page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if pages <= 0 || pages*size > maxDiskBytes {
		t.Fatalf("unbounded database: %d x %d", pages, size)
	}
	now := time.Now().Unix() - 10
	for _, domain := range []string{"old", "a.example", "b.example", "c.example"} {
		d.Queue.Add(Record{Time: now, Domain: domain, User: "reader", Node: "local", Inbound: "in", Outbound: "out", Network: "udp", Source: "routed"})
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d.Queue.Add(Record{User: "late"})
	if d.Queue.Query(Filter{}).Total != 0 {
		t.Fatal("retired queue accepted records")
	}
	d = testDisk(t, path, 3)
	defer d.Close()
	got, err := d.Query(Filter{User: "reader", Domain: "EXAMPLE", Outbound: "out", Node: "local", Page: 2, Limit: 1})
	if err != nil || got.Total != 3 || !got.Truncated || len(got.Items) != 1 || got.Items[0].Domain != "b.example" || got.Items[0].Network != "udp" {
		t.Fatalf("lost page on restart: %+v %v", got, err)
	}
}

func TestDiskExpiresWhileStopped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.sqlite")
	d := testDisk(t, path, 10)
	close(d.stop)
	<-d.done
	now := time.Now().Unix()
	if _, err := d.db.Exec("INSERT INTO events(ts) VALUES(?),(?)", now-day-2, now+3600); err != nil {
		t.Fatal(err)
	}
	if err := d.db.Close(); err != nil {
		t.Fatal(err)
	}
	d = testDisk(t, path, 10)
	defer d.Close()
	var n int
	if err := d.db.QueryRow("SELECT COUNT(*) FROM events").Scan(&n); err != nil || n != 0 {
		t.Fatalf("stale or future rows survived: %d %v", n, err)
	}
}

func TestDiskQueueOverflow(t *testing.T) {
	d := testDisk(t, filepath.Join(t.TempDir(), "access.sqlite"), queueSize*2)
	defer d.Close()
	d.mu.Lock() // simulate a busy writer
	for i := range queueSize + 1 {
		d.Queue.Add(Record{User: fmt.Sprint(i)})
	}
	d.mu.Unlock()
	got, err := d.Query(Filter{Limit: queueSize})
	if err != nil || !got.Truncated || got.Total != queueSize || got.Items[0].User != fmt.Sprint(queueSize) || got.Items[queueSize-1].User != "1" {
		t.Fatalf("unreported loss or incorrect queue order: %d %v %v", got.Total, got.Truncated, err)
	}
}

func TestDiskConcurrent(t *testing.T) {
	d := testDisk(t, filepath.Join(t.TempDir(), "access.sqlite"), 1000)
	defer d.Close()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				d.Queue.Add(Record{Domain: "test.example"})
			}
		})
		wg.Go(func() {
			if _, err := d.Query(Filter{}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, err := d.Query(Filter{})
	if err != nil || got.Total != 400 || got.Truncated {
		t.Fatalf("got %d rows, %v", got.Total, err)
	}
}
