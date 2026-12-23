package api

import (
	"database/sql"
	"fmt"
	"strings"

	"fantom/internal/db"
	"fantom/internal/netutil"
	"fantom/internal/snmpx"
)

func init() {
	register("get_topology_tree", getTopologyTree)
	register("save_location", saveLocation)
	register("delete_location", deleteLocation)
	register("save_rack", saveRack)
	register("delete_rack", deleteRack)
	register("get_rack_detail", getRackDetail)
	register("save_device", saveDevice)
	register("move_device", moveDevice)
	register("delete_device", deleteDevice)
	register("get_device_detail", getDeviceDetail)
	register("save_port", savePort)
	register("delete_port", deletePort)
	register("save_link", saveLink)
	register("delete_link", deleteLink)
	register("topology_discover", topologyDiscover)
	register("topology_apply_links", topologyApplyLinks)
}

// validateDevicePlacement checks U range + overlap ("" = valid).
func validateDevicePlacement(rackID, uStart, uSize, excludeID int) string {
	if rackID == 0 {
		return "" // unplaced devices are allowed
	}
	rack, _ := db.QueryRow("SELECT id, u_height FROM racks WHERE id = ?", rackID)
	if rack == nil {
		return "Rack not found"
	}
	if uStart == 0 {
		return "" // in the rack, position not decided yet
	}
	if uStart < 1 {
		return "U position must be 1 or greater"
	}
	uEnd := uStart + uSize - 1
	if uEnd > db.Int(rack, "u_height") {
		return fmt.Sprintf("Device exceeds rack height (%dU)", db.Int(rack, "u_height"))
	}
	conflict, _ := db.QueryRow(
		"SELECT name FROM devices WHERE rack_id = ? AND id != ? AND u_start IS NOT NULL AND u_start <= ? AND (u_start + u_size - 1) >= ?",
		rackID, excludeID, uEnd, uStart)
	if conflict != nil {
		return fmt.Sprintf("U range overlaps with device '%s'", db.Str(conflict, "name"))
	}
	return ""
}

func getTopologyTree(c *Ctx) {
	locations, err := db.Query("SELECT * FROM locations ORDER BY name ASC")
	if err != nil {
		c.Error("Could not load topology")
		return
	}
	racks, err := db.Query(`
		SELECT r.*, (SELECT COUNT(*) FROM devices d WHERE d.rack_id = r.id) AS device_count
		FROM racks r ORDER BY r.name ASC`)
	if err != nil {
		c.Error("Could not load topology")
		return
	}
	devices, err := db.Query("SELECT id, rack_id, name, type FROM devices ORDER BY name ASC")
	if err != nil {
		c.Error("Could not load topology")
		return
	}
	c.Success("", map[string]any{"locations": locations, "racks": racks, "devices": devices})
}

func saveLocation(c *Ctx) {
	id := c.Int("id")
	parentID := c.Int("parent_id")
	name := strings.TrimSpace(c.Str("name"))
	locType := c.Str("type")
	if locType == "" {
		locType = "site"
	}
	description := strings.TrimSpace(c.Str("description"))

	if name == "" {
		c.Error("Location name is required")
		return
	}
	if locType != "site" && locType != "floor" && locType != "room" {
		c.Error("Invalid location type")
		return
	}
	if parentID != 0 {
		if row, _ := db.QueryRow("SELECT id FROM locations WHERE id = ?", parentID); row == nil {
			c.Error("Parent location not found")
			return
		}
		// Prevent cycles: walking up from the proposed parent must not reach id
		if id != 0 {
			cursor := parentID
			for cursor != 0 {
				if cursor == id {
					c.Error("A location cannot be its own descendant")
					return
				}
				row, _ := db.QueryRow("SELECT parent_id FROM locations WHERE id = ?", cursor)
				if row == nil {
					break
				}
				cursor = db.Int(row, "parent_id")
			}
		}
	}
	if id != 0 {
		old := nameOf("locations", id)
		if old == "" {
			c.Error("Location not found")
			return
		}
		if _, err := db.Exec("UPDATE locations SET parent_id = ?, name = ?, type = ?, description = ? WHERE id = ?",
			nullableInt(parentID), name, locType, description, id); err != nil {
			c.Error("Could not update location")
			return
		}
		EmitTopologyChanged()
		c.Audit(0, name, change("name", old, name))
		c.Success("Location updated", nil)
		return
	}
	res, err := db.Exec("INSERT INTO locations (parent_id, name, type, description) VALUES (?, ?, ?, ?)",
		nullableInt(parentID), name, locType, description)
	if err != nil {
		c.Error("Could not add location")
		return
	}
	newID, _ := res.LastInsertId()
	EmitTopologyChanged()
	c.Audit(0, name)
	c.Success("Location added", map[string]any{"id": int(newID)})
}

