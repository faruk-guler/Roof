package api

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"fmt"
	"io"
	"regexp"
	"strings"

	"fantom/internal/db"
	"fantom/internal/netutil"
)

func init() {
	register("get_ips", getIPs)
	register("save_ip", saveIP)
	register("delete_ip", deleteIP)
	register("export_ips", exportIPs)
	register("import_ips", importIPs)
	register("bulk_update_ips", bulkUpdateIPs)
}

// bulkUpdateIPs applies one operation to the selected addresses of a subnet:
// "release" deletes the rows (the address becomes free), any other value is the
// target status. Admin only (listed in modifying) and audited by Ctx.Respond.
func bulkUpdateIPs(c *Ctx) {
	ids := c.IntSlice("ids")
	op := strings.TrimSpace(c.Str("op"))
	if len(ids) == 0 {
		c.Error("No IP addresses selected")
		return
	}
	if len(ids) > 1000 {
		c.Error("Too many addresses selected (max 1000)")
		return
	}
	switch op {
	case "release", "active", "reserved", "offline":
	default:
		c.Error("Invalid operation")
		return
	}

	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}

	var res sql.Result
	var err error
	if op == "release" {
		res, err = db.Exec("DELETE FROM ip_addresses WHERE id IN ("+placeholders+")", args...)
	} else {
		res, err = db.Exec("UPDATE ip_addresses SET status = ? WHERE id IN ("+placeholders+")",
			append([]any{op}, args...)...)
	}
	if err != nil {
		c.Error("Bulk operation failed: " + err.Error())
		return
	}
	affected := 0
	if res != nil {
		if n, err := res.RowsAffected(); err == nil {
			affected = int(n)
		}
	}
	verb := "released"
	if op != "release" {
		verb = "set to " + op
	}
	c.Success(fmt.Sprintf("%d address(es) %s", affected, verb), map[string]any{
		"affected": affected, "op": op,
	})
}

func getIPs(c *Ctx) {
	subnetID := c.QInt("subnet_id")
	if subnetID == 0 {
		c.Error("Invalid Subnet ID")
		return
	}
	subnet, err := db.QueryRow("SELECT * FROM subnets WHERE id = ?", subnetID)
	if err != nil || subnet == nil {
		c.Error("Subnet not found")
		return
	}
	dbIPs, err := db.Query("SELECT * FROM ip_addresses WHERE subnet_id = ?", subnetID)
	if err != nil {
		c.Error("Could not load IPs")
		return
	}
	ipMap := map[string]map[string]any{}
	for _, row := range dbIPs {
		ipMap[db.Str(row, "ip")] = row
	}

	mask := db.Int(subnet, "mask")
	var ips []map[string]any
	if mask >= 22 {
		for _, ip := range netutil.IPRange(db.Str(subnet, "subnet"), mask) {
			if row, ok := ipMap[ip]; ok {
				ips = append(ips, row)
			} else {
				ips = append(ips, map[string]any{
					"id": nil, "subnet_id": subnetID, "ip": ip, "status": "free",
					"hostname": "", "mac": "", "ports": nil, "description": "", "last_seen": nil,
				})
			}
		}
	} else {
		ips = dbIPs
	}
	subnet["is_private"] = netutil.IsPrivate(db.Str(subnet, "subnet"))
	c.Success("", map[string]any{
		"subnet": subnet, "ips": ips, "is_full_range": mask >= 22,
	})
}

