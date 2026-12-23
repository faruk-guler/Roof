// Package api implements the api.php?action=... contract in Go so the
// existing vanilla JS frontend works unchanged.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"fantom/internal/auth"
	"fantom/internal/db"
	"fantom/internal/events"
)

type Ctx struct {
	W    http.ResponseWriter
	R    *http.Request
	Sess *auth.Session
	// Action is the requested api.php action, kept so Respond can audit
	// successful mutating calls without touching any individual handler.
	Action string

	input       map[string]any
	inputParsed bool

	auditDetail string // set by Audit
	auditSubnet int
	noAudit     bool // nothing worth a line in the audit log
}

// Request body limits in bytes.
const (
	maxJSONBody   = 1 << 20
	maxBackupBody = 512 << 20 // streamed to disk, not held in memory
)

var handlers = map[string]func(*Ctx){}

func register(action string, h func(*Ctx)) { handlers[action] = h }

// modifying actions require admin role + CSRF (api.php $modifying_actions)
var modifying = map[string]bool{
	"add_subnet": true, "edit_subnet": true, "delete_subnet": true,
	"save_ip": true, "delete_ip": true, "scan_subnet": true, "ping_ip": true,
	"snmp_discover": true, "bulk_update_ips": true,
	"reset_db": true, "restore_db": true, "save_settings": true,
	"add_tag": true, "edit_tag": true, "delete_tag": true,
	"add_user": true, "update_user": true, "delete_user": true,
	"save_location": true, "delete_location": true, "save_rack": true, "delete_rack": true,
	"save_device": true, "delete_device": true, "move_device": true,
	"save_port": true, "delete_port": true, "save_link": true, "delete_link": true,
	"topology_discover": true, "topology_apply_links": true, "save_map": true,
	"check_ports": true, "set_port_alert": true,
	"clear_events": true, "revoke_session": true,
	"save_monitor": true, "delete_monitor": true, "check_monitor": true,
}

// csrfOnly actions require a valid CSRF token but any authenticated role
// (e.g. a read-only user changing their own password).
var csrfOnly = map[string]bool{
	"change_password": true,
}

func (c *Ctx) parseInput() {
	if c.inputParsed {
		return
	}
	c.inputParsed = true
	c.input = map[string]any{}
	if c.R.Method == http.MethodPost && strings.Contains(c.R.Header.Get("Content-Type"), "application/json") {
		json.NewDecoder(c.R.Body).Decode(&c.input)
	}
}

// Str reads a JSON body field as string (PHP loose-cast semantics).
func (c *Ctx) Str(key string) string {
	c.parseInput()
	v, ok := c.input[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		if t {
			return "1"
		}
		return ""
	default:
		return fmt.Sprint(t)
	}
}

func (c *Ctx) Int(key string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(c.Str(key)))
	return n
}

// Has reports whether the field was present and non-null (isset semantics).
func (c *Ctx) Has(key string) bool {
	c.parseInput()
	v, ok := c.input[key]
	return ok && v != nil
}

// IntSlice reads a JSON array of numbers.
func (c *Ctx) IntSlice(key string) []int {
	c.parseInput()
	arr, ok := c.input[key].([]any)
	if !ok {
		return nil
	}
	out := []int{}
	for _, v := range arr {
		if f, ok := v.(float64); ok && int(f) > 0 {
			out = append(out, int(f))
		}
	}
	return out
}

func (c *Ctx) Q(key string) string { return c.R.URL.Query().Get(key) }
func (c *Ctx) QInt(key string) int {
	n, _ := strconv.Atoi(c.Q(key))
	return n
}

func (c *Ctx) Respond(status, message string, data map[string]any) {
	payload := map[string]any{"status": status, "message": message}
	for k, v := range data {
		payload[k] = v
	}
	c.W.Header().Set("Content-Type", "application/json")
	json.NewEncoder(c.W).Encode(payload)
	c.recordAudit(status, message)
}

// recordAudit writes one events_log row per successful mutating call. Hooking
// Respond covers the whole handler registry from a single interception point,
// so new actions are audited automatically. Read-only actions are skipped.
func (c *Ctx) recordAudit(status, message string) {
	if status != "success" || c.noAudit || c.Sess == nil || c.Sess.Username == "" {
		return
	}
	if !modifying[c.Action] && !csrfOnly[c.Action] {
		return
	}
	if c.auditDetail != "" {
		message += ": " + c.auditDetail
	}
	LogEvent("audit", c.Action, "info", c.Sess.Username, c.auditSubnet, 0, message)
}

func (c *Ctx) Error(msg string)                        { c.Respond("error", msg, nil) }
func (c *Ctx) Success(msg string, data map[string]any) { c.Respond("success", msg, data) }

func (c *Ctx) ErrorHTTP(code int, msg string) {
	c.W.WriteHeader(code)
	c.Error(msg)
}

