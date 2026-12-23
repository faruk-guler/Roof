package api

import (
	"net/http"
	"regexp"
	"strings"

	"fantom/internal/auth"
	"fantom/internal/db"
)

func init() {
	register("get_users", getUsers)
	register("add_user", addUser)
	register("update_user", updateUser)
	register("delete_user", deleteUser)
}

var usernameRe = regexp.MustCompile(`^[a-z0-9_.-]{2,32}$`)

func normalizeUsername(u string) string {
	return strings.ToLower(strings.TrimSpace(u))
}

func countAdmins() int {
	return countQuery("SELECT COUNT(*) FROM users WHERE role = 'admin'")
}

func getUsers(c *Ctx) {
	if c.Sess.Role != "admin" {
		c.ErrorHTTP(http.StatusForbidden, "Unauthorized action (Read-Only account)")
		return
	}
	rows, err := db.Query("SELECT id, username, role, created_at FROM users ORDER BY id")
	if err != nil {
		c.Error("Could not load users")
		return
	}
	c.Success("", map[string]any{"users": rows})
}

func addUser(c *Ctx) {
	username := normalizeUsername(c.Str("username"))
	password := c.Str("password")
	role := c.Str("role")
	if !usernameRe.MatchString(username) {
		c.Error("Invalid username (2-32 chars: letters, digits, _ . -)")
		return
	}
	if msg := auth.CheckPassword(password); msg != "" {
		c.Error(msg)
		return
	}
	if role != "admin" && role != "readonly" {
		c.Error("Invalid role")
		return
	}
	if countQuery("SELECT COUNT(*) FROM users WHERE username = ?", username) > 0 {
		c.Error("Username already exists")
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		c.Error("Could not hash password")
		return
	}
	if _, err := db.Exec("INSERT INTO users (username, password_hash, role) VALUES (?, ?, ?)", username, hash, role); err != nil {
		c.Error("Could not create user")
		return
	}
	c.Audit(0, username, "role: "+role)
	c.Success("User created successfully", nil)
}

func updateUser(c *Ctx) {
	id := c.Int("id")
	row, _ := db.QueryRow("SELECT username, role FROM users WHERE id = ?", id)
	if row == nil {
		c.Error("User not found")
		return
	}
	oldRole := db.Str(row, "role")
	role := oldRole
	if c.Has("role") {
		role = c.Str("role")
	}
	if role != "admin" && role != "readonly" {
		c.Error("Invalid role")
		return
	}
	if oldRole == "admin" && role != "admin" && countAdmins() <= 1 {
		c.Error("Cannot demote the last Root user")
		return
	}
	if password := c.Str("password"); password != "" {
		if msg := auth.CheckPassword(password); msg != "" {
			c.Error(msg)
			return
		}
		hash, err := auth.HashPassword(password)
		if err != nil {
			c.Error("Could not hash password")
			return
		}
		if _, err := db.Exec("UPDATE users SET role = ?, password_hash = ? WHERE id = ?", role, hash, id); err != nil {
			c.Error("Could not update user")
			return
		}
	} else if _, err := db.Exec("UPDATE users SET role = ? WHERE id = ?", role, id); err != nil {
		c.Error("Could not update user")
		return
	}
	// A role or password change must not leave an existing session running with
	// the old identity for the rest of its TTL, so drop this user's other
	// sessions. The caller's own session survives (an admin editing themselves
	// is not logged out mid-request).
	if role != oldRole || c.Str("password") != "" {
		auth.RevokeUserExcept(db.Str(row, "username"), auth.TokenFromRequest(c.R))
		auth.SetRole(db.Str(row, "username"), role)
	}
	// Root resets its own password here, so the default-password band goes too.
	if c.Str("password") != "" && c.Sess != nil && c.Sess.Username == db.Str(row, "username") {
		auth.ClearMustChange(c.Sess)
	}
	reset := ""
	if c.Str("password") != "" {
		reset = "password reset"
	}
	c.Audit(0, db.Str(row, "username"), change("role", oldRole, role), reset)
	c.Success("User updated successfully", nil)
}

func deleteUser(c *Ctx) {
	id := c.Int("id")
	row, _ := db.QueryRow("SELECT username, role FROM users WHERE id = ?", id)
	if row == nil {
		c.Error("User not found")
		return
	}
	if db.Str(row, "username") == c.Sess.Username {
		c.Error("You cannot delete your own account")
		return
	}
	if db.Str(row, "role") == "admin" && countAdmins() <= 1 {
		c.Error("Cannot delete the last Root user")
		return
	}
	if _, err := db.Exec("DELETE FROM users WHERE id = ?", id); err != nil {
		c.Error("Could not delete user")
		return
	}
	// Self-deletion is refused above, so no session needs protecting here: a
	// deleted account must lose access immediately instead of riding out its TTL.
	auth.RevokeUserExcept(db.Str(row, "username"), "")
	c.Audit(0, db.Str(row, "username"))
	c.Success("User deleted successfully", nil)
}
