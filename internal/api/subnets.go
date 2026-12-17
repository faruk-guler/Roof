package api

import (
	"fmt"
	"strings"

	"fantom/internal/db"
	"fantom/internal/netutil"
)

func init() {
	register("get_subnets", getSubnets)
	register("add_subnet", addSubnet)
	register("edit_subnet", editSubnet)
	register("delete_subnet", deleteSubnet)
}

// isSubnetDescendant walks up from childID; true if it reaches parentID.
func isSubnetDescendant(childID, parentID int) bool {
	if childID == 0 || parentID == 0 {
		return false
	}
	curr := childID
	for depth := 0; curr != 0 && depth < 50; depth++ {
		if curr == parentID {
			return true
		}
		row, err := db.QueryRow("SELECT parent_id FROM subnets WHERE id = ?", curr)
		if err != nil || row == nil {
			return false
		}
		curr = db.Int(row, "parent_id")
	}
	return false
}

func subnetAllTags(subnetID int) []map[string]any {
	rows, err := db.Query(`
		SELECT tags.id, tags.name, tags.color, tags.description
		FROM tags
		JOIN subnet_tags ON tags.id = subnet_tags.tag_id
		WHERE subnet_tags.subnet_id = ?`, subnetID)
	if err != nil {
		return []map[string]any{}
	}
	return rows
}

func getSubnets(c *Ctx) {
	subnets, err := db.Query(`
		SELECT subnets.*, tags.name as tag_name, tags.color as tag_color,
		       locations.name as location_name, locations.type as location_type,
		       COUNT(ip_addresses.id) as total_ips,
		       SUM(CASE WHEN ip_addresses.status='active' THEN 1 ELSE 0 END) as active_ips,
		       SUM(CASE WHEN ip_addresses.status='offline' THEN 1 ELSE 0 END) as offline_ips
		FROM subnets
		LEFT JOIN tags ON subnets.tag_id = tags.id
		LEFT JOIN locations ON subnets.location_id = locations.id
		LEFT JOIN ip_addresses ON subnets.id = ip_addresses.subnet_id
		GROUP BY subnets.id
		ORDER BY subnets.subnet ASC`)
	if err != nil {
		c.Error("Could not load subnets")
		return
	}
	for _, s := range subnets {
		s["total_ips"] = db.Int(s, "total_ips")
		s["active_ips"] = db.Int(s, "active_ips")
		s["offline_ips"] = db.Int(s, "offline_ips")
		s["is_private"] = netutil.IsPrivate(db.Str(s, "subnet"))
		s["all_tags"] = subnetAllTags(db.Int(s, "id"))
	}
	c.Success("", map[string]any{"subnets": subnets})
}

// validateLocationID rejects a location that no longer exists so a stale sidebar
// selection cannot leave a dangling location_id behind.
func validateLocationID(id int) string {
	if id == 0 {
		return ""
	}
	row, _ := db.QueryRow("SELECT id FROM locations WHERE id = ?", id)
	if row == nil {
		return "Selected location does not exist"
	}
	return ""
}

// normalizeSubnet masks the address down to its network address.
func normalizeSubnet(subnet string, mask int) (string, bool) {
	u, ok := netutil.IPToU32(subnet)
	if !ok {
		return "", false
	}
	var m uint32
	if mask > 0 {
		m = ^uint32(0) << (32 - mask)
	}
	return netutil.U32ToIP(u & m), true
}

// optInt reads an optional id field: absent/empty -> 0 (NULL in SQL).
func (c *Ctx) optID(key string) int {
	if !c.Has(key) || strings.TrimSpace(c.Str(key)) == "" {
		return 0
	}
	return c.Int(key)
}