// locationDescendants walks the location tree below parentID. save_location
// already refuses cycles, so the walk terminates.
func locationDescendants(parentID int) []int {
	out := []int{}
	rows, err := db.Query("SELECT id FROM locations WHERE parent_id = ?", parentID)
	if err != nil {
		return out
	}
	for _, r := range rows {
		id := db.Int(r, "id")
		out = append(out, id)
		out = append(out, locationDescendants(id)...)
	}
	return out
}

func deleteLocation(c *Ctx) {
	id := c.Int("id")
	if id == 0 {
		c.Error("Missing location id")
		return
	}
	// subnets.location_id is a plain column (no FK), so unassign it explicitly.
	// Child locations cascade-delete with this one, so their subnets count too.
	name := nameOf("locations", id)
	if name == "" {
		c.Error("Location not found")
		return
	}
	affected := append([]int{id}, locationDescendants(id)...)
	err := db.Tx(func(tx *sql.Tx) error {
		for _, lid := range affected {
			if _, err := tx.Exec("UPDATE subnets SET location_id = NULL WHERE location_id = ?", lid); err != nil {
				return err
			}
			// The racks go too; their devices stay as unplaced inventory.
			if _, err := tx.Exec("UPDATE devices SET rack_id = NULL, u_start = NULL WHERE rack_id IN (SELECT id FROM racks WHERE location_id = ?)", lid); err != nil {
				return err
			}
		}
		_, err := tx.Exec("DELETE FROM locations WHERE id = ?", id)
		return err
	})
	if err != nil {
		c.Error("Could not delete location")
		return
	}
	EmitTopologyChanged()
	c.Audit(0, name)
	c.Success("Location deleted (racks and devices inside were removed/unplaced)", nil)
}

func saveRack(c *Ctx) {
	id := c.Int("id")
	locationID := c.Int("location_id")
	name := strings.TrimSpace(c.Str("name"))
	uHeight := c.Int("u_height")
	if !c.Has("u_height") {
		uHeight = 42
	}
	description := strings.TrimSpace(c.Str("description"))

	if name == "" {
		c.Error("Rack name is required")
		return
	}
	if locationID == 0 {
		c.Error("Rack must belong to a location (room)")
		return
	}
	if uHeight < 1 || uHeight > 60 {
		c.Error("Rack height must be between 1 and 60U")
		return
	}
	if row, _ := db.QueryRow("SELECT id FROM locations WHERE id = ?", locationID); row == nil {
		c.Error("Location not found")
		return
	}
	if id != 0 {
		over, _ := db.QueryRow(
			"SELECT name, u_start + u_size - 1 AS u_end FROM devices WHERE rack_id = ? AND u_start IS NOT NULL AND u_start + u_size - 1 > ?",
			id, uHeight)
		if over != nil {
			c.Error(fmt.Sprintf("Cannot shrink: device '%s' sits at U%d", db.Str(over, "name"), db.Int(over, "u_end")))
			return
		}
		old := nameOf("racks", id)
		if old == "" {
			c.Error("Rack not found")
			return
		}
		if _, err := db.Exec("UPDATE racks SET location_id = ?, name = ?, u_height = ?, description = ? WHERE id = ?",
			locationID, name, uHeight, description, id); err != nil {
			c.Error("Could not update rack")
			return
		}
		EmitTopologyChanged()
		c.Audit(0, name, change("name", old, name))
		c.Success("Rack updated", nil)
		return
	}
	res, err := db.Exec("INSERT INTO racks (location_id, name, u_height, description) VALUES (?, ?, ?, ?)",
		locationID, name, uHeight, description)
	if err != nil {
		c.Error("Could not add rack")
		return
	}
	newID, _ := res.LastInsertId()
	EmitTopologyChanged()
	c.Audit(0, name)
	c.Success("Rack added", map[string]any{"id": int(newID)})
}

