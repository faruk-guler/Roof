package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"fantom/internal/auth"
	"fantom/internal/db"
)

func init() {
	register("login", loginAction)
	register("logout", logoutAction)
	register("check_auth", checkAuthAction)
	register("change_password", changePasswordAction)
}

func loginAction(c *Ctx) {
	if c.R.Method != http.MethodPost {
		c.Error("Invalid request method")
		return
	}
	username := strings.ToLower(strings.TrimSpace(c.Str("username")))
	if username == "" {
		c.Error("Username cannot be empty")
		return
	}
	password := c.Str("password")
	if password == "" {
		c.Error("Password cannot be empty")
		return
	}

	s := c.Sess
	if time.Now().Before(s.Lockout) {
		wait := int(time.Until(s.Lockout).Seconds()) + 1
		c.Error(fmt.Sprintf("Too many failed attempts. Try again in %d seconds.", wait))
		return
	}

	fail := func() {
		s.Attempts++
		if s.Attempts >= 5 {
			s.Lockout = time.Now().Add(60 * time.Second)
			s.Attempts = 0
		}
		// Failed sign-ins are part of the audit trail: login is not in the
		// modifying whitelist, so recordAudit never sees it.
		LogEvent("audit", "login_failed", "warn", username, 0, 0, "Incorrect username or password")
		c.Error("Incorrect username or password")
	}

	row, err := db.QueryRow("SELECT role, password_hash FROM users WHERE username = ?", username)
	if err != nil || row == nil {
		fail()
		return
	}
	if auth.VerifyPassword(db.Str(row, "password_hash"), password) {
		role := db.Str(row, "role")
		mustChange := isFactoryCredential(username, password)
		c.Sess = auth.Login(c.W, s, role, username, mustChange)
		LogEvent("audit", "login", "info", username, 0, 0, "User signed in")
		c.Success("Login successful", map[string]any{
			"csrf_token": c.Sess.CSRF, "role": role, "username": username,
			"must_change_password": mustChange,
		})
	} else {
		fail()
	}
}

func logoutAction(c *Ctx) {
	auth.Logout(c.W, c.R)
	c.Success("Logged out", nil)
}

func checkAuthAction(c *Ctx) {
	s := c.Sess
	loggedIn := s != nil && (s.Role == "admin" || s.Role == "readonly")
	csrf := ""
	role, username := "guest", ""
	mustChange := false
	if loggedIn {
		auth.EnsureCSRF(s)
		csrf = s.CSRF
		role, username = s.Role, s.Username
		mustChange = s.MustChange
	}
	c.Success("", map[string]any{
		"logged_in": loggedIn, "csrf_token": csrf, "role": role, "username": username,
		"must_change_password": mustChange,
	})
}

func changePasswordAction(c *Ctx) {
	oldPassword := c.Str("old_password")
	newPassword := c.Str("new_password")
	if oldPassword == "" || newPassword == "" {
		c.Error("All fields are required")
		return
	}

	if len(newPassword) < 6 {
		c.Error("New password must be at least 6 characters")
		return
	}
	row, err := db.QueryRow("SELECT id, password_hash FROM users WHERE username = ?", c.Sess.Username)
	if err != nil || row == nil {
		c.Error("Current password incorrect")
		return
	}
	if !auth.VerifyPassword(db.Str(row, "password_hash"), oldPassword) {
		c.Error("Current password incorrect")
		return
	}
	newHash, err := auth.HashPassword(newPassword)
	if err != nil {
		c.Error("Could not hash password")
		return
	}
	if _, err := db.Exec("UPDATE users SET password_hash = ? WHERE id = ?", newHash, db.Int(row, "id")); err != nil {
		c.Error("Could not update password")
		return
	}
	// A new password invalidates every other session of this account, and it
	// satisfies the factory-credential warning.
	auth.RevokeUserExcept(c.Sess.Username, auth.TokenFromRequest(c.R))
	auth.ClearMustChange(c.Sess)
	c.Success("Password updated successfully", nil)
}

// isFactoryCredential reports the seeded default logins (db.go creates root with
// password "admin" and readonly with "readonly" on a fresh database). The check
// is free because the plaintext password is already in hand, and it stops
// matching as soon as the password is changed.
func isFactoryCredential(username, password string) bool {
	return (username == "root" && password == "admin") ||
		(username == "readonly" && password == "readonly")
}