func saveIP(c *Ctx) {
	id := c.Int("id")
	subnetID := c.Int("subnet_id")
	ip := strings.TrimSpace(c.Str("ip"))
	status := strings.TrimSpace(c.Str("status"))
	if status != "active" && status != "offline" && status != "reserved" {
		status = "active"
	}
	hostname := strings.TrimSpace(c.Str("hostname"))
	mac := strings.ToUpper(strings.TrimSpace(c.Str("mac")))
	description := strings.TrimSpace(c.Str("description"))

	if mac != "" && !netutil.ValidMAC(mac) {
		c.Error("Invalid MAC Address format")
		return
	}
	if subnetID == 0 || ip == "" {
		c.Error("Subnet ID and IP fields are required")
		return
	}
	if _, ok := netutil.IPToU32(ip); !ok {
		c.Error("Invalid IP format")
		return
	}
	subnet, _ := db.QueryRow("SELECT subnet, mask FROM subnets WHERE id = ?", subnetID)
	if subnet == nil {
		c.Error("Subnet not found")
		return
	}
	if !netutil.CIDROverlap(ip, 32, db.Str(subnet, "subnet"), db.Int(subnet, "mask")) {
		c.Error(fmt.Sprintf("The IP %s does not belong to subnet %s/%d!", ip, db.Str(subnet, "subnet"), db.Int(subnet, "mask")))
		return
	}

	if id != 0 {
		res, err := db.Exec("UPDATE ip_addresses SET status = ?, hostname = ?, mac = ?, description = ? WHERE id = ?",
			status, hostname, mac, description, id)
		if err != nil {
			c.Error("Could not update IP address: " + err.Error())
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			c.Error("IP address not found")
			return
		}
		EmitIPStatus(ip, subnetID, status, hostname)
		c.Success("IP address updated", nil)
		return
	}
	if row, _ := db.QueryRow("SELECT id FROM ip_addresses WHERE subnet_id = ? AND ip = ?", subnetID, ip); row != nil {
		if _, err := db.Exec("UPDATE ip_addresses SET status = ?, hostname = ?, mac = ?, description = ? WHERE subnet_id = ? AND ip = ?",
			status, hostname, mac, description, subnetID, ip); err != nil {
			c.Error("Could not update IP address: " + err.Error())
			return
		}
		EmitIPStatus(ip, subnetID, status, hostname)
		c.Success("IP address updated", nil)
		return
	}
	// The Exec results used to be discarded, so a failed write was still
	// reported to the UI as "saved successfully".
	if _, err := db.Exec("INSERT INTO ip_addresses (subnet_id, ip, status, hostname, mac, description) VALUES (?, ?, ?, ?, ?, ?)",
		subnetID, ip, status, hostname, mac, description); err != nil {
		c.Error("Could not save IP address: " + err.Error())
		return
	}
	EmitIPStatus(ip, subnetID, status, hostname)
	c.Success("IP address saved successfully", nil)
}

func deleteIP(c *Ctx) {
	id := c.Int("id")
	subnetID := c.Int("subnet_id")
	ip := strings.TrimSpace(c.Str("ip"))
	if id != 0 {
		res, err := db.Exec("DELETE FROM ip_addresses WHERE id = ?", id)
		if err != nil {
			c.Error("Could not delete IP address: " + err.Error())
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			c.Error("IP address not found")
			return
		}
		c.Success("IP address deleted (released)", nil)
		return
	}
	if subnetID != 0 && ip != "" {
		res, err := db.Exec("DELETE FROM ip_addresses WHERE subnet_id = ? AND ip = ?", subnetID, ip)
		if err != nil {
			c.Error("Could not delete IP address: " + err.Error())
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			c.Error("IP address not found")
			return
		}
		c.Success("IP address deleted (released)", nil)
		return
	}
	c.Error("Invalid parameters")
}

var csvNameClean = regexp.MustCompile(`[^a-zA-Z0-9_\-]`)

func exportIPs(c *Ctx) {
	subnetID := c.QInt("subnet_id")
	if subnetID == 0 {
		c.Error("Invalid Subnet ID")
		return
	}
	subnet, _ := db.QueryRow("SELECT * FROM subnets WHERE id = ?", subnetID)
	if subnet == nil {
		c.Error("Subnet not found")
		return
	}
	ips, err := db.Query("SELECT ip, status, hostname, mac, description FROM ip_addresses WHERE subnet_id = ?", subnetID)
	if err != nil {
		c.Error("Could not load IPs")
		return
	}
	var buf bytes.Buffer
	buf.WriteString("\xEF\xBB\xBF") // UTF-8 BOM for Excel
	w := csv.NewWriter(&buf)
	w.Write([]string{"IP Address", "Status", "Device Name", "MAC Address", "Description"})
	for _, ip := range ips {
		w.Write([]string{db.Str(ip, "ip"), db.Str(ip, "status"), db.Str(ip, "hostname"), db.Str(ip, "mac"), db.Str(ip, "description")})
	}
	w.Flush()

	filename := fmt.Sprintf("subnet_%s_%d.csv", csvNameClean.ReplaceAllString(db.Str(subnet, "subnet"), "_"), db.Int(subnet, "mask"))
	c.W.Header().Set("Content-Type", "text/csv; charset=utf-8")
	c.W.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	c.W.Write(buf.Bytes())
}