func deleteRack(c *Ctx) {
	id := c.Int("id")
	if id == 0 {
		c.Error("Missing rack id")
		return
	}
	name := nameOf("racks", id)
	if name == "" {
		c.Error("Rack not found")
		return
	}
	if err := execAll(id,
		"UPDATE devices SET u_start = NULL WHERE rack_id = ?",
		"DELETE FROM racks WHERE id = ?"); err != nil {
		c.Error("Could not delete rack")
		return
	}
	EmitTopologyChanged()
	c.Audit(0, name)
	c.Success("Rack deleted (devices kept as unplaced inventory)", nil)
}

func getRackDetail(c *Ctx) {
	rackID := c.QInt("rack_id")
	if rackID == 0 {
		c.Error("Missing rack_id")
		return
	}
	rack, _ := db.QueryRow("SELECT * FROM racks WHERE id = ?", rackID)
	if rack == nil {
		c.Error("Rack not found")
		return
	}
	// Breadcrumb: walk up the location chain (room > floor > site)
	path := []map[string]any{}
	cursor := db.Int(rack, "location_id")
	for cursor != 0 {
		loc, _ := db.QueryRow("SELECT id, parent_id, name, type FROM locations WHERE id = ?", cursor)
		if loc == nil {
			break
		}
		path = append([]map[string]any{loc}, path...)
		cursor = db.Int(loc, "parent_id")
	}
	devices, err := db.Query(`
		SELECT d.*, ia.ip, ia.status AS ip_status, ia.reachable AS ip_reachable, `+downSQL+` AS ip_down, ia.hostname,
			(SELECT COUNT(*) FROM ports p WHERE p.device_id = d.id) AS actual_port_count,
			(SELECT COUNT(*) FROM links l JOIN ports p ON (l.port_a_id = p.id OR l.port_b_id = p.id) WHERE p.device_id = d.id) AS link_count
		FROM devices d
		LEFT JOIN ip_addresses ia ON ia.id = d.ip_id
		WHERE d.rack_id = ?
		ORDER BY d.u_start IS NULL, d.u_start ASC, d.name ASC`, rackID)
	if err != nil {
		c.Error("Could not load rack devices")
		return
	}
	c.hideSecrets(devices...)
	attachTags("device", devices...)
	c.Success("", map[string]any{"rack": rack, "location_path": path, "devices": devices})
}

func saveDevice(c *Ctx) {
	id := c.Int("id")
	rackID := c.Int("rack_id")
	name := strings.TrimSpace(c.Str("name"))
	devType := c.Str("type")
	if devType == "" {
		devType = "other"
	}
	uStart := 0
	if c.Has("u_start") && strings.TrimSpace(c.Str("u_start")) != "" {
		uStart = c.Int("u_start")
	}
	uSize := c.Int("u_size")
	if uSize < 1 {
		uSize = 1
	}
	model := strings.TrimSpace(c.Str("model"))
	serial := strings.TrimSpace(c.Str("serial"))
	ipID := c.Int("ip_id")
	portCount := c.Int("port_count")
	if portCount < 0 {
		portCount = 0
	}
	if portCount > 256 {
		portCount = 256
	}
	snmpCommunity := strings.TrimSpace(c.Str("snmp_community"))
	description := strings.TrimSpace(c.Str("description"))

	allowedTypes := map[string]bool{
		"switch": true, "router": true, "firewall": true, "server": true,
		"storage": true, "ups": true, "patch_panel": true, "other": true,
	}
	if name == "" {
		c.Error("Device name is required")
		return
	}
	if !allowedTypes[devType] {
		c.Error("Invalid device type")
		return
	}
	if rackID == 0 {
		uStart = 0
	}
	if msg := validateDevicePlacement(rackID, uStart, uSize, id); msg != "" {
		c.Error(msg)
		return
	}
	if ipID != 0 {
		if row, _ := db.QueryRow("SELECT id FROM ip_addresses WHERE id = ?", ipID); row == nil {
			c.Error("Linked IP record not found")
			return
		}
	}
	watch := c.Str("ports_watch") == "1"
	if watch && ipID == 0 {
		c.Error("Port monitoring needs a linked IP address")
		return
	}

	if id != 0 {
		old := nameOf("devices", id)
		if old == "" {
			c.Error("Device not found")
			return
		}
		before := countQuery("SELECT ports_watch FROM devices WHERE id = ?", id)
		if !c.Has("ports_watch") {
			watch = before == 1
		}
		_, err := db.Exec(`UPDATE devices SET rack_id = ?, name = ?, type = ?, u_start = ?, u_size = ?, model = ?, serial = ?,
			ip_id = ?, port_count = ?, snmp_community = ?, description = ? WHERE id = ?`,
			nullableInt(rackID), name, devType, nullableInt(uStart), uSize, model, serial,
			nullableInt(ipID), portCount, nullableStr(snmpCommunity), description, id)
		if err != nil {
			c.Error("Could not update device")
			return
		}
		after := 0
		if watch {
			after = 1
		}
		if after != before {
			if err := setPortsWatch(id, watch); err != nil {
				c.Error("Could not change port monitoring")
				return
			}
		}
		tags, err := c.saveTags("device", id)
		EmitTopologyChanged()
		c.Audit(0, name, change("name", old, name), change("port monitoring", onOff(before), onOff(after)), tags)
		if err != nil {
			c.Error(msgTagsNotSaved)
			return
		}
		c.Success("Device updated", nil)
		return
	}

	var newID int64
	err := db.Tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO devices (rack_id, name, type, u_start, u_size, model, serial, ip_id, port_count, snmp_community, description)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			nullableInt(rackID), name, devType, nullableInt(uStart), uSize, model, serial,
			nullableInt(ipID), portCount, nullableStr(snmpCommunity), description)
		if err != nil {
			return err
		}
		newID, _ = res.LastInsertId()
		// Auto-generate numbered ports for new devices (e.g. 24-port switch)
		for i := 1; i <= portCount; i++ {
			if _, err := tx.Exec("INSERT INTO ports (device_id, name, type) VALUES (?, ?, 'rj45')", newID, fmt.Sprintf("%d", i)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.Error("Could not create device: " + err.Error())
		return
	}
	if watch {
		if err := setPortsWatch(int(newID), true); err != nil {
			c.Error("The device was added, but port monitoring could not be switched on")
			return
		}
	}
	tags, err := c.saveTags("device", int(newID))
	EmitTopologyChanged()
	c.Audit(0, name, tags)
	if err != nil {
		c.Error(msgTagsNotSaved)
		return
	}
	c.Success("Device added", map[string]any{"id": int(newID)})
}