// Handler dispatches /api.php requests exactly like the PHP router.
func Handler(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			// The detail goes to the server log only: echoing it to the caller
			// leaks internals such as driver errors and SQL fragments.
			log.Printf("API panic [%s]: %v\n%s", r.URL.Query().Get("action"), rec, debug.Stack())
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]any{
				"status": "error", "message": "Internal server error",
			})
		}
	}()

	action := r.URL.Query().Get("action")
	// Bound the request body: login is reachable without a session, so an
	// unlimited body would let anyone exhaust memory. A backup gets more room.
	limit := int64(maxJSONBody)
	if action == "restore_db" {
		limit = maxBackupBody
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	c := &Ctx{W: w, R: r, Action: action}

	// Public auth actions
	if action == "login" || action == "logout" || action == "check_auth" {
		c.Sess = auth.FromRequest(r) // nil for a visitor who is not signed in
		if h, ok := handlers[action]; ok {
			h(c)
		}
		return
	}

	sess := auth.FromRequest(r)
	if sess == nil || (sess.Role != "admin" && sess.Role != "readonly") {
		c.ErrorHTTP(http.StatusUnauthorized, "Unauthorized access")
		return
	}
	c.Sess = sess

	// backup_db: admin-only GET download (no CSRF, like PHP)
	if action == "backup_db" && sess.Role != "admin" {
		c.ErrorHTTP(http.StatusForbidden, "Unauthorized action (Read-Only account)")
		return
	}

	if modifying[action] || csrfOnly[action] {
		if modifying[action] && sess.Role != "admin" {
			c.ErrorHTTP(http.StatusForbidden, "Unauthorized action (Read-Only account)")
			return
		}
		// Header only: a CSRF token in the query string ends up in proxy and
		// access logs and in Referer headers.
		clientToken := r.Header.Get("X-CSRF-Token")
		if sess.CSRF == "" || subtle.ConstantTimeCompare([]byte(sess.CSRF), []byte(clientToken)) != 1 {
			c.ErrorHTTP(http.StatusForbidden, "Invalid or missing CSRF token")
			return
		}
	}

	h, ok := handlers[action]
	if !ok {
		c.Error("Invalid operation")
		return
	}
	h(c)
}

// Events is the SSE endpoint (/api/events): live alarms, status and progress.
func Events(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromRequest(r)
	if sess == nil || (sess.Role != "admin" && sess.Role != "readonly") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]any{"status": "error", "message": "Unauthorized access"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := events.Default.Subscribe()
	defer events.Default.Unsubscribe(ch)

	fmt.Fprint(w, "event: hello\ndata: {}\n\n")
	flusher.Flush()

	// The stream outlives the request that opened it, so the session has to be
	// checked again: a signed-out, revoked or deleted user must stop receiving.
	valid := func() bool { return auth.FromRequest(r) == sess }

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case ev := <-ch:
			if !valid() {
				return
			}
			data, err := json.Marshal(ev.Data)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data)
			flusher.Flush()
		case <-ticker.C:
			if !valid() {
				return
			}
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

// ---------------------------------------------------------------------------
// Live event helpers shared by write endpoints and the poller
// ---------------------------------------------------------------------------

// PublishIPStatus refreshes open browsers without recording an event.
func PublishIPStatus(ip string, subnetID int, status, hostname string) {
	events.Publish("ip_status", map[string]any{
		"ip": ip, "subnet_id": subnetID, "status": status, "hostname": hostname,
	})
}

// EmitIPStatus announces and records that an address went up or down. Call it
// only when that really changed; otherwise use PublishIPStatus.
func EmitIPStatus(ip string, subnetID int, status, hostname string) {
	row, _ := db.QueryRow("SELECT id, watch FROM ip_addresses WHERE subnet_id = ? AND ip = ?", subnetID, ip)
	ipID, watched := db.Int(row, "id"), db.Int(row, "watch") == 1
	events.Publish("ip_status", map[string]any{
		"ip": ip, "subnet_id": subnetID, "status": status, "hostname": hostname, "watched": watched,
	})
	if ipID > 0 {
		emitDeviceAlarm(ipID, status, watched)
	}
	// Persist the transition so the Tasks & Events tab and the notification
	// centre keep history after the SSE clients are gone.
	severity := "info"
	if status == "offline" {
		severity = "warn"
		if watched {
			severity = "error"
		}
	}
	msg := fmt.Sprintf("%s is now %s", ip, status)
	if hostname != "" {
		msg += " (" + hostname + ")"
	}
	LogEvent("alarm", "ip_status", severity, "", subnetID, ipID, msg)
}

// emitDeviceAlarm tells about rack devices linked to the address.
func emitDeviceAlarm(ipID int, status string, watched bool) {
	devs, err := db.Query("SELECT id, name FROM devices WHERE ip_id = ?", ipID)
	if err != nil {
		return
	}
	for _, d := range devs {
		events.Publish("device_alarm", map[string]any{
			"device_id": db.Int(d, "id"), "device_name": db.Str(d, "name"),
			"ip_id": ipID, "status": status, "watched": watched,
		})
		severity := "info"
		if status == "offline" {
			severity = "error"
		}
		LogEvent("alarm", "device_alarm", severity, "", 0, ipID,
			fmt.Sprintf("Device %s is %s", db.Str(d, "name"), status))
	}
}

func EmitTopologyChanged() { events.Publish("topology_changed", map[string]any{}) }
