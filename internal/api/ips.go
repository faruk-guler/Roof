package api

import (
	"database/sql"
	"fmt"
	"strings"

	"fantom/internal/db"
	"fantom/internal/netutil"
)

func init() {
	register("get_ips", getIPs)
	register("save_ip", saveIP)
	register("delete_ip", deleteIP)
	register("bulk_update_ips", bulkUpdateIPs)
}

// bulkUpdateIPs applies one operation to the selected addresses of a subnet:
// "release" deletes the rows (the address becomes free), any other value is the
// target status, except "tag" and "untag", which add or remove tag_ids and keep
// the other tags. Admin only (listed in modifying) and audited by Ctx.Respond.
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
	case "release", "active", "reserved", "offline", "tag", "untag":
	default:
		c.Error("Invalid operation")
		return
	}

	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}

	// Read before the change: released rows are gone afterwards.
	touched, _ := db.Query("SELECT id, ip, subnet_id FROM ip_addresses WHERE id IN ("+placeholders+") ORDER BY id", args...)
	names, subnetID := []string{}, 0
	for i, row := range touched {
		names = append(names, db.Str(row, "ip"))
		if i == 0 {
			subnetID = db.Int(row, "subnet_id")
		} else if subnetID != db.Int(row, "subnet_id") {
			subnetID = 0
		}
	}

	if op == "tag" || op == "untag" {
		tags, err := bulkTagIPs(touched, c.IntSlice("tag_ids"), op == "tag")
		if err != nil {
			c.Error("Bulk operation failed: " + err.Error())
			return
		}
		if tags == "" {
			c.Error("No tags selected")
			return
		}
		verb := "tagged"
		if op == "untag" {
			verb = "untagged"
		}
		c.Audit(subnetID, verb+": "+tags, shortList(names))
		c.Success(fmt.Sprintf("%d address(es) %s", len(touched), verb), map[string]any{"affected": len(touched), "op": op})
		return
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
	c.Audit(subnetID, shortList(names))
	c.Success(fmt.Sprintf("%d address(es) %s", affected, verb), map[string]any{
		"affected": affected, "op": op,
	})
}