func moveDevice(c *Ctx) {
	id := c.Int("id")
	if id == 0 {
		c.Error("Missing device id")
		return
	}
	device, _ := db.QueryRow("SELECT * FROM devices WHERE id = ?", id)
	if device == nil {
		c.Error("Device not found")
		return
	}
	rackID := c.Int("rack_id")
	uStart := 0
	if c.Has("u_start") && strings.TrimSpace(c.Str("u_start")) != "" {
		uStart = c.Int("u_start")
	}
	if rackID == 0 {
		uStart = 0
	}
	if msg := validateDevicePlacement(rackID, uStart, db.Int(device, "u_size"), id); msg != "" {
		c.Error(msg)
		return
	}
	if _, err := db.Exec("UPDATE devices SET rack_id = ?, u_start = ? WHERE id = ?", nullableInt(rackID), nullableInt(uStart), id); err != nil {
		c.Error("Could not move device")
		return
	}
	EmitTopologyChanged()
	place := "unplaced"
	if rackID != 0 {
		place = "to " + nameOf("racks", rackID)
		if uStart != 0 {
			place += fmt.Sprintf(" U%d", uStart)
		}
	}
	c.Audit(0, db.Str(device, "name"), place)
	c.Success("Device moved", nil)
}

func deleteDevice(c *Ctx) {
	id := c.Int("id")
	if id == 0 {
		c.Error("Missing device id")
		return
	}
	name := nameOf("devices", id)
	if name == "" {
		c.Error("Device not found")
		return
	}
	if err := execAll(id, "DELETE FROM devices WHERE id = ?"); err != nil {
		c.Error("Could not delete device")
		return
	}
	EmitTopologyChanged()
	c.Audit(0, name)
	c.Success("Device deleted (ports and cables removed)", nil)
}

