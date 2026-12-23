package api

import (
	"fmt"
	"net/http"
	"strings"

	"fantom/internal/auth"
	"fantom/internal/db"
)

func init() {
	register("login", loginAction)
	register("logout", logoutAction)
	register("check_auth", checkAuthAction)
	register("change_password", changePasswordAction)
}

// maxUsernameLen matches usernameRe in users.go.
const maxUsernameLen = 32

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

	// Anything longer than the longest valid username cannot exist. Cutting it
	// here keeps attacker-sized text out of the limiter and the event log.
	if len(username) > maxUsernameLen {
		username = strings.ToValidUTF8(username[:maxUsernameLen], "")
	}

	addr := auth.ClientAddr(c.R)
	if wait := auth.BeginLogin(addr, username); wait > 0 {
		c.Error(fmt.Sprintf("Too many failed attempts. Try again in %d seconds.", int(wait.Seconds())+1))
		return
	}

	fail := func() {
		// Failed sign-ins are part of the audit trail: login is not in the
		// modifying whitelist, so recordAudit never sees it.
		LogEvent("audit", "login_failed", "warn", username, 0, 0, "Incorrect username or password")
		c.Error("Incorrect username or password")
	}

	row, err := db.QueryRow("SELECT role, password_hash FROM users WHERE username = ?", username)
	if err != nil || row == nil {
		auth.SpendPasswordCheck(password)
		fail()
		return
	}
	if auth.VerifyPassword(db.Str(row, "password_hash"), password) {
		role := db.Str(row, "role")
		mustChange := isFactoryCredential(username, password)
		auth.LoginSucceeded(addr, username)
		c.Sess = auth.Login(c.W, c.Sess, role, username, mustChange)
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
	// POST only: the session cookie is SameSite=Lax, so a link or an image on
	// another site cannot sign the user out.
	if c.R.Method != http.MethodPost {
		c.Error("Invalid request method")
		return
	}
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

	if msg := auth.CheckPassword(newPassword); msg != "" {
		c.Error(msg)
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
// password "root" and readonly with "readonly" on a fresh database;
// earlier releases used root/admin). It only drives an optional reminder. The check
// is free because the plaintext password is already in hand, and it stops
// matching as soon as the password is changed.
func isFactoryCredential(username, password string) bool {
	return (username == "root" && (password == "root" || password == "admin")) ||
		(username == "readonly" && password == "readonly")
}
