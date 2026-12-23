package api

import (
	"database/sql"
	"errors"
	"sync"

	"fantom/internal/db"
)

var (
	scanMu   sync.Mutex
	scanning = map[int]bool{}
)

// TryScanLock reserves a subnet for one scan at a time; the manual scan, the
// poller and SNMP discovery share it. Call the returned function when done.
func TryScanLock(subnetID int) (release func(), ok bool) {
	scanMu.Lock()
	defer scanMu.Unlock()
	if scanning[subnetID] {
		return nil, false
	}
	scanning[subnetID] = true
	return func() {
		scanMu.Lock()
		delete(scanning, subnetID)
		scanMu.Unlock()
	}, true
}

var errSubnetChanged = errors.New("the subnet was changed or deleted during the scan")

// ScanRows reads the address rows inside the scan's own transaction. Probing
// takes seconds; rows read before it would overwrite edits made meanwhile (a
// fresh reservation, a deleted record). It also refuses results for a subnet
// whose range is no longer the one that was scanned.
func ScanRows(tx *sql.Tx, subnetID int, network string, mask int) (map[string]map[string]any, error) {
	cur, err := db.TxQueryRow(tx, "SELECT subnet, mask FROM subnets WHERE id = ?", subnetID)
	if err != nil {
		return nil, err
	}
	if cur == nil || db.Str(cur, "subnet") != network || db.Int(cur, "mask") != mask {
		return nil, errSubnetChanged
	}
	rows, err := db.TxQuery(tx, "SELECT * FROM ip_addresses WHERE subnet_id = ?", subnetID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		out[db.Str(row, "ip")] = row
	}
	return out, nil
}