func getDeviceDetail(c *Ctx) {
	deviceID := c.QInt("device_id")
	if deviceID == 0 {
		c.Error("Missing device_id")
		return
	}
	device, _ := db.QueryRow(`
		SELECT d.*, ia.ip, ia.status AS ip_status, ia.reachable AS ip_reachable, `+downSQL+` AS ip_down, r.name AS rack_name
		FROM devices d
		LEFT JOIN ip_addresses ia ON ia.id = d.ip_id
		LEFT JOIN racks r ON r.id = d.rack_id
		WHERE d.id = ?`, deviceID)
	if device == nil {
		c.Error("Device not found")
		return
	}
	ports, err := db.Query(`
		SELECT p.id, p.name, p.type, p.description,
			l.id AS link_id, l.cable_type, l.source AS link_source,
			rp.id AS remote_port_id, rp.name AS remote_port_name,
			rd.id AS remote_device_id, rd.name AS remote_device_name
		FROM ports p
		LEFT JOIN links l ON (l.port_a_id = p.id OR l.port_b_id = p.id)
		LEFT JOIN ports rp ON rp.id = CASE WHEN l.port_a_id = p.id THEN l.port_b_id ELSE l.port_a_id END
		LEFT JOIN devices rd ON rd.id = rp.device_id
		WHERE p.device_id = ?
		ORDER BY p.id ASC`, deviceID)
	if err != nil {
		c.Error("Could not load ports")
		return
	}
	c.hideSecrets(device)
	attachTags("device", device)
	c.Success("", map[string]any{"device": device, "ports": ports})
}

// portLabel is "device / port", "" when the port does not exist.
func portLabel(id int) string {
	row, _ := db.QueryRow("SELECT d.name AS device, p.name AS port FROM ports p JOIN devices d ON d.id = p.device_id WHERE p.id = ?", id)
	if row == nil {
		return ""
	}
	return db.Str(row, "device") + " / port " + db.Str(row, "port")
}

func savePort(c *Ctx) {
	id := c.Int("id")
	deviceID := c.Int("device_id")
	name := strings.TrimSpace(c.Str("name"))
	portType := c.Str("type")
	if portType == "" {
		portType = "rj45"
	}
	description := strings.TrimSpace(c.Str("description"))

	if deviceID == 0 || name == "" {
		c.Error("Device and port name are required")
		return
	}
	validTypes := map[string]bool{"rj45": true, "sfp": true, "sfp+": true, "console": true, "power": true}
	if !validTypes[portType] {
		c.Error("Invalid port type")
		return
	}
	if row, _ := db.QueryRow("SELECT id FROM ports WHERE device_id = ? AND name = ? AND id != ?", deviceID, name, id); row != nil {
		c.Error(fmt.Sprintf("Port '%s' already exists on this device", name))
		return
	}
	if id != 0 {
		old := portLabel(id)
		if old == "" {
			c.Error("Port not found")
			return
		}
		if _, err := db.Exec("UPDATE ports SET name = ?, type = ?, description = ? WHERE id = ?", name, portType, description, id); err != nil {
			c.Error("Could not update port")
			return
		}
		EmitTopologyChanged()
		c.Audit(0, old, "name: "+name, "type: "+portType)
		c.Success("Port updated", nil)
		return
	}
	res, err := db.Exec("INSERT INTO ports (device_id, name, type, description) VALUES (?, ?, ?, ?)", deviceID, name, portType, description)
	if err != nil {
		c.Error("Could not add port")
		return
	}
	newID, _ := res.LastInsertId()
	EmitTopologyChanged()
	c.Audit(0, portLabel(int(newID)))
	c.Success("Port added", map[string]any{"id": int(newID)})
}

func deletePort(c *Ctx) {
	id := c.Int("id")
	if id == 0 {
		c.Error("Missing port id")
		return
	}
	label := portLabel(id)
	if label == "" {
		c.Error("Port not found")
		return
	}
	if err := execAll(id, "DELETE FROM ports WHERE id = ?"); err != nil {
		c.Error("Could not delete port")
		return
	}
	EmitTopologyChanged()
	c.Audit(0, label)
	c.Success("Port deleted (cable removed)", nil)
}