func importIPs(c *Ctx) {
	subnetID := c.QInt("subnet_id")
	if subnetID == 0 {
		c.Error("Invalid Subnet ID")
		return
	}
	if err := c.R.ParseMultipartForm(32 << 20); err != nil {
		c.Error("File upload error occurred")
		return
	}
	file, _, err := c.R.FormFile("csv_file")
	if err != nil {
		c.Error("File upload error occurred")
		return
	}
	defer file.Close()
	subnet, _ := db.QueryRow("SELECT * FROM subnets WHERE id = ?", subnetID)
	if subnet == nil {
		c.Error("Subnet not found")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(file, 16<<20))
	if err != nil {
		c.Error("Could not read file")
		return
	}
	raw = bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))

	// Delimiter sniffing on the first line (comma vs semicolon)
	delim := ','
	if idx := bytes.IndexByte(raw, '\n'); idx >= 0 {
		first := raw[:idx]
		if bytes.Count(first, []byte(";")) > bytes.Count(first, []byte(",")) {
			delim = ';'
		}
	}
	reader := csv.NewReader(bytes.NewReader(raw))
	reader.Comma = delim
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	records, err := reader.ReadAll()
	if err != nil {
		c.Error("Could not parse CSV file")
		return
	}
	// If the first row is actually an IP (no header), keep it as data
	start := 0
	if len(records) > 0 && len(records[0]) > 0 {
		if _, ok := netutil.IPToU32(strings.TrimSpace(records[0][0])); !ok {
			start = 1
		}
	}

	field := func(row []string, i int) string {
		if i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}

	imported := 0
	err = db.Tx(func(tx *sql.Tx) error {
		for i := start; i < len(records) && i-start < 50000; i++ {
			row := records[i]
			if len(row) == 0 || field(row, 0) == "" {
				continue
			}
			ip := field(row, 0)
			status := strings.ToLower(field(row, 1))
			if status != "active" && status != "offline" && status != "reserved" {
				status = "active"
			}
			hostname := field(row, 2)
			mac := strings.ToUpper(field(row, 3))
			if mac != "" && !netutil.ValidMAC(mac) {
				mac = ""
			}
			description := field(row, 4)
			if _, ok := netutil.IPToU32(ip); !ok {
				continue
			}
			if !netutil.CIDROverlap(ip, 32, db.Str(subnet, "subnet"), db.Int(subnet, "mask")) {
				continue
			}
			existing, err := db.TxQueryRow(tx, "SELECT id FROM ip_addresses WHERE subnet_id = ? AND ip = ?", subnetID, ip)
			if err != nil {
				return err
			}
			if existing != nil {
				if _, err := tx.Exec("UPDATE ip_addresses SET status = ?, hostname = ?, mac = ?, description = ? WHERE id = ?",
					status, hostname, mac, description, db.Int(existing, "id")); err != nil {
					return err
				}
			} else {
				if _, err := tx.Exec("INSERT INTO ip_addresses (subnet_id, ip, status, hostname, mac, description) VALUES (?, ?, ?, ?, ?, ?)",
					subnetID, ip, status, hostname, mac, description); err != nil {
					return err
				}
			}
			imported++
		}
		return nil
	})
	if err != nil {
		c.Error("Import failed: " + err.Error())
		return
	}
	c.Success(fmt.Sprintf("Total %d IP addresses successfully imported.", imported), nil)
}
