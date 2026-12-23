package poller

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"fantom/internal/api"
	"fantom/internal/db"
)

// Silent private addresses: every probe waits for its timeout, so scanning the
// subnets one after another takes about four times as long as scanning them at
// the same time.
func TestSubnetsAreScannedInParallel(t *testing.T) {
	if err := db.Open(filepath.Join(t.TempDir(), "p.sqlite")); err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	db.Exec("UPDATE settings SET ports_to_scan = '1', scan_interval = 15, last_scan_time = NULL, lldp_auto = 0")
	for i := range 4 {
		db.Exec("INSERT INTO subnets (subnet, mask, name) VALUES (?, 32, ?)", fmt.Sprintf("10.255.254.%d", 10+i), fmt.Sprintf("S%d", i))
	}

	start := time.Now()
	api.RunScan(1, "10.255.254.10", 32)
	one := time.Since(start)

	start = time.Now()
	runOnce(context.Background())
	all := time.Since(start)
	if all > one*5/2 {
		t.Errorf("4 subnets took %v, one took %v: not in parallel", all, one)
	}
	if n := countEvents(); n != 2 {
		t.Errorf("%d task events, want start and finish", n)
	}
}

func countEvents() int {
	n := 0
	db.DB.QueryRow("SELECT COUNT(*) FROM events_log WHERE action = 'auto_scan'").Scan(&n)
	return n
}
