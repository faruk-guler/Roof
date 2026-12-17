// Tasks & Events / Audit Log backend: one persistent events_log table feeds
// the subnet object pane tabs, the Audit Log view and the notification centre.
//
// Rows are written from three places only:
//   - Ctx.recordAudit (api.go) for every successful mutating API call,
//   - EmitIPStatus / EmitDeviceAlarm for live alarms,
//   - the poller for scheduled-scan task start/finish.
package api

import (
	"log"
	"net/http"
	"strings"

	"fantom/internal/auth"
	"fantom/internal/db"
)

func init() {
	register("get_events", getEvents)
	register("get_audit", getAudit)
	register("get_notifications", getNotifications)
	register("get_sessions", getSessions)
	register("clear_events", clearEvents)
	register("revoke_session", revokeSession)
}

// LogEvent persists one events_log row. Logging is best effort: a failure here
// must never break the request or scan cycle that triggered it.
func LogEvent(kind, action, severity, username string, subnetID, ipID int, message string) {
	var user, sid, iid any
	if username != "" {
		user = username
	}
	if subnetID > 0 {
		sid = subnetID
	}
	if ipID > 0 {
		iid = ipID
	}
	_, err := db.Exec(
		"INSERT INTO events_log (kind, action, severity, username, subnet_id, ip_id, message) VALUES (?, ?, ?, ?, ?, ?, ?)",
		kind, action, severity, user, sid, iid, message)
	if err != nil {
		log.Printf("events_log: %v", err)
	}
}

// queryEvents builds the filtered, paginated event list shared by the subnet
// Tasks & Events tab (subnet_id filter) and the Audit Log view (user/action
// filters). defaultKind "" means "any kind".
func queryEvents(c *Ctx, defaultKind string) {
	limit := c.QInt("limit")
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	offset := c.QInt("offset")
	if offset < 0 {
		offset = 0
	}

	where := []string{}
	args := []any{}
	kind := c.Q("kind")
	if kind == "" {
		kind = defaultKind
	}
	if kind != "" && kind != "all" {
		where = append(where, "kind = ?")
		args = append(args, kind)
	}
	if id := c.QInt("subnet_id"); id > 0 {
		where = append(where, "subnet_id = ?")
		args = append(args, id)
	}
	if sev := c.Q("severity"); sev != "" && sev != "all" {
		where = append(where, "severity = ?")
		args = append(args, sev)
	}
	if u := strings.TrimSpace(c.Q("username")); u != "" {
		where = append(where, "username = ?")
		args = append(args, u)
	}
	// The event action is read from "ev_action": the plain "action" key already
	// carries the API route name (/api.php?action=...) and would filter on it.
	if a := strings.TrimSpace(c.Q("ev_action")); a != "" {
		where = append(where, "action = ?")
		args = append(args, a)
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}

	total := 0
	if row, err := db.QueryRow("SELECT COUNT(*) AS n FROM events_log"+clause, args...); err == nil {
		total = db.Int(row, "n")
	}
	rows, err := db.Query(
		"SELECT id, ts, kind, action, severity, username, subnet_id, ip_id, message FROM events_log"+
			clause+" ORDER BY id DESC LIMIT ? OFFSET ?",
		append(args, limit, offset)...)
	if err != nil {
		c.Error("Could not load events")
		return
	}
	c.Success("Events loaded", map[string]any{
		"events": rows, "total": total, "limit": limit, "offset": offset,
	})
}

// getEvents: every kind (used by the subnet Tasks & Events tab and the bell).
func getEvents(c *Ctx) { queryEvents(c, "") }

// getAudit: audit trail only (Administration > Audit Log).
func getAudit(c *Ctx) { queryEvents(c, "audit") }

// getNotifications feeds the header bell: the newest rows plus how many of them
// this browser has not seen yet. "since" is the newest event id the client
// stored locally, so the unread count survives a reload without a new table.
func getNotifications(c *Ctx) {
	since := c.QInt("since")
	if since < 0 {
		since = 0
	}
	rows, err := db.Query(
		"SELECT id, ts, kind, action, severity, username, subnet_id, message FROM events_log ORDER BY id DESC LIMIT 8")
	if err != nil {
		c.Error("Could not load notifications")
		return
	}
	unread, newest := 0, 0
	if row, err := db.QueryRow("SELECT COUNT(*) AS n FROM events_log WHERE id > ?", since); err == nil {
		unread = db.Int(row, "n")
	}
	if len(rows) > 0 {
		newest = db.Int(rows[0], "id")
	}
	c.Success("Notifications loaded", map[string]any{
		"events": rows, "unread": unread, "newest": newest,
	})
}

// getSessions lists live in-memory sessions. Admin only, like get_users.
func getSessions(c *Ctx) {
	if c.Sess.Role != "admin" {
		c.ErrorHTTP(http.StatusForbidden, "Unauthorized action (Read-Only account)")
		return
	}
	c.Success("Sessions loaded", map[string]any{
		"sessions": auth.Snapshot(auth.TokenFromRequest(c.R)),
	})
}

// revokeSession ends another user's session. Admin only; revoking the session
// that issued the call is rejected server-side (auth.Revoke).
func revokeSession(c *Ctx) {
	if c.Sess.Role != "admin" {
		c.ErrorHTTP(http.StatusForbidden, "Unauthorized action (Read-Only account)")
		return
	}
	id := strings.TrimSpace(c.Str("id"))
	if id == "" {
		c.Error("Session id is required")
		return
	}
	if !auth.Revoke(id, auth.TokenFromRequest(c.R)) {
		c.Error("Session not found, or it is your own active session")
		return
	}
	c.Success("Session revoked", nil)
}

// clearEvents purges stored history. Admin only (listed in modifying).
func clearEvents(c *Ctx) {
	kind := c.Str("kind")
	if kind != "" && kind != "all" {
		db.Exec("DELETE FROM events_log WHERE kind = ?", kind)
	} else {
		db.Exec("DELETE FROM events_log")
	}
	// The purge itself is re-audited by Ctx.recordAudit after this response.
	c.Success("History cleared", nil)
}
