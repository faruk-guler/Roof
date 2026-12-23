package api

import (
	"database/sql"
	"fmt"
	"regexp"
	"strings"

	"fantom/internal/db"
)

func init() {
	register("get_tags", getTags)
	register("add_tag", addTag)
	register("edit_tag", editTag)
	register("delete_tag", deleteTag)
}

// attachTags adds the tags of each row as "tags". kind names the join table:
// subnet, ip, device or monitor; it is always a constant in the calling code.
func attachTags(kind string, rows ...map[string]any) {
	if len(rows) == 0 {
		return
	}
	links, _ := db.Query(fmt.Sprintf(`
		SELECT l.%[1]s_id AS owner, tags.id, tags.name, tags.color
		FROM %[1]s_tags l JOIN tags ON tags.id = l.tag_id
		ORDER BY tags.name COLLATE NOCASE`, kind))
	byOwner := map[int][]map[string]any{}
	for _, l := range links {
		owner := db.Int(l, "owner")
		delete(l, "owner")
		byOwner[owner] = append(byOwner[owner], l)
	}
	for _, row := range rows {
		row["tags"] = byOwner[db.Int(row, "id")]
	}
}

func tagsOf(kind string, id int) string {
	rows, _ := db.Query(fmt.Sprintf(
		"SELECT tags.name FROM %[1]s_tags l JOIN tags ON tags.id = l.tag_id WHERE l.%[1]s_id = ? ORDER BY tags.name COLLATE NOCASE", kind), id)
	names := []string{}
	for _, row := range rows {
		names = append(names, db.Str(row, "name"))
	}
	return strings.Join(names, " ")
}

// saveTags stores the submitted tag_ids and describes the change for the audit
// trail. Requests without the field leave the tags as they are.
func (c *Ctx) saveTags(kind string, id int) (string, error) {
	if !c.Has("tag_ids") {
		return "", nil
	}
	before := tagsOf(kind, id)
	err := db.Tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(fmt.Sprintf("DELETE FROM %[1]s_tags WHERE %[1]s_id = ?", kind), id); err != nil {
			return err
		}
		for _, tag := range c.IntSlice("tag_ids") {
			// Taken from the table, so a tag deleted meanwhile is skipped.
			if _, err := tx.Exec(fmt.Sprintf("INSERT OR IGNORE INTO %[1]s_tags (%[1]s_id, tag_id) SELECT ?, id FROM tags WHERE id = ?", kind), id, tag); err != nil {
				return err
			}
		}
		return nil
	})
	return change("tags", before, tagsOf(kind, id)), err
}

const msgTagsNotSaved = "Saved, but the tags could not be stored"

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

// taggedSubnets lists the names of the subnets carrying a tag, for the audit trail.
func taggedSubnets(tagID int) string {
	names := []string{}
	for _, s := range tagSubnets(tagID) {
		names = append(names, db.Str(s, "name"))
	}
	return shortList(names)
}

func getTags(c *Ctx) {
	tags, err := db.Query("SELECT * FROM tags ORDER BY name ASC")
	if err != nil {
		c.Error("Could not load tags")
		return
	}
	for _, t := range tags {
		id := db.Int(t, "id")
		t["subnets"] = tagSubnets(id)
		t["ip_count"] = countQuery("SELECT COUNT(*) FROM ip_tags WHERE tag_id = ?", id)
		t["device_count"] = countQuery("SELECT COUNT(*) FROM device_tags WHERE tag_id = ?", id)
		t["monitor_count"] = countQuery("SELECT COUNT(*) FROM monitor_tags WHERE tag_id = ?", id)
	}
	c.Success("", map[string]any{"tags": tags})
}

var tagColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// tagColor accepts only #rrggbb: the value ends up in a style attribute.
func tagColor(c *Ctx) string {
	if color := strings.TrimSpace(c.Str("color")); tagColorRe.MatchString(color) {
		return color
	}
	return "#3b82f6"
}

func addTag(c *Ctx) {
	name := strings.TrimSpace(c.Str("name"))
	color := tagColor(c)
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
	c.Audit(0, name, taggedSubnets(int(newID)))
	c.Success("Tag added successfully", nil)
}

func editTag(c *Ctx) {
	id := c.Int("id")
	name := strings.TrimSpace(c.Str("name"))
	color := tagColor(c)
	description := strings.TrimSpace(c.Str("description"))
	if id == 0 || name == "" {
		c.Error("Missing required parameters")
		return
	}
	if row, _ := db.QueryRow("SELECT id FROM tags WHERE name = ? AND id != ?", name, id); row != nil {
		c.Error("A tag with this name already exists")
		return
	}
	before, _ := db.QueryRow("SELECT * FROM tags WHERE id = ?", id)
	if before == nil {
		c.Error("Tag not found")
		return
	}
	subnetsBefore := taggedSubnets(id)
	err := db.Tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE tags SET name = ?, color = ?, description = ? WHERE id = ?", name, color, description, id); err != nil {
			return err
		}
		if !c.Has("subnet_ids") {
			return nil
		}
		if _, err := tx.Exec("DELETE FROM subnet_tags WHERE tag_id = ?", id); err != nil {
			return err
		}
		for _, sid := range c.IntSlice("subnet_ids") {
			if _, err := tx.Exec("INSERT OR IGNORE INTO subnet_tags (subnet_id, tag_id) VALUES (?, ?)", sid, id); err != nil {
				return err
			}
		}
		// A subnet that lost this tag must not keep it as its main tag either.
		_, err := tx.Exec(`UPDATE subnets SET tag_id = NULL WHERE tag_id = ?
			AND id NOT IN (SELECT subnet_id FROM subnet_tags WHERE tag_id = ?)`, id, id)
		return err
	})
	if err != nil {
		c.Error("Could not update tag")
		return
	}
	c.Audit(0, name,
		change("name", db.Str(before, "name"), name),
		change("description", db.Str(before, "description"), description),
		change("subnets", subnetsBefore, taggedSubnets(id)))
	c.Success("Tag updated successfully", nil)
}

func deleteTag(c *Ctx) {
	id := c.Int("id")
	if id == 0 {
		c.Error("Invalid ID")
		return
	}
	name := nameOf("tags", id)
	if name == "" {
		c.Error("Tag not found")
		return
	}
	if err := execAll(id,
		"DELETE FROM subnet_tags WHERE tag_id = ?",
		"DELETE FROM ip_tags WHERE tag_id = ?",
		"DELETE FROM device_tags WHERE tag_id = ?",
		"DELETE FROM monitor_tags WHERE tag_id = ?",
		"UPDATE subnets SET tag_id = NULL WHERE tag_id = ?",
		"DELETE FROM tags WHERE id = ?"); err != nil {
		c.Error("Could not delete tag")
		return
	}
	c.Audit(0, name)
	c.Success("Tag deleted successfully", nil)
}