// bulkTagIPs adds the tags to every address or removes them, and returns their
// names ("" when none of the tags exists).
func bulkTagIPs(ips []map[string]any, tagIDs []int, add bool) (string, error) {
	names := []string{}
	err := db.Tx(func(tx *sql.Tx) error {
		for _, tagID := range tagIDs {
			tag, err := db.TxQueryRow(tx, "SELECT name FROM tags WHERE id = ?", tagID)
			if err != nil {
				return err
			}
			if tag == nil {
				continue
			}
			names = append(names, db.Str(tag, "name"))
			query := "DELETE FROM ip_tags WHERE ip_id = ? AND tag_id = ?"
			if add {
				query = "INSERT OR IGNORE INTO ip_tags (ip_id, tag_id) VALUES (?, ?)"
			}
			for _, ip := range ips {
				if _, err := tx.Exec(query, db.Int(ip, "id"), tagID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return strings.Join(names, " "), err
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
	dbIPs, err := db.Query("SELECT *, "+downSQL+" AS down FROM ip_addresses WHERE subnet_id = ?", subnetID)
	if err != nil {
		c.Error("Could not load IPs")
		return
	}
	attachTags("ip", dbIPs...)
	ipMap := map[string]map[string]any{}
	for _, row := range dbIPs {
		ipMap[db.Str(row, "ip")] = row
	}

	mask := db.Int(subnet, "mask")
	var ips []map[string]any
	hosts := 0 // addresses that belong to this subnet and not to a smaller one inside it
	if mask >= MinScanMask {
		covered := childCover(subnetID, db.Str(subnet, "subnet"), mask)
		for _, ip := range netutil.IPRange(db.Str(subnet, "subnet"), mask) {
			if row, ok := ipMap[ip]; ok {
				ips = append(ips, row)
				delete(ipMap, ip)
				hosts++
			} else if covered(ip) {
				continue // listed in the smaller subnet
			} else {
				hosts++
				ips = append(ips, map[string]any{
					"id": nil, "subnet_id": subnetID, "ip": ip, "status": "free",
					"hostname": "", "mac": "", "ports": nil, "description": "", "last_seen": nil,
				})
			}
		}
		// Records outside the host range (a network address saved by an earlier
		// release) are listed too, otherwise nobody could find and delete them.
		for _, row := range dbIPs {
			if ipMap[db.Str(row, "ip")] != nil {
				ips = append(ips, row)
			}
		}
	} else {
		ips = dbIPs
	}
	attachMonitors(ips)
	subnet["is_private"] = netutil.IsPrivate(db.Str(subnet, "subnet"))
	subnet["all_tags"] = subnetAllTags(subnetID)
	c.Success("", map[string]any{
		"subnet": subnet, "ips": ips, "is_full_range": mask >= MinScanMask, "hosts": hosts,
	})
}

func onOff(n int) string {
	if n == 1 {
		return "on"
	}
	return "off"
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

	// Left out of the request (older clients, forms without the option): unchanged.
	watchFor := func(old map[string]any) int {
		if !c.Has("watch") {
			return db.Int(old, "watch")
		}
		return min(1, max(0, c.Int("watch")))
	}

	// An address is checked either by "Watch" or by a ping entry on the
	// Monitoring page; both listed it twice there.
	pinged := func(old map[string]any) string {
		if watchFor(old) != 1 || db.Int(old, "watch") == 1 {
			return ""
		}
		row, _ := db.QueryRow("SELECT name FROM monitors WHERE kind = 'ping' AND target = ?", ip)
		if row == nil {
			return ""
		}
		return fmt.Sprintf("%s is already checked by ping on the Monitoring page (%s). Remove that entry first, or leave Watch off.", ip, db.Str(row, "name"))
	}

	finish := func(old map[string]any, message string) {
		row, _ := db.QueryRow("SELECT id FROM ip_addresses WHERE subnet_id = ? AND ip = ?", subnetID, ip)
		tags, err := c.saveTags("ip", db.Int(row, "id"))
		if db.Str(old, "status") != status {
			EmitIPStatus(ip, subnetID, status, hostname)
		} else {
			PublishIPStatus(ip, subnetID, status, hostname)
		}
		c.Audit(subnetID, ipLabel(ip, subnetID),
			change("status", db.Str(old, "status"), status),
			change("hostname", db.Str(old, "hostname"), hostname),
			change("mac", db.Str(old, "mac"), mac),
			change("description", db.Str(old, "description"), description),
			change("watch", onOff(db.Int(old, "watch")), onOff(watchFor(old))), tags)
		if err != nil {
			c.Error(msgTagsNotSaved)
			return
		}
		c.Success(message, nil)
	}

	if id != 0 {
		// The record decides which address this is, not the submitted text.
		old, _ := db.QueryRow("SELECT * FROM ip_addresses WHERE id = ?", id)
		if old == nil {
			c.Error("IP address not found")
			return
		}
		ip, subnetID = db.Str(old, "ip"), db.Int(old, "subnet_id")
		if msg := pinged(old); msg != "" {
			c.Error(msg)
			return
		}
		res, err := db.Exec("UPDATE ip_addresses SET status = ?, hostname = ?, mac = ?, description = ?, watch = ? WHERE id = ?",
			status, hostname, mac, description, watchFor(old), id)
		if err != nil {
			c.Error("Could not update IP address: " + err.Error())
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			c.Error("IP address not found")
			return
		}
		finish(old, "IP address updated")
		return
	}
	if row, _ := db.QueryRow("SELECT * FROM ip_addresses WHERE subnet_id = ? AND ip = ?", subnetID, ip); row != nil {
		if msg := pinged(row); msg != "" {
			c.Error(msg)
			return
		}
		if _, err := db.Exec("UPDATE ip_addresses SET status = ?, hostname = ?, mac = ?, description = ?, watch = ? WHERE subnet_id = ? AND ip = ?",
			status, hostname, mac, description, watchFor(row), subnetID, ip); err != nil {
			c.Error("Could not update IP address: " + err.Error())
			return
		}
		finish(row, "IP address updated")
		return
	}
	if !netutil.IsHostAddress(ip, db.Str(subnet, "subnet"), db.Int(subnet, "mask")) {
		c.Error(msgNotAssignable(ip))
		return
	}
	// Recorded in both, the address was listed and counted twice.
	if child := childOf(subnetID, db.Str(subnet, "subnet"), db.Int(subnet, "mask"), ip); child != "" {
		c.Error(fmt.Sprintf("%s belongs to the smaller subnet %s inside this one. Add it there.", ip, child))
		return
	}
	if msg := pinged(nil); msg != "" {
		c.Error(msg)
		return
	}
	// The Exec results used to be discarded, so a failed write was still
	// reported to the UI as "saved successfully".
	if _, err := db.Exec("INSERT INTO ip_addresses (subnet_id, ip, status, hostname, mac, description, watch) VALUES (?, ?, ?, ?, ?, ?, ?)",
		subnetID, ip, status, hostname, mac, description, watchFor(nil)); err != nil {
		c.Error("Could not save IP address: " + err.Error())
		return
	}
	finish(nil, "IP address saved successfully")
}

func deleteIP(c *Ctx) {
	id := c.Int("id")
	subnetID := c.Int("subnet_id")
	ip := strings.TrimSpace(c.Str("ip"))
	if id != 0 {
		if row, _ := db.QueryRow("SELECT ip, subnet_id FROM ip_addresses WHERE id = ?", id); row != nil {
			c.Audit(db.Int(row, "subnet_id"), ipLabel(db.Str(row, "ip"), db.Int(row, "subnet_id")))
		}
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
		c.Audit(subnetID, ipLabel(ip, subnetID))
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
