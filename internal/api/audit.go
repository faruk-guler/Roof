package api

import (
	"fmt"
	"strings"

	"fantom/internal/db"
)

// maxAuditDetail bounds one audit message (in characters).
const maxAuditDetail = 500

// Audit names the object an action touched and what changed. recordAudit adds
// it to the message, so the trail says "IP address updated: 10.0.0.5 in Office
// (10.0.0.0/24), status: active → reserved" and not just "IP address updated".
// subnetID (0 = none) also files the row under the subnet's Tasks & Events tab.
// Every account can read the trail: never pass passwords or SNMP communities.
func (c *Ctx) Audit(subnetID int, parts ...string) {
	kept := []string{}
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	c.auditSubnet = subnetID
	c.auditDetail = strings.Join(kept, ", ")
	if runes := []rune(c.auditDetail); len(runes) > maxAuditDetail {
		c.auditDetail = string(runes[:maxAuditDetail]) + "…"
	}
}

// change describes one edited field, "" when the value stayed the same.
func change(label, before, after string) string {
	if before == after {
		return ""
	}
	if before == "" {
		before = "-"
	}
	if after == "" {
		after = "-"
	}
	return fmt.Sprintf("%s: %s → %s", label, before, after)
}

// nameOf returns the name column of a row ("" for id 0). table is always a
// constant in the calling code.
func nameOf(table string, id int) string {
	if id == 0 {
		return ""
	}
	row, _ := db.QueryRow("SELECT name FROM "+table+" WHERE id = ?", id)
	return db.Str(row, "name")
}

func subnetLabel(id int) string {
	row, _ := db.QueryRow("SELECT name, subnet, mask FROM subnets WHERE id = ?", id)
	if row == nil {
		return ""
	}
	return fmt.Sprintf("%s (%s/%s)", db.Str(row, "name"), db.Str(row, "subnet"), db.Str(row, "mask"))
}

func ipLabel(ip string, subnetID int) string {
	if label := subnetLabel(subnetID); label != "" {
		return ip + " in " + label
	}
	return ip
}

// shortList joins at most 20 items and counts the rest.
func shortList(items []string) string {
	if len(items) > 20 {
		return strings.Join(items[:20], " ") + fmt.Sprintf(" and %d more", len(items)-20)
	}
	return strings.Join(items, " ")
}