func saveLink(c *Ctx) {
	portA := c.Int("port_a_id")
	portB := c.Int("port_b_id")
	cableType := c.Str("cable_type")
	if cableType == "" {
		cableType = "data"
	}
	description := strings.TrimSpace(c.Str("description"))

	if portA == 0 || portB == 0 {
		c.Error("Both ports are required")
		return
	}
	if portA == portB {
		c.Error("A port cannot connect to itself")
		return
	}
	if cableType != "data" && cableType != "mgmt" && cableType != "fiber" {
		c.Error("Invalid cable type")
		return
	}
	if portA > portB {
		portA, portB = portB, portA
	}
	rows, _ := db.Query("SELECT p.id, p.device_id, d.name AS device_name FROM ports p JOIN devices d ON d.id = p.device_id WHERE p.id IN (?, ?)", portA, portB)
	if len(rows) != 2 {
		c.Error("One or both ports not found")
		return
	}
	if db.Int(rows[0], "device_id") == db.Int(rows[1], "device_id") {
		c.Error("Both ports belong to the same device")
		return
	}
	if row, _ := db.QueryRow("SELECT id FROM links WHERE port_a_id IN (?, ?) OR port_b_id IN (?, ?)", portA, portB, portA, portB); row != nil {
		c.Error("One of the ports already has a cable connected")
		return
	}
	res, err := db.Exec("INSERT INTO links (port_a_id, port_b_id, cable_type, source, description) VALUES (?, ?, ?, 'manual', ?)",
		portA, portB, cableType, description)
	if err != nil {
		c.Error("Could not connect cable")
		return
	}
	newID, _ := res.LastInsertId()
	EmitTopologyChanged()
	c.Audit(0, portLabel(portA)+" ↔ "+portLabel(portB))
	c.Success("Cable connected", map[string]any{"id": int(newID)})
}

func deleteLink(c *Ctx) {
	id := c.Int("id")
	if id == 0 {
		c.Error("Missing link id")
		return
	}
	link, _ := db.QueryRow("SELECT port_a_id, port_b_id FROM links WHERE id = ?", id)
	if link == nil {
		c.Error("Cable not found")
		return
	}
	label := portLabel(db.Int(link, "port_a_id")) + " ↔ " + portLabel(db.Int(link, "port_b_id"))
	if err := execAll(id, "DELETE FROM links WHERE id = ?"); err != nil {
		c.Error("Could not disconnect cable")
		return
	}
	EmitTopologyChanged()
	c.Audit(0, label)
	c.Success("Cable disconnected", nil)
}

// ---------------------------------------------------------------------------
// LLDP discovery (functions/topology.php + functions/snmp.php equivalents)
// ---------------------------------------------------------------------------

// MatchLldp matches neighbors against inventory, auto-creating local ports.
func MatchLldp(deviceID int, neighbors []snmpx.Neighbor) []map[string]any {
	localPorts := map[string]int{}
	rows, _ := db.Query("SELECT id, name FROM ports WHERE device_id = ?", deviceID)
	for _, p := range rows {
		localPorts[strings.ToLower(db.Str(p, "name"))] = db.Int(p, "id")
	}
	for _, n := range neighbors {
		key := strings.ToLower(n.LocalPort)
		if _, ok := localPorts[key]; !ok {
			db.Exec("INSERT OR IGNORE INTO ports (device_id, name, type) VALUES (?, ?, 'rj45')", deviceID, n.LocalPort)
			if row, _ := db.QueryRow("SELECT id FROM ports WHERE device_id = ? AND name = ?", deviceID, n.LocalPort); row != nil {
				localPorts[key] = db.Int(row, "id")
			}
		}
	}

	devByName := map[string]int{}
	allDevs, _ := db.Query("SELECT id, name FROM devices")
	for _, d := range allDevs {
		devByName[strings.ToLower(strings.TrimSpace(db.Str(d, "name")))] = db.Int(d, "id")
	}

	suggestions := []map[string]any{}
	for _, n := range neighbors {
		var localID any
		if id, ok := localPorts[strings.ToLower(n.LocalPort)]; ok {
			localID = id
		}
		var remoteDevID any
		var remotePortID any
		remotePortName := n.RemotePort
		if devID, ok := devByName[strings.ToLower(strings.TrimSpace(n.RemoteSys))]; ok {
			remoteDevID = devID
			rps, _ := db.Query("SELECT id, name FROM ports WHERE device_id = ?", devID)
			for _, rp := range rps {
				rpName := db.Str(rp, "name")
				if strings.EqualFold(rpName, n.RemotePort) || strings.EqualFold(rpName, n.RemotePortDesc) {
					remotePortID = db.Int(rp, "id")
					remotePortName = rpName
					break
				}
			}
		}
		occupied := false
		if localID != nil {
			if row, _ := db.QueryRow("SELECT id FROM links WHERE port_a_id = ? OR port_b_id = ?", localID, localID); row != nil {
				occupied = true
			}
		}
		suggestions = append(suggestions, map[string]any{
			"local_port_id":      localID,
			"local_port_name":    n.LocalPort,
			"remote_device_id":   remoteDevID,
			"remote_device_name": n.RemoteSys,
			"remote_port_id":     remotePortID,
			"remote_port_name":   remotePortName,
			"ready":              localID != nil && remotePortID != nil && !occupied,
			"occupied":           occupied,
		})
	}
	return suggestions
}

