// Network map: every device with its state, and the cables between them. The
// browser arranges the devices; positions are stored only once somebody has
// moved one by hand.
package api

import (
	"database/sql"
	"math"

	"fantom/internal/db"
)

func init() {
	register("get_map", getMap)
	register("save_map", saveMap)
}

const maxMapCoord = 1_000_000

// mapPortSQL looks up what SNMP says about port p of a cable, NULL when the port
// is not monitored or its device has stopped answering.
func mapPortSQL(p, column string) string {
	return "(SELECT " + column + " FROM interfaces i JOIN devices d ON d.id = i.device_id AND d.snmp_fails < 3 WHERE i.device_id = " + p +
		".device_id AND LOWER(" + p + ".name) IN (LOWER(i.name), LOWER(i.descr)) LIMIT 1)"
}

const mapLoadSQL = "CASE WHEN i.state = 'up' AND i.speed > 0 THEN MAX(i.in_bps, i.out_bps) / (i.speed * 10000) END"

func getMap(c *Ctx) {
	devices, err := db.Query(`
		SELECT d.id, d.name, d.type, d.model, d.rack_id, d.ip_id, d.map_x, d.map_y, r.name AS rack_name, r.location_id,
			ia.ip, ia.status AS ip_status, ia.reachable AS ip_reachable, ia.watch AS ip_watch, ia.last_seen AS ip_last_seen, ` + downSQL + ` AS ip_down
		FROM devices d
		LEFT JOIN racks r ON r.id = d.rack_id
		LEFT JOIN ip_addresses ia ON ia.id = d.ip_id
		ORDER BY d.name COLLATE NOCASE, d.id`)
	if err != nil {
		c.Error("Could not load the map")
		return
	}
	links, err := db.Query(`
		SELECT l.id, l.cable_type, pa.device_id AS a, pa.name AS a_port, pb.device_id AS b, pb.name AS b_port,
			` + mapPortSQL("pa", "i.state") + ` AS a_state, ` + mapPortSQL("pb", "i.state") + ` AS b_state,
			` + mapPortSQL("pa", mapLoadSQL) + ` AS a_load, ` + mapPortSQL("pb", mapLoadSQL) + ` AS b_load
		FROM links l JOIN ports pa ON pa.id = l.port_a_id JOIN ports pb ON pb.id = l.port_b_id ORDER BY l.id`)
	if err != nil {
		c.Error("Could not load the map")
		return
	}
	locations, err := db.Query("SELECT id, parent_id, name FROM locations ORDER BY name COLLATE NOCASE")
	if err != nil {
		c.Error("Could not load the map")
		return
	}
	c.Success("", map[string]any{"devices": devices, "links": links, "locations": locations})
}

// saveMap stores where the devices were dragged to, or forgets it (reset).
func saveMap(c *Ctx) {
	if c.Str("reset") == "1" {
		if _, err := db.Exec("UPDATE devices SET map_x = NULL, map_y = NULL"); err != nil {
			c.Error("Could not reset the map")
			return
		}
		c.Success("Map arranged automatically", nil)
		return
	}

	c.noAudit = true // moving a box on the map changes nothing in the inventory
	raw, _ := c.input["positions"].([]any)
	if len(raw) == 0 {
		c.Error("No positions to save")
		return
	}
	type position struct{ id, x, y int }
	list := make([]position, 0, len(raw))
	for _, item := range raw {
		m, _ := item.(map[string]any)
		id, okID := m["id"].(float64)
		x, okX := m["x"].(float64)
		y, okY := m["y"].(float64)
		if !okID || !okX || !okY || math.Abs(x) > maxMapCoord || math.Abs(y) > maxMapCoord {
			c.Error("Invalid position")
			return
		}
		list = append(list, position{int(id), int(math.Round(x)), int(math.Round(y))})
	}
	err := db.Tx(func(tx *sql.Tx) error {
		for _, p := range list {
			if _, err := tx.Exec("UPDATE devices SET map_x = ?, map_y = ? WHERE id = ?", p.x, p.y, p.id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.Error("Could not save the map")
		return
	}
	c.Success("Map saved", nil)
}