func nullableInt(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

// validateSubnetChange runs the shared containment / overlap checks.
// Returns an error message ("" when valid).
func validateSubnetChange(id int, subnet string, mask int, parentID int) string {
	if parentID != 0 {
		if parentID == id {
			return "Subnet cannot be its own parent"
		}
		// Cycle check: walk up from the proposed parent
		curr := parentID
		for depth := 0; curr != 0 && depth < 100; depth++ {
			if curr == id {
				return "Cyclic inheritance detected: Setting this parent would create an infinite loop."
			}
			row, _ := db.QueryRow("SELECT parent_id FROM subnets WHERE id = ?", curr)
			if row == nil {
				break
			}
			curr = db.Int(row, "parent_id")
		}
		p, _ := db.QueryRow("SELECT subnet, mask FROM subnets WHERE id = ?", parentID)
		if p == nil {
			return "Parent subnet not found"
		}
		pSubnet, pMask := db.Str(p, "subnet"), db.Int(p, "mask")
		if !netutil.CIDROverlap(subnet, mask, pSubnet, pMask) || mask <= pMask {
			return fmt.Sprintf("Subnet must be strictly contained within its Master Subnet (%s/%d)", pSubnet, pMask)
		}
	}

	existing, err := db.Query("SELECT id, name, subnet, mask, parent_id FROM subnets WHERE id != ?", id)
	if err != nil {
		return "Could not validate subnet"
	}
	for _, ex := range existing {
		exID := db.Int(ex, "id")
		exSubnet, exMask := db.Str(ex, "subnet"), db.Int(ex, "mask")
		exName := db.Str(ex, "name")
		if subnet == exSubnet && mask == exMask {
			return fmt.Sprintf("This subnet identically conflicts with existing '%s' subnet!", exName)
		}
		if netutil.CIDROverlap(subnet, mask, exSubnet, exMask) {
			if mask > exMask {
				isAncestor := parentID == exID || isSubnetDescendant(parentID, exID)
				if !isAncestor {
					return fmt.Sprintf("Subnet overlaps with '%s' (%s/%d). Assign a Master Subnet if intended.", exName, exSubnet, exMask)
				}
			} else if id != 0 {
				// We are broader, so ex must be our descendant
				if !isSubnetDescendant(exID, id) {
					return fmt.Sprintf("Subnet overlaps with '%s' (%s/%d). Assign a Master Subnet if intended.", exName, exSubnet, exMask)
				}
			}
		}
	}
	return ""
}

// reparentInside moves sibling subnets strictly inside the given range under it.
func reparentInside(newID int, subnet string, mask int, parentID int) {
	rows, err := db.Query(
		"SELECT id, subnet, mask FROM subnets WHERE id != ? AND (parent_id = ? OR (parent_id IS NULL AND ? IS NULL))",
		newID, nullableInt(parentID), nullableInt(parentID))
	if err != nil {
		return
	}
	for _, pc := range rows {
		if db.Int(pc, "mask") > mask && netutil.CIDROverlap(subnet, mask, db.Str(pc, "subnet"), db.Int(pc, "mask")) {
			db.Exec("UPDATE subnets SET parent_id = ? WHERE id = ?", newID, db.Int(pc, "id"))
		}
	}
}

func addSubnet(c *Ctx) {
	subnet := strings.TrimSpace(c.Str("subnet"))
	mask := c.Int("mask")
	if !c.Has("mask") {
		mask = 24
	}
	name := strings.TrimSpace(c.Str("name"))
	description := strings.TrimSpace(c.Str("description"))
	tagID := c.optID("tag_id")
	parentID := c.optID("parent_id")
	locationID := c.optID("location_id")
	vrf := strings.TrimSpace(c.Str("vrf"))

	if subnet == "" || name == "" {
		c.Error("Subnet and Name fields are required")
		return
	}
	if _, ok := netutil.IPToU32(subnet); !ok {
		c.Error("Invalid IP format")
		return
	}
	if mask < 1 || mask > 32 {
		c.Error("Mask value must be between 1 and 32")
		return
	}
	if msg := validateLocationID(locationID); msg != "" {
		c.Error(msg)
		return
	}
	subnet, _ = normalizeSubnet(subnet, mask)

	if msg := validateSubnetChange(0, subnet, mask, parentID); msg != "" {
		c.Error(msg)
		return
	}

	res, err := db.Exec("INSERT INTO subnets (subnet, mask, name, description, tag_id, parent_id, location_id, vrf) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		subnet, mask, name, description, nullableInt(tagID), nullableInt(parentID), nullableInt(locationID), vrf)
	if err != nil {
		c.Error("Could not add subnet")
		return
	}
	newID, _ := res.LastInsertId()
	if tagID != 0 {
		db.Exec("INSERT OR IGNORE INTO subnet_tags (subnet_id, tag_id) VALUES (?, ?)", newID, tagID)
	}
	reparentInside(int(newID), subnet, mask, parentID)
	c.Success("Subnet added successfully", nil)
}

func editSubnet(c *Ctx) {
	id := c.Int("id")
	subnet := strings.TrimSpace(c.Str("subnet"))
	mask := c.Int("mask")
	if !c.Has("mask") {
		mask = 24
	}
	name := strings.TrimSpace(c.Str("name"))
	description := strings.TrimSpace(c.Str("description"))
	tagID := c.optID("tag_id")
	parentID := c.optID("parent_id")
	locationID := c.optID("location_id")
	vrf := strings.TrimSpace(c.Str("vrf"))

	if id == 0 || subnet == "" || name == "" {
		c.Error("Missing required parameters")
		return
	}
	if _, ok := netutil.IPToU32(subnet); !ok {
		c.Error("Invalid IP format")
		return
	}
	if mask < 1 || mask > 32 {
		c.Error("Mask value must be between 1 and 32")
		return
	}
	if msg := validateLocationID(locationID); msg != "" {
		c.Error(msg)
		return
	}
	subnet, _ = normalizeSubnet(subnet, mask)

	if msg := validateSubnetChange(id, subnet, mask, parentID); msg != "" {
		c.Error(msg)
		return
	}

	// Existing children must remain strictly contained
	children, _ := db.Query("SELECT id, name, subnet, mask FROM subnets WHERE parent_id = ?", id)
	for _, child := range children {
		if !netutil.CIDROverlap(subnet, mask, db.Str(child, "subnet"), db.Int(child, "mask")) || db.Int(child, "mask") <= mask {
			c.Error(fmt.Sprintf("Child subnet '%s' (%s/%d) would not be contained within the new subnet range.",
				db.Str(child, "name"), db.Str(child, "subnet"), db.Int(child, "mask")))
			return
		}
	}

	// Drop IPs that fall outside the modified range
	ips, _ := db.Query("SELECT id, ip FROM ip_addresses WHERE subnet_id = ?", id)
	for _, ipRow := range ips {
		if !netutil.CIDROverlap(db.Str(ipRow, "ip"), 32, subnet, mask) {
			db.Exec("DELETE FROM ip_addresses WHERE id = ?", db.Int(ipRow, "id"))
		}
	}

	if _, err := db.Exec("UPDATE subnets SET subnet = ?, mask = ?, name = ?, description = ?, tag_id = ?, parent_id = ?, location_id = ?, vrf = ? WHERE id = ?",
		subnet, mask, name, description, nullableInt(tagID), nullableInt(parentID), nullableInt(locationID), vrf, id); err != nil {
		c.Error("Could not update subnet")
		return
	}
	db.Exec("DELETE FROM subnet_tags WHERE subnet_id = ?", id)
	if tagID != 0 {
		db.Exec("INSERT OR IGNORE INTO subnet_tags (subnet_id, tag_id) VALUES (?, ?)", id, tagID)
	}
	reparentInside(id, subnet, mask, parentID)
	c.Success("Subnet updated successfully", nil)
}

func deleteSubnet(c *Ctx) {
	id := c.Int("id")
	if id == 0 {
		c.Error("Invalid ID")
		return
	}
	db.Exec("DELETE FROM ip_addresses WHERE subnet_id = ?", id)
	db.Exec("DELETE FROM subnet_tags WHERE subnet_id = ?", id)
	db.Exec("UPDATE subnets SET parent_id = NULL WHERE parent_id = ?", id)
	db.Exec("DELETE FROM subnets WHERE id = ?", id)
	c.Success("Subnet deleted successfully", nil)
}