// ApplyLinkPairs inserts LLDP-sourced cables; invalid/occupied pairs skipped.
func ApplyLinkPairs(pairs [][2]int) (int, int) {
	applied, skipped := 0, 0
	for _, pair := range pairs {
		a, b := pair[0], pair[1]
		if a == 0 || b == 0 || a == b {
			skipped++
			continue
		}
		if a > b {
			a, b = b, a
		}
		pa, _ := db.QueryRow("SELECT id, device_id FROM ports WHERE id = ?", a)
		pb, _ := db.QueryRow("SELECT id, device_id FROM ports WHERE id = ?", b)
		if pa == nil || pb == nil || db.Int(pa, "device_id") == db.Int(pb, "device_id") {
			skipped++
			continue
		}
		if row, _ := db.QueryRow("SELECT id FROM links WHERE port_a_id IN (?, ?) OR port_b_id IN (?, ?)", a, b, a, b); row != nil {
			skipped++
			continue
		}
		if _, err := db.Exec("INSERT INTO links (port_a_id, port_b_id, cable_type, source, description) VALUES (?, ?, 'data', 'lldp', 'Auto-discovered via LLDP')", a, b); err != nil {
			skipped++
			continue
		}
		applied++
	}
	return applied, skipped
}

func topologyDiscover(c *Ctx) {
	deviceID := c.QInt("device_id")
	if deviceID == 0 {
		c.Error("Missing device_id")
		return
	}
	device, _ := db.QueryRow(`
		SELECT d.*, ia.ip FROM devices d
		LEFT JOIN ip_addresses ia ON ia.id = d.ip_id
		WHERE d.id = ?`, deviceID)
	if device == nil {
		c.Error("Device not found")
		return
	}
	ip := db.Str(device, "ip")
	if ip == "" {
		c.Error("Link an IPAM IP record to this device first (Edit Device > Linked IP)")
		return
	}
	params := SNMPSettings().With(db.Str(device, "snmp_community"))

	neighbors, err := snmpx.LldpNeighbors(ip, params)
	if err != nil {
		text := "LLDP query failed. Verify the SNMP settings and that LLDP is enabled on the device."
		if snmpx.Rejected(err) {
			text = snmpx.Reason(err, params)
		}
		c.Error(text)
		return
	}
	suggestions := MatchLldp(deviceID, neighbors)

	// FDB: locate endpoint IPs (from IPAM MAC records) on switch ports
	fdbMatches := []map[string]any{}
	if fdb, err := snmpx.BridgeFdb(ip, params); err == nil && len(fdb) > 0 {
		ipRows, _ := db.Query("SELECT id, ip, hostname, mac FROM ip_addresses WHERE mac IS NOT NULL AND mac != ''")
		ipByMac := map[string]map[string]any{}
		for _, row := range ipRows {
			ipByMac[netutil.NormalizeMAC(db.Str(row, "mac"))] = row
		}
		for _, entry := range fdb {
			if row, ok := ipByMac[netutil.NormalizeMAC(entry.Mac)]; ok {
				fdbMatches = append(fdbMatches, map[string]any{
					"mac": entry.Mac, "port": entry.Port,
					"ip": db.Str(row, "ip"), "hostname": db.Str(row, "hostname"),
				})
			}
		}
	}
	c.Audit(0, db.Str(device, "name"))
	c.Success("LLDP discovery complete", map[string]any{
		"device_name": db.Str(device, "name"),
		"suggestions": suggestions,
		"fdb_matches": fdbMatches,
	})
}

func topologyApplyLinks(c *Ctx) {
	c.parseInput()
	raw, ok := c.input["links"].([]any)
	if !ok || len(raw) == 0 {
		c.Error("No links to apply")
		return
	}
	pairs := [][2]int{}
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		a, _ := m["port_a_id"].(float64)
		b, _ := m["port_b_id"].(float64)
		pairs = append(pairs, [2]int{int(a), int(b)})
	}
	applied, skipped := ApplyLinkPairs(pairs)
	if applied > 0 {
		EmitTopologyChanged()
	}
	c.Success(fmt.Sprintf("Applied %d cable(s), skipped %d (occupied or invalid)", applied, skipped), nil)
}

func nullableStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
