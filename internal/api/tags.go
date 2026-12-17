package api

import (
	"strings"

	"fantom/internal/db"
)

func init() {
	register("get_tags", getTags)
	register("add_tag", addTag)
	register("edit_tag", editTag)
	register("delete_tag", deleteTag)
}

func tagSubnets(tagID int) []map[string]any {
	rows, err := db.Query(`
		SELECT subnets.id, subnets.name, subnets.subnet, subnets.mask
		FROM subnets
		JOIN subnet_tags ON subnets.id = subnet_tags.subnet_id
		WHERE subnet_tags.tag_id = ?`, tagID)
	if err != nil {
		return []map[string]any{}
	}
	return rows
}

func getTags(c *Ctx) {
	tags, err := db.Query("SELECT * FROM tags ORDER BY name ASC")
	if err != nil {
		c.Error("Could not load tags")
		return
	}
	for _, t := range tags {
		t["subnets"] = tagSubnets(db.Int(t, "id"))
	}
	c.Success("", map[string]any{"tags": tags})
}

func addTag(c *Ctx) {
	name := strings.TrimSpace(c.Str("name"))
	color := strings.TrimSpace(c.Str("color"))
	if color == "" {
		color = "#3b82f6"
	}
	description := strings.TrimSpace(c.Str("description"))
	if name == "" {
		c.Error("Tag Name is required")
		return
	}
	if row, _ := db.QueryRow("SELECT id FROM tags WHERE name = ?", name); row != nil {
		c.Error("A tag with this name already exists")
		return
	}
	res, err := db.Exec("INSERT INTO tags (name, color, description) VALUES (?, ?, ?)", name, color, description)
	if err != nil {
		c.Error("Could not add tag")
		return
	}
	newID, _ := res.LastInsertId()
	for _, sid := range c.IntSlice("subnet_ids") {
		db.Exec("INSERT OR IGNORE INTO subnet_tags (subnet_id, tag_id) VALUES (?, ?)", sid, newID)
	}
	c.Success("Tag added successfully", nil)
}

func editTag(c *Ctx) {
	id := c.Int("id")
	name := strings.TrimSpace(c.Str("name"))
	color := strings.TrimSpace(c.Str("color"))
	if color == "" {
		color = "#3b82f6"
	}
	description := strings.TrimSpace(c.Str("description"))
	if id == 0 || name == "" {
		c.Error("Missing required parameters")
		return
	}
	if row, _ := db.QueryRow("SELECT id FROM tags WHERE name = ? AND id != ?", name, id); row != nil {
		c.Error("A tag with this name already exists")
		return
	}
	if _, err := db.Exec("UPDATE tags SET name = ?, color = ?, description = ? WHERE id = ?", name, color, description, id); err != nil {
		c.Error("Could not update tag")
		return
	}
	if c.Has("subnet_ids") {
		db.Exec("DELETE FROM subnet_tags WHERE tag_id = ?", id)
		for _, sid := range c.IntSlice("subnet_ids") {
			db.Exec("INSERT OR IGNORE INTO subnet_tags (subnet_id, tag_id) VALUES (?, ?)", sid, id)
		}
	}
	c.Success("Tag updated successfully", nil)
}

func deleteTag(c *Ctx) {
	id := c.Int("id")
	if id == 0 {
		c.Error("Invalid ID")
		return
	}
	db.Exec("DELETE FROM subnet_tags WHERE tag_id = ?", id)
	db.Exec("UPDATE subnets SET tag_id = NULL WHERE tag_id = ?", id)
	db.Exec("DELETE FROM tags WHERE id = ?", id)
	c.Success("Tag deleted successfully", nil)
}
